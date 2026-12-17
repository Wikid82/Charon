package handlers

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// gatewayTestClock is a settable clock for cache expiry tests.
type gatewayTestClock struct{ now time.Time }

func (f *gatewayTestClock) Now() time.Time          { return f.now }
func (f *gatewayTestClock) Advance(d time.Duration) { f.now = f.now.Add(d) }

func newTestDecisionCache(t *testing.T) (*forwardAuthDecisionCache, *gatewayTestClock) {
	t.Helper()
	clock := &gatewayTestClock{now: time.Unix(1_700_000_000, 0)}
	c := newForwardAuthDecisionCache(nil)
	c.now = clock.Now
	return c, clock
}

func TestForwardAuthDecisionCache_HitsUntilTTL(t *testing.T) {
	t.Parallel()
	c, clock := newTestDecisionCache(t)
	key := forwardAuthDecisionKey{userID: 1, sessionVersion: 0, host: "app.example.com"}

	c.put(key, forwardAuthDecision{email: "a@example.com", name: "A", role: "user"}, c.generation())
	got, ok := c.get(key)
	require.True(t, ok)
	assert.Equal(t, "a@example.com", got.email)

	clock.Advance(forwardAuthDecisionTTL - time.Nanosecond)
	_, ok = c.get(key)
	assert.True(t, ok, "entry is valid just before the TTL")

	clock.Advance(time.Nanosecond)
	_, ok = c.get(key)
	assert.False(t, ok, "entry expires at the TTL")
	assert.Equal(t, 5*time.Second, forwardAuthDecisionTTL)
}

func TestForwardAuthDecisionCache_KeyIncludesSessionVersionAndHost(t *testing.T) {
	t.Parallel()
	c, _ := newTestDecisionCache(t)
	c.put(forwardAuthDecisionKey{userID: 1, sessionVersion: 1, host: "app.example.com"}, forwardAuthDecision{email: "a"}, c.generation())

	_, ok := c.get(forwardAuthDecisionKey{userID: 1, sessionVersion: 2, host: "app.example.com"})
	assert.False(t, ok, "a bumped session version is a different key")
	_, ok = c.get(forwardAuthDecisionKey{userID: 1, sessionVersion: 1, host: "app.example.com:8443"})
	assert.False(t, ok, "a different host (with port) is a different key")
}

func TestForwardAuthDecisionCache_InvalidateDropsEntries(t *testing.T) {
	t.Parallel()
	c, _ := newTestDecisionCache(t)
	key := forwardAuthDecisionKey{userID: 1, host: "app.example.com"}
	c.put(key, forwardAuthDecision{email: "a"}, c.generation())

	c.invalidate()
	_, ok := c.get(key)
	assert.False(t, ok)
}

func TestForwardAuthDecisionCache_RejectsDecisionsFromBeforeInvalidation(t *testing.T) {
	t.Parallel()
	c, _ := newTestDecisionCache(t)
	key := forwardAuthDecisionKey{userID: 1, host: "app.example.com"}

	// The decision was read before the write that invalidates it; storing it must not resurrect it.
	stale := c.generation()
	c.invalidate()
	c.put(key, forwardAuthDecision{email: "a"}, stale)

	_, ok := c.get(key)
	assert.False(t, ok)
}

func TestForwardAuthDecisionCache_BoundedAtMaxEntries(t *testing.T) {
	t.Parallel()
	c, _ := newTestDecisionCache(t)
	for i := 0; i <= forwardAuthDecisionMaxEntries; i++ {
		c.put(forwardAuthDecisionKey{userID: uint(i + 1), host: "app.example.com"}, forwardAuthDecision{}, c.generation())
	}
	assert.Equal(t, forwardAuthDecisionMaxEntries, c.size())
	_, ok := c.get(forwardAuthDecisionKey{userID: 1, host: "app.example.com"})
	assert.False(t, ok, "the least recently used entry is evicted")
}

