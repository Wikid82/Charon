package hosticon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/styxworks/charon/backend/internal/network"
)

// testIndex is the selfh.st index shape the library reads (Name, Reference, Tags; other fields are ignored).
var testIndex = []map[string]string{
	{"Name": "Jellyfin", "Reference": "jellyfin", "Tags": "media, streaming", "WebP": "Yes"},
	{"Name": "Jellystat", "Reference": "jellystat", "Tags": "statistics", "WebP": "Yes"},
	{"Name": "Gitea", "Reference": "gitea", "Tags": "git, code", "WebP": "Yes"},
	{"Name": "Bad Ref", "Reference": "Not Valid", "Tags": "", "WebP": "Yes"},
}

// fakeCDN is an httptest stand-in for jsDelivr. It counts index and icon requests and can be told to fail.
type fakeCDN struct {
	server      *httptest.Server
	indexHits   atomic.Int32
	iconHits    atomic.Int32
	failIndex   atomic.Bool
	indexDelay  time.Duration
	indexBody   func() []byte
	iconHandler http.HandlerFunc
}

func newFakeCDN(t *testing.T) *fakeCDN {
	t.Helper()
	f := &fakeCDN{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index.json":
			f.indexHits.Add(1)
			if f.indexDelay > 0 {
				time.Sleep(f.indexDelay)
			}
			if f.failIndex.Load() {
				http.Error(w, "down", http.StatusInternalServerError)
				return
			}
			if f.indexBody != nil {
				_, _ = w.Write(f.indexBody())
				return
			}
			_ = json.NewEncoder(w).Encode(testIndex)
		case strings.HasPrefix(r.URL.Path, "/webp/"):
			f.iconHits.Add(1)
			if f.iconHandler != nil {
				f.iconHandler(w, r)
				return
			}
			_, _ = w.Write(mustWebP(t))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

// clock is a settable time source for the refresh backoff and TTL.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// newTestLibrary points a Library at the fake CDN with the production safety client, plus localhost (the fake server
// listens on 127.0.0.1, which the production client blocks).
func newTestLibrary(f *fakeCDN, c *clock) *Library {
	client := network.NewSafeHTTPClient(network.WithTimeout(5*time.Second), network.WithAllowLocalhost())
	return newLibrary(f.server.URL, client, c.Now)
}

func TestSelfhstBaseURL_IsTheFixedCDN(t *testing.T) {
	if selfhstBaseURL != "https://cdn.jsdelivr.net/gh/selfhst/icons@main" {
		t.Fatalf("selfhstBaseURL = %q", selfhstBaseURL)
	}
	if NewLibrary() == nil {
		t.Fatal("NewLibrary returned nil")
	}
}

func TestLibrary_SearchRanksExactPrefixThenSubstring(t *testing.T) {
	f := newFakeCDN(t)
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})

	got, err := lib.Search(context.Background(), "jelly", 10)
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}
	var refs []string
	for _, e := range got {
		refs = append(refs, e.Reference)
	}
	if strings.Join(refs, ",") != "jellyfin,jellystat" {
		t.Fatalf("Search(jelly) = %v, want [jellyfin jellystat]", refs)
	}

	got, err = lib.Search(context.Background(), "STREAMING", 10)
	if err != nil {
		t.Fatalf("Search(tag) error = %v", err)
	}
	if len(got) != 1 || got[0].Reference != "jellyfin" {
		t.Fatalf("Search(STREAMING) = %+v, want jellyfin via its tags", got)
	}

	got, err = lib.Search(context.Background(), "gitea", 1)
	if err != nil || len(got) != 1 || got[0].Reference != "gitea" {
		t.Fatalf("Search(gitea, limit 1) = %+v, %v", got, err)
	}
}

func TestLibrary_SearchDropsInvalidReferences(t *testing.T) {
	f := newFakeCDN(t)
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})
	got, err := lib.Search(context.Background(), "bad", 10)
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("Search(bad) returned entries with invalid references: %+v", got)
	}
}

func TestLibrary_ConcurrentSearchesFetchIndexOnce(t *testing.T) {
	f := newFakeCDN(t)
	f.indexDelay = 50 * time.Millisecond
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := lib.Search(context.Background(), "git", 5); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Search() error = %v", err)
	}
	if hits := f.indexHits.Load(); hits != 1 {
		t.Fatalf("index requests = %d, want 1 (single-flight)", hits)
	}
}

func TestLibrary_CancelledWaiterLeavesOthersUnaffected(t *testing.T) {
	f := newFakeCDN(t)
	f.indexDelay = 80 * time.Millisecond
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lib.Search(cancelled, "git", 5); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Search() error = %v, want context.Canceled", err)
	}

	// The refresh runs on its own context, so the other waiter still gets the index.
	got, err := lib.Search(context.Background(), "git", 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("Search after cancelled waiter = %+v, %v", got, err)
	}
}

