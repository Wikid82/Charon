// Package network provides SSRF-safe HTTP client and networking utilities.
// This package implements comprehensive Server-Side Request Forgery (SSRF) protection
// by validating IP addresses at multiple layers: URL validation, DNS resolution, and connection time.
package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// ErrBlockedAddress is wrapped (with %w) by every error that reports a
// destination rejected by the address policy. Its message never contains a
// resolved IP address, so it is safe to surface to administrators. Callers
// should test for it with errors.Is rather than matching message text.
var ErrBlockedAddress = errors.New("destination address is not allowed")

// lookupIPAddr resolves a host to IP addresses. It is a package-level seam so
// tests can supply a controlled resolver; production always uses the default.
// Tests that replace it must not call t.Parallel(): the swap is process-wide.
var lookupIPAddr = net.DefaultResolver.LookupIPAddr

// LookupHostIPs resolves host through the package lookup seam. It returns a
// wrapped ctx.Err() without starting a lookup when ctx is already done, so a
// dead context can never race a fast resolver and "succeed". The returned
// error wraps the context error (errors.Is works). It does not reject empty
// results; callers keep their own empty-result and policy handling.
func LookupHostIPs(ctx context.Context, host string) ([]net.IPAddr, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("DNS resolution aborted: %w", err)
	}
	return lookupIPAddr(ctx, host)
}

// privateBlocks holds pre-parsed CIDR blocks for private/reserved IP ranges.
// These are parsed once at package initialization for performance.
var (
	privateBlocks []*net.IPNet
	initOnce      sync.Once
)

// rfc1918Blocks holds pre-parsed CIDR blocks for RFC 1918 private address ranges only.
// Initialized once and used by IsRFC1918 to support the AllowRFC1918 bypass path.
var (
	rfc1918Blocks []*net.IPNet
	rfc1918Once   sync.Once
)

// rfc1918CIDRs enumerates exactly the three RFC 1918 private address ranges.
// Intentionally excludes loopback, link-local, cloud metadata (169.254.x.x),
// and all other reserved ranges — those remain blocked regardless of AllowRFC1918.
var rfc1918CIDRs = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
}

// alwaysBlockedCIDRs are cloud instance service addresses. AddressPolicy.Blocked
// tests them before every allow branch, so no Allow* option, exact allow or
// carve-out can reach them. Keep this list to addresses that serve instance
// credentials or configuration.
var alwaysBlockedCIDRs = []string{
	"169.254.169.254/32", // AWS, GCP and Azure instance metadata (IPv4)
	"fd00:ec2::/32",      // AWS instance services (IPv6, includes fd00:ec2::254)
	"fd20:ce::254/128",   // GCP instance metadata (IPv6)
	"100.100.100.200/32", // Alibaba Cloud instance metadata, inside the CGNAT range
	"168.63.129.16/32",   // Azure host service (wire server)
}

// privateCIDRs defines all private and reserved IP ranges to block for SSRF protection.
// This list covers:
// - RFC 1918 private networks (10.x, 172.16-31.x, 192.168.x)
// - Loopback addresses (127.x.x.x, ::1)
// - Link-local addresses (169.254.x.x, fe80::) including cloud metadata endpoints
// - Reserved ranges (0.x.x.x, 240.x.x.x, 255.255.255.255)
// - IPv6 unique local addresses (fc00::)
// The always-blocked list is checked separately by IsAlwaysBlocked.
var privateCIDRs = []string{
	// IPv4 Private Networks (RFC 1918)
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",

	// IPv4 Link-Local (RFC 3927) - includes AWS/GCP/Azure metadata service (169.254.169.254)
	"169.254.0.0/16",

	// IPv4 Loopback
	"127.0.0.0/8",

	// IPv4 Reserved ranges
	"0.0.0.0/8",          // "This network"
	"240.0.0.0/4",        // Reserved for future use
	"255.255.255.255/32", // Broadcast

	// IPv6 Loopback
	"::1/128",

	// IPv6 Unique Local Addresses (RFC 4193)
	"fc00::/7",

	// IPv6 Link-Local
	"fe80::/10",
}

