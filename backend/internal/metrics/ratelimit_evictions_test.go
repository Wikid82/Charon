package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
)

func TestIncRateLimitEviction_CountsPerLimiter(t *testing.T) {
	before := testutil.ToFloat64(RateLimitEvictionsCounter("api"))
	IncRateLimitEviction("api")
	assert.Equal(t, before+1, testutil.ToFloat64(RateLimitEvictionsCounter("api")))
}
