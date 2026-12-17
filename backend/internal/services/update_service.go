package services

import (
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/network"
	"github.com/styxworks/charon/backend/internal/version"
)

type UpdateService struct {
	currentVersion string
	lastCheck      time.Time
	cachedResult   *UpdateInfo
	apiURL         string       // For testing
	httpClient     *http.Client // Test-only override; nil selects the default safe client
}

type UpdateInfo struct {
	Available      bool   `json:"available"`
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	ChangelogURL   string `json:"changelog_url"`
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
}

// githubAPIHost is the only host the update checker may be redirected to.
const githubAPIHost = "api.github.com"

// githubAPIMaxRedirects is the number of redirects the update checker follows.
const githubAPIMaxRedirects = 1

func NewUpdateService() *UpdateService {
	return &UpdateService{
		currentVersion: version.Version,
		apiURL:         "https://api.github.com/repos/StyxWorks/charon/releases/latest",
	}
}

// githubAPIRedirectPolicy wraps next (the safe client's SSRF-checking redirect
// hook) so a redirect is only followed when it targets https://api.github.com.
func githubAPIRedirectPolicy(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		// via holds the original request plus each followed hop, so a hop is
		// allowed only while len(via) <= githubAPIMaxRedirects.
		if len(via) > githubAPIMaxRedirects {
			return fmt.Errorf("update check exceeded %d redirect(s)", githubAPIMaxRedirects)
		}
		if req.URL.Scheme != "https" || req.URL.Host != githubAPIHost {
			return fmt.Errorf("update check refused redirect to %s", req.URL.Host)
		}
		return next(req, via)
	}
}

// newGitHubAPIClient returns the default outbound client for the update checker:
// SSRF-safe, one redirect at most, and only to api.github.com.
func newGitHubAPIClient() *http.Client {
	client := network.NewSafeHTTPClient(
		network.WithTimeout(5*time.Second),
		// The safe client refuses once len(via) >= MaxRedirects, and via counts the
		// original request, so one followed hop needs a limit of hops+1.
		network.WithMaxRedirects(githubAPIMaxRedirects+1),
	)
	client.CheckRedirect = githubAPIRedirectPolicy(client.CheckRedirect)
	return client
}

// SetAPIURL sets the GitHub API URL for testing.
// CRITICAL FIX: Added validation to prevent SSRF if this becomes user-exposed.
// This function returns an error if the URL is invalid or not a GitHub domain.
//
// Note: For testing purposes, this accepts HTTP URLs (for httptest.Server).
// In production, only HTTPS GitHub URLs should be used.
func (s *UpdateService) SetAPIURL(url string) error {
	parsed, err := neturl.Parse(url)
	if err != nil {
		return fmt.Errorf("invalid API URL: %w", err)
	}

	// Only allow HTTP/HTTPS
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return fmt.Errorf("API URL must use HTTP or HTTPS")
	}

	// For test servers (127.0.0.1 or localhost), allow any URL
	// This is safe because test servers are never exposed to user input
	host := parsed.Hostname()
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		s.apiURL = url
		return nil
	}

	// For production, only allow GitHub domains
	allowedHosts := []string{
		"api.github.com",
		"github.com",
	}

	hostAllowed := false
	for _, allowed := range allowedHosts {
		if parsed.Host == allowed {
			hostAllowed = true
			break
		}
	}

	if !hostAllowed {
		return fmt.Errorf("API URL must be a GitHub domain (api.github.com or github.com) or localhost for testing, got: %s", parsed.Host)
	}

	// Enforce HTTPS for production GitHub URLs
	if parsed.Scheme != "https" {
		return fmt.Errorf("GitHub API URL must use HTTPS")
	}

	s.apiURL = url
	return nil
}

// SetCurrentVersion sets the current version for testing.
func (s *UpdateService) SetCurrentVersion(v string) {
	s.currentVersion = v
}

// ClearCache clears the update cache for testing.
func (s *UpdateService) ClearCache() {
	s.cachedResult = nil
	s.lastCheck = time.Time{}
}

func (s *UpdateService) CheckForUpdates() (*UpdateInfo, error) {
	// Cache for 1 hour
	if s.cachedResult != nil && time.Since(s.lastCheck) < 1*time.Hour {
		return s.cachedResult, nil
	}

	// SetAPIURL already validates the URL against the github.com allowlist;
	// the default client additionally blocks private and loopback targets.
	client := s.outboundClient()

	req, err := http.NewRequest("GET", s.apiURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Charon-Update-Checker")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			logger.Log().WithError(err).Warn("failed to close update service response body")
		}
	}()

	if resp.StatusCode != http.StatusOK {
		// If rate limited or not found, just return no update available
		return &UpdateInfo{Available: false, CurrentVersion: s.currentVersion}, nil
	}

	var release githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, err
	}

	info := &UpdateInfo{
		Available:      updateAvailable(s.currentVersion, release.TagName),
		CurrentVersion: s.currentVersion,
		LatestVersion:  release.TagName,
		ChangelogURL:   releaseURL(release.HTMLURL),
	}

	s.cachedResult = info
	s.lastCheck = time.Now()

	return info, nil
}

// updateAvailable reports whether tag names a release strictly newer than
// running. Unversioned running builds ("dev") never report an
// update, and neither do non-SemVer or empty tags. A leading "v" on the tag is
// accepted; build metadata on either side is ignored.
func updateAvailable(running, tag string) bool {
	latest := strings.TrimPrefix(tag, "v")
	cmp, ok := version.Compare(running, latest)
	return ok && cmp < 0
}

// releaseURL returns raw only when it is an https link whose hostname is exactly
// github.com and which carries no userinfo. Anything else, including empty or
// unparseable input, yields "" so the UI never renders an unvetted link.
func releaseURL(raw string) string {
	parsed, err := neturl.Parse(raw)
	if err != nil {
		return ""
	}
	if parsed.Scheme != "https" || parsed.Hostname() != "github.com" || parsed.User != nil {
		return ""
	}
	return raw
}

// SetHTTPClient overrides the outbound client. Intended for tests that need
// to reach local httptest servers; production code never calls it.
func (s *UpdateService) SetHTTPClient(c *http.Client) {
	s.httpClient = c
}

// outboundClient returns the injected client, or the default SSRF-safe client.
func (s *UpdateService) outboundClient() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return newGitHubAPIClient()
}
