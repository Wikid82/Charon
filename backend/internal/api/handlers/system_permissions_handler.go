package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"

	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/util"
)

type PermissionChecker interface {
	Check(path, required string) util.PermissionCheck
}

type OSChecker struct{}

func (OSChecker) Check(path, required string) util.PermissionCheck {
	return util.CheckPathPermissions(path, required)
}

type SystemPermissionsHandler struct {
	cfg             config.Config
	checker         PermissionChecker
	securityService *services.SecurityService
}

type permissionsPathSpec struct {
	Path     string
	Required string
}

type permissionsRepairRequest struct {
	Paths     []string `json:"paths" binding:"required,min=1"`
	GroupMode bool     `json:"group_mode"`
}

type permissionsRepairResult struct {
	Path       string `json:"path"`
	Status     string `json:"status"`
	OwnerUID   int    `json:"owner_uid,omitempty"`
	OwnerGID   int    `json:"owner_gid,omitempty"`
	ModeBefore string `json:"mode_before,omitempty"`
	ModeAfter  string `json:"mode_after,omitempty"`
	Message    string `json:"message,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
}

// outsideAllowlistResult builds the standard rejection result shared by
// every allowlist-containment guard in repairPath (both the original
// filepath.Rel-based check and the CodeQL-recognized strings.HasPrefix
// guard). No new error code or message shape versus before this helper
// existed -- purely a shared constructor for an already-identical literal.
func outsideAllowlistResult(path string) permissionsRepairResult {
	return repairError(path, "permissions_outside_allowlist", "path outside allowlist")
}

// repairError builds a failed repair result with a stable error code and a
// message that is safe to show to the admin.
func repairError(path, code, msg string) permissionsRepairResult {
	return permissionsRepairResult{
		Path:      path,
		Status:    "error",
		ErrorCode: code,
		Message:   msg,
	}
}

// sanitizedErrorText returns the error message with control characters removed so
// it is safe to place in a log field. A nil error yields an empty string.
func sanitizedErrorText(err error) string {
	if err == nil {
		return ""
	}
	return util.SanitizeForLog(err.Error())
}

// repairFailure builds a failed repair result for an unexpected system error.
// The admin sees only the fixed message; the underlying error is logged.
func repairFailure(path, code, msg string, err error) permissionsRepairResult {
	logger.Log().WithField("error", sanitizedErrorText(err)).WithField("error_code", code).Warn("permission repair failed")
	return repairError(path, code, msg)
}

func NewSystemPermissionsHandler(cfg config.Config, securityService *services.SecurityService, checker PermissionChecker) *SystemPermissionsHandler {
	if checker == nil {
		checker = OSChecker{}
	}
	return &SystemPermissionsHandler{
		cfg:             cfg,
		checker:         checker,
		securityService: securityService,
	}
}

func (h *SystemPermissionsHandler) GetPermissions(c *gin.Context) {
	if !requireAdmin(c) {
		h.logAudit(c, "permissions_diagnostics", "blocked", "permissions_admin_only", 0)
		return
	}

	paths := h.defaultPaths()
	results := make([]util.PermissionCheck, 0, len(paths))
	for _, spec := range paths {
		results = append(results, h.checker.Check(spec.Path, spec.Required))
	}

	h.logAudit(c, "permissions_diagnostics", "ok", "", len(results))
	c.JSON(http.StatusOK, gin.H{"paths": results})
}

func (h *SystemPermissionsHandler) RepairPermissions(c *gin.Context) {
	if !requireAdmin(c) {
		h.logAudit(c, "permissions_repair", "blocked", "permissions_admin_only", 0)
		return
	}

	if !h.cfg.SingleContainer {
		h.logAudit(c, "permissions_repair", "blocked", "permissions_repair_disabled", 0)
		c.JSON(http.StatusForbidden, gin.H{
			"error":      "repair disabled",
			"error_code": "permissions_repair_disabled",
		})
		return
	}

	if os.Geteuid() != 0 {
		h.logAudit(c, "permissions_repair", "blocked", "permissions_non_root", 0)
		c.JSON(http.StatusForbidden, gin.H{
			"error":      "root privileges required",
			"error_code": "permissions_non_root",
		})
		return
	}

	var req permissionsRepairRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	results := make([]permissionsRepairResult, 0, len(req.Paths))
	allowlist := h.allowlistRoots()

	for _, rawPath := range req.Paths {
		result := h.repairPath(rawPath, req.GroupMode, allowlist)
		results = append(results, result)
	}

	h.logAudit(c, "permissions_repair", "ok", "", len(results))
	c.JSON(http.StatusOK, gin.H{"paths": results})
}

func (h *SystemPermissionsHandler) repairPath(rawPath string, groupMode bool, allowlist []string) permissionsRepairResult {
	cleanPath, invalidCode := normalizePath(rawPath)
	if invalidCode != "" {
		return repairError(rawPath, invalidCode, "invalid path")
	}

	normalizedAllowlist := normalizeAllowlist(allowlist)
	if !isWithinAllowlist(cleanPath, normalizedAllowlist) {
		return outsideAllowlistResult(cleanPath)
	}

	// requiredPrefix identifies which allowlist root cleanPath falls under
	// and pre-resolves the exact prefix string to confirm against; finding
	// it may use any logic (it is not itself security-load-bearing, since
	// isWithinAllowlist above already gated cleanPath). The
	// strings.HasPrefix call immediately below -- on the bare cleanPath
	// value, unmodified -- is what directly guards cleanPath at the point
	// of use, in this same function, for every sink that follows; cleanPath
	// is never reassigned after this point.
	//
	// This branch is structurally unreachable via any real call to
	// repairPath: cleanPath only ever arrives here after already passing
	// the isWithinAllowlist check above, and firstAllowlistPrefix is a
	// proven superset of isWithinAllowlist's containment decision for
	// every absolute, ".."-free path (the only kind normalizePath ever lets
	// through) -- re-derived and re-verified against every edge case
	// (root == "/", relative/malformed roots, empty roots, trailing
	// separators) while closing this coverage gap; see
	// PR #1216 for the full proof. It exists
	// purely to give CodeQL's go/path-injection query a recognizable,
	// in-function sanitizer directly on the value passed to the sinks
	// below (§1.4). The shared outsideAllowlistResult call keeps this
	// dead-in-practice branch to a single line instead of duplicating the
	// full result literal a second time.
	requiredPrefix := firstAllowlistPrefix(cleanPath, normalizedAllowlist)
	if requiredPrefix == "" || !strings.HasPrefix(cleanPath, requiredPrefix) {
		return outsideAllowlistResult(cleanPath)
	}

	hasSymlinkComponent, symlinkErr := pathHasSymlink(cleanPath, normalizedAllowlist)
	if symlinkErr != nil {
		return pathReadError(cleanPath, symlinkErr)
	}
	if hasSymlinkComponent {
		return symlinkRejectedResult(cleanPath)
	}

	// The leaf is opened relative to the allowlist root that requiredPrefix
	// matched. O_PATH needs no read permission and never blocks on a FIFO, and
	// a symlink leaf opens as the link itself, so the descriptor below is the
	// only thing that is checked and changed.
	allowRoot := allowRootFromPrefix(requiredPrefix)
	root, err := os.OpenRoot(allowRoot)
	if err != nil {
		return repairFailure(cleanPath, "permissions_repair_failed", "could not read the path", err)
	}
	defer func() { _ = root.Close() }()

	rel, err := filepath.Rel(allowRoot, cleanPath)
	if err != nil {
		return outsideAllowlistResult(cleanPath)
	}

	if beforeOpenHook != nil {
		beforeOpenHook(cleanPath)
	}
	leaf, err := root.OpenFile(rel, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return pathReadError(cleanPath, err)
	}
	defer func() { _ = leaf.Close() }()

	var st unix.Stat_t
	if err := unix.Fstat(int(leaf.Fd()), &st); err != nil {
		return repairFailure(cleanPath, "permissions_repair_failed", "could not read the path", err)
	}
	return repairOpenedLeaf(cleanPath, leaf, &st, groupMode)
}

// repairOpenedLeaf checks the opened descriptor and, when the owner or mode
// differ, changes them through that descriptor only.
func repairOpenedLeaf(path string, leaf *os.File, st *unix.Stat_t, groupMode bool) permissionsRepairResult {
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return symlinkRejectedResult(path)
	case unix.S_IFREG:
		if st.Nlink > 1 {
			return repairError(path, "permissions_hardlink_rejected", "files with more than one link are not changed")
		}
	case unix.S_IFDIR:
	default:
		return repairError(path, "permissions_unsupported_type", "unsupported path type")
	}

	uid := os.Geteuid()
	gid := os.Getegid()
	isDir := st.Mode&unix.S_IFMT == unix.S_IFDIR
	modeBefore := fmt.Sprintf("%04o", st.Mode&0o777)
	modeAfter := targetMode(isDir, groupMode)

	if isOwnedByStat(st, uid, gid) && modeBefore == modeAfter {
		return permissionsRepairResult{
			Path:       path,
			Status:     "skipped",
			OwnerUID:   uid,
			OwnerGID:   gid,
			ModeBefore: modeBefore,
			ModeAfter:  modeAfter,
			Message:    "ownership and mode already correct",
			ErrorCode:  "permissions_repair_skipped",
		}
	}

	// The mode is changed through /proc. Without it nothing is changed, so
	// the check runs before the owner changes to avoid a half-applied repair.
	if _, err := os.Stat(procSelfFDDir); err != nil {
		return repairFailure(path, "permissions_repair_unavailable", "this system does not allow changing the mode safely", err)
	}

	fd := int(leaf.Fd())
	if err := changeOwnerOfDescriptor(fd, uid, gid); err != nil {
		return repairFailure(path, mapRepairErrorCode(err), "could not change ownership", err)
	}

	parsedMode, parseErr := parseMode(modeAfter)
	if parseErr != nil {
		return repairFailure(path, "permissions_repair_failed", "could not change the mode", parseErr)
	}
	if err := os.Chmod(filepath.Join(procSelfFDDir, strconv.Itoa(fd)), parsedMode); err != nil {
		return repairFailure(path, mapRepairErrorCode(err), "could not change the mode", err)
	}

	return permissionsRepairResult{
		Path:       path,
		Status:     "repaired",
		OwnerUID:   uid,
		OwnerGID:   gid,
		ModeBefore: modeBefore,
		ModeAfter:  modeAfter,
		Message:    "ownership and mode updated",
	}
}

// allowRootFromPrefix turns a prefix from firstAllowlistPrefix back into the
// allowlist root it was built from ("/" for the filesystem root).
func allowRootFromPrefix(prefix string) string {
	root := strings.TrimSuffix(prefix, string(os.PathSeparator))
	if root == "" {
		return string(os.PathSeparator)
	}
	return root
}

// changeOwnerOfDescriptor sets the owner of the open descriptor fd. It is a variable so tests can simulate a refused change.
var changeOwnerOfDescriptor = func(fd, uid, gid int) error {
	return unix.Fchownat(fd, "", uid, gid, unix.AT_EMPTY_PATH)
}

// procSelfFDDir is where /proc exposes this process's descriptors. It is a
// variable so tests can simulate a system without /proc.
var procSelfFDDir = "/proc/self/fd"

// beforeOpenHook, when set by a test, runs after the path checks and before
// the leaf is opened, so a test can change the leaf at that point.
var beforeOpenHook func(path string)

func symlinkRejectedResult(path string) permissionsRepairResult {
	return repairError(path, "permissions_symlink_rejected", "symlink not allowed")
}

// pathReadError maps a failed path lookup to a result: a missing path gets its
// own code, anything else is a read failure with a fixed message.
func pathReadError(path string, err error) permissionsRepairResult {
	if os.IsNotExist(err) {
		return repairError(path, "permissions_missing_path", "path does not exist")
	}
	return repairFailure(path, "permissions_repair_failed", "could not read the path", err)
}

func (h *SystemPermissionsHandler) defaultPaths() []permissionsPathSpec {
	dataRoot := filepath.Dir(h.cfg.DatabasePath)
	return []permissionsPathSpec{
		{Path: dataRoot, Required: "rwx"},
		{Path: h.cfg.DatabasePath, Required: "rw"},
		{Path: filepath.Join(dataRoot, "backups"), Required: "rwx"},
		{Path: filepath.Join(dataRoot, "imports"), Required: "rwx"},
		{Path: filepath.Join(dataRoot, "caddy"), Required: "rwx"},
		{Path: filepath.Join(dataRoot, "crowdsec"), Required: "rwx"},
		{Path: filepath.Join(dataRoot, "geoip"), Required: "rwx"},
		{Path: h.cfg.ConfigRoot, Required: "rwx"},
		{Path: h.cfg.CaddyLogDir, Required: "rwx"},
		{Path: h.cfg.CrowdSecLogDir, Required: "rwx"},
		{Path: h.cfg.PluginsDir, Required: "r-x"},
	}
}

func (h *SystemPermissionsHandler) allowlistRoots() []string {
	dataRoot := filepath.Dir(h.cfg.DatabasePath)
	return []string{
		dataRoot,
		h.cfg.ConfigRoot,
		h.cfg.CaddyLogDir,
		h.cfg.CrowdSecLogDir,
	}
}

func (h *SystemPermissionsHandler) logAudit(c *gin.Context, action, result, code string, pathCount int) {
	if h.securityService == nil {
		return
	}
	payload := map[string]any{
		"result":     result,
		"error_code": code,
		"path_count": pathCount,
		"admin":      isAdmin(c),
	}
	payloadJSON, _ := json.Marshal(payload)

	_ = h.securityService.LogAudit(&models.SecurityAudit{
		Actor:         auditActor(c),
		Action:        action,
		EventCategory: "permissions",
		Details:       string(payloadJSON),
		IPAddress:     clientaddr.AuditAddr(c),
		UserAgent:     c.Request.UserAgent(),
	})
}

func normalizePath(rawPath string) (clean, code string) {
	if rawPath == "" {
		return "", "permissions_invalid_path"
	}
	if !filepath.IsAbs(rawPath) {
		return "", "permissions_invalid_path"
	}
	clean = filepath.Clean(rawPath)
	if clean == "." || clean == ".." {
		return "", "permissions_invalid_path"
	}
	if containsParentReference(clean) {
		return "", "permissions_invalid_path"
	}
	return clean, ""
}

func containsParentReference(clean string) bool {
	if clean == ".." {
		return true
	}
	if strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return true
	}
	if strings.Contains(clean, string(os.PathSeparator)+".."+string(os.PathSeparator)) {
		return true
	}
	return strings.HasSuffix(clean, string(os.PathSeparator)+"..")
}

func normalizeAllowlist(allowlist []string) []string {
	normalized := make([]string, 0, len(allowlist))
	for _, root := range allowlist {
		if root == "" {
			continue
		}
		normalized = append(normalized, filepath.Clean(root))
	}
	return normalized
}

// pathHasSymlink walks path component-by-component from the filesystem
// root, Lstat-ing every successive prefix, to reliably detect a
// symlink anywhere in the chain (not just at the leaf). allowlist is the
// normalized set of admin-configured safe roots. clean (path, normalized)
// is guarded once against allowlist immediately below via a direct
// strings.HasPrefix call in this function; every current value used at
// the Lstat sink is derived exclusively from that already-guarded clean
// value via filepath.Clean/strings.Split/filepath.Join, so the guard
// covers the whole walk, not just the final component.
func pathHasSymlink(path string, allowlist []string) (bool, error) {
	clean := filepath.Clean(path)
	pathSep := string(os.PathSeparator)

	// requiredPrefix identifies which allowlist root clean falls under and
	// pre-resolves the exact prefix string to confirm against; see the
	// matching comment in repairPath for why the lookup itself need not be
	// the recognized guard -- the strings.HasPrefix call below, on the
	// bare clean value, is.
	requiredPrefix := firstAllowlistPrefix(clean, allowlist)
	if requiredPrefix == "" || !strings.HasPrefix(clean, requiredPrefix) {
		return false, fmt.Errorf("%w: %s", errPathEscapesAllowlist, clean)
	}

	parts := strings.Split(clean, pathSep)
	current := pathSep
	for _, part := range parts {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true, nil
		}
	}
	return false, nil
}

var errPathEscapesAllowlist = errors.New("path escapes allowed roots during traversal")

func isWithinAllowlist(path string, allowlist []string) bool {
	for _, root := range allowlist {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			continue
		}
		if rel == "." || (!strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && rel != "..") {
			return true
		}
	}
	return false
}

// firstAllowlistPrefix returns a prefix p such that strings.HasPrefix(current, p)
// is true if and only if current is within (or equal to) one of allowlist's
// roots, or "" if no root matches. When current exactly equals the matching
// root, p is current itself (any string trivially has itself as a prefix);
// otherwise p is root+separator, so a real descendant is required (avoiding
// "/foo" being mistaken for a prefix of "/foobar"). A root of exactly the
// separator ("/") always matches, since every absolute path starts with "/".
//
// This is kept separate from isWithinAllowlist (above) rather than merged
// into it: isWithinAllowlist is filepath.Rel-based and CodeQL's Go
// path-injection sanitizer does not recognize that idiom at all, whereas it
// does recognize a direct strings.HasPrefix(taintedVar, ...) call -- but
// only when that call sits in the sink's own function, is not itself
// wrapped behind a helper call, and is not inside a loop. Merging the two
// would either move the recognized HasPrefix call back behind a function
// boundary (unrecognized again) or force isWithinAllowlist's existing,
// separately-tested Rel-error-branch behavior to change; both are exactly
// what this split avoids.
func firstAllowlistPrefix(current string, allowlist []string) string {
	sep := string(os.PathSeparator)
	for _, root := range allowlist {
		if root == "" {
			continue
		}
		if root == sep {
			return sep
		}
		if current == root {
			return current
		}
		if strings.HasPrefix(current, root+sep) {
			return root + sep
		}
	}
	return ""
}

func targetMode(isDir, groupMode bool) string {
	if isDir {
		if groupMode {
			return "0770"
		}
		return "0700"
	}
	if groupMode {
		return "0660"
	}
	return "0600"
}

func parseMode(mode string) (os.FileMode, error) {
	if mode == "" {
		return 0, fmt.Errorf("mode required")
	}
	var parsed uint32
	if _, err := fmt.Sscanf(mode, "%o", &parsed); err != nil {
		return 0, fmt.Errorf("parse mode: %w", err)
	}
	return os.FileMode(parsed), nil
}

func isOwnedByStat(st *unix.Stat_t, uid, gid int) bool {
	return int(st.Uid) == uid && int(st.Gid) == gid
}

func mapRepairErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, syscall.EROFS):
		return "permissions_readonly"
	case errors.Is(err, syscall.EACCES) || os.IsPermission(err):
		return "permissions_write_denied"
	default:
		return "permissions_repair_failed"
	}
}
