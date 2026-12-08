package handlers

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/api/middleware"
	"github.com/Wikid82/charon/backend/internal/hosticon"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/network"
	"github.com/Wikid82/charon/backend/internal/security"
	"github.com/Wikid82/charon/backend/internal/services"
	"github.com/Wikid82/charon/backend/internal/util"
)

// Error codes returned in the error_code field of icon responses.
const (
	iconCodeNotFound        = "icon_not_found"
	iconCodeTooLarge        = "icon_too_large"
	iconCodeMissing         = "icon_missing"
	iconCodeTypeUnsupported = "icon_type_unsupported"
	iconCodeDimensions      = "icon_dimensions_too_large"
	iconCodeImageInvalid    = "icon_image_invalid"
	iconCodeSourceInvalid   = "icon_source_invalid"
	iconCodeReferenceBad    = "icon_reference_invalid"
	iconCodeDownloadFailed  = "icon_download_failed"
	iconCodeLibraryDown     = "icon_library_unavailable"
	iconCodeQueryInvalid    = "icon_query_invalid"
	iconCodeLucideNameBad   = "icon_lucide_name_invalid"
	iconCodeColorBad        = "icon_color_invalid"
	iconCodeEmojiBad        = "icon_emoji_invalid"
	iconCodeLinkInvalid     = "icon_link_invalid"
)

const (
	// iconFormField is the multipart field name of an uploaded icon.
	iconFormField = "icon"
	// libraryDefaultLimit and libraryMaxLimit bound the number of library results. The limit is clamped to 1..max.
	libraryDefaultLimit = 24
	libraryMaxLimit     = 50
	// libraryMaxQueryRunes caps the length of a library search term.
	libraryMaxQueryRunes = 64
	// iconCacheMaxAge is the browser cache lifetime of a served icon, in seconds (24 hours).
	iconCacheMaxAge = 86400
	// iconSourceLink is the request-only source for an icon fetched from an https URL. It is not a stored IconSource: the
	// fetched bytes are saved as an upload.
	iconSourceLink = "link"
	// linkFetchTimeout bounds the whole download of an icon link.
	linkFetchTimeout = 10 * time.Second
	// statusClientClosedRequest is the nginx-style status recorded when the caller disconnected mid-request.
	statusClientClosedRequest = 499
	// iconLinkRefusedMessage is the one answer for every refused icon link. The validator's detail (hostnames,
	// resolved addresses, block reasons) is logged only, so the endpoint cannot be used to probe the internal network.
	iconLinkRefusedMessage = "Icon links must be public https:// addresses"
)

// HostIconHandler manages the one icon each proxy host may have, and serves the image icons to the launcher.
type HostIconHandler struct {
	db         *gorm.DB
	icons      *services.HostIconService
	library    hosticon.IconLibrary
	linkClient *http.Client
	// linkValidate checks an icon link URL before it is fetched; PreviewLink and putLink call it. Production uses
	// security.ValidateIconLink; tests swap in a relaxed validator so a loopback test server can stand in for a remote host.
	linkValidate func(rawURL string) (string, error)
}

// NewHostIconHandler returns a HostIconHandler.
func NewHostIconHandler(db *gorm.DB, icons *services.HostIconService, library hosticon.IconLibrary) *HostIconHandler {
	return &HostIconHandler{
		db:           db,
		icons:        icons,
		library:      library,
		linkClient:   network.NewSafeHTTPClient(network.WithTimeout(linkFetchTimeout)),
		linkValidate: security.ValidateIconLink,
	}
}

// RegisterManagementRoutes mounts the library search and the per-host icon routes. The group must already require
// management access, so passthrough accounts are refused there.
func (h *HostIconHandler) RegisterManagementRoutes(r *gin.RouterGroup) {
	r.GET("/host-icons/library", h.SearchLibrary)
	r.GET("/proxy-hosts/:uuid/icon", h.Get)
	r.POST("/host-icons/link-preview", h.PreviewLink)
	r.PUT("/proxy-hosts/:uuid/icon", LimitSmallJSONBody(), h.Put)
	r.POST("/proxy-hosts/:uuid/icon", h.Upload)
	r.DELETE("/proxy-hosts/:uuid/icon", h.Delete)
}

