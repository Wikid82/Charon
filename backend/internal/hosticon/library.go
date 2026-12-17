package hosticon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/network"
)

// selfhstBaseURL is the only origin that icons are ever fetched from. It is a constant: there is no setting or
// environment variable that can change it.
const selfhstBaseURL = "https://cdn.jsdelivr.net/gh/selfhst/icons@main"

const (
	// indexMaxBytes caps the selfh.st index download (about 0.9 MB today).
	indexMaxBytes = 8 << 20
	// indexTTL is how long a fetched index is used before a refresh is attempted.
	indexTTL = 24 * time.Hour
	// retryAfter is the backoff after a failed refresh. While it runs, no new refresh starts.
	retryAfter = 5 * time.Minute
	// refreshTimeout bounds one index refresh. It runs on its own context, not a request's.
	refreshTimeout = 10 * time.Second
	// libraryHTTPTimeout bounds each individual request made to the CDN.
	libraryHTTPTimeout = 10 * time.Second
)

// referencePattern is the only shape of selfh.st reference that is ever put into a URL.
var referencePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var (
	// ErrLibraryUnavailable reports that the index could not be fetched and no copy is cached.
	ErrLibraryUnavailable = errors.New("icon library unavailable")
	// ErrUnknownReference reports a reference that is malformed or not in the index. No request is made for it.
	ErrUnknownReference = errors.New("unknown icon reference")
	// ErrDownloadFailed reports an icon download that did not return a usable body.
	ErrDownloadFailed = errors.New("icon download failed")
)

// LibraryEntry is one selfh.st icon as listed in the index.
type LibraryEntry struct {
	Reference string
	Name      string
	tags      string
}

// IconLibrary is what the API needs from the selfh.st library. The handler depends on this interface so its tests can
// use a fake.
type IconLibrary interface {
	Search(ctx context.Context, q string, limit int) ([]LibraryEntry, error)
	Fetch(ctx context.Context, reference string) ([]byte, error)
	PreviewURL(reference string) string
}

// index is one fetched copy of the selfh.st index.
type index struct {
	entries []LibraryEntry
	byRef   map[string]LibraryEntry
}

// Library reads the selfh.st index and downloads icons from selfhstBaseURL. Index refreshes are single-flight: one
// request runs at a time, on a context of its own, so that one cancelled caller cannot fail the others.
type Library struct {
	client  *http.Client
	baseURL string
	now     func() time.Time

	mu          sync.Mutex
	idx         *index        // last successful index; may be stale
	fetchedAt   time.Time     // when idx was fetched
	lastFailure time.Time     // when the last refresh failed; drives the backoff
	inflight    chan struct{} // non-nil while a refresh runs; closed when it ends
}

// NewLibrary returns the production library: the fixed selfh.st base, the SSRF-safe client and the real clock.
func NewLibrary() *Library {
	client := network.NewSafeHTTPClient(network.WithTimeout(libraryHTTPTimeout))
	return newLibrary(selfhstBaseURL, client, time.Now)
}

// newLibrary builds a Library with an injected base URL, client and clock. Tests use it to point at a fake CDN.
func newLibrary(baseURL string, client *http.Client, now func() time.Time) *Library {
	return &Library{client: client, baseURL: baseURL, now: now}
}

// Search returns up to limit icons whose name, reference or tags match q (case-insensitive). Exact matches rank first,
// then prefix matches, then substring matches; ties sort by name.
func (l *Library) Search(ctx context.Context, q string, limit int) ([]LibraryEntry, error) {
	idx, err := l.ensureIndex(ctx)
	if err != nil {
		return nil, err
	}

	needle := strings.ToLower(strings.TrimSpace(q))
	type ranked struct {
		entry LibraryEntry
		rank  int
	}
	var hits []ranked
	for _, e := range idx.entries {
		if rank := matchRank(e, needle); rank >= 0 {
			hits = append(hits, ranked{entry: e, rank: rank})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].rank != hits[j].rank {
			return hits[i].rank < hits[j].rank
		}
		return strings.ToLower(hits[i].entry.Name) < strings.ToLower(hits[j].entry.Name)
	})

	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]LibraryEntry, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.entry)
	}
	return out, nil
}

// matchRank scores one entry against a lower-case needle: 0 exact, 1 prefix, 2 substring, -1 no match.
func matchRank(e LibraryEntry, needle string) int {
	name := strings.ToLower(e.Name)
	ref := strings.ToLower(e.Reference)
	switch {
	case needle == "":
		return -1
	case name == needle || ref == needle:
		return 0
	case strings.HasPrefix(name, needle) || strings.HasPrefix(ref, needle):
		return 1
	case strings.Contains(name, needle) || strings.Contains(ref, needle) || strings.Contains(strings.ToLower(e.tags), needle):
		return 2
	default:
		return -1
	}
}

