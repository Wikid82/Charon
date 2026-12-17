package caddy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// fakeLookup answers names from a fixed table and counts the calls per name.
type fakeLookup struct {
	mu      sync.Mutex
	answers map[string][]netip.Addr
	errs    map[string]error
	calls   map[string]int
}

func newFakeLookup() *fakeLookup {
	return &fakeLookup{answers: map[string][]netip.Addr{}, errs: map[string]error{}, calls: map[string]int{}}
}

func (f *fakeLookup) Lookup(_ context.Context, host string) ([]netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[host]++
	if err := f.errs[host]; err != nil {
		return nil, err
	}
	return f.answers[host], nil
}

func (f *fakeLookup) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

// resolveCfg builds a hop config that uses lookup and the given pin cache.
func resolveCfg(t *testing.T, lookup func(context.Context, string) ([]netip.Addr, error), pins *SelfPinCache) *selfHopConfig {
	t.Helper()
	secret, err := selfhop.NewSecret()
	require.NoError(t, err)
	return &selfHopConfig{
		ctx:    context.Background(),
		secret: secret,
		port:   "8080",
		local:  selfhop.NewLocalAddrs(),
		pins:   pins,
		lookup: lookup,
	}
}

// resolveOne prepares the dial as a single host's upstream and returns its resolution.
func resolveOne(t *testing.T, cfg *selfHopConfig, dial string) selfDial {
	t.Helper()
	require.NoError(t, cfg.prepare([]selfHopTarget{{hostUUID: "u-test", dial: dial}}))
	return cfg.resolve(dial)
}

func addrs(t *testing.T, raw ...string) []netip.Addr {
	t.Helper()
	out := make([]netip.Addr, 0, len(raw))
	for _, r := range raw {
		out = append(out, netip.MustParseAddr(r))
	}
	return out
}

func TestSelfHopConfig_ResolveLiteralsAndLocalhost(t *testing.T) {
	fake := newFakeLookup()
	cfg := resolveCfg(t, fake.Lookup, NewSelfPinCache())

	tests := []struct {
		name string
		dial string
		want selfDial
	}{
		{name: "localhost", dial: "localhost:8080", want: selfDial{Dial: "127.0.0.1:8080", Proof: true}},
		{name: "localhost with trailing dot and case", dial: "LocalHost.:8080", want: selfDial{Dial: "127.0.0.1:8080", Proof: true}},
		{name: "loopback v4", dial: "127.0.0.1:8080", want: selfDial{Dial: "127.0.0.1:8080", Proof: true}},
		{name: "loopback v6", dial: "[::1]:8080", want: selfDial{Dial: "[::1]:8080", Proof: true}},
		{name: "unspecified v4 maps to loopback", dial: "0.0.0.0:8080", want: selfDial{Dial: "127.0.0.1:8080", Proof: true}},
		{name: "unspecified v6 maps to loopback v6", dial: "[::]:8080", want: selfDial{Dial: "[::1]:8080", Proof: true}},
		{name: "numeric port compares by value", dial: "127.0.0.1:08080", want: selfDial{Dial: "127.0.0.1:8080", Proof: true}},
		{name: "remote literal", dial: "198.51.100.7:8080", want: selfDial{Dial: "198.51.100.7:8080"}},
		{name: "other port", dial: "127.0.0.1:8081", want: selfDial{Dial: "127.0.0.1:8081"}},
		{name: "unparsable port", dial: "127.0.0.1:abc", want: selfDial{Dial: "127.0.0.1:abc"}},
		{name: "no port", dial: "127.0.0.1", want: selfDial{Dial: "127.0.0.1"}},
		{name: "empty", dial: "", want: selfDial{Dial: ""}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, resolveOne(t, cfg, tc.dial))
		})
	}
	assert.Equal(t, 0, fake.total(), "literals and localhost never reach the resolver")
}