// SearchLibrary handles GET /host-icons/library?q=&limit=: it searches the selfh.st index.
func (h *HostIconHandler) SearchLibrary(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if !validLibraryQuery(q) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Search text must be 1 to 64 characters", "error_code": iconCodeQueryInvalid})
		return
	}

	entries, err := h.library.Search(c.Request.Context(), q, parseLibraryLimit(c.Query("limit")))
	if err != nil {
		respondIconError(c, err)
		return
	}
	icons := make([]gin.H, 0, len(entries))
	for _, e := range entries {
		icons = append(icons, gin.H{
			"reference":   e.Reference,
			"name":        e.Name,
			"preview_url": h.library.PreviewURL(e.Reference),
		})
	}
	c.JSON(http.StatusOK, gin.H{"icons": icons, "attribution": libraryAttribution()})
}

// Get handles GET /proxy-hosts/:uuid/icon: the icon's metadata, without its image bytes.
func (h *HostIconHandler) Get(c *gin.Context) {
	host, ok := h.findHost(c)
	if !ok {
		return
	}
	icon, err := h.icons.Meta(host.ID)
	if err != nil {
		respondIconError(c, err)
		return
	}
	c.JSON(http.StatusOK, iconResponse(host.UUID, icon))
}

// Put handles PUT /proxy-hosts/:uuid/icon for the library, link and glyph sources. Each source accepts only its own fields;
// a body carrying another source's field is refused before anything is validated or written. Uploads use POST.
func (h *HostIconHandler) Put(c *gin.Context) {
	host, ok := h.findHost(c)
	if !ok {
		return
	}

	var req iconSourceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid icon request", "error_code": iconCodeSourceInvalid})
		return
	}
	switch req.Source {
	case string(models.IconSourceSelfhst):
		if req.hasLucideFields() || req.hasEmojiField() || req.hasURLField() {
			respondIconSourceMismatch(c)
			return
		}
		h.putSelfhst(c, host, req.Reference)
	case string(models.IconSourceLucide):
		if req.Reference != "" || req.hasEmojiField() || req.hasURLField() {
			respondIconSourceMismatch(c)
			return
		}
		h.putLucide(c, host, req)
	case string(models.IconSourceEmoji):
		if req.Reference != "" || req.hasLucideFields() || req.hasURLField() {
			respondIconSourceMismatch(c)
			return
		}
		h.putEmoji(c, host, req.Emoji)
	case iconSourceLink:
		if req.Reference != "" || req.hasLucideFields() || req.hasEmojiField() {
			respondIconSourceMismatch(c)
			return
		}
		h.putLink(c, host, req.URL)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "Icon source must be selfhst, link, upload, lucide or emoji", "error_code": iconCodeSourceInvalid})
	}
}

// putSelfhst stores a selfh.st library icon. The download and the image work run before the write, so no network or
// decode happens inside the write lock.
func (h *HostIconHandler) putSelfhst(c *gin.Context, host *models.ProxyHost, reference string) {
	if reference == "" {
		respondIconError(c, hosticon.ErrUnknownReference)
		return
	}
	data, err := h.library.Fetch(c.Request.Context(), reference)
	if err != nil {
		respondIconError(c, err)
		return
	}
	h.save(c, host, models.ProxyHostIcon{Source: models.IconSourceSelfhst, Data: data, SourceRef: reference})
}

// putLink fetches an image from an https URL and stores it like an upload. The bytes pass the same normalization as an
// upload, whatever the URL served, and nothing is kept to re-fetch later.
func (h *HostIconHandler) putLink(c *gin.Context, host *models.ProxyHost, rawURL string) {
	validURL, err := h.linkValidate(rawURL)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "error_code": iconCodeLinkInvalid})
		return
	}
	raw, err := hosticon.GetCapped(c.Request.Context(), h.linkClient, validURL, hosticon.MaxUploadBytes+1)
	if err != nil {
		respondIconError(c, fmt.Errorf("download icon link: %w", errors.Join(hosticon.ErrDownloadFailed, err)))
		return
	}
	if len(raw) > hosticon.MaxUploadBytes {
		respondIconError(c, fmt.Errorf("download icon link: body over %d bytes: %w", hosticon.MaxUploadBytes, hosticon.ErrTooLarge))
		return
	}
	data, err := hosticon.Normalize(c.Request.Context(), raw)
	if err != nil {
		respondIconError(c, err)
		return
	}
	h.save(c, host, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: data})
}

