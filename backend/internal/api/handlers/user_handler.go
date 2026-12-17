package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/ratelimit"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/util"
	"github.com/styxworks/charon/backend/internal/utils"
	"github.com/styxworks/charon/backend/internal/version"
)

// seedLastSeenVersion returns the value newly-activated users should be
// seeded with for LastSeenVersion, so they never see historical "What's
// New" entries on their first login. It is the bare SemVer form of
// version.Version (build metadata stripped, so it matches what
// dismiss_permanent later stores), or "" for an unversioned build. An
// empty seed means "pre-existing user, behind everything". Unversioned
// covers the literal "dev" sentinel, non-SemVer version strings (e.g.
// a branch name), shorthand, and a leading "v". Seeding any of those
// would be wrong: they don't compare against real release versions, and
// a non-empty invalid value would leave the user unable to see entries
// once the deployment upgrades to a tagged release.
func seedLastSeenVersion() string {
	canonical, ok := version.Canonical(version.Version)
	if !ok {
		return ""
	}
	return canonical
}

type UserHandler struct {
	DB          *gorm.DB
	AuthService *services.AuthService
	MailService *services.MailService
	securitySvc *services.SecurityService
	invites     *services.InviteService
	// apiKeys issues, revokes and authenticates the per-user API keys.
	apiKeys *services.APIKeyService
	// passwordGuard throttles password verification; nil allows every attempt.
	passwordGuard PasswordAttemptGuard
	// setupCode checks the first-run setup code; nil accepts no code.
	setupCode *services.SetupCodeGuard
	// setupLimiter throttles first-run setup attempts per client, ahead of any code check.
	setupLimiter *ratelimit.KeyedLimiter
	// setupHashGate lets one first-run setup run at a time (a semaphore of one), so
	// password hashing cost cannot stack up while no user exists.
	setupHashGate sync.Mutex
}

const (
	setupAttemptsPerWindow = 5
	setupAttemptWindow     = 5 * time.Minute

	setupCodeRejectedMessage = "Invalid setup code"
	setupCodeRejectedErrCode = "setup_code_invalid"
)

func NewUserHandler(db *gorm.DB, authService *services.AuthService) *UserHandler {
	rate, burst := ratelimit.PerWindow(setupAttemptsPerWindow, setupAttemptWindow)
	return &UserHandler{
		DB:           db,
		AuthService:  authService,
		MailService:  services.NewMailService(db),
		securitySvc:  services.NewSecurityService(db),
		invites:      services.NewInviteService(db),
		apiKeys:      services.NewAPIKeyService(db, time.Now),
		setupLimiter: ratelimit.MustNewKeyedLimiter(ratelimit.Config{Rate: rate, Burst: burst}),
	}
}

// Close stops the audit worker the handler owns and waits for its queued audits to be written. Call it before the
// database the handler uses is closed; the handler must not log further audits afterwards.
func (h *UserHandler) Close() {
	if h.securitySvc != nil {
		h.securitySvc.Close()
	}
}

// SetPasswordAttemptGuard charges email-change password checks to the sign-in budget.
func (h *UserHandler) SetPasswordAttemptGuard(g PasswordAttemptGuard) {
	h.passwordGuard = g
}

// SetSetupCodeGuard installs the first-run setup code that Setup accepts.
func (h *UserHandler) SetSetupCodeGuard(g *services.SetupCodeGuard) {
	h.setupCode = g
}

func (h *UserHandler) logUserAudit(c *gin.Context, action string, user *models.User, details map[string]any) {
	if h.securitySvc == nil || user == nil {
		return
	}

	detailsJSON, err := json.Marshal(details)
	if err != nil {
		detailsJSON = []byte("{}")
	}

	_ = h.securitySvc.LogAudit(&models.SecurityAudit{
		Actor:         auditActor(c),
		Action:        action,
		EventCategory: "user",
		ResourceID:    &user.ID,
		ResourceUUID:  user.UUID,
		Details:       string(detailsJSON),
		IPAddress:     clientaddr.AuditAddr(c),
		UserAgent:     c.Request.UserAgent(),
	})
}

// GetSetupStatus checks if the application needs initial setup (i.e., no users exist).
func (h *UserHandler) GetSetupStatus(c *gin.Context) {
	var count int64
	if err := h.DB.Model(&models.User{}).Count(&count).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check setup status"})
		return
	}

	setupRequired := count == 0
	c.JSON(http.StatusOK, gin.H{
		"setupRequired":       setupRequired,
		"setup_code_required": setupRequired && h.setupCode.Active(),
	})
}

type SetupRequest struct {
	Name     string `json:"name" binding:"required"`
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required,min=8"`
	// SetupCode is the first-run setup code printed to the log at startup or preset
	// through CHARON_SETUP_TOKEN.
	SetupCode string `json:"setup_code,omitempty"`
}

// isUniqueConstraintError reports whether err is a unique-index violation. Lock errors never match.
func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}

	errText := strings.ToLower(err.Error())
	return strings.Contains(errText, "unique constraint failed") ||
		strings.Contains(errText, "duplicate key")
}