func TestLibrary_BackoffAfterFailureThenRetry(t *testing.T) {
	f := newFakeCDN(t)
	f.failIndex.Store(true)
	c := &clock{now: time.Unix(1_000_000, 0)}
	lib := newTestLibrary(f, c)

	if _, err := lib.Search(context.Background(), "git", 5); !errors.Is(err, ErrLibraryUnavailable) {
		t.Fatalf("first Search() error = %v, want ErrLibraryUnavailable", err)
	}
	if _, err := lib.Search(context.Background(), "git", 5); !errors.Is(err, ErrLibraryUnavailable) {
		t.Fatalf("Search inside backoff error = %v, want ErrLibraryUnavailable", err)
	}
	if hits := f.indexHits.Load(); hits != 1 {
		t.Fatalf("index requests inside backoff = %d, want 1", hits)
	}

	c.Advance(retryAfter + time.Second)
	f.failIndex.Store(false)
	got, err := lib.Search(context.Background(), "git", 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("Search after backoff = %+v, %v", got, err)
	}
	if hits := f.indexHits.Load(); hits != 2 {
		t.Fatalf("index requests after backoff = %d, want 2", hits)
	}
}

func TestLibrary_StaleCopyServedWhenRefreshFails(t *testing.T) {
	f := newFakeCDN(t)
	c := &clock{now: time.Unix(1_000_000, 0)}
	lib := newTestLibrary(f, c)

	if _, err := lib.Search(context.Background(), "git", 5); err != nil {
		t.Fatalf("initial Search() error = %v", err)
	}
	c.Advance(indexTTL + time.Hour)
	f.failIndex.Store(true)

	got, err := lib.Search(context.Background(), "git", 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("stale Search() = %+v, %v; want the cached entry", got, err)
	}
}

func TestLibrary_OversizedIndexIsRejected(t *testing.T) {
	f := newFakeCDN(t)
	f.indexBody = func() []byte { return bytes.Repeat([]byte(" "), indexMaxBytes+1) }
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})
	if _, err := lib.Search(context.Background(), "git", 5); !errors.Is(err, ErrLibraryUnavailable) {
		t.Fatalf("Search(oversized index) error = %v, want ErrLibraryUnavailable", err)
	}
}

func TestLibrary_FetchReturnsNormalizedPNG(t *testing.T) {
	f := newFakeCDN(t)
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})

	out, err := lib.Fetch(context.Background(), "jellyfin")
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("Fetch() output is not a PNG: %v", err)
	}
	if hits := f.iconHits.Load(); hits != 1 {
		t.Fatalf("icon requests = %d, want 1", hits)
	}
}

func TestLibrary_FetchRefusesReferencesOutsideTheIndex(t *testing.T) {
	// Each crafted reference must fail before any icon request is made.
	crafted := []string{"", "../x", "a/b", "%2e%2e", "Jellyfin", "jellyfin.webp", "jellyfin?x=1", "unknown", "-lead"}
	for _, ref := range crafted {
		t.Run(fmt.Sprintf("ref=%q", ref), func(t *testing.T) {
			f := newFakeCDN(t)
			lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})
			_, err := lib.Fetch(context.Background(), ref)
			if !errors.Is(err, ErrUnknownReference) {
				t.Fatalf("Fetch(%q) error = %v, want ErrUnknownReference", ref, err)
			}
			if hits := f.iconHits.Load(); hits != 0 {
				t.Fatalf("Fetch(%q) made %d icon requests, want 0", ref, hits)
			}
		})
	}
}

func TestLibrary_FetchRefusesRedirects(t *testing.T) {
	f := newFakeCDN(t)
	f.iconHandler = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/elsewhere.webp", http.StatusFound)
	}
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})
	if _, err := lib.Fetch(context.Background(), "jellyfin"); !errors.Is(err, ErrDownloadFailed) {
		t.Fatalf("Fetch(redirect) error = %v, want ErrDownloadFailed", err)
	}
}

func TestLibrary_FetchNonOKIsDownloadFailure(t *testing.T) {
	f := newFakeCDN(t)
	f.iconHandler = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})
	if _, err := lib.Fetch(context.Background(), "jellyfin"); !errors.Is(err, ErrDownloadFailed) {
		t.Fatalf("Fetch(404) error = %v, want ErrDownloadFailed", err)
	}
}

func TestLibrary_FetchOversizedBodyIsRejected(t *testing.T) {
	f := newFakeCDN(t)
	f.iconHandler = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, MaxUploadBytes+1))
	}
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})
	if _, err := lib.Fetch(context.Background(), "jellyfin"); !errors.Is(err, ErrDownloadFailed) {
		t.Fatalf("Fetch(oversized) error = %v, want ErrDownloadFailed", err)
	}
}

func TestLibrary_FetchRejectsNonImageBody(t *testing.T) {
	f := newFakeCDN(t)
	f.iconHandler = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<svg></svg>")) }
	lib := newTestLibrary(f, &clock{now: time.Unix(1_000_000, 0)})
	if _, err := lib.Fetch(context.Background(), "jellyfin"); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("Fetch(svg body) error = %v, want ErrUnsupportedType", err)
	}
}

func TestLibrary_PreviewURLUsesTheFixedBase(t *testing.T) {
	lib := NewLibrary()
	want := selfhstBaseURL + "/webp/jellyfin.webp"
	if got := lib.PreviewURL("jellyfin"); got != want {
		t.Fatalf("PreviewURL() = %q, want %q", got, want)
	}
}