// iconLinkPreviewRequest is the link preview body.
type iconLinkPreviewRequest struct {
	URL string `json:"url"`
}

// PreviewLink handles POST /host-icons/link-preview: it downloads an https image link and returns Charon's normalized
// PNG as a data: URL, so the picker can show and crop it. Nothing is stored. The browser uploads the cropped result.
func (h *HostIconHandler) PreviewLink(c *gin.Context) {
	var req iconLinkPreviewRequest
	if !bindSmallJSON(c, &req, func() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid icon link request", "error_code": iconCodeLinkInvalid})
	}) {
		return
	}
	validURL, err := h.linkValidate(req.URL)
	if err != nil {
		middleware.GetRequestLogger(c).WithField("reason", util.SanitizeForLog(err.Error())).Info("icon link refused")
		c.JSON(http.StatusBadRequest, gin.H{"error": iconLinkRefusedMessage, "error_code": iconCodeLinkInvalid})
		return
	}

	ctx := c.Request.Context()
	raw, err := hosticon.GetCapped(ctx, h.linkClient, validURL, hosticon.MaxUploadBytes+1)
	if err != nil {
		respondPreviewFailure(c, fmt.Errorf("preview icon link: %w", errors.Join(hosticon.ErrDownloadFailed, err)))
		return
	}
	if len(raw) > hosticon.MaxUploadBytes {
		respondIconError(c, fmt.Errorf("preview icon link: body over %d bytes: %w", hosticon.MaxUploadBytes, hosticon.ErrTooLarge))
		return
	}
	data, err := hosticon.Normalize(ctx, raw)
	if err != nil {
		respondPreviewFailure(c, err)
		return
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)})
}

// respondPreviewFailure answers a failed preview step. A caller that went away mid-request gets a bodiless 499 and no
// error log, since it is not a server failure. Anything else is mapped by respondIconError.
func respondPreviewFailure(c *gin.Context, err error) {
	if c.Request.Context().Err() != nil {
		c.AbortWithStatus(statusClientClosedRequest)
		return
	}
	respondIconError(c, err)
}

// putLucide stores a Lucide glyph: a name and two colours, no bytes.
func (h *HostIconHandler) putLucide(c *gin.Context, host *models.ProxyHost, req iconSourceRequest) {
	name, fg, bg, err := hosticon.NormalizeLucide(req.LucideName, req.FgColor, req.BgColor)
	if err != nil {
		respondIconError(c, err)
		return
	}
	h.save(c, host, models.ProxyHostIcon{Source: models.IconSourceLucide, LucideName: name, FgColor: fg, BgColor: bg})
}

// putEmoji stores a single emoji glyph, no bytes.
func (h *HostIconHandler) putEmoji(c *gin.Context, host *models.ProxyHost, emoji string) {
	normalized, err := hosticon.NormalizeEmoji(emoji)
	if err != nil {
		respondIconError(c, err)
		return
	}
	h.save(c, host, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: normalized})
}

// Upload handles POST /proxy-hosts/:uuid/icon with a multipart file in the "icon" field.
func (h *HostIconHandler) Upload(c *gin.Context) {
	host, ok := h.findHost(c)
	if !ok {
		return
	}

	raw, err := readMultipartFile(c, iconFormField, hosticon.MaxUploadBytes)
	if err != nil {
		respondUploadReadError(c, err)
		return
	}
	data, err := hosticon.Normalize(c.Request.Context(), raw)
	if err != nil {
		respondIconError(c, err)
		return
	}
	h.save(c, host, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: data})
}