func TestSelfHopConfig_ResolveNames(t *testing.T) {
	tests := []struct {
		name    string
		answers map[string][]string
		errs    map[string]error
		dial    string
		want    selfDial
	}{
		{name: "own loopback answer", answers: map[string][]string{"charon.test": {"127.0.0.1"}}, dial: "charon.test:8080", want: selfDial{Dial: "127.0.0.1:8080", Proof: true}},
		{name: "own v6 answer", answers: map[string][]string{"ip6.test": {"::1"}}, dial: "ip6.test:8080", want: selfDial{Dial: "[::1]:8080", Proof: true}},
		{name: "remote answer", answers: map[string][]string{"remote.test": {"198.51.100.7"}}, dial: "remote.test:8080", want: selfDial{Dial: "remote.test:8080"}},
		{name: "mixed remote and own", answers: map[string][]string{"mixed.test": {"198.51.100.7", "127.0.0.1"}}, dial: "mixed.test:8080", want: selfDial{Dial: "127.0.0.1:8080", Proof: true}},
		{name: "ipv4 preferred over ipv6", answers: map[string][]string{"dual.test": {"::1", "127.0.0.1"}}, dial: "dual.test:8080", want: selfDial{Dial: "127.0.0.1:8080", Proof: true}},
		{name: "only unspecified answer", answers: map[string][]string{"any.test": {"0.0.0.0"}}, dial: "any.test:8080", want: selfDial{Dial: "any.test:8080"}},
		{name: "empty answer", answers: map[string][]string{"none.test": {}}, dial: "none.test:8080", want: selfDial{Dial: "none.test:8080"}},
		{name: "lookup failure without pin", errs: map[string]error{"down.test": errors.New("no such host")}, dial: "down.test:8080", want: selfDial{Dial: "down.test:8080"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeLookup()
			for name, raw := range tc.answers {
				fake.answers[name] = addrs(t, raw...)
			}
			fake.errs = tc.errs
			cfg := resolveCfg(t, fake.Lookup, NewSelfPinCache())
			assert.Equal(t, tc.want, resolveOne(t, cfg, tc.dial))
		})
	}
}

func TestSelfHopConfig_ResolveNameUsesOwnInterfaceAddress(t *testing.T) {
	own := ownInterfaceIPv4(t)
	fake := newFakeLookup()
	fake.answers["self.test"] = addrs(t, own.String())
	cfg := resolveCfg(t, fake.Lookup, NewSelfPinCache())

	assert.Equal(t, selfDial{Dial: "127.0.0.1:8080", Proof: true}, resolveOne(t, cfg, "self.test:8080"))
	assert.Equal(t, selfDial{Dial: "127.0.0.1:8080", Proof: true}, resolveOne(t, cfg, own.String()+":8080"))
}

// ownInterfaceIPv4 returns a non-loopback IPv4 address of this host, or skips the test.
func ownInterfaceIPv4(t *testing.T) netip.Addr {
	t.Helper()
	ifaceAddrs, err := net.InterfaceAddrs()
	require.NoError(t, err)
	for _, a := range ifaceAddrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() {
			return netip.MustParseAddr(ipn.IP.To4().String())
		}
	}
	t.Skip("no non-loopback IPv4 interface address")
	return netip.Addr{}
}

func TestSelfHopConfig_ResolveNilSettingsNeverProve(t *testing.T) {
	var nilCfg *selfHopConfig
	assert.Equal(t, selfDial{Dial: "127.0.0.1:8080"}, nilCfg.resolve("127.0.0.1:8080"))
	assert.Equal(t, selfDial{Dial: "localhost:8080"}, (&selfHopConfig{port: "8080", local: selfhop.NewLocalAddrs()}).resolve("localhost:8080"))
	assert.NoError(t, nilCfg.prepare(nil))
}

func TestSelfHopConfig_ResolveConcurrentOncePerName(t *testing.T) {
	var mu sync.Mutex
	inFlight, peak := 0, 0
	calls := map[string]int{}
	lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
		mu.Lock()
		calls[host]++
		inFlight++
		if inFlight > peak {
			peak = inFlight
		}
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	cfg := resolveCfg(t, lookup, NewSelfPinCache())

	var targets []selfHopTarget
	for i := range 20 {
		name := "Name-" + string(rune('a'+i)) + ".example"
		targets = append(targets, selfHopTarget{hostUUID: "u", dial: name + ":8080"}, selfHopTarget{hostUUID: "v", dial: strings.ToLower(name) + ":8080"})
	}
	require.NoError(t, cfg.prepare(targets))

	assert.Len(t, calls, 20, "each name is looked up once, whatever its letter case")
	for host, n := range calls {
		assert.Equal(t, 1, n, host)
	}
	assert.LessOrEqual(t, peak, selfLookupConcurrency)
	assert.Greater(t, peak, 1, "lookups run concurrently")
}

