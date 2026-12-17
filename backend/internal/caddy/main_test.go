package caddy

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"testing"

	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// testHopInstance is the relay marker value of the proxy under test.
const testHopInstance = selfhop.InstanceID("test-instance")

// TestMain disables name lookups for the whole package. Tests that need an answer pass a
// fake through SelfHopSettings.Lookup, so no test reaches the network.
func TestMain(m *testing.M) {
	selfHopLookup = func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("name lookups are disabled in package tests")
	}
	os.Exit(m.Run())
}