// Delete handles DELETE /proxy-hosts/:uuid/icon. Deleting when there is no icon succeeds.
func (h *HostIconHandler) Delete(c *gin.Context) {
	host, ok := h.findHost(c)
	if !ok {
		return
	}
	if err := h.icons.Delete(host.ID); err != nil {
		respondInternalError(c, "Could not remove the icon.", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Icon removed"})
}

// Serve handles GET /auth/host-icons/:uuid: the stored PNG of a host's image icon. Every case that must not reveal
// the icon (unknown host, host the caller may not open, no icon, glyph icon) gets the same 404 body.
func (h *HostIconHandler) Serve(c *gin.Context) {
	var host models.ProxyHost
	if err := h.db.Where("uuid = ?", c.Param("uuid")).First(&host).Error; err != nil {
		respondIconNotFound(c)
		return
	}
	if !h.callerMayOpen(c, &host) {
		respondIconNotFound(c)
		return
	}

	icon, err := h.icons.Get(host.ID)
	if errors.Is(err, services.ErrIconNotFound) || (err == nil && (!icon.Source.IsImage() || len(icon.Data) == 0)) {
		respondIconNotFound(c)
		return
	}
	if err != nil {
		respondInternalError(c, "Could not load the icon.", err)
		return
	}

	etag := `"` + icon.SHA256 + `"`
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Cache-Control", "private, max-age="+strconv.Itoa(iconCacheMaxAge))
	c.Header("ETag", etag)
	if etagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, "image/png", icon.Data)
}

// callerMayOpen reports whether the caller may read the icon of host. Admin and user roles may. A passthrough account
// may only when the host is enabled and granted to it.
func (h *HostIconHandler) callerMayOpen(c *gin.Context, host *models.ProxyHost) bool {
	if middleware.CallerRole(c) != string(models.RolePassthrough) {
		return true
	}
	userID, ok := middleware.CallerID(c)
	if !ok || !host.Enabled {
		return false
	}
	var user models.User
	if err := h.db.Preload("PermittedHosts").First(&user, userID).Error; err != nil {
		return false
	}
	return user.CanAccessHost(host.ID)
}

// findHost loads the proxy host named by the :uuid route parameter, or answers 404 and reports false.
func (h *HostIconHandler) findHost(c *gin.Context) (*models.ProxyHost, bool) {
	var host models.ProxyHost
	if err := h.db.Where("uuid = ?", c.Param("uuid")).First(&host).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Proxy host not found"})
			return nil, false
		}
		respondInternalError(c, "Could not load the proxy host.", err)
		return nil, false
	}
	return &host, true
}

// save writes a finished icon row and answers with the management view of it.
func (h *HostIconHandler) save(c *gin.Context, host *models.ProxyHost, icon models.ProxyHostIcon) {
	saved, err := h.icons.Set(host.ID, icon)
	if err != nil {
		respondIconError(c, err)
		return
	}
	c.JSON(http.StatusOK, iconResponse(host.UUID, saved))
}

// iconSourceRequest is the PUT body. Source selects which of the other fields may be set.
type iconSourceRequest struct {
	Source     string `json:"source"`
	Reference  string `json:"reference"`
	LucideName string `json:"lucide_name"`
	FgColor    string `json:"fg_color"`
	BgColor    string `json:"bg_color"`
	Emoji      string `json:"emoji"`
	URL        string `json:"url"`
}

// hasLucideFields reports whether any Lucide field is set. A body of another source carrying one is refused rather
// than silently dropping data.
func (r iconSourceRequest) hasLucideFields() bool {
	return r.LucideName != "" || r.FgColor != "" || r.BgColor != ""
}

// hasURLField reports whether the link URL field is set.
func (r iconSourceRequest) hasURLField() bool {
	return r.URL != ""
}

// hasEmojiField reports whether the emoji field is set.
func (r iconSourceRequest) hasEmojiField() bool {
	return r.Emoji != ""
}

// respondIconSourceMismatch refuses a body whose fields belong to a different source than its source field.
func respondIconSourceMismatch(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{"error": "Icon fields do not match its source", "error_code": iconCodeSourceInvalid})
}

// iconResponse builds the management response of an icon. host_uuid is the proxy host's UUID, never the icon's own.
func iconResponse(hostUUID string, icon *models.ProxyHostIcon) gin.H {
	return gin.H{
		"host_uuid":  hostUUID,
		"icon":       services.ViewOf(hostUUID, icon, true),
		"updated_at": icon.UpdatedAt,
	}
}

