package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/util"
)

type dockerAPI interface {
	ListContainers(ctx context.Context, host string) ([]services.DockerContainer, error)
	LocalStatus(ctx context.Context) services.LocalDockerStatus
}

type remoteServerGetter interface {
	GetByUUID(uuidStr string) (*models.RemoteServer, error)
}

type orthrusProxyResolver interface {
	GetProxyAddr(agentUUID string) (string, bool)
}

type DockerHandler struct {
	dockerService       dockerAPI
	remoteServerService remoteServerGetter
	orthrusResolver     orthrusProxyResolver
}

func NewDockerHandler(dockerService dockerAPI, remoteServerService remoteServerGetter) *DockerHandler {
	return &DockerHandler{
		dockerService:       dockerService,
		remoteServerService: remoteServerService,
	}
}

func (h *DockerHandler) SetOrthrusResolver(r orthrusProxyResolver) {
	// Guard against the Go typed-nil trap: a nil *T passed as an interface
	// produces a non-nil interface (type descriptor present, data nil), which
	// would bypass the h.orthrusResolver == nil guard and panic in GetProxyAddr.
	if r == nil || (reflect.ValueOf(r).Kind() == reflect.Pointer && reflect.ValueOf(r).IsNil()) {
		h.orthrusResolver = nil
		return
	}
	h.orthrusResolver = r
}

func (h *DockerHandler) RegisterRoutes(r *gin.RouterGroup) {
	r.GET("/docker/containers", h.ListContainers)
	r.GET("/docker/status", h.LocalStatus)
}

// LocalStatus reports whether the local Docker socket is usable. Unavailable
// Docker is a normal 200 answer; the payload never exposes path or uid details.
func (h *DockerHandler) LocalStatus(c *gin.Context) {
	c.JSON(http.StatusOK, h.dockerService.LocalStatus(c.Request.Context()))
}

func (h *DockerHandler) ListContainers(c *gin.Context) {
	log := middleware.GetRequestLogger(c)

	host := strings.TrimSpace(c.Query("host"))
	serverID := strings.TrimSpace(c.Query("server_id"))

	// SSRF hardening: do not accept arbitrary host values from the client.
	// Only allow explicit local selection ("local") or empty (default local).
	if host != "" && host != "local" {
		log.WithFields(map[string]any{"host": util.SanitizeForLog(host)}).Warn("rejected docker host query param")
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid docker host selector"})
		return
	}

	// If server_id is provided, look up the remote server
	if serverID != "" {
		server, err := h.remoteServerService.GetByUUID(serverID)
		if err != nil {
			log.WithFields(map[string]any{"server_id": util.SanitizeForLog(serverID)}).Warn("remote server not found")
			c.JSON(http.StatusNotFound, gin.H{"error": "Remote server not found"})
			return
		}
		if !server.Enabled {
			log.WithFields(map[string]any{"server_id": util.SanitizeForLog(serverID)}).Warn("remote server is disabled")
			c.JSON(http.StatusBadRequest, gin.H{"error": "Remote server is disabled"})
			return
		}

		// Construct Docker host string
		switch server.ConnectionType {
		case models.ConnectionTypeOrthrus:
			if h.orthrusResolver == nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Orthrus subsystem unavailable"})
				return
			}
			if server.OrthrusAgentUUID == nil || *server.OrthrusAgentUUID == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Remote server has no Orthrus agent UUID configured"})
				return
			}
			proxyAddr, ok := h.orthrusResolver.GetProxyAddr(*server.OrthrusAgentUUID)
			if !ok {
				c.JSON(http.StatusBadGateway, gin.H{"error": "Orthrus agent is not currently connected"})
				return
			}
			host = "tcp://" + proxyAddr
		default:
			host = fmt.Sprintf("tcp://%s:%d", server.Host, server.Port)
		}
	}

	containers, err := h.dockerService.ListContainers(c.Request.Context(), host)
	if err != nil {
		var timeoutErr *services.DockerTimeoutError
		if errors.As(err, &timeoutErr) {
			log.WithFields(map[string]any{"server_id": util.SanitizeForLog(serverID), "host": util.SanitizeForLog(host), "error": util.SanitizeForLog(err.Error())}).Warn("docker daemon responded slowly (bounded timeout fired)")
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error":   "Docker daemon is responding slowly",
				"details": timeoutErr.Details(),
			})
			return
		}

		var unavailableErr *services.DockerUnavailableError
		if errors.As(err, &unavailableErr) {
			details := unavailableErr.Details()
			if details == "" {
				details = "Cannot connect to Docker. Please ensure Docker is running and the socket is accessible (e.g., /var/run/docker.sock is mounted)."
			}
			log.WithFields(map[string]any{"server_id": util.SanitizeForLog(serverID), "host": util.SanitizeForLog(host), "error": util.SanitizeForLog(err.Error())}).Warn("docker unavailable")
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error":   "Docker daemon unavailable",
				"details": details,
			})
			return
		}

		log.WithFields(map[string]any{"server_id": util.SanitizeForLog(serverID), "host": util.SanitizeForLog(host), "error": util.SanitizeForLog(err.Error())}).Error("failed to list containers")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to list containers"})
		return
	}

	c.JSON(http.StatusOK, containers)
}
