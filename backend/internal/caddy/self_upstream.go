package caddy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"

	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/security/selfhop"
)

// selfHopConfig carries what GenerateConfig needs to mark requests whose
// upstream is Charon's own API.
type selfHopConfig struct {
	secret *selfhop.Secret
	// port is the port the API listens on.
	port  string
	local *selfhop.LocalAddrs
}

// isSelfUpstream reports whether dial points at this process's own API: a host
// naming this machine on the API's listen port.
func (s *selfHopConfig) isSelfUpstream(dial string) bool {
	if s == nil || s.secret == nil {
		return false
	}
	host, port, err := net.SplitHostPort(dial)
	if err != nil {
		return false
	}
	if p, err := strconv.Atoi(port); err != nil || strconv.Itoa(p) != s.port {
		return false
	}
	return s.local.IsLocalHost(host)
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

// proxyHandler builds the reverse_proxy handler for dial. An HTTPS scheme adds a
// TLS transport, except for Charon's own API, which stays on plain HTTP. The hop
// headers are added only when the upstream is Charon itself.
func (o *generateConfigOptions) proxyHandler(dial, scheme, application string, enableStandardHeaders bool) Handler {
	h := ReverseProxyHandler(dial, application, enableStandardHeaders)
	if !o.selfHop.isSelfUpstream(dial) {
		if isHTTPSScheme(scheme) {
			h["transport"] = upstreamTLSTransport()
		}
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
// placeholder text somewhere other than the hop secret header slot of a handler
// whose upstreams are all Charon's own API.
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
// the hop secret header value of a reverse_proxy handler is filled. A snapshot
// that holds the placeholder anywhere else is refused, because the text is
// reserved for that slot.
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

	hop := &selfHopConfig{secret: m.hopSecret, port: m.hopPort, local: selfhop.NewLocalAddrs()}
	fillHopSecretSlots(doc, hop)
	if containsReservedPlaceholder(doc) {
		return nil, errSnapshotPlaceholderMisplaced
	}
	restored, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	return restored, nil
}

// fillHopSecretSlots walks a decoded JSON document and fills each eligible hop
// secret slot (see fillProxyHopSecret). Placeholder text in any other position is
// left for the caller to refuse.
func fillHopSecretSlots(node any, hop *selfHopConfig) {
	switch x := node.(type) {
	case map[string]any:
		if x["handler"] == "reverse_proxy" {
			fillProxyHopSecret(x, hop)
		}
		for _, child := range x {
			fillHopSecretSlots(child, hop)
		}
	case []any:
		for _, child := range x {
			fillHopSecretSlots(child, hop)
		}
	}
}

// fillProxyHopSecret fills the hop secret header slot of one reverse_proxy handler,
// but only when every upstream of the handler is Charon's own API. A handler that
// reaches any other address keeps its placeholder, so the document is refused.
func fillProxyHopSecret(handler map[string]any, hop *selfHopConfig) {
	upstreams, _ := handler["upstreams"].([]any)
	if len(upstreams) == 0 {
		return
	}
	for _, u := range upstreams {
		upstream, _ := u.(map[string]any)
		dial, _ := upstream["dial"].(string)
		if !hop.isSelfUpstream(dial) {
			return
		}
	}
	headers, _ := handler["headers"].(map[string]any)
	request, _ := headers["request"].(map[string]any)
	set, _ := request["set"].(map[string]any)
	values, _ := set[selfhop.HeaderSecret].([]any)
	for i, v := range values {
		if s, ok := v.(string); ok && s == selfhop.SnapshotPlaceholder {
			values[i] = hop.secret.Reveal()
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
func (o *generateConfigOptions) warnIfSelfUpstreamHTTPS(hostUUID, dial, scheme string) {
	if isHTTPSScheme(scheme) && o.selfHop.isSelfUpstream(dial) {
		logger.Log().WithFields(map[string]any{"host_uuid": hostUUID, "dial": dial}).Warn(selfUpstreamHTTPSWarning)
	}
}
