package middleware

import (
	"net"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// RelayedUnknownClient makes a request that carries the relay marker an unknown
// client. It is for listeners that have no trusted proxies and no proof check, such
// as the emergency server: the marker is not verified there, so the request is
// decided by the delivering peer. The marker is always removed before the next
// handler runs.
func RelayedUnknownClient() gin.HandlerFunc {
	return func(c *gin.Context) {
		relayed := c.Request.Header.Values(selfhop.HeaderRelayed) != nil
		c.Request.Header.Del(selfhop.HeaderRelayed)
		if relayed {
			peer, _, err := net.SplitHostPort(c.Request.RemoteAddr)
			if err != nil {
				peer = c.Request.RemoteAddr
			}
			clientaddr.MarkUnknownClient(c, peer)
		}
		c.Next()
	}
}
