package middleware

import (
	"fmt"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/metrics"
	"github.com/styxworks/charon/backend/internal/ratelimit"
)

// newEvictionTestLimiter builds a limiter on a fake clock and captures its eviction WARNs.
func newEvictionTestLimiter(t *testing.T) (*AuthRateLimiter, *throttleClock, *logtest.Hook) {
	t.Helper()
	clock := newThrottleClock()
	lim, err := NewAuthRateLimiter(smallBudget(1, 1), nil, WithAuthRateLimitClock(clock.Now))
	require.NoError(t, err)
	base, hook := logtest.NewNullLogger()
	base.SetLevel(logrus.DebugLevel)
	lim.evictLog = logrus.NewEntry(base)
	return lim, clock, hook
}

// evictionWarns returns the WARN lines about tracking capacity.
func evictionWarns(hook *logtest.Hook) []*logrus.Entry {
	var out []*logrus.Entry
	for _, e := range hook.AllEntries() {
		if e.Level == logrus.WarnLevel && e.Message == authEvictionWarnMsg {
			out = append(out, e)
		}
	}
	return out
}

// TestAuthRateLimiter_EvictionsReportedPerClass fills each class limiter one key past its default cap, so the
// constructor wiring (not a test seam) must report exactly one eviction under that class label.
func TestAuthRateLimiter_EvictionsReportedPerClass(t *testing.T) {
	lim, _, _ := newEvictionTestLimiter(t)
	cases := []struct {
		class   AuthRateLimitClass
		limiter *ratelimit.KeyedLimiter
	}{
		{AuthRateLimitLogin, lim.login},
		{AuthRateLimitSession, lim.session},
		{AuthRateLimitAccount, lim.account},
	}
	for _, tc := range cases {
		t.Run(string(tc.class), func(t *testing.T) {
			before := testutil.ToFloat64(metrics.RateLimitEvictionsCounter(string(tc.class)))
			for i := 0; i <= ratelimit.DefaultMaxKeys; i++ {
				tc.limiter.Allow(fmt.Sprintf("%s-key-%d", tc.class, i))
			}
			assert.InDelta(t, before+1, testutil.ToFloat64(metrics.RateLimitEvictionsCounter(string(tc.class))), 0)
		})
	}
}

func TestAuthRateLimiter_EvictionWarnOncePerEpisode(t *testing.T) {
	lim, clock, hook := newEvictionTestLimiter(t)

	lim.recordEviction(AuthRateLimitLogin)
	lim.recordEviction(AuthRateLimitSession)
	lim.recordEviction(AuthRateLimitAccount)
	warns := evictionWarns(hook)
	require.Len(t, warns, 1, "later evictions inside the same episode must not repeat the WARN")
	assert.Equal(t, "login", warns[0].Data["class"])

	clock.Advance(authThrottleWarnInterval)
	lim.recordEviction(AuthRateLimitLogin)
	assert.Len(t, evictionWarns(hook), 2, "a new episode logs one more WARN")
}

func TestAuthRateLimiter_EvictionWarnUsesSharedBudget(t *testing.T) {
	lim, clock, hook := newEvictionTestLimiter(t)
	for i := 0; i < authThrottleWarnBurst; i++ {
		lim.warn.Take()
	}

	// The budget is spent: the eviction is still counted but produces no WARN yet.
	before := testutil.ToFloat64(metrics.RateLimitEvictionsCounter(string(AuthRateLimitLogin)))
	lim.recordEviction(AuthRateLimitLogin)
	assert.InDelta(t, before+1, testutil.ToFloat64(metrics.RateLimitEvictionsCounter(string(AuthRateLimitLogin))), 0)
	assert.Empty(t, evictionWarns(hook))

	// After the window refills, the next episode WARN reports the suppressed episode.
	clock.Advance(authThrottleWarnInterval)
	lim.recordEviction(AuthRateLimitLogin)
	warns := evictionWarns(hook)
	require.Len(t, warns, 1)
	assert.Equal(t, uint64(1), warns[0].Data["suppressed"])
}