// isLockedError reports whether err is a SQLite lock timeout.
func isLockedError(err error) bool {
	if err == nil {
		return false
	}

	errText := strings.ToLower(err.Error())
	return strings.Contains(errText, "database is locked") ||
		strings.Contains(errText, "database table is locked")
}

// isSetupConflictError reports whether a first-run setup write lost a race: a unique violation or a lock timeout.
func isSetupConflictError(err error) bool {
	return isUniqueConstraintError(err) || isLockedError(err)
}

// errSetupAlreadyCompleted signals that a user already exists, detected inside
// the setup transaction.
var errSetupAlreadyCompleted = errors.New("setup already completed")

// Setup creates the initial admin user and configures the ACME email.
func (h *UserHandler) Setup(c *gin.Context) {
	// 1. Cheap early rejection. The authoritative check is repeated inside the
	// transaction below, which is what makes setup single-shot.
	var count int64
	if err := h.DB.Model(&models.User{}).Count(&count).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check setup status"})
		return
	}

	if count > 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "Setup already completed"})
		return
	}

	// 2. Parse request
	var req SetupRequest
	if !bindJSON(c, &req) {
		return
	}

	// 3. Throttle per client, then check the setup code. Both run before any hashing.
	// The rejection never says whether the code was missing or wrong.
	if decision := h.setupLimiter.Allow(clientaddr.ThrottleKey(c)); !decision.Allowed {
		ratelimit.Reject(c, decision)
		return
	}
	if !h.setupCode.Verify(req.SetupCode) {
		c.JSON(http.StatusForbidden, gin.H{"error": setupCodeRejectedMessage, "error_code": setupCodeRejectedErrCode})
		return
	}

	// 4. Hash and write one setup at a time.
	h.setupHashGate.Lock()
	defer h.setupHashGate.Unlock()

	// 5. Create User
	user := models.User{
		UUID:            uuid.New().String(),
		Name:            req.Name,
		Email:           strings.ToLower(req.Email),
		Role:            models.RoleAdmin,
		Enabled:         true,
		LastSeenVersion: seedLastSeenVersion(),
	}

	if err := user.SetPassword(req.Password); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to hash password"})
		return
	}

	// 6. Create Setting for ACME Email
	acmeEmailSetting := models.Setting{
		Key:      "caddy.acme_email",
		Value:    req.Email,
		Type:     "string",
		Category: "caddy",
	}

	// Take the write lock before the eligibility check so check and insert are
	// one atomic unit: a concurrent setup waits for the winner, then observes
	// its user and is rejected.
	err := services.WithWriteLock(h.DB, &models.User{}, func(tx *gorm.DB) error {
		var existing int64
		if err := tx.Model(&models.User{}).Count(&existing).Error; err != nil {
			return fmt.Errorf("check setup status: %w", err)
		}
		if existing > 0 {
			return errSetupAlreadyCompleted
		}

		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		// Use Save to update if exists (though it shouldn't in fresh setup) or create
		if err := tx.Where(models.Setting{Key: "caddy.acme_email"}).Assign(models.Setting{Value: req.Email}).FirstOrCreate(&acmeEmailSetting).Error; err != nil {
			return err
		}
		return nil
	})

	if err != nil {
		if errors.Is(err, errSetupAlreadyCompleted) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Setup already completed"})
			return
		}

		var postTxCount int64
		if countErr := h.DB.Model(&models.User{}).Count(&postTxCount).Error; countErr == nil && postTxCount > 0 {
			c.JSON(http.StatusForbidden, gin.H{"error": "Setup already completed"})
			return
		}

		if isSetupConflictError(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "Setup conflict: setup already in progress or completed"})
			return
		}

		middleware.GetRequestLogger(c).WithError(err).Error("Setup: failed to complete setup")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to complete setup"})
		return
	}

	// The first account exists, so the setup code has no further use.
	h.setupCode.Discard()

	c.JSON(http.StatusCreated, gin.H{
		"message": "Setup completed successfully",
		"user": gin.H{
			"id":    user.ID,
			"email": user.Email,
			"name":  user.Name,
		},
	})
}

// rejectPassthrough aborts with 403 if the caller is a passthrough user.
// Returns true if the request was rejected (caller should return).
func rejectPassthrough(c *gin.Context, action string) bool {
	if middleware.CallerRole(c) == string(models.RolePassthrough) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Passthrough users cannot " + action})
		return true
	}
	return false
}

// loadAPIKeyOwner returns the signed-in user whose key is being changed. It answers the failure itself: 401 for no
// caller, 404 for a user that no longer exists, 500 for a database failure.
func (h *UserHandler) loadAPIKeyOwner(c *gin.Context) (*models.User, bool) {
	userID, ok := requireUserID(c)
	if !ok {
		return nil, false
	}
	var user models.User
	if err := h.DB.First(&user, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
			return nil, false
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update API key"})
		return nil, false
	}
	return &user, true
}