// cgnatCIDRs is the shared-address space used by carrier-grade NAT and many
// overlay networks. It is NOT part of IsPrivateIP; AddressPolicy blocks it unless
// AllowCGNAT is set.
var cgnatCIDRs = []string{
	"100.64.0.0/10",
}

// benchmarkCIDRs is the range fake-IP DNS resolvers (Clash, sing-box, OpenClash)
// answer with. It is part of transitionCIDRs and is allowed only by AllowBenchmarking.
var benchmarkCIDRs = []string{
	"198.18.0.0/15", // Benchmarking (RFC 2544)
}

// transitionCIDRs lists IPv4/IPv6 transition, translation and special-purpose
// ranges that have no legitimate use as an outbound HTTP destination. They are
// NOT part of IsPrivateIP; AddressPolicy always blocks them, except the
// benchmarking range when AllowBenchmarking is set.
var transitionCIDRs = []string{
	"192.0.0.0/24",   // IETF protocol assignments
	"198.18.0.0/15",  // Benchmarking
	"64:ff9b::/96",   // NAT64 (RFC 6052)
	"64:ff9b:1::/48", // NAT64 local-use (RFC 8215)
	"2002::/16",      // 6to4
	"::/96",          // IPv4-compatible IPv6 (deprecated)
	"2001::/32",      // Teredo
}

var (
	cgnatBlocks       []*net.IPNet
	cgnatOnce         sync.Once
	transitionBlocks  []*net.IPNet
	transitionOnce    sync.Once
	alwaysBlocked     []*net.IPNet
	alwaysBlockedOnce sync.Once
	benchmarkBlocks   []*net.IPNet
	benchmarkOnce     sync.Once
)

// IsAlwaysBlocked reports whether ip is one of the cloud instance service
// addresses that no policy option can allow. IPv4-mapped IPv6 addresses are
// matched through their IPv4 form.
func IsAlwaysBlocked(ip net.IP) bool {
	if ip == nil {
		return false
	}
	alwaysBlockedOnce.Do(func() { alwaysBlocked = parseBlocks(alwaysBlockedCIDRs) })
	return containsAny(alwaysBlocked, ip)
}

// IsUniqueLocal reports whether ip is an IPv6 unique local address (fc00::/7,
// RFC 4193). IPv4 and IPv4-mapped addresses never match.
func IsUniqueLocal(ip net.IP) bool {
	if len(ip) != net.IPv6len || ip.To4() != nil {
		return false
	}
	return ip[0]&0xfe == 0xfc
}

// IsBenchmarking reports whether ip is in the benchmarking range 198.18.0.0/15
// used by fake-IP DNS resolvers.
func IsBenchmarking(ip net.IP) bool {
	if ip == nil {
		return false
	}
	benchmarkOnce.Do(func() { benchmarkBlocks = parseBlocks(benchmarkCIDRs) })
	return containsAny(benchmarkBlocks, ip)
}

// parseBlocks parses CIDR strings into networks. Invalid entries are skipped;
// they cannot occur with the compile-time constant lists in this file.
func parseBlocks(cidrs []string) []*net.IPNet {
	blocks := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, block, err := net.ParseCIDR(cidr)
		if err != nil {
			continue
		}
		blocks = append(blocks, block)
	}
	return blocks
}

// initPrivateBlocks parses all CIDR blocks once at startup.
func initPrivateBlocks() {
	initOnce.Do(func() {
		privateBlocks = parseBlocks(privateCIDRs)
	})
}

// initRFC1918Blocks parses the three RFC 1918 CIDR blocks once at startup.
func initRFC1918Blocks() {
	rfc1918Once.Do(func() {
		rfc1918Blocks = parseBlocks(rfc1918CIDRs)
	})
}

