package caddy

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"
)

// minLiteralVarsRegexpCaddy is the first Caddy release whose vars_regexp matcher does not expand placeholders inside
// the request value before matching. The request filter depends on that behavior.
const minLiteralVarsRegexpCaddy = "v2.11.2"

var caddyVersionArg = regexp.MustCompile(`(?m)^ARG CADDY_VERSION=(\S+)$`)

// TestCaddyVersionSupportsLiteralVarsRegexp checks that the Caddy version pinned in the Dockerfile is at least
// minLiteralVarsRegexpCaddy. It also checks that the inline toolchain builds that same pinned module version and
// verifies it, so the prebuilt and inline images are built from one Caddy version.
func TestCaddyVersionSupportsLiteralVarsRegexp(t *testing.T) {
	dockerfile := filepath.Clean(filepath.Join(repoRoot(t), "Dockerfile"))
	raw, err := os.ReadFile(dockerfile)
	require.NoError(t, err)
	content := string(raw)

	match := caddyVersionArg.FindStringSubmatch(content)
	require.NotNil(t, match, "Dockerfile pins ARG CADDY_VERSION")
	version := "v" + match[1]
	require.True(t, semver.IsValid(version), "pinned Caddy version %q is a valid semantic version", version)
	require.GreaterOrEqual(t, semver.Compare(version, minLiteralVarsRegexpCaddy), 0,
		"the request filter needs a Caddy release of %s or newer, whose vars_regexp matches placeholder values without expansion; Dockerfile pins %s",
		minLiteralVarsRegexpCaddy, version)

	require.Contains(t, content, "--with github.com/caddyserver/caddy/v2@v${CADDY_VERSION}",
		"the inline toolchain builds the module at the pinned version")
	require.Contains(t, content, `if [ "$ACTUAL_CADDY_VERSION" != "v${CADDY_VERSION}" ]`,
		"the inline toolchain fails when the resolved module version differs from the pin")
	require.Contains(t, content, "ACTUAL_CADDY_VERSION=", "the inline toolchain records the resolved module version")
}
