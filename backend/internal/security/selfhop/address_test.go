package selfhop

import (
	"net"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalAddrs_IsOwnAddr(t *testing.T) {
	l := NewLocalAddrs()
	l.lister = fakeLister(ipnet(t, "172.18.0.5/16"))

	cases := map[string]bool{
		"127.0.0.1":        true,
		"::1":              true,
		"::ffff:127.0.0.1": true,
		"172.18.0.5":       true,
		"fe80::1%eth0":     false,
		"0.0.0.0":          true,
		"::":               true,
		"172.18.0.6":       false,
		"203.0.113.9":      false,
	}
	for raw, want := range cases {
		addr, err := netip.ParseAddr(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, l.IsOwnAddr(addr), raw)
	}
}

func TestLocalAddrs_IsOwnAddr_InvalidAddressIsFalse(t *testing.T) {
	l := NewLocalAddrs()
	assert.False(t, l.IsOwnAddr(netip.Addr{}))
}

func TestLocalAddrs_Contains_UnspecifiedIsNotOwn(t *testing.T) {
	l := NewLocalAddrs()
	l.lister = fakeLister()
	assert.False(t, l.Contains(net.ParseIP("0.0.0.0")))
	assert.False(t, l.Contains(net.ParseIP("::")))
}

func TestLocalAddrs_IsOwnAddr_Interface(t *testing.T) {
	l := NewLocalAddrs()
	l.lister = fakeLister(&net.IPAddr{IP: net.ParseIP("10.1.2.3")})
	addr := netip.MustParseAddr("10.1.2.3")
	assert.True(t, l.IsOwnAddr(addr))
	assert.True(t, l.IsOwnAddr(netip.MustParseAddr("10.1.2.3").WithZone("eth0")))
}

func TestNewInstanceID_UniqueHexOfSixteenBytes(t *testing.T) {
	a, err := NewInstanceID()
	require.NoError(t, err)
	b, err := NewInstanceID()
	require.NoError(t, err)

	assert.Len(t, a, 32)
	assert.Regexp(t, "^[0-9a-f]{32}$", string(a))
	assert.NotEqual(t, a, b)
}

func TestNewInstanceID_EntropyFailure(t *testing.T) {
	orig := randRead
	randRead = func([]byte) (int, error) { return 0, assert.AnError }
	t.Cleanup(func() { randRead = orig })

	_, err := NewInstanceID()
	require.Error(t, err)
}

func TestHeaderRelayed_Name(t *testing.T) {
	assert.Equal(t, "X-Charon-Relayed", HeaderRelayed)
}
