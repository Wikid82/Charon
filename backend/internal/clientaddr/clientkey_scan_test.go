package clientaddr

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNoDirectRatelimitClientKeyCalls keeps every throttle keyed through
// ThrottleKey. A direct call to ratelimit.ClientKey would key a relayed request by
// the proxy address instead of the peer that delivered it.
func TestNoDirectRatelimitClientKeyCalls(t *testing.T) {
	backend := filepath.Join("..", "..")
	roots := []string{filepath.Join(backend, "internal"), filepath.Join(backend, "cmd")}
	fset := token.NewFileSet()
	var offenders []string

	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name := filepath.Base(path); name == "clientaddr" || name == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			require.NoError(t, parseErr)
			ast.Inspect(file, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if ok && pkg.Name == "ratelimit" && sel.Sel.Name == "ClientKey" {
					offenders = append(offenders, fset.Position(sel.Pos()).String())
				}
				return true
			})
			return nil
		})
		require.NoError(t, err)
	}

	assert.Empty(t, offenders, "use clientaddr.ThrottleKey instead of ratelimit.ClientKey")
}
