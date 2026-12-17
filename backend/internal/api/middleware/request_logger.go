package middleware

import (
	"time"

	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/util"

	"github.com/gin-gonic/gin"
)

// RequestLogger logs basic request information along with the request_id.
func RequestLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		latency := time.Since(start)
		entry := GetRequestLogger(c)
		fields := map[string]any{
			"status":  c.Writer.Status(),
			"method":  c.Request.Method,
			"path":    SanitizePath(c.Request.URL.Path),
			"latency": latency.String(),
			"client":  util.SanitizeForLog(clientaddr.AuditAddr(c)),
		}
		if _, relayed := clientaddr.RelayedRequestFrom(c); relayed {
			fields["relayed"] = true
		}
		entry.WithFields(fields).Info("handled request")
	}
}
