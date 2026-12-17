// Command orthrus-agent is the Charon Orthrus reverse-proxy agent.
//
// The agent dials out to a Charon server over a secure WebSocket connection and
// multiplexes Docker socket streams back using yamux.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/styxworks/charon/agent/leash"
	"github.com/styxworks/charon/agent/privdrop"
)

// Liveness protocol. The running agent rewrites livenessFilePath every
// livenessTouchInterval; the Docker HEALTHCHECK runs `orthrus-agent -healthcheck`,
// which fails once the file is older than livenessStaleAfter. The scratch image
// has no shell, so this binary is its own probe.
const (
	// livenessFilePath is pre-created at build time with mode 0666 (see Dockerfile):
	// PUID/PGID are operator-chosen at runtime, so any uid must be able to write it.
	livenessFilePath      = "/orthrus-healthy"
	livenessTouchInterval = 15 * time.Second
	livenessStaleAfter    = 3 * livenessTouchInterval
	healthcheckFlag       = "-healthcheck"
	healthcheckLongFlag   = "--healthcheck"
)

// wantsHealthcheck reports whether args (os.Args[1:]) invoke healthcheck mode.
// It checks only the first argument, since the Docker HEALTHCHECK and the
// generated install snippets always invoke this binary with -healthcheck as
// its sole argument; checking only that position (rather than scanning every
// arg) avoids a false match when some other flag's value happens to equal
// "-healthcheck".
func wantsHealthcheck(args []string) bool {
	return len(args) == 1 && (args[0] == healthcheckFlag || args[0] == healthcheckLongFlag)
}

// checkLiveness returns an error unless path exists and was modified within
// livenessStaleAfter of now.
func checkLiveness(path string, now time.Time) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("liveness file %s: %w", path, err)
	}
	if age := now.Sub(info.ModTime()); age > livenessStaleAfter {
		return fmt.Errorf("liveness file %s is stale: last touched %s ago (limit %s)", path, age.Round(time.Second), livenessStaleAfter)
	}
	return nil
}

// runHealthcheck is the -healthcheck mode body. It returns the process exit code
// and prints a one-line reason to stderr on failure.
func runHealthcheck(path string) int {
	if err := checkLiveness(path, time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "orthrus healthcheck: unhealthy: %v\n", err)
		return 1
	}
	return 0
}

// touchLiveness writes the current unix timestamp to path. os.WriteFile truncates an
// existing file, so only write permission on the file itself is required.
func touchLiveness(path string) error {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	if err := os.WriteFile(path, []byte(ts), 0o666); err != nil { //nolint:gosec // G306: the liveness file is intentionally world-writable so any PUID/PGID can update it
		return fmt.Errorf("write liveness file %s: %w", path, err)
	}
	return nil
}

// runLivenessToucher touches path immediately and then every interval until ctx is
// done. A failed write is logged, never fatal: the Docker healthcheck is the signal.
func runLivenessToucher(ctx context.Context, log *logrus.Logger, path string, interval time.Duration) {
	touch := func() {
		if err := touchLiveness(path); err != nil {
			log.WithError(err).Warn("orthrus: cannot update liveness file; docker healthcheck may fail")
		}
	}
	touch()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			touch()
		}
	}
}

// authKeySource records where the agent key came from. It is logged; the key is not.
type authKeySource string

const (
	authKeySourceFile authKeySource = "file"
	authKeySourceEnv  authKeySource = "env"
	authKeySourceFlag authKeySource = "flag"
)

// resolveAuthKey picks the agent key. fileSet reports whether ORTHRUS_AUTH_KEY_FILE
// was set, and fileKey holds its already-read contents. Setting both the file and
// ORTHRUS_AUTH_KEY is an error; the file otherwise wins over env and flag.
func resolveAuthKey(fileSet bool, fileKey, envKey, flagKey string) (string, authKeySource, error) {
	switch {
	case fileSet && envKey != "":
		return "", "", errors.New("orthrus: set only one of ORTHRUS_AUTH_KEY_FILE and ORTHRUS_AUTH_KEY")
	case fileSet:
		return fileKey, authKeySourceFile, nil
	case envKey != "":
		return envKey, authKeySourceEnv, nil
	case flagKey != "":
		return flagKey, authKeySourceFlag, nil
	default:
		return "", "", errors.New("orthrus: auth key required — set ORTHRUS_AUTH_KEY_FILE, ORTHRUS_AUTH_KEY env var or --auth-key flag")
	}
}