// Fetch downloads the WebP of a listed icon and returns it normalised to a PNG. The reference must match
// referencePattern and be present in the index; only then is a URL built, from the fixed base and that reference.
func (l *Library) Fetch(ctx context.Context, reference string) ([]byte, error) {
	if !referencePattern.MatchString(reference) {
		return nil, fmt.Errorf("fetch icon %q: %w", reference, ErrUnknownReference)
	}
	idx, err := l.ensureIndex(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := idx.byRef[reference]; !ok {
		return nil, fmt.Errorf("fetch icon %q: %w", reference, ErrUnknownReference)
	}

	body, err := l.get(ctx, l.PreviewURL(reference), MaxUploadBytes+1)
	if err != nil {
		return nil, fmt.Errorf("download icon %q: %w", reference, errors.Join(ErrDownloadFailed, err))
	}
	if len(body) > MaxUploadBytes {
		return nil, fmt.Errorf("download icon %q: body over %d bytes: %w", reference, MaxUploadBytes, ErrDownloadFailed)
	}
	return Normalize(ctx, body)
}

// PreviewURL returns the CDN URL of an icon's WebP. It is also the URL Fetch downloads from.
func (l *Library) PreviewURL(reference string) string {
	return l.baseURL + "/webp/" + reference + ".webp"
}

// ensureIndex returns a usable index. A fresh copy is used as is. Otherwise one refresh runs, and every caller waits
// for it or for its own context to end. During the backoff after a failure, the stale copy is served, or
// ErrLibraryUnavailable is returned when nothing is cached.
func (l *Library) ensureIndex(ctx context.Context) (*index, error) {
	l.mu.Lock()
	now := l.now()
	if l.idx != nil && now.Sub(l.fetchedAt) < indexTTL {
		idx := l.idx
		l.mu.Unlock()
		return idx, nil
	}

	if l.inflight == nil && (l.lastFailure.IsZero() || now.Sub(l.lastFailure) >= retryAfter) {
		done := make(chan struct{})
		l.inflight = done
		go l.refresh(done) //nolint:gosec // G118: the refresh is detached from the caller by design, so one cancelled request cannot fail the others
	}
	wait := l.inflight
	l.mu.Unlock()

	if wait == nil {
		return l.cachedOrUnavailable()
	}
	select {
	case <-wait:
		return l.cachedOrUnavailable()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// cachedOrUnavailable returns the last index fetched, even if stale, or ErrLibraryUnavailable when there is none.
func (l *Library) cachedOrUnavailable() (*index, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.idx != nil {
		return l.idx, nil
	}
	return nil, ErrLibraryUnavailable
}

// refresh fetches the index on a context of its own and publishes the result. It never holds mu during I/O.
func (l *Library) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
	defer cancel()

	idx, err := l.fetchIndex(ctx)

	l.mu.Lock()
	if err != nil {
		l.lastFailure = l.now()
		if l.idx != nil {
			logger.Log().WithError(err).Warn("selfh.st icon index refresh failed; serving the cached copy")
		} else {
			logger.Log().WithError(err).Warn("selfh.st icon index unavailable")
		}
	} else {
		l.idx = idx
		l.fetchedAt = l.now()
		l.lastFailure = time.Time{}
	}
	l.inflight = nil
	l.mu.Unlock()
	close(done)
}

// fetchIndex downloads and parses the index, keeping only entries whose reference is safe to use.
func (l *Library) fetchIndex(ctx context.Context) (*index, error) {
	body, err := l.get(ctx, l.baseURL+"/index.json", indexMaxBytes+1)
	if err != nil {
		return nil, fmt.Errorf("fetch selfh.st index: %w", err)
	}
	if len(body) > indexMaxBytes {
		return nil, fmt.Errorf("selfh.st index over %d bytes", indexMaxBytes)
	}

	var raw []struct {
		Name      string `json:"Name"`
		Reference string `json:"Reference"`
		Tags      string `json:"Tags"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("parse selfh.st index: %w", err)
	}

	built := &index{byRef: make(map[string]LibraryEntry, len(raw))}
	for _, r := range raw {
		if !referencePattern.MatchString(r.Reference) {
			continue
		}
		entry := LibraryEntry{Reference: r.Reference, Name: r.Name, tags: r.Tags}
		if _, dup := built.byRef[entry.Reference]; dup {
			continue
		}
		built.byRef[entry.Reference] = entry
		built.entries = append(built.entries, entry)
	}
	return built, nil
}

// get performs a size-capped GET through the library's safe client.
func (l *Library) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	return GetCapped(ctx, l.client, url, limit)
}

// GetCapped performs a GET through client and returns at most limit bytes of body. Any status other than 200 is an
// error. Redirects are refused by the safe client. Callers pass a client built by network.NewSafeHTTPClient.
func GetCapped(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	return body, nil
}