// IsPrivateIP checks if an IP address is private, loopback, link-local, or otherwise restricted.
// This function implements comprehensive SSRF protection by blocking:
//   - Private IPv4 ranges (RFC 1918): 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16
//   - Loopback addresses: 127.0.0.0/8, ::1/128
//   - Link-local addresses: 169.254.0.0/16, fe80::/10 (includes cloud metadata endpoints)
//   - Reserved ranges: 0.0.0.0/8, 240.0.0.0/4, 255.255.255.255/32
//   - IPv6 unique local addresses: fc00::/7
//
// It does NOT cover the shared-address space (other than the one metadata alias)
// or the transition and special-purpose ranges. Use AddressPolicy.Blocked, the
// single policy entry point, to apply those rules.
//
// IPv4-mapped IPv6 addresses (::ffff:x.x.x.x) are correctly handled by extracting
// the IPv4 portion and validating it.
//
// Returns true if the IP should be blocked, false if it's safe for external requests.
func IsPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true // nil IPs should be blocked
	}

	// Ensure private blocks are initialized
	initPrivateBlocks()

	// Handle IPv4-mapped IPv6 addresses (::ffff:x.x.x.x)
	// Convert to IPv4 for consistent checking
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}

	// Check built-in Go functions for common cases (fast path)
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}

	// Cloud instance service addresses are private for every caller.
	if IsAlwaysBlocked(ip) {
		return true
	}

	// Check against all private/reserved CIDR blocks
	return containsAny(privateBlocks, ip)
}