// RegenerateAPIKey issues the signed-in user a new API key and returns it once. The previous key stops working at
// once. Only the key's hash is stored, so the key cannot be shown again. Session callers only.
func (h *UserHandler) RegenerateAPIKey(c *gin.Context) {
	if rejectPassthrough(c, "manage API keys") {
		return
	}
	user, ok := h.loadAPIKeyOwner(c)
	if !ok {
		return
	}

	plaintext, prefix, created, err := h.apiKeys.Generate(user.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update API key"})
		return
	}

	action := "api_key_created"
	if user.APIKeyHash != nil {
		action = "api_key_regenerated"
	}
	h.logUserAudit(c, action, user, map[string]any{"api_key_prefix": prefix})

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"api_key":            plaintext,
		"api_key_prefix":     prefix,
		"api_key_created_at": created.UTC().Format(time.RFC3339),
	})
}

// RevokeAPIKey removes the signed-in user's API key so that no key works for that user. Revoking a user who has no
// key succeeds and writes no audit entry. Session callers only.
func (h *UserHandler) RevokeAPIKey(c *gin.Context) {
	if rejectPassthrough(c, "manage API keys") {
		return
	}
	user, ok := h.loadAPIKeyOwner(c)
	if !ok {
		return
	}

	hadKey := user.APIKeyHash != nil
	if err := h.apiKeys.Revoke(user.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to revoke API key"})
		return
	}
	if hadKey {
		h.logUserAudit(c, "api_key_revoked", user, map[string]any{"api_key_prefix": user.APIKeyPrefix})
	}

	c.JSON(http.StatusOK, gin.H{"has_api_key": false})
}

// GetProfile returns the signed-in user's profile with the metadata of the API key. The key itself is never returned
// here, and auth_method reports which credential signed this request.
func (h *UserHandler) GetProfile(c *gin.Context) {
	if rejectPassthrough(c, "access profile") {
		return
	}
	user, ok := h.loadAPIKeyOwner(c)
	if !ok {
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":                   user.ID,
		"email":                user.Email,
		"name":                 user.Name,
		"role":                 user.Role,
		"has_api_key":          user.APIKeyHash != nil,
		"api_key_prefix":       user.APIKeyPrefix,
		"api_key_created_at":   formatOptionalTime(user.APIKeyCreatedAt),
		"api_key_last_used_at": formatOptionalTime(user.APIKeyLastUsedAt),
		"auth_method":          authMethod(c),
	})
}

// formatOptionalTime renders a timestamp as RFC 3339 in UTC, or null when it is unset.
func formatOptionalTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

type UpdateProfileRequest struct {
	Name            string `json:"name" binding:"required"`
	Email           string `json:"email" binding:"required,email"`
	CurrentPassword string `json:"current_password"`
}

// UpdateProfile updates the authenticated user's profile.
func (h *UserHandler) UpdateProfile(c *gin.Context) {
	if rejectPassthrough(c, "update profile") {
		return
	}
	userID, ok := requireUserID(c)
	if !ok {
		return
	}

	var req UpdateProfileRequest
	if !bindJSON(c, &req) {
		return
	}

	// Get current user
	var user models.User
	if err := h.DB.First(&user, userID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	// Check if email is already taken by another user
	req.Email = strings.ToLower(req.Email)
	var count int64
	if err := h.DB.Model(&models.User{}).Where("email = ? AND id != ?", req.Email, userID).Count(&count).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check email availability"})
		return
	}

	if count > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "Email already in use"})
		return
	}

	// If email is changing, verify password
	if req.Email != user.Email {
		if req.CurrentPassword == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Current password is required to change email"})
			return
		}
		if !allowPasswordAttempt(h.passwordGuard, c) {
			return
		}
		if !user.CheckPassword(req.CurrentPassword) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid password"})
			return
		}
	}

	if err := h.DB.Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{
		"name":  req.Name,
		"email": req.Email,
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update profile"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Profile updated successfully"})
}

// ListUsers returns all users (admin only).
func (h *UserHandler) ListUsers(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var users []models.User
	if err := h.DB.Preload("PermittedHosts").Find(&users).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch users"})
		return
	}

	// Return users with safe fields only
	result := make([]gin.H, len(users))
	for i, u := range users {
		result[i] = gin.H{
			"id":                   u.ID,
			"uuid":                 u.UUID,
			"email":                u.Email,
			"name":                 u.Name,
			"role":                 u.Role,
			"enabled":              u.Enabled,
			"last_login":           u.LastLogin,
			"invite_status":        u.InviteStatus,
			"invited_at":           u.InvitedAt,
			"permission_mode":      u.PermissionMode,
			"permitted_host_uuids": permittedHostUUIDs(u.PermittedHosts),
			"created_at":           u.CreatedAt,
			"updated_at":           u.UpdatedAt,
		}
	}

	c.JSON(http.StatusOK, result)
}

var (
	// errRetiredPermittedHostsField rejects the numeric permitted_hosts field that clients can no longer send.
	errRetiredPermittedHostsField = errors.New("permitted_hosts is no longer accepted; send permitted_host_uuids")
	// errInvalidPermittedHostUUID rejects a permitted_host_uuids entry that is not a UUID.
	errInvalidPermittedHostUUID = errors.New("permitted_host_uuids must contain valid proxy host UUIDs")
	// errUnknownPermittedHost rejects a permitted_host_uuids entry that matches no proxy host.
	errUnknownPermittedHost = errors.New("permitted_host_uuids contains a proxy host that does not exist")
)

