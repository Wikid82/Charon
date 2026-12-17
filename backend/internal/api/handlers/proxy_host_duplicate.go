package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/services"
)

// duplicateProxyHostRequest is the optional body of POST /proxy-hosts/:uuid/duplicate. Only name is accepted; any
// other key is refused so a caller never believes an override took effect.
type duplicateProxyHostRequest struct {
	Name *string `json:"name"`
}

// respondDuplicateError answers a duplicate refusal that has a fixed status and code. It reports whether it answered.
// Any other error is left to respondHostWriteError, which maps the write refusals as Create does.
func respondDuplicateError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "proxy host not found"})
	case errors.Is(err, services.ErrDuplicateNameUnavailable):
		respondCoded(c, http.StatusConflict, codeDuplicateNameUnavailable, msgDuplicateNameUnavailable, nil)
	case errors.Is(err, services.ErrDuplicateSourceDomainInvalid):
		respondCoded(c, http.StatusConflict, codeDuplicateSourceDomainInvalid, msgDuplicateSourceDomainInvalid, nil)
	case errors.Is(err, services.ErrDuplicateSourceChanged):
		respondCoded(c, http.StatusConflict, codeDuplicateSourceChanged, msgDuplicateSourceChanged, nil)
	default:
		return false
	}
	return true
}

// Duplicate copies a proxy host into a new, disabled host and returns the copy in the shape Get uses.
func (h *ProxyHostHandler) Duplicate(c *gin.Context) {
	var req duplicateProxyHostRequest
	if !bindOptionalJSON(c, &req) {
		return
	}

	written, err := h.service.DuplicateAsSnapshot(c.Param("uuid"), isAdmin(c), services.DuplicateOptions{Name: req.Name})
	if err != nil {
		if !respondDuplicateError(c, err) {
			respondHostWriteError(c, err)
		}
		return
	}

	// The copy is disabled, so the apply adds no route. The apply still runs, to keep the rule that every host write
	// is followed by an apply, and a refused apply removes the copy as Create does.
	if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
		return h.service.RemoveCreated(written)
	}); applyErr != nil {
		respondProxyApplyFailed(c, applyErr, nil)
		return
	}

	if h.notificationService != nil {
		h.notificationService.SendExternal(c.Request.Context(),
			"proxy_host",
			"Proxy Host Created",
			"A new proxy host was successfully created.",
			proxyHostCreatedEventData(&written.Host),
		)
	}

	// No immediate uptime check: the copy is disabled and its placeholder name is not a useful target.
	host, err := h.service.GetByUUID(written.Host.UUID)
	if err != nil {
		respondInternalError(c, "Could not load the copied proxy host.", err)
		return
	}
	jsonForRoleWithFlags(c, http.StatusCreated, *host, proxyHostRedactedFields, proxyHostFlagsWith(h.leftOutHosts(), isAdmin(c)))
}
