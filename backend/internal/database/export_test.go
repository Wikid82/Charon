package database

import "slices"

// ConnectionPragmasForTesting returns a copy of the per-connection pragmas, so the parity test can keep the
// test helpers in internal/testutil equal to production.
func ConnectionPragmasForTesting() []string {
	return slices.Clone(connectionPragmas)
}