func TestSelfHopConfig_ResolveTimeoutUsesLastGoodPin(t *testing.T) {
	pins := NewSelfPinCache()
	fake := newFakeLookup()
	fake.answers["charon.test"] = addrs(t, "127.0.0.1")
	cfg := resolveCfg(t, fake.Lookup, pins)
	require.Equal(t, selfDial{Dial: "127.0.0.1:8080", Proof: true}, resolveOne(t, cfg, "charon.test:8080"))

	// Generation 2 times out: the pinned own address keeps the route.
	fake.errs["charon.test"] = context.DeadlineExceeded
	assert.Equal(t, selfDial{Dial: "127.0.0.1:8080", Proof: true}, resolveOne(t, cfg, "charon.test:8080"))

	// A pinned address that is not this host's own gives no proof.
	pins.put("charon.test", netip.MustParseAddr("198.51.100.7"))
	assert.Equal(t, selfDial{Dial: "charon.test:8080"}, resolveOne(t, cfg, "charon.test:8080"))
}

func TestSelfHopConfig_ResolveSuccessfulRemoteAnswerDropsPin(t *testing.T) {
	pins := NewSelfPinCache()
	fake := newFakeLookup()
	fake.answers["moved.test"] = addrs(t, "127.0.0.1")
	cfg := resolveCfg(t, fake.Lookup, pins)
	resolveOne(t, cfg, "moved.test:8080")
	_, pinned := pins.get("moved.test")
	require.True(t, pinned)

	fake.answers["moved.test"] = addrs(t, "198.51.100.7")
	assert.Equal(t, selfDial{Dial: "moved.test:8080"}, resolveOne(t, cfg, "moved.test:8080"))
	_, pinned = pins.get("moved.test")
	assert.False(t, pinned, "a successful answer without an own address removes the pin")
}

func TestSelfHopConfig_AnswerChange_HandlerDialsPinnedAddress(t *testing.T) {
	fake := newFakeLookup()
	fake.answers["charon.test"] = addrs(t, "::1")
	cfg := resolveCfg(t, fake.Lookup, NewSelfPinCache())
	assert.Equal(t, selfDial{Dial: "[::1]:8080", Proof: true}, resolveOne(t, cfg, "charon.test:8080"))

	fake.answers["charon.test"] = addrs(t, "127.0.0.1")
	assert.Equal(t, selfDial{Dial: "127.0.0.1:8080", Proof: true}, resolveOne(t, cfg, "charon.test:8080"))
}

func TestGenerateConfig_CancelledContextFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fake := newFakeLookup()
	fake.answers["charon.test"] = addrs(t, "127.0.0.1")
	opts := []GenerateConfigOption{WithSelfHop(ctx, SelfHopSettings{Secret: testHopSecret(t), Port: "8080", Lookup: fake.Lookup})}

	_, err := GenerateConfig([]models.ProxyHost{{UUID: "u", DomainNames: "a.example.com", ForwardHost: "charon.test", ForwardPort: 8080, Enabled: true}}, t.TempDir(), "", "", "", false, false, false, false, false, "", nil, nil, nil, nil, nil, opts...)
	require.ErrorIs(t, err, context.Canceled)
}