// permittedHostsRequest is the host-access field shared by the user write requests.
type permittedHostsRequest struct {
	PermittedHostUUIDs []string `json:"permitted_host_uuids"`
	// RetiredPermittedHosts is bound only so a request that still sends the numeric field is refused, not ignored.
	RetiredPermittedHosts json.RawMessage `json:"permitted_hosts"`
}

// normalizedHostUUIDs validates the request's host UUIDs. Entries are trimmed, canonicalised and de-duplicated.
// An absent or empty list resolves to an empty slice, which clears the exceptions on update.
func (r permittedHostsRequest) normalizedHostUUIDs() ([]string, error) {
	if r.RetiredPermittedHosts != nil {
		return nil, errRetiredPermittedHostsField
	}

	seen := make(map[string]struct{}, len(r.PermittedHostUUIDs))
	uuids := make([]string, 0, len(r.PermittedHostUUIDs))
	for _, raw := range r.PermittedHostUUIDs {
		parsed, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			return nil, errInvalidPermittedHostUUID
		}
		canonical := parsed.String()
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		uuids = append(uuids, canonical)
	}
	return uuids, nil
}

// assignPermittedHosts replaces the user's permitted hosts with the proxy hosts named by uuids. It must run inside
// the caller's transaction so a failed lookup leaves the user untouched.
func assignPermittedHosts(tx *gorm.DB, user *models.User, uuids []string) error {
	var hosts []models.ProxyHost
	if len(uuids) > 0 {
		if err := tx.Where("uuid IN ?", uuids).Find(&hosts).Error; err != nil {
			return fmt.Errorf("load permitted hosts: %w", err)
		}
		if len(hosts) != len(uuids) {
			return errUnknownPermittedHost
		}
	}
	if err := tx.Model(user).Association("PermittedHosts").Replace(hosts); err != nil {
		return fmt.Errorf("replace permitted hosts: %w", err)
	}
	return nil
}

// respondPermittedHostInputError answers 400 when err is a host-access input error and reports whether it did.
func respondPermittedHostInputError(c *gin.Context, err error) bool {
	if !errors.Is(err, errRetiredPermittedHostsField) &&
		!errors.Is(err, errInvalidPermittedHostUUID) &&
		!errors.Is(err, errUnknownPermittedHost) {
		return false
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	return true
}

// permittedHostUUIDs lists the UUIDs of the given hosts in sorted order. It is never nil, so JSON carries [].
func permittedHostUUIDs(hosts []models.ProxyHost) []string {
	uuids := make([]string, 0, len(hosts))
	for _, host := range hosts {
		uuids = append(uuids, host.UUID)
	}
	slices.Sort(uuids)
	return uuids
}

// CreateUserRequest represents the request body for creating a user.
type CreateUserRequest struct {
	Email          string `json:"email" binding:"required,email"`
	Name           string `json:"name" binding:"required"`
	Password       string `json:"password" binding:"required,min=8"`
	Role           string `json:"role"`
	PermissionMode string `json:"permission_mode"`
	permittedHostsRequest
}

// resolveNewUserPermissionMode picks the permission mode for an account created by an admin. An empty request
// gets the role's default (pass-through accounts start with nothing granted). A supplied value must be a
// recognised mode; ok is false otherwise so callers can answer 400 rather than store an unknown mode.
func resolveNewUserPermissionMode(role models.UserRole, requested string) (mode models.PermissionMode, ok bool) {
	if requested == "" {
		return models.DefaultPermissionMode(role), true
	}
	mode = models.PermissionMode(requested)
	return mode, mode.IsValid()
}

// CreateUser creates a new user with a password (admin only).
func (h *UserHandler) CreateUser(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var req CreateUserRequest
	if !bindJSON(c, &req) {
		return
	}

	// Default role to "user"
	if req.Role == "" {
		req.Role = string(models.RoleUser)
	}

	if !models.UserRole(req.Role).IsValid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid role"})
		return
	}

	permissionMode, ok := resolveNewUserPermissionMode(models.UserRole(req.Role), req.PermissionMode)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid permission mode"})
		return
	}

	hostUUIDs, hostErr := req.normalizedHostUUIDs()
	if respondPermittedHostInputError(c, hostErr) {
		return
	}

	// Check if email already exists
	var count int64
	if err := h.DB.Model(&models.User{}).Where("email = ?", strings.ToLower(req.Email)).Count(&count).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check email"})
		return
	}
	if count > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "Email already in use"})
		return
	}

	user := models.User{
		UUID:            uuid.New().String(),
		Email:           strings.ToLower(req.Email),
		Name:            req.Name,
		Role:            models.UserRole(req.Role),
		Enabled:         true,
		PermissionMode:  permissionMode,
		LastSeenVersion: seedLastSeenVersion(),
	}

	if err := user.SetPassword(req.Password); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to hash password"})
		return
	}

	err := h.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		return assignPermittedHosts(tx, &user, hostUUIDs)
	})

	if err != nil {
		if respondPermittedHostInputError(c, err) {
			return
		}
		// The email check above runs outside the transaction, so a concurrent create can lose at the unique index.
		if isUniqueConstraintError(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "Email already in use"})
			return
		}
		middleware.GetRequestLogger(c).WithError(err).Error("Failed to create user")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create user"})
		return
	}

	h.logUserAudit(c, "user_create", &user, map[string]any{
		"target_email": user.Email,
		"target_role":  user.Role,
	})

	c.JSON(http.StatusCreated, gin.H{
		"id":    user.ID,
		"uuid":  user.UUID,
		"email": user.Email,
		"name":  user.Name,
		"role":  user.Role,
	})
}

