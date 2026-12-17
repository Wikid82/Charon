package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/util"
)

func requireAdmin(c *gin.Context) bool {
	if isAdmin(c) {
		return true
	}
	respondAdminOnly(c)
	return false
}

// respondAdminOnly writes the 403 returned when a caller lacks administrator rights.
func respondAdminOnly(c *gin.Context) {
	c.JSON(http.StatusForbidden, gin.H{
		"error":      "admin privileges required",
		"error_code": "permissions_admin_only",
	})
}

// respondAdminOnlyHostError writes the 403 for a rejected admin-only host field
// and reports whether err was that rejection.
func respondAdminOnlyHostError(c *gin.Context, err error) bool {
	if !errors.Is(err, services.ErrAdminOnlyHostField) {
		return false
	}
	respondAdminOnly(c)
	return true
}

// forwardTargetRefusedCode is the error_code for a forward target this proxy will not dial.
const forwardTargetRefusedCode = "forward_target_refused"

// forwardTargetRefusedText is the one message for every refused forward target. It
// does not say which rule applied, so a caller learns nothing about this proxy's
// reserved ports or address policy.
const forwardTargetRefusedText = "This forward target is not allowed."

// msgHostStorage is the public text of a storage failure during a host write. The driver text is logged, never sent.
const msgHostStorage = "Could not save the proxy host."

// msgSelectedItemDeleted is the per-host text when a host write refers to an item that is not there.
const msgSelectedItemDeleted = "a selected item was deleted"

// codeProxyHostChanged is the error_code of a save refused because other requests kept changing the host.
const codeProxyHostChanged = "proxy_host_changed"

// isForwardTargetRefused reports whether err is a refused forward target of any cause.
func isForwardTargetRefused(err error) bool {
	return errors.Is(err, services.ErrOrthrusListenerTarget) || errors.Is(err, services.ErrAgentForwardTarget) || errors.Is(err, services.ErrForwardTargetAddress)
}

// hostWriteFailure is the text a per-host result (an import or a bulk edit) shows for a failed host write. A refused
// forward target shows the one forward target message the host form shows, and a foreign key failure shows the
// deleted-item text. A storage failure shows msgHostStorage, and its error is logged with the request logger.
func hostWriteFailure(c *gin.Context, err error) string {
	switch {
	case database.IsForeignKeyViolation(err):
		return msgSelectedItemDeleted
	case isForwardTargetRefused(err):
		return forwardTargetRefusedText
	case errors.Is(err, services.ErrHostStorage):
		middleware.GetRequestLogger(c).WithField("error", util.SanitizeForLog(err.Error())).Error(msgHostStorage)
		return msgHostStorage
	default:
		return err.Error()
	}
}

// respondForwardTargetRefused writes the 400 for a refused forward target and reports
// whether err was that refusal. Every cause gets the same text.
func respondForwardTargetRefused(c *gin.Context, err error) bool {
	if !isForwardTargetRefused(err) {
		return false
	}
	c.JSON(http.StatusBadRequest, gin.H{
		"error":      forwardTargetRefusedText,
		"error_code": forwardTargetRefusedCode,
	})
	return true
}

// Advanced configuration size refusal (400, see services.MaxAdvancedConfigBytes).
const (
	codeAdvancedConfigTooLarge = "advanced_config_too_large"
	msgAdvancedConfigTooLarge  = "The advanced configuration is too large (limit 256 KiB)."
	codeReferenceMissing       = "reference_missing"
	msgReferenceMissing        = "An item selected for this host was deleted. Reload the page and try again."

	// Duplicate refusals (409). The texts name no stored domain value.
	codeDuplicateNameUnavailable     = "duplicate_name_unavailable"
	msgDuplicateNameUnavailable      = "Could not find a free name for the copy. Rename or delete earlier copies (hosts whose domain names start with \"copy\") and try again."
	codeDuplicateSourceDomainInvalid = "duplicate_source_domain_invalid"
	msgDuplicateSourceDomainInvalid  = "This host's domain names cannot be copied: one is not a valid domain name, or is too long to add a \"copy\" label to. Fix the host's domain names, then try again."
	codeDuplicateSourceChanged       = "duplicate_source_changed"
	msgDuplicateSourceChanged        = "The proxy host changed while it was being copied. Try again."
)