func TestGenerateConfig_TimeoutWarnsOnceWithHostUUIDs(t *testing.T) {
	var buf bytes.Buffer
	logger.Init(false, &buf)
	t.Cleanup(func() { logger.Init(false, io.Discard) })

	fake := newFakeLookup()
	fake.errs["slow.test"] = context.DeadlineExceeded
	hosts := []models.ProxyHost{
		{UUID: "u-b", DomainNames: "b.example.com", ForwardHost: "slow.test", ForwardPort: 8080, Enabled: true},
		{UUID: "u-a", DomainNames: "a.example.com", ForwardHost: "SLOW.test", ForwardPort: 8080, Enabled: true},
	}
	_, err := GenerateConfig(hosts, t.TempDir(), "", "", "", false, false, false, false, false, "", nil, nil, nil, nil, nil,
		WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "8080", Lookup: fake.Lookup}))
	require.NoError(t, err)

	out := buf.String()
	assert.Equal(t, 1, strings.Count(out, "could not be checked in time"))
	assert.Contains(t, out, "u-a")
	assert.Contains(t, out, "u-b")
	assert.Equal(t, 1, fake.calls["slow.test"], "one lookup per name")
}

func TestProxyHandler_ProofOnlyForAllowedDial(t *testing.T) {
	cfg := resolveCfg(t, nil, nil)
	o := &generateConfigOptions{selfHop: cfg}

	// A proof target whose dial is not a loopback literal on the API port gets no hop headers.
	for _, dial := range []string{"x.example:8080", "127.0.0.1:9000", "198.51.100.7:8080"} {
		assert.False(t, carriesHopSecret(o.proxyHandler(selfDial{Dial: dial, Proof: true}, "http", "", true)), dial)
	}

	assert.True(t, carriesHopSecret(o.proxyHandler(selfDial{Dial: "127.0.0.1:8080", Proof: true}, "http", "", true)))
}

func TestProxyHandler_ProofTargetSkipsTLSTransport(t *testing.T) {
	cfg := resolveCfg(t, nil, nil)
	o := &generateConfigOptions{selfHop: cfg}
	h := o.proxyHandler(selfDial{Dial: "127.0.0.1:8080", Proof: true}, "https", "", true)
	assert.NotContains(t, h, "transport")

	plain := o.proxyHandler(selfDial{Dial: "198.51.100.7:443"}, "https", "", true)
	assert.Contains(t, plain, "transport")
}

func TestProofDialAllowed(t *testing.T) {
	tests := map[string]bool{
		"127.0.0.1:8080":    true,
		"127.0.0.1:08080":   true,
		"[::1]:8080":        true,
		"127.0.0.2:8080":    true,
		"localhost:8080":    false,
		"charon:8080":       false,
		"10.0.0.5:8080":     false,
		"127.0.0.1:9090":    false,
		"0.0.0.0:8080":      false,
		"127.0.0.1":         false,
		"127.0.0.1:port":    false,
		"":                  false,
		"[::1%lo]:8080":     false,
		"198.51.100.7:8080": false,
	}
	for dial, want := range tests {
		assert.Equal(t, want, proofDialAllowed(dial, "8080"), "dial=%q", dial)
	}
}

func TestSelfHopConfig_PrepareWithoutNameLookups(t *testing.T) {
	cfg := resolveCfg(t, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}, NewSelfPinCache())
	require.NoError(t, cfg.prepare([]selfHopTarget{{hostUUID: "u", dial: "localhost:8080"}}), "literals and localhost need no lookup")
}

// carriesHopSecret reports whether a generated handler sets the hop secret header.
func carriesHopSecret(h Handler) bool {
	headers, _ := h["headers"].(map[string]any)
	request, _ := headers["request"].(map[string]any)
	set, _ := request["set"].(map[string][]string)
	_, ok := set[selfhop.HeaderSecret]
	return ok
}

// ip6-localhost is an ordinary name, not the localhost special case. It is pinned to the IPv6 loopback when it answers
// with it, so the proof-carrying dial is the bracketed IPv6 loopback on the API port.
func TestSelfHopConfig_ResolveIP6LocalhostPinsToIPv6Loopback(t *testing.T) {
	fake := newFakeLookup()
	fake.answers["ip6-localhost"] = addrs(t, "::1")
	cfg := resolveCfg(t, fake.Lookup, NewSelfPinCache())

	assert.Equal(t, selfDial{Dial: "[::1]:8080", Proof: true}, resolveOne(t, cfg, "ip6-localhost:8080"))
}