// InviteUserRequest represents the request body for inviting a user.
type InviteUserRequest struct {
	Email          string `json:"email" binding:"required,email"`
	Role           string `json:"role"`
	PermissionMode string `json:"permission_mode"`
	permittedHostsRequest
}

// generateSecureToken creates a cryptographically secure invite token.
func generateSecureToken() (string, error) {
	return services.GenerateInviteToken()
}

// InviteUser creates a new user with an invite token and sends an email (admin only).
func (h *UserHandler) InviteUser(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	inviterID, ok := requireUserID(c)
	if !ok {
		return
	}

	var req InviteUserRequest
	if !bindJSON(c, &req) {
		return
	}

	// Default role to "user"
	if req.Role == "" {
		req.Role = string(models.RoleUser)
	}

	if !models.UserRole(req.Role).IsValid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid role"})
		return
	}

	permissionMode, ok := resolveNewUserPermissionMode(models.UserRole(req.Role), req.PermissionMode)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid permission mode"})
		return
	}

	hostUUIDs, hostErr := req.normalizedHostUUIDs()
	if respondPermittedHostInputError(c, hostErr) {
		return
	}

	// Check if email already exists
	var existingUser models.User
	if err := h.DB.Where("email = ?", strings.ToLower(req.Email)).First(&existingUser).Error; err == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "Email already in use"})
		return
	}

	// Generate invite token
	inviteToken, err := generateSecureToken()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate invite token"})
		return
	}

	// Set invite expiration
	inviteExpires := time.Now().Add(services.InviteTTL)
	invitedAt := time.Now()

	user := models.User{
		UUID:            uuid.New().String(),
		Email:           strings.ToLower(req.Email),
		Role:            models.UserRole(req.Role),
		Enabled:         false, // Disabled until invite is accepted
		PermissionMode:  permissionMode,
		InviteTokenHash: util.HashInviteToken(inviteToken),
		InviteExpires:   &inviteExpires,
		InvitedAt:       &invitedAt,
		InvitedBy:       &inviterID,
		InviteStatus:    "pending",
	}

	err = h.DB.Transaction(func(tx *gorm.DB) error {
		// The invite is created disabled. The helper keeps enabled=false in the row and in user, where GORM would apply its default.
		if txErr := services.CreateKeepingSent(tx, &user, []string{"enabled"}); txErr != nil {
			return txErr
		}
		return assignPermittedHosts(tx, &user, hostUUIDs)
	})

	if err != nil {
		if respondPermittedHostInputError(c, err) {
			return
		}
		// A concurrent invite for the same address can pass the check above and lose at the unique index.
		if isUniqueConstraintError(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "Email already in use"})
			return
		}
		middleware.GetRequestLogger(c).WithError(err).Error("Failed to create invited user")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create user"})
		return
	}

	h.logUserAudit(c, "user_invite", &user, map[string]any{
		"target_email":  user.Email,
		"target_role":   user.Role,
		"invite_status": user.InviteStatus,
	})

	// Send invite email asynchronously (non-blocking)
	// Capture the generated invite URL from configured public URL only.
	inviteURL := ""
	baseURL, hasConfiguredPublicURL := utils.GetConfiguredPublicURL(h.DB)
	if hasConfiguredPublicURL {
		inviteURL = fmt.Sprintf("%s/accept-invite?token=%s", strings.TrimSuffix(baseURL, "/"), inviteToken)
	}

	// Only mark as sent when SMTP is configured AND invite URL is usable.
	emailSent := false
	if h.MailService.IsConfigured() && hasConfiguredPublicURL {
		emailSent = true
		userEmail := user.Email
		userToken := inviteToken
		appName := getAppName(h.DB)

		// The request context is recycled once the handler returns, so the logger is taken here.
		logger := middleware.GetRequestLogger(c)
		go func() {
			// userEmail validated as RFC 5321 format; rejectCRLF + net/mail.ParseAddress in mail_service.go cover this path.
			if err := h.MailService.SendInvite(userEmail, userToken, appName, baseURL); err != nil {
				// Log failure but don't block response
				logger.WithField("user_email", sanitizeForLog(userEmail)).WithField("error", sanitizeForLog(err.Error())).Error("Failed to send invite email")
			}
		}()
	}

	c.JSON(http.StatusCreated, gin.H{
		"id":                  user.ID,
		"uuid":                user.UUID,
		"email":               user.Email,
		"role":                user.Role,
		"invite_token_masked": maskSecretForResponse(inviteToken),
		"invite_url":          redactInviteURL(inviteURL),
		"email_sent":          emailSent,
		"expires_at":          inviteExpires,
	})
}