// IsRFC1918 reports whether an IP address belongs to one of the three RFC 1918
// private address ranges: 10.0.0.0/8, 172.16.0.0/12, or 192.168.0.0/16.
//
// Unlike IsPrivateIP, this function only covers RFC 1918 ranges. It does NOT
// return true for loopback, link-local (169.254.x.x), cloud metadata endpoints,
// or any other reserved ranges. Use this to implement the AllowRFC1918 bypass
// while keeping all other SSRF protections in place.
//
// Exported so url_validator.go (package security) can call it without duplicating logic.
func IsRFC1918(ip net.IP) bool {
	if ip == nil {
		return false
	}

	initRFC1918Blocks()

	// Normalise IPv4-mapped IPv6 addresses (::ffff:192.168.x.x → 192.168.x.x)
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}

	for _, block := range rfc1918Blocks {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

// IsCGNAT reports whether ip is in the carrier-grade NAT shared address space
// (100.64.0.0/10). IPv4-mapped IPv6 addresses are normalised first.
func IsCGNAT(ip net.IP) bool {
	if ip == nil {
		return false
	}
	cgnatOnce.Do(func() { cgnatBlocks = parseBlocks(cgnatCIDRs) })
	return containsAny(cgnatBlocks, ip)
}

// IsTransitionRange reports whether ip is in an IPv4/IPv6 transition,
// translation or special-purpose range (192.0.0.0/24, 198.18.0.0/15,
// 64:ff9b::/96, 64:ff9b:1::/48, 2002::/16, ::/96, 2001::/32).
//
// IPv6-only forms are matched on the raw 16-byte address; IPv4-mapped IPv6
// addresses are matched through their IPv4 form. The unspecified and loopback
// addresses are excluded here because IsPrivateIP already covers them.
func IsTransitionRange(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() {
		return false
	}
	transitionOnce.Do(func() { transitionBlocks = parseBlocks(transitionCIDRs) })
	return containsAny(transitionBlocks, ip)
}

// containsAny reports whether ip is inside any of the blocks. net.IPNet.Contains
// already compares IPv4-mapped addresses through their 4-byte form and never
// matches an IPv4 address against an IPv6 block (or vice versa).
func containsAny(blocks []*net.IPNet, ip net.IP) bool {
	for _, block := range blocks {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientOptions configures the behavior of the safe HTTP client.
type ClientOptions struct {
	// Timeout is the total request timeout (default: 10s)
	Timeout time.Duration

	// AllowLocalhost permits connections to localhost/127.0.0.1 (default: false)
	// Use only for testing or when connecting to known-safe local services.
	AllowLocalhost bool

	// MaxRedirects sets the maximum number of redirects to follow (default: 0)
	// Set to 0 to disable redirects entirely.
	MaxRedirects int

	// DialTimeout is the connection timeout for individual dial attempts (default: 5s)
	DialTimeout time.Duration

	// AllowRFC1918 permits connections to RFC 1918 private address ranges:
	// 10.0.0.0/8, 172.16.0.0/12, and 192.168.0.0/16.
	//
	// SECURITY NOTE: Enable only for admin-configured features (e.g., uptime monitors
	// targeting internal hosts). All other restricted ranges — loopback, link-local,
	// cloud metadata (169.254.x.x), and reserved — remain blocked regardless.
	AllowRFC1918 bool

	// AllowCGNAT permits the shared address space used by overlay networks.
	AllowCGNAT bool

	// AllowUniqueLocal permits IPv6 unique local addresses (fc00::/7).
	AllowUniqueLocal bool

	// AllowBenchmarking permits the benchmarking range 198.18.0.0/15 used by
	// fake-IP DNS resolvers.
	AllowBenchmarking bool

	// allowExact returns exact addresses that are allowed even when their range
	// is blocked (for example the gateway names of a container runtime). It is
	// called on every dial, so the list can change at runtime.
	allowExact func() []netip.Addr

	// dialGuards are checked on each literal address the dialer connects to.
	dialGuards []DialGuard

	// keepAlive, when true, enables HTTP connection pooling on the SSRF-safe
	// client. When false (the default) the client keeps its historical
	// behaviour byte-for-byte: DisableKeepAlives=true, MaxIdleConns=1,
	// MaxIdleConnsPerHost=0 (net/http default), IdleConnTimeout=Timeout.
	// Only WithKeepAlive sets this; every other option path is unaffected.
	keepAlive           bool
	maxIdleConns        int
	maxIdleConnsPerHost int
	idleConnTimeout     time.Duration
}

// Option is a functional option for configuring ClientOptions.
type Option func(*ClientOptions)

// defaultOptions returns the default safe client configuration.
func defaultOptions() ClientOptions {
	return ClientOptions{
		Timeout:        10 * time.Second,
		AllowLocalhost: false,
		MaxRedirects:   0,
		DialTimeout:    5 * time.Second,
	}
}

// WithTimeout sets the total request timeout.
func WithTimeout(timeout time.Duration) Option {
	return func(opts *ClientOptions) {
		opts.Timeout = timeout
	}
}

// WithAllowLocalhost permits connections to localhost addresses.
// Use this option only when connecting to known-safe local services (e.g., CrowdSec LAPI).
func WithAllowLocalhost() Option {
	return func(opts *ClientOptions) {
		opts.AllowLocalhost = true
	}
}

// WithMaxRedirects sets the maximum number of redirects to follow.
// Default is 0 (no redirects). Each redirect target is validated against SSRF rules.
func WithMaxRedirects(maxRedirects int) Option {
	return func(opts *ClientOptions) {
		opts.MaxRedirects = maxRedirects
	}
}

// WithDialTimeout sets the connection timeout for individual dial attempts.
func WithDialTimeout(timeout time.Duration) Option {
	return func(opts *ClientOptions) {
		opts.DialTimeout = timeout
	}
}

// WithAllowRFC1918 permits connections to RFC 1918 private address ranges
// (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16).
//
// Use only for admin-configured features such as uptime monitors that need to
// reach internal hosts. All other SSRF protections remain active.
func WithAllowRFC1918() Option {
	return func(opts *ClientOptions) {
		opts.AllowRFC1918 = true
	}
}

// WithAllowCGNAT permits destinations in the shared address space used by
// overlay networks. The cloud metadata alias inside it stays blocked.
func WithAllowCGNAT() Option {
	return func(opts *ClientOptions) {
		opts.AllowCGNAT = true
	}
}

// WithAllowUniqueLocal permits IPv6 unique local addresses (fc00::/7), the
// range used by IPv6 LANs. Always-blocked instance addresses stay blocked.
func WithAllowUniqueLocal() Option {
	return func(opts *ClientOptions) {
		opts.AllowUniqueLocal = true
	}
}

// WithAllowBenchmarking permits the benchmarking range 198.18.0.0/15 used by
// fake-IP DNS resolvers.
func WithAllowBenchmarking() Option {
	return func(opts *ClientOptions) {
		opts.AllowBenchmarking = true
	}
}

// WithAllowExact permits the addresses returned by allow, even inside blocked
// ranges. The function is called on every dial. Always-blocked addresses stay
// blocked whatever it returns.
func WithAllowExact(allow func() []netip.Addr) Option {
	return func(opts *ClientOptions) {
		opts.allowExact = allow
	}
}

// WithDialGuard adds a check on every literal address the dialer connects to.
// Guards run after the AddressPolicy and can only refuse.
func WithDialGuard(guard DialGuard) Option {
	return func(opts *ClientOptions) {
		if guard != nil {
			opts.dialGuards = append(opts.dialGuards, guard)
		}
	}
}

// AddressPolicy is the single outbound address policy. The zero value is the
// strictest policy: only public addresses are allowed. Every opt-in is explicit.
type AddressPolicy struct {
	// AllowLocalhost permits loopback addresses.
	AllowLocalhost bool
	// AllowRFC1918 permits the three RFC 1918 private ranges.
	AllowRFC1918 bool
	// AllowCGNAT permits the shared address space used by overlay networks.
	// The cloud metadata alias inside it stays blocked.
	AllowCGNAT bool
	// AllowUniqueLocal permits IPv6 unique local addresses (fc00::/7).
	AllowUniqueLocal bool
	// AllowBenchmarking permits the benchmarking range 198.18.0.0/15.
	AllowBenchmarking bool
	// AllowExact permits these exact addresses, even inside a blocked range.
	AllowExact []netip.Addr
}

// Blocked reports whether ip must NOT be connected to under the policy. It is
// shared by every dial-time, redirect and URL pre-validation check.
//
// The order is fixed: always-blocked instance addresses first, so no allow
// option or exact entry can reach them; then the exact allow list; then the
// range rules. The always-on rules (IsPrivateIP, which includes loopback and
// link-local) can only be relaxed by the explicit Allow* branches, and each of
// those branches matches only its own range.
func (p AddressPolicy) Blocked(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if IsAlwaysBlocked(ip) {
		return true
	}
	if containsExact(p.AllowExact, ip) {
		return false
	}
	// Transition ranges are matched on the raw address first: IPv6-only forms
	// do not survive the To4 normalisation in IsPrivateIP.
	if IsTransitionRange(ip) && (!p.AllowBenchmarking || !IsBenchmarking(ip)) {
		return true
	}
	if p.AllowLocalhost && ip.IsLoopback() {
		return false
	}
	if p.AllowRFC1918 && IsRFC1918(ip) {
		return false
	}
	if p.AllowUniqueLocal && IsUniqueLocal(ip) {
		return false
	}
	if IsCGNAT(ip) && !p.AllowCGNAT {
		return true
	}
	return IsPrivateIP(ip)
}

// containsExact reports whether ip equals one of the exact addresses. Both
// sides are unmapped and zone-free so an IPv4-mapped form matches its IPv4 entry.
func containsExact(exact []netip.Addr, ip net.IP) bool {
	if len(exact) == 0 {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.WithZone("").Unmap()
	for _, allowed := range exact {
		if allowed.WithZone("").Unmap() == addr {
			return true
		}
	}
	return false
}

// policy derives the address policy from the client options. The exact list is
// read on every call.
func (o *ClientOptions) policy() AddressPolicy {
	p := AddressPolicy{
		AllowLocalhost:    o.AllowLocalhost,
		AllowRFC1918:      o.AllowRFC1918,
		AllowCGNAT:        o.AllowCGNAT,
		AllowUniqueLocal:  o.AllowUniqueLocal,
		AllowBenchmarking: o.AllowBenchmarking,
	}
	if o.allowExact != nil {
		p.AllowExact = o.allowExact()
	}
	return p
}

// WithKeepAlive enables connection pooling (HTTP keep-alives) on the SSRF-safe
// client. Without this option the client's transport is byte-for-byte identical
// to today: keep-alives disabled, a single idle connection, IdleConnTimeout
// equal to the request timeout.
//
//   - maxIdle:      total idle connections retained across all hosts (Transport.MaxIdleConns)
//   - perHost:      idle connections retained per host (Transport.MaxIdleConnsPerHost)
//   - idleTimeout:  how long an idle pooled connection is kept before it is closed
//     and dropped from the pool (Transport.IdleConnTimeout)
//
// SECURITY NOTE: only DisableKeepAlives / MaxIdleConns / MaxIdleConnsPerHost /
// IdleConnTimeout change. safeDialer (which re-validates the resolved IP against
// the SSRF policy on every *new* connection), the redirect policy, and every
// timeout are untouched. A pooled connection skips dial-time re-resolution for
// its idle lifetime, so idleTimeout bounds that staleness window — an
// established TCP connection cannot be re-bound to a different IP, so this is
// not an SSRF vector, but keep idleTimeout tight (the uptime worker pool uses
// 30s).
func WithKeepAlive(maxIdle, perHost int, idleTimeout time.Duration) Option {
	return func(opts *ClientOptions) {
		opts.keepAlive = true
		opts.maxIdleConns = maxIdle
		opts.maxIdleConnsPerHost = perHost
		opts.idleConnTimeout = idleTimeout
	}
}

// safeDialer creates a custom dial function that validates IP addresses at connection time.
// This prevents DNS rebinding attacks by:
// 1. Resolving the hostname to IP addresses
// 2. Validating ALL resolved IPs against IsPrivateIP
// 3. Connecting directly to the validated IP (not the hostname)
//
// This approach defeats Time-of-Check to Time-of-Use (TOCTOU) attacks where
// DNS could return different IPs between validation and connection.
func safeDialer(opts *ClientOptions) func(ctx context.Context, network, addr string) (net.Conn, error) {
	// The guarded dialer refuses each literal address at connect time, including
	// the localhost shortcut below, which bypasses the name lookup.
	guarded := NewGuardedDialer(opts.DialTimeout, opts.policy, opts.dialGuards...)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		// Parse host:port from address
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid address format: %w", err)
		}

		// Check if this is an allowed localhost address
		isLocalhost := host == "localhost" || host == "127.0.0.1" || host == "::1"
		if isLocalhost && opts.AllowLocalhost {
			// Allow localhost connections when explicitly permitted
			return guarded.DialContext(ctx, network, addr)
		}

		policy := opts.policy()

		// Resolve DNS with context timeout
		ips, err := LookupHostIPs(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("DNS resolution failed for %s: %w", host, err)
		}

		if len(ips) == 0 {
			return nil, fmt.Errorf("no IP addresses found for host: %s", host)
		}

		// Validate ALL resolved IPs - if ANY are blocked, reject the entire request.
		// This prevents attackers from using DNS load balancing to mix private/public IPs.
		// The error deliberately omits the resolved address.
		for _, ip := range ips {
			if policy.Blocked(ip.IP) {
				return nil, fmt.Errorf("connection to private IP blocked for host %s: %w", host, ErrBlockedAddress)
			}
		}

		// Select the first IP that passes the same policy predicate, so a
		// blocked address can never be chosen even if the loops drift apart.
		var selectedIP net.IP
		for _, ip := range ips {
			if !policy.Blocked(ip.IP) {
				selectedIP = ip.IP
				break
			}
		}

		if selectedIP == nil {
			return nil, fmt.Errorf("connection to private IP blocked for host %s: no usable address: %w", host, ErrBlockedAddress)
		}

		// Connect to the validated IP (prevents DNS rebinding TOCTOU attacks)
		return guarded.DialContext(ctx, network, net.JoinHostPort(selectedIP.String(), port))
	}
}

// validateRedirectTarget checks if a redirect URL is safe to follow.
// It applies the same address policy as the dialer (AddressPolicy.Blocked), so the
// AllowLocalhost, AllowRFC1918 and range-blocking options behave identically.
func validateRedirectTarget(req *http.Request, opts *ClientOptions) error {
	host := req.URL.Hostname()
	if host == "" {
		return fmt.Errorf("missing hostname in redirect URL")
	}

	// Check localhost
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		if opts.AllowLocalhost {
			return nil
		}
		return fmt.Errorf("redirect to localhost blocked: %w", ErrBlockedAddress)
	}

	// Resolve and validate IPs
	ctx, cancel := context.WithTimeout(context.Background(), opts.DialTimeout)
	defer cancel()

	policy := opts.policy()
	ips, err := LookupHostIPs(ctx, host)
	if err != nil {
		return fmt.Errorf("DNS resolution failed for redirect target %s: %w", host, err)
	}

	for _, ip := range ips {
		if policy.Blocked(ip.IP) {
			return fmt.Errorf("redirect to private IP blocked for host %s: %w", host, ErrBlockedAddress)
		}
	}

	return nil
}

// NewSafeHTTPClient creates an HTTP client with comprehensive SSRF protection.
// The client validates IP addresses at connection time to prevent:
//   - Direct connections to private/reserved IP ranges
//   - DNS rebinding attacks (TOCTOU)
//   - Redirects to private IP addresses
//   - Cloud metadata endpoint access (169.254.169.254)
//
// Default configuration:
//   - 10 second timeout
//   - No redirects (returns http.ErrUseLastResponse)
//   - Keep-alives disabled
//   - Private, shared-address and reserved ranges blocked
//
// Use functional options to customize behavior:
//
//	// Allow localhost for local service communication
//	client := network.NewSafeHTTPClient(network.WithAllowLocalhost())
//
//	// Set custom timeout
//	client := network.NewSafeHTTPClient(network.WithTimeout(5 * time.Second))
//
//	// Allow specific redirects
//	client := network.NewSafeHTTPClient(network.WithMaxRedirects(2))
func NewSafeHTTPClient(opts ...Option) *http.Client {
	cfg := defaultOptions()
	for _, opt := range opts {
		opt(&cfg)
	}

	transport := &http.Transport{
		// Explicitly ignore proxy environment variables for SSRF-sensitive requests.
		Proxy:                 nil,
		DialContext:           safeDialer(&cfg),
		DisableKeepAlives:     true,
		MaxIdleConns:          1,
		IdleConnTimeout:       cfg.Timeout,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: cfg.Timeout,
	}

	// Only WithKeepAlive flips these four fields; the default path above is
	// unchanged, so existing callers get exactly the transport they had before.
	if cfg.keepAlive {
		transport.DisableKeepAlives = false
		transport.MaxIdleConns = cfg.maxIdleConns
		transport.MaxIdleConnsPerHost = cfg.maxIdleConnsPerHost
		transport.IdleConnTimeout = cfg.idleConnTimeout
	}

	return &http.Client{
		Timeout:   cfg.Timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// No redirects allowed by default
			if cfg.MaxRedirects == 0 {
				return http.ErrUseLastResponse
			}

			// Check redirect count
			if len(via) >= cfg.MaxRedirects {
				return fmt.Errorf("too many redirects (max %d)", cfg.MaxRedirects)
			}

			// Validate redirect target for SSRF
			if err := validateRedirectTarget(req, &cfg); err != nil {
				return err
			}

			return nil
		},
	}
}