func TestForwardAuthDecisionCache_NilCacheIsInert(t *testing.T) {
	t.Parallel()
	var c *forwardAuthDecisionCache
	key := forwardAuthDecisionKey{userID: 1, host: "app.example.com"}
	c.put(key, forwardAuthDecision{}, c.generation())
	c.invalidate()
	_, ok := c.get(key)
	assert.False(t, ok)
	assert.Equal(t, 0, c.size())
}

func TestForwardAuthDecisionCache_WriteHooksInvalidateOnlyGatewayTables(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	key := forwardAuthDecisionKey{userID: 1, host: "app.example.com"}

	g.handler.decisions.put(key, forwardAuthDecision{email: "a"}, g.handler.decisions.generation())
	require.NoError(t, g.db.Exec("CREATE TABLE unrelated_rows (id INTEGER PRIMARY KEY)").Error)
	require.NoError(t, g.db.Table("unrelated_rows").Create(map[string]any{"id": 1}).Error)
	_, ok := g.handler.decisions.get(key)
	assert.True(t, ok, "writes to unrelated tables keep the cache")

	require.NoError(t, g.db.Create(&models.Setting{Key: "unrelated.key", Value: "v", Category: "general", Type: "string"}).Error)
	_, ok = g.handler.decisions.get(key)
	assert.False(t, ok, "a settings write invalidates the cache, because the cookie domain binds gateway tokens")

	g.handler.decisions.put(key, forwardAuthDecision{email: "a"}, g.handler.decisions.generation())
	seedForwardAuthHost(t, g.db, "other.example.com", false)
	_, ok = g.handler.decisions.get(key)
	assert.False(t, ok, "a proxy host write invalidates the cache")
}

func TestForwardAuth_CachedDecisionSkipsDatabase(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	protected := seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll, protected)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}

	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code)
	// The host table is gone, so only a cached decision can still answer.
	require.NoError(t, g.db.Migrator().DropTable(&models.ProxyHost{}))
	w := g.hop(http.MethodGet, host, cookie)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, user.Email, w.Header().Get("X-Forwarded-User"))
}

func TestForwardAuth_CachedDecisionExpiresAfterTTL(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	protected := seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll, protected)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}
	clock := &gatewayTestClock{now: time.Unix(1_700_000_000, 0)}
	g.handler.decisions.now = clock.Now

	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code)
	require.NoError(t, g.db.Migrator().DropTable(&models.ProxyHost{}))
	clock.Advance(forwardAuthDecisionTTL)
	assert.Equal(t, http.StatusForbidden, g.hop(http.MethodGet, host, cookie).Code, "after the TTL the database answers again")
}

func TestForwardAuth_PermissionRemovalTakesEffectImmediately(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	protected := seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll, protected)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}

	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code)
	require.NoError(t, g.db.Model(user).Association("PermittedHosts").Clear())
	assert.Equal(t, http.StatusForbidden, g.hop(http.MethodGet, host, cookie).Code)
}

func TestForwardAuth_PermissionGrantTakesEffectImmediately(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	protected := seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}

	require.Equal(t, http.StatusForbidden, g.hop(http.MethodGet, host, cookie).Code)
	require.NoError(t, g.db.Model(user).Association("PermittedHosts").Append(protected))
	assert.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code, "denials are never cached")
}

func TestForwardAuth_HostGatewayToggleTakesEffectImmediately(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	open := seedForwardAuthHost(t, g.db, "app.example.com", false)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}

	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code, "open host admits any signed-in user")
	require.NoError(t, g.db.Model(open).Update("forward_auth_enabled", true).Error)
	assert.Equal(t, http.StatusForbidden, g.hop(http.MethodGet, host, cookie).Code)
}

func TestForwardAuth_DisabledUserLeavesCacheImmediately(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	seedForwardAuthHost(t, g.db, "open.test", false)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "open.test"}

	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code)
	require.NoError(t, g.db.Model(&models.User{}).Where("id = ?", user.ID).Update("enabled", false).Error)
	assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, host, cookie).Code)
}