// PreviewInviteURLRequest represents the request for previewing an invite URL.
type PreviewInviteURLRequest struct {
	Email string `json:"email" binding:"required,email"`
}

// PreviewInviteURL returns what the invite URL would look like with current settings.
func (h *UserHandler) PreviewInviteURL(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var req PreviewInviteURLRequest
	if !bindJSON(c, &req) {
		return
	}

	baseURL, isConfigured := utils.GetConfiguredPublicURL(h.DB)
	// Generate a sample token for preview (not stored)
	sampleToken := "SAMPLE_TOKEN_PREVIEW"
	inviteURL := ""
	if isConfigured {
		inviteURL = fmt.Sprintf("%s/accept-invite?token=%s", strings.TrimSuffix(baseURL, "/"), sampleToken)
	}

	warningMessage := ""
	if !isConfigured {
		warningMessage = "Application URL not configured. The invite link may not be accessible from external networks."
	}

	c.JSON(http.StatusOK, gin.H{
		"preview_url":     inviteURL,
		"base_url":        baseURL,
		"is_configured":   isConfigured,
		"email":           req.Email,
		"warning":         !isConfigured,
		"warning_message": warningMessage,
	})
}

// getAppName retrieves the application name from settings or returns a default.
func getAppName(db *gorm.DB) string {
	var setting models.Setting
	if err := db.Where("key = ?", "app_name").First(&setting).Error; err == nil && setting.Value != "" {
		return setting.Value
	}
	return "Charon"
}

// GetUser returns a single user by ID (admin only).
func (h *UserHandler) GetUser(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	idParam := c.Param("id")
	id, err := strconv.ParseUint(idParam, 10, 32)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}

	var user models.User
	if err := h.DB.Preload("PermittedHosts").First(&user, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":                   user.ID,
		"uuid":                 user.UUID,
		"email":                user.Email,
		"name":                 user.Name,
		"role":                 user.Role,
		"enabled":              user.Enabled,
		"last_login":           user.LastLogin,
		"invite_status":        user.InviteStatus,
		"invited_at":           user.InvitedAt,
		"permission_mode":      user.PermissionMode,
		"permitted_host_uuids": permittedHostUUIDs(user.PermittedHosts),
		"created_at":           user.CreatedAt,
		"updated_at":           user.UpdatedAt,
	})
}

// UpdateUserRequest represents the request body for updating a user.
type UpdateUserRequest struct {
	Name     string  `json:"name"`
	Email    string  `json:"email"`
	Password *string `json:"password" binding:"omitempty,min=8"`
	// CurrentPassword must accompany a password change on the caller's own account.
	CurrentPassword string `json:"current_password"`
	Role            string `json:"role"`
	Enabled         *bool  `json:"enabled"`
}

