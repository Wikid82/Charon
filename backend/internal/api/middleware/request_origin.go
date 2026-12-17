package middleware

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/ratelimit"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
	"github.com/styxworks/charon/backend/internal/util"
)

// requestOriginKey is the gin context key holding the RequestOrigin record.
const requestOriginKey = "request_origin"

// RequestOrigin describes a request that reached the API through Charon's own
// reverse proxy and presented a verified proof of that hop.
type RequestOrigin struct {
	// Addr is the client address reported by the proxy (the raw peer when the
	// proxy did not supply a usable one).
	Addr string
	// Peer is the address of the TCP peer that delivered the request.
	Peer string
	// Scheme is the scheme the client used ("http" or "https"), or empty.
	Scheme string
	// Host is the host the client addressed, or empty.
	Host string
	// ProxyPeer is the TCP peer that connected to Charon's proxy, as the proxy reported it, or empty.
	ProxyPeer string
	// ForwardedFor is the X-Forwarded-For chain the client sent to the proxy, as received, or empty.
	ForwardedFor string
}

// RequestOriginFrom returns the verified origin record, if the request carried one.
func RequestOriginFrom(c *gin.Context) (RequestOrigin, bool) {
	v, ok := c.Get(requestOriginKey)
	if !ok {
		return RequestOrigin{}, false
	}
	origin, ok := v.(RequestOrigin)
	return origin, ok
}

// peerChecker decides whether a TCP peer is one of this host's own addresses.
type peerChecker interface {
	Contains(ip net.IP) bool
}

// SelfHop recognises requests forwarded by Charon's own reverse proxy.
//
// The proxy sets selfhop.HeaderSecret and selfhop.HeaderClient on requests whose
// upstream is Charon. When the peer is loopback or an address of this host and
// the secret verifies, the client address replaces the connection address for
// the rest of the chain (so c.ClientIP() reports the real client) and a
// RequestOrigin record is stored.
//
// The proxy also sets selfhop.HeaderRelayed on every request it forwards. A
// relayed request without a verified proof is decided by relayWithoutProof, which
// makes it an unknown client unless a trusted proxy relayed another proxy's request.
// Every hop header is removed before the next handler runs.
//
// It must be the first middleware on the engine.
func SelfHop(secret *selfhop.Secret, instance selfhop.InstanceID, trusted security.TrustedProxyMatcher) gin.HandlerFunc {
	return selfHopHandler(secret, instance, trusted, selfhop.NewLocalAddrs(), ratelimit.NewWarnBudget(3, time.Minute, nil))
}

func selfHopHandler(secret *selfhop.Secret, instance selfhop.InstanceID, trusted security.TrustedProxyMatcher, local peerChecker, warn *ratelimit.WarnBudget) gin.HandlerFunc {
	return func(c *gin.Context) {
		hdr := c.Request.Header
		secretVals, hasSecret := hdr[http.CanonicalHeaderKey(selfhop.HeaderSecret)]
		clientVals, hasClient := hdr[http.CanonicalHeaderKey(selfhop.HeaderClient)]
		peerVals := hdr[http.CanonicalHeaderKey(selfhop.HeaderPeer)]
		forwardedVals := hdr[http.CanonicalHeaderKey(selfhop.HeaderForwarded)]
		relayedVals, hasRelayed := hdr[http.CanonicalHeaderKey(selfhop.HeaderRelayed)]
		// The hop headers never reach a handler, whether or not they verify.
		hdr.Del(selfhop.HeaderSecret)
		hdr.Del(selfhop.HeaderClient)
		hdr.Del(selfhop.HeaderPeer)
		hdr.Del(selfhop.HeaderForwarded)
		hdr.Del(selfhop.HeaderRelayed)
		if !hasSecret && !hasClient && !hasRelayed {
			c.Next()
			return
		}

		peerHost, _, err := net.SplitHostPort(c.Request.RemoteAddr)
		if err != nil {
			peerHost = c.Request.RemoteAddr
		}
		peerIP := net.ParseIP(peerHost)
		peerAddr, _ := netip.AddrFromSlice(peerIP)
		peerAddr = peerAddr.Unmap()

		if peerIP == nil || !local.Contains(peerIP) || len(secretVals) != 1 || !secret.Verify(secretVals[0]) {
			if hasSecret || hasClient {
				if ok, suppressed := warn.Take(); ok {
					logger.Log().WithFields(map[string]any{
						"peer":       util.SanitizeForLog(peerHost),
						"suppressed": suppressed,
					}).Warn("Ignored unverified forwarding proof on request")
				}
			}
			if hasRelayed {
				relayWithoutProof(c, local, trusted, instance, peerIP, peerHost, firstValue(relayedVals), warn)
			}
			c.Next()
			return
		}

		// An unusable client value must never fall back to the connection address:
		// that address is this host's own, which later checks treat as local. It
		// resolves to the unspecified address, which no local or management-network
		// check accepts. Scheme and host still come from the verified hop.
		addr := netip.IPv4Unspecified()
		clientOK := false
		if len(clientVals) == 1 {
			addr, clientOK = parseClientAddr(clientVals[0])
			if !clientOK {
				addr = netip.IPv4Unspecified()
			}
		}
		if !clientOK {
			if ok, suppressed := warn.Take(); ok {
				logger.Log().WithField("suppressed", suppressed).Warn("Verified forwarding proof carried no usable client address")
			}
		}
		origin := RequestOrigin{
			Addr:         addr.String(),
			Peer:         peerIP.String(),
			Scheme:       forwardedScheme(hdr.Get("X-Forwarded-Proto")),
			Host:         firstListEntry(hdr.Get("X-Forwarded-Host")),
			ProxyPeer:    firstValue(peerVals),
			ForwardedFor: firstValue(forwardedVals),
		}

		// A peer the operator configured as a trusted proxy keeps the configured
		// forwarded-header handling. Otherwise the reported client address replaces
		// the connection address and the client-address headers are dropped.
		if trusted.Contains(peerAddr) {
			origin.Addr = c.ClientIP()
		} else {
			c.Request.RemoteAddr = net.JoinHostPort(origin.Addr, "0")
			hdr.Del("X-Forwarded-For")
			hdr.Del("X-Real-IP")
		}
		c.Set(requestOriginKey, origin)
		c.Next()
	}
}

