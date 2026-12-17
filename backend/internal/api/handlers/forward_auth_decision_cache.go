package handlers

import (
	"sync/atomic"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/logger"
)

const (
	// forwardAuthDecisionTTL bounds how long an allowed gateway decision is reused without a database read.
	forwardAuthDecisionTTL = 5 * time.Second
	// forwardAuthDecisionMaxEntries bounds the cache. The least recently used decision is dropped first.
	forwardAuthDecisionMaxEntries = 10000
)

// forwardAuthWriteTables are the tables whose writes can change a gateway decision: the settings (the cookie domain a
// token is bound to), the user (enabled flag and session version), the user's host permissions, and the proxy host
// (domains and the gateway flag).
var forwardAuthWriteTables = map[string]bool{
	"settings":             true,
	"users":                true,
	"user_permitted_hosts": true,
	"proxy_hosts":          true,
}

// forwardAuthDecisionKey identifies one gateway decision. The session version makes a bumped session miss, and the
// host includes any port, so an allow for one stored entry never answers for another.
type forwardAuthDecisionKey struct {
	userID         uint
	sessionVersion uint
	host           string
}

// forwardAuthDecision is the identity Verify returns for an allowed request.
type forwardAuthDecision struct {
	email string
	name  string
	role  string
}

// cachedDecision is one stored decision with its expiry and the invalidation generation it was read under.
type cachedDecision struct {
	decision   forwardAuthDecision
	expiresAt  time.Time
	generation uint64
}

// forwardAuthDecisionCache remembers allowed gateway decisions for a few seconds, so a busy protected site does not
// repeat the user and host lookups on every request. Only allows are stored: a denial is always re-checked.
//
// Writes to the tables in forwardAuthWriteTables invalidate every entry through a GORM hook. The TTL bounds staleness
// for any change the hook does not see, such as a raw SQL statement or a restore.
//
// A nil cache is inert: every lookup misses and every store is dropped.
type forwardAuthDecisionCache struct {
	entries *lru.Cache[forwardAuthDecisionKey, cachedDecision]
	gen     atomic.Uint64
	now     func() time.Time
}

// newForwardAuthDecisionCache returns an empty cache. With a database, it also hooks the gateway's write tables.
func newForwardAuthDecisionCache(db *gorm.DB) *forwardAuthDecisionCache {
	entries, err := lru.New[forwardAuthDecisionKey, cachedDecision](forwardAuthDecisionMaxEntries)
	if err != nil {
		panic(err) // unreachable: the size is a positive constant
	}
	c := &forwardAuthDecisionCache{entries: entries, now: time.Now}
	if db != nil {
		c.watch(db)
	}
	return c
}

// watch invalidates the cache after every create, update or delete on a gateway write table.
func (c *forwardAuthDecisionCache) watch(db *gorm.DB) {
	invalidate := func(tx *gorm.DB) {
		if forwardAuthWriteTables[tx.Statement.Table] {
			c.invalidate()
		}
	}
	for _, hook := range []struct {
		kind     string
		register func(string, func(*gorm.DB)) error
	}{
		{"create", db.Callback().Create().After("gorm:create").Register},
		{"update", db.Callback().Update().After("gorm:update").Register},
		{"delete", db.Callback().Delete().After("gorm:delete").Register},
	} {
		if err := hook.register("charon:forward_auth_decisions:"+hook.kind, invalidate); err != nil {
			logger.Log().WithError(err).Warn("Sign-in gateway decision cache is not hooked to " + hook.kind + " writes; decisions expire on their TTL only")
		}
	}
}

// get returns a cached allow that is still inside its TTL and was read under the current generation.
func (c *forwardAuthDecisionCache) get(key forwardAuthDecisionKey) (forwardAuthDecision, bool) {
	if c == nil {
		return forwardAuthDecision{}, false
	}
	entry, ok := c.entries.Get(key)
	if !ok {
		return forwardAuthDecision{}, false
	}
	if entry.generation != c.gen.Load() || !c.now().Before(entry.expiresAt) {
		c.entries.Remove(key)
		return forwardAuthDecision{}, false
	}
	return entry.decision, true
}

// put stores an allow read under generation. A decision read before an invalidation is stored with its old generation
// and is refused by get.
func (c *forwardAuthDecisionCache) put(key forwardAuthDecisionKey, decision forwardAuthDecision, generation uint64) {
	if c == nil {
		return
	}
	c.entries.Add(key, cachedDecision{decision: decision, expiresAt: c.now().Add(forwardAuthDecisionTTL), generation: generation})
}

// generation returns the current invalidation generation. Read it before the lookups a decision depends on.
func (c *forwardAuthDecisionCache) generation() uint64 {
	if c == nil {
		return 0
	}
	return c.gen.Load()
}

// invalidate drops every cached decision. It runs after a write that can change a decision, and on logout.
func (c *forwardAuthDecisionCache) invalidate() {
	if c == nil {
		return
	}
	c.gen.Add(1)
}

// size returns the number of stored entries, including expired ones not yet evicted.
func (c *forwardAuthDecisionCache) size() int {
	if c == nil {
		return 0
	}
	return c.entries.Len()
}