// respondIconNotFound writes the one 404 body used for every case that must look the same to the caller.
func respondIconNotFound(c *gin.Context) {
	c.JSON(http.StatusNotFound, gin.H{"error": "Icon not found", "error_code": iconCodeNotFound})
}

// respondUploadReadError maps a failure to read the uploaded file to its response.
func respondUploadReadError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrFileTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Icon file is larger than 512 KiB", "error_code": iconCodeTooLarge})
	case errors.Is(err, errMissingFileField):
		c.JSON(http.StatusBadRequest, gin.H{"error": "Choose an icon file to upload", "error_code": iconCodeMissing})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "The uploaded icon could not be read", "error_code": iconCodeImageInvalid})
	}
}

// respondIconError maps the icon pipeline's sentinel errors to their HTTP status and error_code. Anything else is an
// internal error.
func respondIconError(c *gin.Context, err error) {
	var status int
	var code, message string
	switch {
	case errors.Is(err, services.ErrHostNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "Proxy host not found"})
		return
	case errors.Is(err, services.ErrIconNotFound):
		respondIconNotFound(c)
		return
	case errors.Is(err, ErrFileTooLarge), errors.Is(err, hosticon.ErrTooLarge):
		status, code, message = http.StatusRequestEntityTooLarge, iconCodeTooLarge, "Icon file is larger than 512 KiB"
	case errors.Is(err, hosticon.ErrUnsupportedType):
		status, code, message = http.StatusBadRequest, iconCodeTypeUnsupported, "Icons must be PNG, JPEG or WebP images"
	case errors.Is(err, hosticon.ErrDimensions):
		status, code, message = http.StatusBadRequest, iconCodeDimensions, "Icon image is larger than 2048 pixels on a side"
	case errors.Is(err, hosticon.ErrInvalidImage):
		status, code, message = http.StatusBadRequest, iconCodeImageInvalid, "The icon image could not be decoded"
	case errors.Is(err, hosticon.ErrUnknownReference):
		status, code, message = http.StatusBadRequest, iconCodeReferenceBad, "That icon is not in the selfh.st library"
	case errors.Is(err, hosticon.ErrDownloadFailed):
		status, code, message = http.StatusBadGateway, iconCodeDownloadFailed, "The icon could not be downloaded"
	case errors.Is(err, hosticon.ErrLibraryUnavailable):
		status, code, message = http.StatusServiceUnavailable, iconCodeLibraryDown,
			"The icon library can't be reached right now. You can upload an image or pick a symbol or emoji instead."
	case errors.Is(err, hosticon.ErrLucideName):
		status, code, message = http.StatusBadRequest, iconCodeLucideNameBad, "That symbol name is not valid"
	case errors.Is(err, hosticon.ErrColor):
		status, code, message = http.StatusBadRequest, iconCodeColorBad, "Colours must be six-digit hex values such as #7c3aed"
	case errors.Is(err, hosticon.ErrEmoji):
		status, code, message = http.StatusBadRequest, iconCodeEmojiBad, "Choose a single emoji"
	default:
		respondInternalError(c, "Could not process the icon.", err)
		return
	}
	c.JSON(status, gin.H{"error": message, "error_code": code})
}

// validLibraryQuery reports whether a trimmed search term is 1 to 64 characters with no control characters.
func validLibraryQuery(q string) bool {
	if q == "" || len([]rune(q)) > libraryMaxQueryRunes {
		return false
	}
	return strings.IndexFunc(q, unicode.IsControl) < 0
}

// parseLibraryLimit reads the limit parameter. A missing or invalid value gets the default; the result is clamped.
func parseLibraryLimit(raw string) int {
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return libraryDefaultLimit
	}
	return min(max(limit, 1), libraryMaxLimit)
}

// etagMatches reports whether an If-None-Match header covers etag.
func etagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || candidate == etag || candidate == "W/"+etag {
			return true
		}
	}
	return false
}

// libraryAttribution is the licence notice the admin picker must show with library results (CC BY 4.0).
func libraryAttribution() gin.H {
	return gin.H{
		"text":    "Icons from selfh.st",
		"license": "CC BY 4.0",
		"url":     "https://selfh.st/icons/",
	}
}

// The production library must satisfy the port the handler depends on.
var _ hosticon.IconLibrary = (*hosticon.Library)(nil)
