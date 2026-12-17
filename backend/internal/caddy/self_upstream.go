package caddy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
	"github.com/styxworks/charon/backend/internal/util"
)

// selfLookupTimeout bounds one name lookup made while a configuration is generated.
const selfLookupTimeout = 2 * time.Second

// selfLookupConcurrency is the number of name lookups in flight at once.
const selfLookupConcurrency = 8

// selfHopLookup answers names with the system resolver. It is a variable so tests of
// the package never reach the network: TestMain replaces it.
var selfHopLookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// SelfHopSettings configures proof headers for routes to Charon's own API.
type SelfHopSettings struct {
	// Secret is the live hop secret. A nil secret disables proof headers.
	Secret *selfhop.Secret
	// Port is the port the API listens on.
	Port string
	// Pins holds the last address each name was seen at on this host. It may be nil.
	Pins *SelfPinCache
	// Lookup answers a name. Nil uses the system resolver.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

// SelfPinCache remembers, per lower-cased host name, the address the name last
// answered with when that address was this host's own. It survives across
// generations so a name that cannot be checked in time keeps its route.
type SelfPinCache struct {
	mu   sync.Mutex
	pins map[string]netip.Addr
}

// NewSelfPinCache returns an empty pin cache.
func NewSelfPinCache() *SelfPinCache {
	return &SelfPinCache{pins: make(map[string]netip.Addr)}
}

func (c *SelfPinCache) get(name string) (netip.Addr, bool) {
	if c == nil {
		return netip.Addr{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	addr, ok := c.pins[name]
	return addr, ok
}

func (c *SelfPinCache) put(name string, addr netip.Addr) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pins[name] = addr
}

func (c *SelfPinCache) drop(name string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pins, name)
}

// selfHopConfig carries what GenerateConfig needs to decide which routes reach
// Charon's own API and carry the proof.
type selfHopConfig struct {
	ctx    context.Context
	secret *selfhop.Secret
	// port is the port the API listens on.
	port   string
	local  *selfhop.LocalAddrs
	pins   *SelfPinCache
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// names holds the outcome of every name lookup of the current generation, by lower-cased host.
	names map[string]selfName
}

// selfName is the outcome for one host name. proof is set when the name reaches this
// host's own API; loopback is then the loopback address the dial uses.
type selfName struct {
	loopback netip.Addr
	proof    bool
}

// selfDial is the destination of one upstream after resolution. Proof is set when the
// route carries the hop headers, and then Dial is a loopback literal on the API port.
type selfDial struct {
	Dial  string
	Proof bool
}

// selfHopTarget is one upstream dial of a host or one of its locations.
type selfHopTarget struct {
	hostUUID string
	dial     string
}

// WithSelfHop enables hop headers on proxy routes whose upstream is Charon's own API.
// Names on the API port are looked up once per generation, so ctx bounds that work:
// when it is cancelled the generation fails.
func WithSelfHop(ctx context.Context, s SelfHopSettings) GenerateConfigOption {
	return func(o *generateConfigOptions) {
		lookup := s.Lookup
		if lookup == nil {
			lookup = selfHopLookup
		}
		o.selfHop = &selfHopConfig{
			ctx:    ctx,
			secret: s.Secret,
			port:   s.Port,
			local:  selfhop.NewLocalAddrs(),
			pins:   s.Pins,
			lookup: lookup,
		}
	}
}

// proofDialAllowed reports whether a route may carry the hop headers to dial: a
// loopback IP literal on the API port, compared numerically. Resolution, proxy
// building and the load-time check all use this one rule.
func proofDialAllowed(dial, port string) bool {
	host, dialPort, err := net.SplitHostPort(dial)
	if err != nil || !samePort(dialPort, port) {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// samePort compares two decimal port strings by value, so "08080" equals "8080".
func samePort(a, b string) bool {
	pa, errA := strconv.Atoi(a)
	pb, errB := strconv.Atoi(b)
	return errA == nil && errB == nil && pa == pb
}

// loopbackDial returns the loopback dial of addr's family on port.
func loopbackDial(addr netip.Addr, port string) string {
	if addr.Is4() {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return net.JoinHostPort("::1", port)
}

// apiNameOf returns the lower-cased host name of dial when dial names a host on the
// API port and is not an address literal. The second result is false for any other dial.
func (s *selfHopConfig) apiNameOf(dial string) (string, bool) {
	host, port, err := net.SplitHostPort(dial)
	if err != nil || !samePort(port, s.port) {
		return "", false
	}
	if net.ParseIP(host) != nil {
		return "", false
	}
	return normalizeSelfName(host), true
}

// normalizeSelfName lower-cases a host name and drops a trailing dot.
func normalizeSelfName(host string) string {
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// resolve decides the destination and proof of one dial. It never performs a lookup:
// prepare has already answered every name the generation uses.
func (s *selfHopConfig) resolve(dial string) selfDial {
	plain := selfDial{Dial: dial}
	if s == nil || s.secret == nil {
		return plain
	}
	host, port, err := net.SplitHostPort(dial)
	if err != nil || !samePort(port, s.port) {
		return plain
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !s.local.IsOwnAddr(ip) {
			return plain
		}
		return selfDial{Dial: loopbackDial(ip, s.port), Proof: true}
	}
	name := normalizeSelfName(host)
	if name == "localhost" {
		return selfDial{Dial: net.JoinHostPort("127.0.0.1", s.port), Proof: true}
	}
	if outcome, ok := s.names[name]; ok && outcome.proof {
		return selfDial{Dial: loopbackDial(outcome.loopback, s.port), Proof: true}
	}
	return plain
}

// prepare answers every name on the API port that the targets dial, once per name, and
// keeps the outcomes for resolve. Lookups run concurrently and each is bounded by
// selfLookupTimeout. A cancelled context fails the generation. A name that cannot be
// checked and has no usable pin is reported in one warning.
func (s *selfHopConfig) prepare(targets []selfHopTarget) error {
	if s == nil || s.secret == nil {
		return nil
	}
	s.names = make(map[string]selfName)
	uuids := make(map[string][]string)
	for _, t := range targets {
		name, ok := s.apiNameOf(t.dial)
		if !ok || name == "localhost" {
			continue
		}
		uuids[name] = append(uuids[name], t.hostUUID)
	}
	names := make([]string, 0, len(uuids))
	for name := range uuids {
		names = append(names, name)
	}
	slices.Sort(names)

	type answer struct {
		addrs []netip.Addr
		err   error
	}
	answers := make([]answer, len(names))
	sem := make(chan struct{}, selfLookupConcurrency)
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, name string) {
			defer wg.Done()
			defer func() { <-sem }()
			lookupCtx, cancel := context.WithTimeout(s.ctx, selfLookupTimeout)
			defer cancel()
			addrs, err := s.lookup(lookupCtx, name)
			answers[i] = answer{addrs: addrs, err: err}
		}(i, name)
	}
	wg.Wait()
	if err := s.ctx.Err(); err != nil {
		return fmt.Errorf("check destinations on Charon's own port: %w", err)
	}

	unchecked := make(map[string]struct{})
	for i, name := range names {
		outcome, checked := s.settle(name, answers[i].addrs, answers[i].err)
		s.names[name] = outcome
		if !checked {
			for _, uuid := range uuids[name] {
				unchecked[uuid] = struct{}{}
			}
		}
	}
	if len(unchecked) > 0 {
		hostUUIDs := make([]string, 0, len(unchecked))
		for uuid := range unchecked {
			hostUUIDs = append(hostUUIDs, uuid)
		}
		slices.Sort(hostUUIDs)
		logger.Log().WithField("host_uuids", hostUUIDs).Warn("Some destinations on Charon's own port could not be checked in time")
	}
	return nil
}

// settle turns one name's answer into its outcome and records or drops its pin. The
// second result is false when the name could not be checked and had no usable pin.
func (s *selfHopConfig) settle(name string, addrs []netip.Addr, err error) (selfName, bool) {
	if err == nil {
		own, ok := s.ownCandidate(addrs)
		if !ok {
			s.pins.drop(name)
			return selfName{}, true
		}
		s.pins.put(name, own)
		return selfName{loopback: loopbackOf(own), proof: true}, true
	}
	if pinned, ok := s.pins.get(name); ok && s.local.IsOwnAddr(pinned) {
		return selfName{loopback: loopbackOf(pinned), proof: true}, true
	}
	return selfName{}, false
}

// ownCandidate picks the address a name answers with on this host. Unspecified
// addresses never qualify. The first IPv4 candidate wins, else the first IPv6 candidate.
func (s *selfHopConfig) ownCandidate(addrs []netip.Addr) (netip.Addr, bool) {
	var v6 netip.Addr
	for _, raw := range addrs {
		addr := raw.WithZone("").Unmap()
		if !addr.IsValid() || addr.IsUnspecified() || !s.local.IsOwnAddr(addr) {
			continue
		}
		if addr.Is4() {
			return addr, true
		}
		if !v6.IsValid() {
			v6 = addr
		}
	}
	return v6, v6.IsValid()
}

// loopbackOf returns the loopback address of addr's family.
func loopbackOf(addr netip.Addr) netip.Addr {
	if addr.Is4() {
		return netip.AddrFrom4([4]byte{127, 0, 0, 1})
	}
	return netip.IPv6Loopback()
}

// dialAddress is the address a request to Charon's own API is dialled on: the loopback
// address and the API's listen port. Requests that must reach the API from Caddy (the
// forward-auth check) use it, so no other address is hard-coded.
func (s *selfHopConfig) dialAddress() string {
	return net.JoinHostPort("127.0.0.1", s.port)
}

// selfHopHeaders are the request headers set on a self upstream. They are set
// (never added), so a client-supplied value cannot survive. The client address
// is the connecting peer as the proxy sees it; scheme and host are included so
// the API reads them from a proxy-set source.
func (s *selfHopConfig) selfHopHeaders() map[string][]string {
	return map[string][]string{
		selfhop.HeaderSecret:    {s.secret.Reveal()},
		selfhop.HeaderClient:    {selfhop.ClientPlaceholder},
		selfhop.HeaderPeer:      {selfhop.PeerPlaceholder},
		selfhop.HeaderForwarded: {selfhop.ForwardedPlaceholder},
		"X-Forwarded-Proto":     {"{http.request.scheme}"},
		"X-Forwarded-Host":      {"{http.request.host}"},
	}
}

// selfUpstreamHTTPSWarning is logged once per host when its HTTPS scheme cannot
// apply because the upstream is Charon's own API, which serves plain HTTP.
const selfUpstreamHTTPSWarning = "HTTPS is not used for Charon's own API, which serves HTTP; the connection stays on HTTP"

// proxyHandler builds the reverse_proxy handler for target. An HTTPS scheme adds a
// TLS transport, except for Charon's own API, which stays on plain HTTP. The hop
// headers are added only when the target carries proof and its dial is allowed.
func (o *generateConfigOptions) proxyHandler(target selfDial, scheme, application string, enableStandardHeaders bool) Handler {
	h := ReverseProxyHandler(target.Dial, application, enableStandardHeaders)
	if !target.Proof {
		if isHTTPSScheme(scheme) {
			h["transport"] = upstreamTLSTransport()
		}
		return h
	}
	if !proofDialAllowed(target.Dial, o.selfHop.port) {
		logger.Log().WithField("dial", util.SanitizeForLog(target.Dial)).Error("Hop headers withheld: the destination is not Charon's own API")
		return h
	}
	headers, _ := h["headers"].(map[string]any)
	if headers == nil {
		headers = make(map[string]any)
		h["headers"] = headers
	}
	request, _ := headers["request"].(map[string]any)
	if request == nil {
		request = make(map[string]any)
		headers["request"] = request
	}
	set, _ := request["set"].(map[string][]string)
	if set == nil {
		set = make(map[string][]string)
		request["set"] = set
	}
	for k, v := range o.selfHop.selfHopHeaders() {
		set[k] = v
	}
	return h
}

// errSnapshotPlaceholderMisplaced is returned when a snapshot holds the
// placeholder text somewhere other than the hop secret header slot of a reverse_proxy handler.
var errSnapshotPlaceholderMisplaced = errors.New("snapshot holds reserved marker text outside the hop header")

// errSnapshotTrailingData is returned when a snapshot holds more than one JSON value.
var errSnapshotTrailingData = errors.New("unmarshal snapshot: unexpected data after document")

// errSnapshotNoLiveHopValue is returned when a snapshot holds the placeholder but
// no live hop secret is configured to fill it.
var errSnapshotNoLiveHopValue = errors.New("no live hop value is configured")

// logRestoreSkipped records why a snapshot could not be restored during rollback.
func logRestoreSkipped(err error) {
	switch {
	case errors.Is(err, errSnapshotPlaceholderMisplaced):
		logger.Log().Warn("Rollback skipped: the last snapshot cannot be restored: it holds reserved text outside the hop header")
	case errors.Is(err, errSnapshotNoLiveHopValue):
		logger.Log().Warn("Rollback skipped: the last snapshot cannot be restored: no live hop value is configured")
	default:
		logger.Log().Warn("Rollback skipped: the last snapshot cannot be restored")
	}
}

// redactHopSecret replaces the live secret in a serialized snapshot. The secret
// changes at every restart, so a stored value would only go stale.
func (m *Manager) redactHopSecret(configJSON []byte) []byte {
	secret := m.hopSecret.Reveal()
	if secret == "" {
		return configJSON
	}
	return bytes.ReplaceAll(configJSON, []byte(secret), []byte(selfhop.SnapshotPlaceholder))
}

// restoreHopSecret puts the live secret back into a snapshot read from disk. Only
// the hop secret header value of a reverse_proxy handler is filled. Whether the
// restored handler keeps the proof is decided by the load pass, which checks the
// destination against the current API port. A snapshot that holds the placeholder
// anywhere else is refused, because the text is reserved for that slot.
func (m *Manager) restoreHopSecret(configJSON []byte) ([]byte, error) {
	// Numbers stay as their literal text so large integers and exponent forms round-trip unchanged.
	dec := json.NewDecoder(bytes.NewReader(configJSON))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("unmarshal snapshot: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errSnapshotTrailingData
	}
	if !containsReservedPlaceholder(doc) {
		return configJSON, nil
	}
	if m.hopSecret.Reveal() == "" {
		return nil, errSnapshotNoLiveHopValue
	}

	fillHopSecretSlots(doc, m.hopSecret, selfhop.NewLocalAddrs())
	if containsReservedPlaceholder(doc) {
		return nil, errSnapshotPlaceholderMisplaced
	}
	restored, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	return restored, nil
}

// fillHopSecretSlots walks a decoded JSON document and fills each hop secret header
// slot of a reverse_proxy handler (see fillProxyHopSecret). Placeholder text in any
// other position is left for the caller to refuse.
func fillHopSecretSlots(node any, secret *selfhop.Secret, local *selfhop.LocalAddrs) {
	switch x := node.(type) {
	case map[string]any:
		if x["handler"] == "reverse_proxy" {
			fillProxyHopSecret(x, secret, local)
		}
		for _, child := range x {
			fillHopSecretSlots(child, secret, local)
		}
	case []any:
		for _, child := range x {
			fillHopSecretSlots(child, secret, local)
		}
	}
}

// fillProxyHopSecret fills the hop secret header slot of one reverse_proxy handler, but only
// when every upstream of the handler is on this host, whatever its port. A handler that reaches
// another host keeps its placeholder, so the snapshot is refused. The load pass removes the proof
// again when the port or the form of the destination is not the API's.
func fillProxyHopSecret(handler map[string]any, secret *selfhop.Secret, local *selfhop.LocalAddrs) {
	upstreams, _ := handler["upstreams"].([]any)
	if len(upstreams) == 0 {
		return
	}
	for _, u := range upstreams {
		upstream, _ := u.(map[string]any)
		dial, _ := upstream["dial"].(string)
		host, _, err := net.SplitHostPort(dial)
		if err != nil || !local.IsLocalHost(host) {
			return
		}
	}
	headers, _ := handler["headers"].(map[string]any)
	request, _ := headers["request"].(map[string]any)
	set, _ := request["set"].(map[string]any)
	values, _ := set[selfhop.HeaderSecret].([]any)
	for i, v := range values {
		if s, ok := v.(string); ok && s == selfhop.SnapshotPlaceholder {
			values[i] = secret.Reveal()
		}
	}
}

// containsReservedPlaceholder reports whether any key or string value in a
// decoded JSON document contains the placeholder text, in any letter case.
func containsReservedPlaceholder(node any) bool {
	switch x := node.(type) {
	case string:
		return selfhop.ContainsReservedText(x)
	case []any:
		for _, child := range x {
			if containsReservedPlaceholder(child) {
				return true
			}
		}
	case map[string]any:
		for key, child := range x {
			if selfhop.ContainsReservedText(key) || containsReservedPlaceholder(child) {
				return true
			}
		}
	}
	return false
}

// warnIfSelfUpstreamHTTPS logs selfUpstreamHTTPSWarning when an HTTPS scheme
// points at Charon's own API. Callers invoke it once per host route, not per
// generated handler, so a host gets one warning per generation.
func (o *generateConfigOptions) warnIfSelfUpstreamHTTPS(hostUUID string, target selfDial, scheme string) {
	if isHTTPSScheme(scheme) && target.Proof {
		logger.Log().WithFields(map[string]any{"host_uuid": hostUUID, "dial": target.Dial}).Warn(selfUpstreamHTTPSWarning)
	}
}

// selfHopTargets lists the upstream dial of every host and location, for prepare.
func selfHopTargets(hosts []models.ProxyHost) []selfHopTarget {
	var targets []selfHopTarget
	for i := range hosts {
		host := &hosts[i]
		targets = append(targets, selfHopTarget{hostUUID: host.UUID, dial: forwardDial(host.ForwardHost, host.ForwardPort)})
		for _, loc := range host.Locations {
			targets = append(targets, selfHopTarget{hostUUID: host.UUID, dial: forwardDial(loc.ForwardHost, loc.ForwardPort)})
		}
	}
	return targets
}