// UpdateUser updates an existing user (admin only for management fields, self-service for name/password).
func (h *UserHandler) UpdateUser(c *gin.Context) {
	currentRole := middleware.CallerRole(c)
	currentUserID, ok := middleware.CallerID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication required"})
		return
	}

	idParam := c.Param("id")
	id, err := strconv.ParseUint(idParam, 10, 32)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}

	var user models.User
	if findErr := h.DB.First(&user, id).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	var req UpdateUserRequest
	if !bindJSON(c, &req) {
		return
	}

	isSelf := uint(id) == currentUserID
	isCallerAdmin := currentRole == string(models.RoleAdmin)

	// Non-admin users can only update their own name and password via this endpoint.
	// Email changes require password verification and must go through PUT /user/profile.
	if !isCallerAdmin {
		if !isSelf {
			c.JSON(http.StatusForbidden, gin.H{"error": "Admin access required"})
			return
		}
		if req.Email != "" {
			c.JSON(http.StatusForbidden, gin.H{"error": "Email changes must be made via your profile settings"})
			return
		}
		if req.Role != "" || req.Enabled != nil {
			c.JSON(http.StatusForbidden, gin.H{"error": "Cannot modify role or enabled status"})
			return
		}
	}

	updates := make(map[string]any)

	if req.Name != "" {
		updates["name"] = req.Name
	}

	if req.Email != "" {
		email := strings.ToLower(req.Email)
		var count int64
		if dbErr := h.DB.Model(&models.User{}).Where("email = ? AND id != ?", email, id).Count(&count).Error; dbErr == nil && count > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": "Email already in use"})
			return
		}
		updates["email"] = email
	}

	needsSessionInvalidation := false
	// passwordHash is set when the request changes the password; the transaction applies it through
	// services.ApplyPasswordChange, which also ends sessions and closes a pending invite.
	passwordHash := ""

	if req.Role != "" {
		newRole := models.UserRole(req.Role)
		if !newRole.IsValid() {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid role"})
			return
		}

		if newRole != user.Role {
			// Self-demotion prevention
			if isSelf {
				c.JSON(http.StatusForbidden, gin.H{"error": "Cannot change your own role"})
				return
			}

			updates["role"] = string(newRole)
			needsSessionInvalidation = true
		}
	}

	if req.Password != nil {
		// Changing one's own password requires proof of the current one.
		if isSelf {
			if req.CurrentPassword == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Current password is required to change your password"})
				return
			}
			if !allowPasswordAttempt(h.passwordGuard, c) {
				return
			}
			if !user.CheckPassword(req.CurrentPassword) {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid password"})
				return
			}
		}
		if hashErr := user.SetPassword(*req.Password); hashErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to hash password"})
			return
		}
		passwordHash = user.PasswordHash
	}

	if req.Enabled != nil && *req.Enabled != user.Enabled {
		// Prevent self-disable
		if isSelf && !*req.Enabled {
			c.JSON(http.StatusForbidden, gin.H{"error": "Cannot disable your own account"})
			return
		}

		updates["enabled"] = *req.Enabled
		if !*req.Enabled {
			needsSessionInvalidation = true
		}
	}

	// Wrap the last-admin checks and the actual update in a transaction to prevent
	// race conditions: two concurrent requests could both read adminCount==2
	// and both proceed, leaving zero admins.
	err = h.DB.Transaction(func(tx *gorm.DB) error {
		// Re-fetch user inside transaction for consistent state
		if txErr := tx.First(&user, id).Error; txErr != nil {
			return txErr
		}

		// Last-admin protection for role demotion
		if newRoleStr, ok := updates["role"]; ok {
			newRole := models.UserRole(newRoleStr.(string))
			if user.Role == models.RoleAdmin && newRole != models.RoleAdmin {
				var adminCount int64
				// Policy: count only enabled admins. This is stricter than "WHERE role = ?"
				// because a disabled admin cannot act; treating them as non-existent
				// prevents leaving the system with only disabled admins.
				tx.Model(&models.User{}).Where("role = ? AND enabled = ?", models.RoleAdmin, true).Count(&adminCount)
				if adminCount <= 1 {
					return fmt.Errorf("cannot demote the last admin")
				}
			}
		}

		// Last-admin protection for disabling
		if enabledVal, ok := updates["enabled"]; ok {
			if enabled, isBool := enabledVal.(bool); isBool && !enabled {
				if user.Role == models.RoleAdmin {
					var adminCount int64
					// Policy: count only enabled admins (same rationale as above).
					tx.Model(&models.User{}).Where("role = ? AND enabled = ?", models.RoleAdmin, true).Count(&adminCount)
					if adminCount <= 1 {
						return fmt.Errorf("cannot disable the last admin")
					}
				}
			}
		}

		if len(updates) > 0 {
			if txErr := tx.Model(&user).Updates(updates).Error; txErr != nil {
				return txErr
			}
		}

		if passwordHash != "" {
			if txErr := services.ApplyPasswordChange(tx, user.ID, passwordHash); txErr != nil {
				return txErr
			}
		}

		return nil
	})

	if err != nil {
		errMsg := err.Error()
		if errMsg == "cannot demote the last admin" || errMsg == "cannot disable the last admin" {
			c.JSON(http.StatusForbidden, gin.H{"error": "Cannot" + errMsg[len("cannot"):]})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update user"})
		return
	}

	if len(updates) > 0 || passwordHash != "" {
		if needsSessionInvalidation && h.AuthService != nil {
			if invErr := h.AuthService.InvalidateSessions(user.ID); invErr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to invalidate sessions"})
				return
			}
		}

		fields := mapsKeys(updates)
		if passwordHash != "" {
			fields = append(fields, "password_hash")
		}
		h.logUserAudit(c, "user_update", &user, map[string]any{
			"target_email": user.Email,
			"target_role":  user.Role,
			"fields":       fields,
		})
	}

	c.JSON(http.StatusOK, gin.H{"message": "User updated successfully"})
}

func mapsKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	return keys
}

// DeleteUser deletes a user (admin only).
func (h *UserHandler) DeleteUser(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	currentUserID, _ := middleware.CallerID(c)

	idParam := c.Param("id")
	id, err := strconv.ParseUint(idParam, 10, 32)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}

	// Prevent self-deletion
	if uint(id) == currentUserID {
		c.JSON(http.StatusForbidden, gin.H{"error": "Cannot delete your own account"})
		return
	}

	var user models.User
	if findErr := h.DB.First(&user, id).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	// Clear associations first
	if err := h.DB.Model(&user).Association("PermittedHosts").Clear(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to clear user associations"})
		return
	}

	if err := h.DB.Delete(&user).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete user"})
		return
	}

	h.logUserAudit(c, "user_delete", &user, map[string]any{
		"target_email": user.Email,
		"target_role":  user.Role,
	})

	c.JSON(http.StatusOK, gin.H{"message": "User deleted successfully"})
}