func main() {
	// Healthcheck mode runs before key-file reads and privilege drop so that
	// `docker exec`/HEALTHCHECK stays cheap and side-effect-free.
	if wantsHealthcheck(os.Args[1:]) {
		os.Exit(runHealthcheck(livenessFilePath))
	}

	log := logrus.New()

	// Read the key file before dropping root: a root-owned or 0600 secret is only
	// readable at this point. Its path is an env var, so no flag parsing is needed.
	keyFileSet := os.Getenv(authKeyFileEnv) != ""
	var fileKey string
	if keyFileSet {
		k, err := readAuthKeyFile(os.Getenv(authKeyFileEnv))
		if err != nil {
			log.WithError(err).Fatal("orthrus: cannot use the auth key file")
		}
		fileKey = k
	}

	// Drop root before any flag, config, or network work. No-op when not root.
	if err := privdrop.DropPrivileges(log); err != nil {
		log.WithError(err).Fatal("orthrus: privilege drop failed")
	}

	var (
		serverURL  = flag.String("server-url", "", "WebSocket URL of the Charon Orthrus endpoint (wss://...)")
		authKey    = flag.String("auth-key", "", "Orthrus auth key; prefer ORTHRUS_AUTH_KEY_FILE or ORTHRUS_AUTH_KEY")
		agentID    = flag.String("agent-id", "", "UUID of this agent (from provisioning response)")
		dockerSock = flag.String("docker-socket", "/var/run/docker.sock", "Path to Docker socket")
		logLevel   = flag.String("log-level", "info", "Log level: debug, info, warn, error")
	)
	flag.Parse()

	lvl, err := logrus.ParseLevel(*logLevel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "orthrus: invalid log level %q\n", *logLevel)
		os.Exit(1)
	}
	log.SetLevel(lvl)

	key, keySource, err := resolveAuthKey(keyFileSet, fileKey, os.Getenv("ORTHRUS_AUTH_KEY"), *authKey)
	if err != nil {
		log.Fatal(err)
	}
	if keySource == authKeySourceFlag {
		log.Warn("orthrus: the auth key flag is visible in process listings; use ORTHRUS_AUTH_KEY_FILE")
	}

	svrURL := os.Getenv("ORTHRUS_SERVER_URL")
	if svrURL == "" {
		svrURL = *serverURL
	}
	if svrURL == "" {
		log.Fatal("orthrus: server URL required — set ORTHRUS_SERVER_URL env var or --server-url flag")
	}

	dockSock := os.Getenv("ORTHRUS_DOCKER_SOCKET")
	if dockSock == "" {
		dockSock = *dockerSock
	}

	allowInsecure, err := parseAllowInsecureWS(os.Getenv("ORTHRUS_ALLOW_INSECURE_WS"))
	if err != nil {
		log.WithError(err).Fatal("orthrus: invalid ORTHRUS_ALLOW_INSECURE_WS")
	}
	if err := validateServerURL(svrURL, allowInsecure); err != nil {
		log.WithError(err).Fatal("orthrus: invalid server URL")
	}
	svrURL = normalizeServerURL(svrURL)

	agentName := os.Getenv("ORTHRUS_AGENT_ID")
	if agentName == "" {
		agentName = *agentID
	}
	if agentName == "" {
		agentName = "unknown"
	}

	// NEVER log the auth key value.
	log.WithFields(logrus.Fields{
		"server_url":      svrURL,
		"agent_id":        agentName,
		"docker_socket":   dockSock,
		"uid":             os.Geteuid(),
		"gid":             os.Getegid(),
		"auth_key":        "[REDACTED]",
		"auth_key_source": string(keySource),
	}).Info("orthrus agent starting")

	if err := checkDockerSocket(dockSock); err != nil {
		log.WithError(err).Warn("orthrus: docker socket is not usable; Docker proxy requests will fail")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go runLivenessToucher(ctx, log, livenessFilePath, livenessTouchInterval)

	l := leash.New(leash.Config{
		ServerURL:  svrURL,
		AuthKey:    key,
		AgentID:    agentName,
		DockerSock: dockSock,
		Log:        log,
	})

	if err := l.Run(ctx); err != nil && err != context.Canceled {
		log.WithError(err).Fatal("orthrus agent exited with error")
	}
	log.Info("orthrus agent stopped")
}