// respondBasicAuthRefused answers a *services.BasicAuthRefusedError with a coded 400. It reports whether it answered.
func respondBasicAuthRefused(c *gin.Context, err error) bool {
	var refused *services.BasicAuthRefusedError
	if !errors.As(err, &refused) {
		return false
	}
	respondCoded(c, http.StatusBadRequest, refused.Code, refused.Message, nil)
	return true
}

// respondHostWriteError writes the response for a rejected proxy or redirection
// host write: 403 for an admin-only field, otherwise 400 with the validation message.
func respondHostWriteError(c *gin.Context, err error) {
	if respondAdminOnlyHostError(c, err) {
		return
	}
	if respondForwardTargetRefused(c, err) {
		return
	}
	if respondForwardAuthRefused(c, err) {
		return
	}
	if respondBasicAuthRefused(c, err) {
		return
	}
	if errors.Is(err, services.ErrAdvancedConfigTooLarge) {
		respondCoded(c, http.StatusBadRequest, codeAdvancedConfigTooLarge, msgAdvancedConfigTooLarge, nil)
		return
	}
	if database.IsForeignKeyViolation(err) {
		respondCoded(c, http.StatusConflict, codeReferenceMissing, msgReferenceMissing, nil)
		return
	}
	if errors.Is(err, services.ErrProxyHostNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "proxy host not found"})
		return
	}
	if errors.Is(err, services.ErrProxyHostChangedDuringSave) {
		respondCoded(c, http.StatusConflict, codeProxyHostChanged, services.ErrProxyHostChangedDuringSave.Error(), nil)
		return
	}
	if errors.Is(err, services.ErrHostStorage) {
		respondInternalError(c, msgHostStorage, err)
		return
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
}

func requireAuthenticatedAdmin(c *gin.Context) bool {
	if _, ok := middleware.CallerID(c); !ok {
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": "Authorization header required",
		})
		return false
	}

	return requireAdmin(c)
}

func isAdmin(c *gin.Context) bool {
	return middleware.CallerRole(c) == string(models.RoleAdmin)
}

// redactForRole returns item unchanged for administrators. For any other caller
// it returns the item as a JSON object without the hidden top-level keys, plus
// the flags derived from the original item (for example has_url). Clients keep
// the snake_case names they already read; only the sensitive values are removed.
func redactForRole[T any](c *gin.Context, item T, hidden []string, flags func(T) map[string]any) (any, error) {
	if isAdmin(c) {
		return item, nil
	}
	return redactItem(item, hidden, flags)
}

// redactListForRole applies redactForRole to every element of items. Administrators
// receive the original slice. Other callers receive a non-nil slice, so an empty
// result still encodes as [].
func redactListForRole[T any](c *gin.Context, items []T, hidden []string, flags func(T) map[string]any) (any, error) {
	if isAdmin(c) {
		return items, nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		redacted, err := redactItem(item, hidden, flags)
		if err != nil {
			return nil, err
		}
		out = append(out, redacted)
	}
	return out, nil
}

// jsonForRole writes item as the response body with the caller's redactions applied.
func jsonForRole[T any](c *gin.Context, status int, item T, hidden []string, flags func(T) map[string]any) {
	body, err := redactForRole(c, item, hidden, flags)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build response"})
		return
	}
	c.JSON(status, body)
}

// jsonListForRole writes items as the response body with the caller's redactions applied.
func jsonListForRole[T any](c *gin.Context, status int, items []T, hidden []string, flags func(T) map[string]any) {
	body, err := redactListForRole(c, items, hidden, flags)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build response"})
		return
	}
	c.JSON(status, body)
}

