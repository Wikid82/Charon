package handlers

import (
	"net"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/clientaddr"
)

// MyIPSourceUnknown is the source reported when the request's client address is not known,
// because the request was relayed without a verified client address.
const MyIPSourceUnknown = "unknown"

type SystemHandler struct{}

func NewSystemHandler() *SystemHandler {
	return &SystemHandler{}
}

// MyIPResponse is the body of GET /system/my-ip. Source is "direct", "forwarded" or
// "unknown". An unknown source carries an empty IP.
type MyIPResponse struct {
	IP     string `json:"ip"`
	Source string `json:"source"`
}

// GetMyIP returns the client's IP address as resolved by the server.
// Forwarded-address headers are honored only through the engine's trusted-proxy
// configuration (c.ClientIP), never read directly from the request.
func (h *SystemHandler) GetMyIP(c *gin.Context) {
	if _, relayed := clientaddr.RelayedRequestFrom(c); relayed {
		c.JSON(http.StatusOK, MyIPResponse{IP: "", Source: MyIPSourceUnknown})
		return
	}
	ip := c.ClientIP()

	source := "direct"
	if _, viaProxy := middleware.RequestOriginFrom(c); viaProxy {
		source = "forwarded"
	} else if peer, _, err := net.SplitHostPort(c.Request.RemoteAddr); err != nil || peer != ip {
		source = "forwarded"
	}

	c.JSON(http.StatusOK, MyIPResponse{
		IP:     ip,
		Source: source,
	})
}
