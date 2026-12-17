// Package clientaddr decides which address a request is attributed to when the
// request reached the API through Charon's own reverse proxy without a client
// address that can be relied on. Throttles, audit records, log lines and
// management checks all read the address from here, so they agree.
//
// The package is a leaf: it depends only on gin, the rate limit key helper and
// the utility package, so the middleware, handler, cerberus and orthrus packages
// can all import it.
package clientaddr

import (
	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/ratelimit"
)

// relayedRequestKey is the gin context key holding the RelayedRequest record.
const relayedRequestKey = "relayed_request"

// unknownClientAddr is the address an unknown client reports. It is the
// unspecified address, which no management network or local check accepts.
const unknownClientAddr = "0.0.0.0"

// relayedThrottlePrefix separates throttle keys of relayed requests from the
// keys of direct clients.
const relayedThrottlePrefix = "relayed:"

// RelayedRequest records a request that Charon's proxy forwarded without a client
// address Charon can rely on.
type RelayedRequest struct {
	// Peer is the TCP peer that delivered the request.
	Peer string
}

// RelayedRequestFrom returns the relayed-request record, if the request has one.
func RelayedRequestFrom(c *gin.Context) (RelayedRequest, bool) {
	v, ok := c.Get(relayedRequestKey)
	if !ok {
		return RelayedRequest{}, false
	}
	record, ok := v.(RelayedRequest)
	return record, ok
}

// MarkUnknownClient makes the request an unknown client. Its remote address
// becomes the unspecified address, the forwarding headers are removed, and the
// record of the delivering peer is stored. It is the only writer of the record.
func MarkUnknownClient(c *gin.Context, peer string) {
	c.Request.RemoteAddr = unknownClientAddr + ":0"
	c.Request.Header.Del("X-Forwarded-For")
	c.Request.Header.Del("X-Real-IP")
	c.Set(relayedRequestKey, RelayedRequest{Peer: peer})
}

// ThrottleKey is the key for every client throttle and failure budget. A relayed
// request is keyed by the peer that delivered it, so one proxy path cannot use up
// the budget of the direct clients. Any other request is keyed by its client address.
func ThrottleKey(c *gin.Context) string {
	if record, ok := RelayedRequestFrom(c); ok {
		return relayedThrottlePrefix + ratelimit.ClientKey(record.Peer)
	}
	return ratelimit.ClientKey(c.ClientIP())
}

// AuditAddr is the address recorded in audit entries, WebSocket trackers and
// request logs: the delivering peer for a relayed request, else the client address.
func AuditAddr(c *gin.Context) string {
	if record, ok := RelayedRequestFrom(c); ok {
		return record.Peer
	}
	return c.ClientIP()
}