// redactItem converts item to a JSON object, removes the hidden keys and adds
// the derived flags. Numbers are kept as json.Number so ids and counters keep
// their exact values.
func redactItem[T any](item T, hidden []string, flags func(T) map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(item)
	if err != nil {
		return nil, fmt.Errorf("encode response for redaction: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil {
		return nil, fmt.Errorf("decode response for redaction: %w", err)
	}
	for _, key := range hidden {
		delete(fields, key)
	}
	if flags != nil {
		for key, value := range flags(item) {
			fields[key] = value
		}
	}
	return fields, nil
}

func respondPermissionError(c *gin.Context, securityService *services.SecurityService, action string, err error, path string) bool {
	code, ok := util.MapSaveErrorCode(err)
	if !ok {
		return false
	}

	admin := isAdmin(c)
	response := gin.H{
		"error":      permissionErrorMessage(code),
		"error_code": code,
	}

	if admin {
		if path != "" {
			response["path"] = path
		}
		response["help"] = buildPermissionHelp(path)
	} else {
		response["help"] = "Check volume permissions or contact an administrator."
	}

	logPermissionAudit(securityService, c, action, code, path, admin)
	c.JSON(http.StatusInternalServerError, response)
	return true
}

func permissionErrorMessage(code string) string {
	switch code {
	case "permissions_db_readonly":
		return "database is read-only"
	case "permissions_db_locked":
		return "database is locked"
	case "permissions_readonly":
		return "filesystem is read-only"
	case "permissions_write_denied":
		return "permission denied"
	default:
		return "permission error"
	}
}

func buildPermissionHelp(path string) string {
	uid := os.Geteuid()
	gid := os.Getegid()
	if path == "" {
		return fmt.Sprintf("chown -R %d:%d <path-to-volume>", uid, gid)
	}
	return fmt.Sprintf("chown -R %d:%d %s", uid, gid, path)
}

func logPermissionAudit(securityService *services.SecurityService, c *gin.Context, action, code, path string, admin bool) {
	if securityService == nil {
		return
	}

	details := map[string]any{
		"error_code": code,
		"admin":      admin,
	}
	if admin && path != "" {
		details["path"] = path
	}
	detailsJSON, _ := json.Marshal(details)

	_ = securityService.LogAudit(&models.SecurityAudit{
		Actor:         auditActor(c),
		Action:        action,
		EventCategory: "permissions",
		Details:       string(detailsJSON),
		IPAddress:     clientaddr.AuditAddr(c),
		UserAgent:     c.Request.UserAgent(),
	})
}

// redactForRoleWithFlags is redactForRole for a resource whose derived flags
// administrators need as well. Administrators receive every field plus the flags.
// Other callers also lose the hidden keys.
func redactForRoleWithFlags[T any](c *gin.Context, item T, hidden []string, flags func(T) map[string]any) (any, error) {
	if isAdmin(c) {
		return redactItem(item, nil, flags)
	}
	return redactItem(item, hidden, flags)
}

// redactListForRoleWithFlags applies redactForRoleWithFlags to every element of items.
// An empty result still encodes as [].
func redactListForRoleWithFlags[T any](c *gin.Context, items []T, hidden []string, flags func(T) map[string]any) (any, error) {
	out := make([]map[string]any, 0, len(items))
	admin := isAdmin(c)
	for _, item := range items {
		keep := hidden
		if admin {
			keep = nil
		}
		redacted, err := redactItem(item, keep, flags)
		if err != nil {
			return nil, err
		}
		out = append(out, redacted)
	}
	return out, nil
}

// jsonForRoleWithFlags is jsonForRole for resources whose flags apply to administrators too.
func jsonForRoleWithFlags[T any](c *gin.Context, status int, item T, hidden []string, flags func(T) map[string]any) {
	body, err := redactForRoleWithFlags(c, item, hidden, flags)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build response"})
		return
	}
	c.JSON(status, body)
}

// jsonListForRoleWithFlags is jsonListForRole for resources whose flags apply to administrators too.
func jsonListForRoleWithFlags[T any](c *gin.Context, status int, items []T, hidden []string, flags func(T) map[string]any) {
	body, err := redactListForRoleWithFlags(c, items, hidden, flags)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build response"})
		return
	}
	c.JSON(status, body)
}
