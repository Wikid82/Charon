package routes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
)

// saveAPIBudget stores the strictest management API budget (one request per day, burst of one) and turns the limiter
// on, as an admin does on the Rate Limiting page.
func saveAPIBudget(t *testing.T, app *throttledApp) {
	t.Helper()
	rows := []models.Setting{
		{Key: models.SecurityRateLimitEnabledSettingKey, Value: "true", Type: "bool", Category: "security"},
		{Key: models.SecurityRateLimitRequestsSettingKey, Value: "1", Type: "int", Category: "security"},
		{Key: models.SecurityRateLimitWindowSettingKey, Value: "86400", Type: "int", Category: "security"},
		{Key: models.SecurityRateLimitBurstSettingKey, Value: "1", Type: "int", Category: "security"},
	}
	for i := range rows {
		require.NoError(t, app.db.Create(&rows[i]).Error)
	}
}

// TestRegister_APIBudgetSignInRecovery is the lockout the exemptions exist for: with the strictest saved budget
// (1 call per day), an admin can still sign in, check the session, and change the limit. Other routes stay limited.
func TestRegister_APIBudgetSignInRecovery(t *testing.T) {
	app := newThrottledApp(t, withAuthBudget(100, 100))
	saveAPIBudget(t, app)
	admin, _ := app.createUser(models.RoleAdmin)

	assert.Equal(t, http.StatusOK, app.do(http.MethodGet, "/api/v1/setup", "", "", nil).Code, "setup status is a trivial read")

	login := app.login(admin.Email, "correct-password")
	require.Equal(t, http.StatusOK, login.Code, "body: %s", login.Body.String())
	var session struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(login.Body.Bytes(), &session))
	require.NotEmpty(t, session.Token)

	assert.Equal(t, http.StatusOK, app.do(http.MethodGet, "/api/v1/auth/me", session.Token, "", nil).Code,
		"the session check that follows sign-in must not spend the budget")

	assert.Equal(t, http.StatusOK, app.do(http.MethodGet, "/api/v1/changelog/status", session.Token, "", nil).Code,
		"the first call outside the exempt set uses the one allowed request")
	assertGeneric429(t, app.do(http.MethodGet, "/api/v1/changelog/status", session.Token, "", nil))

	get := app.do(http.MethodGet, "/api/v1/security/api-rate-limit", session.Token, "", nil)
	require.Equal(t, http.StatusOK, get.Code, "body: %s", get.Body.String())
	var before struct {
		Requests int `json:"requests"`
	}
	require.NoError(t, json.Unmarshal(get.Body.Bytes(), &before))
	assert.Equal(t, 1, before.Requests)

	put := app.do(http.MethodPut, "/api/v1/security/api-rate-limit", session.Token, `{"requests":100}`, nil)
	require.Equal(t, http.StatusOK, put.Code, "body: %s", put.Body.String())
	var after struct {
		Requests int `json:"requests"`
	}
	require.NoError(t, json.Unmarshal(put.Body.Bytes(), &after))
	assert.Equal(t, 100, after.Requests)
}

// TestRegister_APIBudgetSignInRecoveryKeepsLoginThrottle shows the exemption does not open sign-in: the login
// limiter still refuses bad passwords once its own budget is spent, whatever the management API budget is.
func TestRegister_APIBudgetSignInRecoveryKeepsLoginThrottle(t *testing.T) {
	app := newThrottledApp(t, withAuthBudget(2, 60))
	saveAPIBudget(t, app)
	admin, _ := app.createUser(models.RoleAdmin)

	assert.Equal(t, http.StatusUnauthorized, app.login(admin.Email, "wrong").Code)
	assert.Equal(t, http.StatusUnauthorized, app.login(admin.Email, "wrong").Code)
	assertGeneric429(t, app.login(admin.Email, "wrong"))
}

// TestRegister_APIBudgetHostIconReadsNotCounted shows a burst of host icon loads (the launcher grid and the proxy
// host icon column) cannot spend the budget, while the next ordinary call is still limited.
func TestRegister_APIBudgetHostIconReadsNotCounted(t *testing.T) {
	app := newThrottledApp(t, withAuthBudget(100, 100))
	saveAPIBudget(t, app)
	_, token := app.createUser(models.RoleAdmin)

	iconPath := "/api/v1/auth/host-icons/" + uuid.NewString()
	for i := 0; i < 5; i++ {
		assert.NotEqual(t, http.StatusTooManyRequests, app.do(http.MethodGet, iconPath, token, "", nil).Code,
			"icon read %d must not spend the budget", i)
	}

	assert.Equal(t, http.StatusOK, app.do(http.MethodGet, "/api/v1/changelog/status", token, "", nil).Code,
		"the first call outside the exempt set uses the one allowed request")
	assertGeneric429(t, app.do(http.MethodGet, "/api/v1/changelog/status", token, "", nil))
}

// TestRegister_APIBudgetExemptRoutesAreExact pins the exempt set. Adding a route here must be a deliberate change
// that also keeps the route under its own limiter or makes it a trivial read.
func TestRegister_APIBudgetExemptRoutesAreExact(t *testing.T) {
	want := []string{
		"POST /api/v1/auth/login",
		"GET /api/v1/auth/me",
		"GET /api/v1/auth/host-icons/:uuid",
		"GET /api/v1/setup",
	}
	got := make([]string, 0, len(apiBudgetExemptRoutes))
	for _, r := range apiBudgetExemptRoutes {
		got = append(got, fmt.Sprintf("%s %s", r.Method, r.Path))
	}
	assert.ElementsMatch(t, want, got)
}

// TestRegister_APIBudgetExemptRoutesRegistered fails when an exempt route is renamed or removed, so a stale entry
// never silently stops matching.
func TestRegister_APIBudgetExemptRoutesRegistered(t *testing.T) {
	app := newThrottledApp(t, testConfig(t, config.Config{}))
	registered := map[string]bool{}
	for _, r := range app.router.Routes() {
		registered[r.Method+" "+r.Path] = true
	}
	for _, r := range apiBudgetExemptRoutes {
		assert.True(t, registered[r.Method+" "+r.Path], "exempt route %s %s is not registered", r.Method, r.Path)
	}
}

// TestRegister_APIBudgetIconLinkPreviewIsCounted is the opposite of TestRegister_APIBudgetHostIconReadsNotCounted: the
// link preview does a live outbound fetch per call, so it spends the management budget (see PR #2219 for the stored
// icon reads that are exempt). With a limit of one, the first call is answered and the second is refused.
func TestRegister_APIBudgetIconLinkPreviewIsCounted(t *testing.T) {
	app := newThrottledApp(t, withAuthBudget(100, 100))
	saveAPIBudget(t, app)
	_, token := app.createUser(models.RoleAdmin)

	const previewPath = "/api/v1/host-icons/link-preview"
	const body = `{"url":"http://x"}`
	first := app.do(http.MethodPost, previewPath, token, body, nil)
	assert.Equal(t, http.StatusBadRequest, first.Code, "the first preview is answered: %s", first.Body.String())
	assertGeneric429(t, app.do(http.MethodPost, previewPath, token, body, nil))
}
