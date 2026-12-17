package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/styxworks/charon/backend/internal/services"
)

type UpdateHandler struct {
	service *services.UpdateService
}

func NewUpdateHandler(service *services.UpdateService) *UpdateHandler {
	return &UpdateHandler{service: service}
}

func (h *UpdateHandler) Check(c *gin.Context) {
	info, err := h.service.CheckForUpdates()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check for updates"})
		return
	}
	c.JSON(http.StatusOK, info)
}