// relayWithoutProof decides a request that carries the relay marker but no verified
// proof. The marker shows that Charon's proxy forwarded the request, so a client
// address read from the request cannot be relied on. The request becomes an unknown
// client, keyed and audited by the peer that delivered it.
//
// The one exception is a trusted proxy that relayed another proxy's request. Its
// client address comes from the trusted chain, and it is kept when the chain names
// a remote host. A chain that names this host or no host is an unknown client.
func relayWithoutProof(c *gin.Context, local peerChecker, trusted security.TrustedProxyMatcher, instance selfhop.InstanceID, peerIP net.IP, peerHost, markerValue string, warn *ratelimit.WarnBudget) {
	peer := peerHost
	if peerIP != nil {
		peer = peerIP.String()
	}
	peerAddr, _ := netip.AddrFromSlice(peerIP)
	peerAddr = peerAddr.Unmap()

	if peerIP != nil && trusted.Contains(peerAddr) && markerValue != string(instance) {
		chain, err := netip.ParseAddr(c.ClientIP())
		if err == nil && !chain.Unmap().IsUnspecified() && !local.Contains(net.IP(chain.Unmap().AsSlice())) {
			return
		}
	}
	clientaddr.MarkUnknownClient(c, peer)
	if ok, suppressed := warn.Take(); ok {
		logger.Log().WithFields(map[string]any{
			"peer":       util.SanitizeForLog(peer),
			"suppressed": suppressed,
		}).Warn("Request forwarded by a proxy without a verified client address; treated as an unknown client")
	}
}

// firstValue returns the first header value, or "" when there is none.
func firstValue(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

func firstListEntry(v string) string {
	first, _, _ := strings.Cut(v, ",")
	return strings.TrimSpace(first)
}

func forwardedScheme(v string) string {
	switch s := strings.ToLower(firstListEntry(v)); s {
	case "http", "https":
		return s
	default:
		return ""
	}
}

// BaseChain returns the engine-wide middleware installed before anything else:
// request-origin resolution first, then request id, request logging and panic
// recovery. Both the server entrypoint and tests build the chain through here
// so the order stays in one place.
func BaseChain(secret *selfhop.Secret, instance selfhop.InstanceID, trusted security.TrustedProxyMatcher, debug bool) []gin.HandlerFunc {
	return []gin.HandlerFunc{
		SelfHop(secret, instance, trusted),
		RequestID(),
		RequestLogger(),
		Recovery(debug),
	}
}

// parseClientAddr parses a client address value. An IPv6 zone is dropped and
// IPv4-mapped addresses are returned in IPv4 form.
func parseClientAddr(v string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(v))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.WithZone("").Unmap(), true
}
