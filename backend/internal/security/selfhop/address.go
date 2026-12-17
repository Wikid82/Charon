package selfhop

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
)

// HeaderRelayed marks a request that Charon's proxy forwarded. The proxy sets it
// on every reverse_proxy handler and its value is the instance ID of that proxy.
// The field is always present on a forwarded request, whatever its value.
const HeaderRelayed = "X-Charon-Relayed"

// instanceIDBytes is the entropy of an instance ID.
const instanceIDBytes = 16

// InstanceID identifies one process's proxy in the relay marker. It is random per
// process. It is not a secret: it only tells apart the proxies that relayed a request.
type InstanceID string

// NewInstanceID returns a fresh random instance ID.
func NewInstanceID() (InstanceID, error) {
	buf := make([]byte, instanceIDBytes)
	if _, err := randRead(buf); err != nil {
		return "", fmt.Errorf("generate instance id: %w", err)
	}
	return InstanceID(hex.EncodeToString(buf)), nil
}

// IsOwnAddr reports whether addr belongs to this host: a loopback or interface
// address, or the unspecified address, which reaches this host when it is dialled.
// The zone is ignored and IPv4-mapped addresses are compared in IPv4 form.
func (l *LocalAddrs) IsOwnAddr(addr netip.Addr) bool {
	addr = addr.WithZone("").Unmap()
	if !addr.IsValid() {
		return false
	}
	if addr.IsUnspecified() {
		return true
	}
	return l.isLoopbackOrInterface(net.IP(addr.AsSlice()))
}