// UpdateUserPermissionsRequest represents the request body for updating user permissions.
type UpdateUserPermissionsRequest struct {
	PermissionMode string `json:"permission_mode" binding:"required,oneof=allow_all deny_all"`
	permittedHostsRequest
}

// ResendInvite regenerates and resends an invitation to a pending user (admin only).
func (h *UserHandler) ResendInvite(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	idParam := c.Param("id")
	id, err := strconv.ParseUint(idParam, 10, 32)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}

	user, inviteToken, inviteExpires, err := h.invites.Reissue(uint(id))
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	case errors.Is(err, services.ErrInviteClosed):
		c.JSON(http.StatusBadRequest, gin.H{"error": "User does not have a pending invite"})
		return
	case err != nil:
		middleware.GetRequestLogger(c).WithError(err).Error("Failed to resend invite")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update invite token"})
		return
	}

	h.logUserAudit(c, "user_invite_resend", user, map[string]any{
		"target_email": user.Email,
	})

	// Try to send invite email
	emailSent := false
	if h.MailService.IsConfigured() {
		baseURL, ok := utils.GetConfiguredPublicURL(h.DB)
		if ok {
			appName := getAppName(h.DB)
			// userEmail validated as RFC 5321 format; rejectCRLF + net/mail.ParseAddress in mail_service.go cover this path.
			if err := h.MailService.SendInvite(user.Email, inviteToken, appName, baseURL); err == nil {
				emailSent = true
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"id":                  user.ID,
		"uuid":                user.UUID,
		"email":               user.Email,
		"role":                user.Role,
		"invite_token_masked": maskSecretForResponse(inviteToken),
		"email_sent":          emailSent,
		"expires_at":          inviteExpires,
	})
}

func maskSecretForResponse(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}

	return "********"
}

func redactInviteURL(inviteURL string) string {
	if strings.TrimSpace(inviteURL) == "" {
		return ""
	}

	return "[REDACTED]"
}

// UpdateUserPermissions updates a user's permission mode and host exceptions (admin only).
func (h *UserHandler) UpdateUserPermissions(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	idParam := c.Param("id")
	id, err := strconv.ParseUint(idParam, 10, 32)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}

	var user models.User
	if findErr := h.DB.First(&user, id).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	var req UpdateUserPermissionsRequest
	if !bindJSON(c, &req) {
		return
	}

	hostUUIDs, err := req.normalizedHostUUIDs()
	if respondPermittedHostInputError(c, err) {
		return
	}

	err = h.DB.Transaction(func(tx *gorm.DB) error {
		// Update permission mode
		if txErr := tx.Model(&user).Update("permission_mode", req.PermissionMode).Error; txErr != nil {
			return txErr
		}
		return assignPermittedHosts(tx, &user, hostUUIDs)
	})

	if err != nil {
		if respondPermittedHostInputError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update permissions"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Permissions updated successfully"})
}

// ValidateInvite validates an invite token (public endpoint).
func (h *UserHandler) ValidateInvite(c *gin.Context) {
	token := c.Query("token")
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Token required"})
		return
	}

	user, err := h.invites.Lookup(token)
	if err != nil {
		respondInviteError(c, err, "Failed to validate invite token")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"valid": true,
		"email": user.Email,
	})
}

// respondInviteError writes the response for a failed invite lookup or acceptance. Storage and
// hashing detail is written to the request log only; the client gets fallback.
func respondInviteError(c *gin.Context, err error, fallback string) {
	switch {
	case errors.Is(err, services.ErrInviteExpired):
		c.JSON(http.StatusGone, gin.H{"error": "Invite token has expired"})
	case errors.Is(err, services.ErrInviteClosed):
		c.JSON(http.StatusConflict, gin.H{"error": "Invite has already been accepted"})
	case errors.Is(err, services.ErrInviteNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "Invalid or expired invite token"})
	case errors.Is(err, services.ErrInvitePasswordHash):
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to set password"})
	default:
		middleware.GetRequestLogger(c).WithError(err).Error(fallback)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fallback})
	}
}

// AcceptInviteRequest represents the request body for accepting an invite.
type AcceptInviteRequest struct {
	Token    string `json:"token" binding:"required"`
	Name     string `json:"name" binding:"required"`
	Password string `json:"password" binding:"required,min=8"`
}

// AcceptInvite accepts an invitation and sets the user's password (public endpoint).
func (h *UserHandler) AcceptInvite(c *gin.Context) {
	var req AcceptInviteRequest
	if !bindJSON(c, &req) {
		return
	}

	// The token is a credential: every attempt draws on the sign-in budget before any lookup.
	if !allowPasswordAttempt(h.passwordGuard, c) {
		return
	}

	user, err := h.invites.Accept(req.Token, req.Name, req.Password, seedLastSeenVersion())
	if err != nil {
		respondInviteError(c, err, "Failed to accept invite")
		return
	}

	h.logUserAudit(c, "user_invite_accept", user, map[string]any{
		"target_email":  user.Email,
		"invite_status": "accepted",
	})

	c.JSON(http.StatusOK, gin.H{
		"message": "Invite accepted successfully",
		"email":   user.Email,
	})
}