// checkDockerSocket dials the Docker socket once to confirm the effective
// uid/gid can reach it. The socket is mounted read-only and is owned by the
// host docker group, so the agent's PGID must equal that group's GID.
//
// The path is operator-supplied configuration. It must be absolute and must
// name an existing unix socket before the dial is attempted.
func checkDockerSocket(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("docker socket %s must be an absolute path", path)
	}
	clean := filepath.Clean(path)

	info, err := os.Stat(clean) //nolint:gosec // G703: path is operator-supplied unix socket config validated above, not request input
	if err != nil {
		switch {
		case errors.Is(err, os.ErrPermission):
			return dockerSocketPermissionError(clean, err)
		case errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("docker socket %s not found: is it mounted?: %w", clean, err)
		default:
			return fmt.Errorf("stat docker socket %s: %w", clean, err)
		}
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s is not a unix socket", clean)
	}

	conn, err := net.Dial("unix", clean) //nolint:gosec // G704: path is operator-supplied unix socket config validated above, not request input
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return dockerSocketPermissionError(clean, err)
		}
		return fmt.Errorf("dial docker socket %s: %w", clean, err)
	}
	return conn.Close()
}

// dockerSocketPermissionError explains how to fix a uid/gid mismatch with the
// Docker socket's owning group.
func dockerSocketPermissionError(path string, err error) error {
	return fmt.Errorf("docker socket %s not accessible to uid=%d gid=%d: set PGID to the host docker group GID (`getent group docker`): %w",
		path, os.Geteuid(), os.Getegid(), err)
}

const orthrusConnectPath = "/api/v1/ws/orthrus/connect"

// normalizeServerURL ensures the URL has the canonical Orthrus WebSocket path.
// Users often provide just the base URL (e.g. ws://host:port); this function
// appends the connect path when the URL has no path set.
func normalizeServerURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = orthrusConnectPath
		logrus.StandardLogger().WithField("normalized_url", u.String()).
			Warn("orthrus: server URL had no path; appended canonical connect path")
	}
	return u.String()
}

// cgnatPrefix is the carrier-grade NAT range (RFC 6598), which Tailscale uses.
// netip.Addr.IsPrivate does not cover it.
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// privateSuffixes are name suffixes reserved for private use, so they cannot
// resolve to public hosts: mDNS (RFC 6762), home.arpa (RFC 8375) and internal
// (ICANN, 2024).
var privateSuffixes = []string{".local", ".home.arpa", ".internal"}

// isPrivateAgentHost reports whether host names a network that may carry an
// unencrypted ws:// link without an explicit opt-in. Private means loopback,
// RFC 1918, CGNAT, or IPv6 ULA addresses; localhost names; single-label names
// (such as a Compose service); and names under a private-use suffix. Link-local
// addresses and every other name are not private.
func isPrivateAgentHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsLoopback() || addr.IsPrivate() || cgnatPrefix.Contains(addr)
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range privateSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// isLoopbackHost reports whether host resolves only to the local machine.
func isLoopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().IsLoopback()
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

// parseAllowInsecureWS reads ORTHRUS_ALLOW_INSECURE_WS. An empty value means
// the opt-in is not set; any other unparsable value is an error.
func parseAllowInsecureWS(value string) (bool, error) {
	if value == "" {
		return false, nil
	}
	allow, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("ORTHRUS_ALLOW_INSECURE_WS=%q: %w", value, err)
	}
	return allow, nil
}

// validateServerURL rejects non-WebSocket schemes. ws:// is accepted without
// the opt-in only when the host is private (see isPrivateAgentHost). Any other
// ws:// host needs allowInsecure, so an unencrypted link to a public or
// link-local address is never the default.
func validateServerURL(rawURL string, allowInsecure bool) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse URL: %w", err)
	}

	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())

	switch scheme {
	case "wss":
		return nil
	case "ws":
		if !isPrivateAgentHost(host) && !allowInsecure {
			return fmt.Errorf("ws:// to %s is unencrypted; use wss:// or set ORTHRUS_ALLOW_INSECURE_WS=true", host)
		}
		if !isLoopbackHost(host) {
			logrus.StandardLogger().Warn("orthrus: ws:// connection is unencrypted; consider deploying Charon behind a TLS-terminating proxy")
		}
		return nil
	case "http", "https":
		return fmt.Errorf("expected WebSocket scheme wss:// (got %q); use wss:// instead of %s://", rawURL, scheme)
	default:
		return fmt.Errorf("unsupported scheme %q: expected wss://", u.Scheme)
	}
}
