package routes

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// passwordCheckAllowlist lists every function allowed to verify an account
// password, and whether it must call the sign-in throttle guard first. Login
// and ChangePassword are throttled by the /api/v1/auth route group instead.
var passwordCheckAllowlist = map[string]bool{
	"checkPasswordUniformCost":                      false, // used by AuthService.Login
	"AuthService.Login":                             false, // placeholder comparison for unknown accounts; throttled by the auth route group
	"AuthService.ChangePassword":                    false,
	"UserHandler.UpdateProfile":                     true,
	"UserHandler.UpdateUser":                        true,
	"CertificateHandler.reauthenticateForKeyExport": true,
}

// funcDeclName returns "Recv.Name" for methods and "Name" for functions.
func funcDeclName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if ident, ok := typ.(*ast.Ident); ok {
		return ident.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

// passwordCheckSite records every CheckPassword selector and every throttle
// guard call found in one function body.
type passwordCheckSite struct {
	file       string
	checkPos   []token.Pos
	checkLines []int
	guardPos   []token.Pos
}

// TestPasswordVerificationCallSitesAreGuarded fails when a new account-password
// check appears outside the allowlist, or when an allowlisted handler that
// needs the sign-in throttle guard has a CheckPassword call that is not
// preceded (by source position) by its own guard call: the i-th check needs at
// least i guard calls before it, so a second unguarded check is caught even
// when the first one is guarded. Route tests cover the runtime behavior.
func TestPasswordVerificationCallSitesAreGuarded(t *testing.T) {
	backendRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)

	fset := token.NewFileSet()
	sites := map[string][]passwordCheckSite{}
	for _, dir := range []string{"internal", "cmd"} {
		walkErr := filepath.WalkDir(filepath.Join(backendRoot, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "testdata" {
				// Go tooling convention: testdata holds deliberately invalid fixtures.
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, parseErr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if parseErr != nil {
				return parseErr
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				site := passwordCheckSite{file: path}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.SelectorExpr:
						switch x.Sel.Name {
						case "CheckPassword":
							site.checkPos = append(site.checkPos, x.Pos())
							site.checkLines = append(site.checkLines, fset.Position(x.Pos()).Line)
						case "AllowPasswordAttempt":
							site.guardPos = append(site.guardPos, x.Pos())
						}
					case *ast.CallExpr:
						if ident, ok := x.Fun.(*ast.Ident); ok && ident.Name == "allowPasswordAttempt" {
							site.guardPos = append(site.guardPos, x.Pos())
						}
						if ident, ok := x.Fun.(*ast.Ident); ok && ident.Name == "comparePasswordHash" {
							site.checkPos = append(site.checkPos, x.Pos())
							site.checkLines = append(site.checkLines, fset.Position(x.Pos()).Line)
						}
					}
					return true
				})
				if len(site.checkPos) > 0 {
					name := funcDeclName(fn)
					sites[name] = append(sites[name], site)
				}
			}
			return nil
		})
		require.NoError(t, walkErr)
	}

	for name, found := range sites {
		needsGuard, allowed := passwordCheckAllowlist[name]
		if !assert.True(t, allowed, "%s verifies an account password (%s:%d); guard it with the sign-in throttle and add it to passwordCheckAllowlist",
			name, found[0].file, found[0].checkLines[0]) {
			continue
		}
		if !needsGuard {
			continue
		}
		for _, s := range found {
			for i, checkPos := range s.checkPos {
				guards := 0
				for _, g := range s.guardPos {
					if g < checkPos {
						guards++
					}
				}
				assert.GreaterOrEqual(t, guards, i+1,
					"%s in %s must call the password attempt guard before CheckPassword (line %d)", name, s.file, s.checkLines[i])
			}
		}
	}
	for name := range passwordCheckAllowlist {
		assert.Contains(t, sites, name, "allowlisted password check %s was not found; update the allowlist", name)
	}
}

// secretCheckCallAllowlist lists the handler functions that run a break-glass code or a
// change-password check, with the call each one must contain. Each such call needs a
// password attempt guard call before it in the same function.
var secretCheckCallAllowlist = map[string]string{
	"SecurityHandler.Enable":     "BreakGlassTokenMatches",
	"SecurityHandler.Disable":    "VerifyBreakGlassToken",
	"AuthHandler.ChangePassword": "ChangePassword",
}

// secretCheckCallNames are the selector names that count as a secret check.
var secretCheckCallNames = map[string]bool{
	"BreakGlassTokenMatches":      true,
	"VerifyBreakGlassToken":       true,
	"ChangePassword":              true,
	"CheckCerberusEnableVerified": true,
}

// secretCheckViolations reports handler functions that run a secret check outside the allowlist, or without a
// guard call before every such check.
func secretCheckViolations(fset *token.FileSet, file *ast.File) []string {
	var out []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		var checks, guards []token.Pos
		called := map[string]bool{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if secretCheckCallNames[x.Sel.Name] {
					checks = append(checks, x.Pos())
					called[x.Sel.Name] = true
				}
				if x.Sel.Name == "AllowPasswordAttempt" {
					guards = append(guards, x.Pos())
				}
			case *ast.CallExpr:
				if ident, ok := x.Fun.(*ast.Ident); ok && ident.Name == "allowPasswordAttempt" {
					guards = append(guards, x.Pos())
				}
			}
			return true
		})
		if len(checks) == 0 {
			continue
		}
		name := funcDeclName(fn)
		want, allowed := secretCheckCallAllowlist[name]
		if !allowed {
			out = append(out, fmt.Sprintf("%s runs a break-glass or password check (%s) and is not in secretCheckCallAllowlist",
				name, fset.Position(checks[0])))
			continue
		}
		if !called[want] {
			out = append(out, fmt.Sprintf("%s does not call %s; update secretCheckCallAllowlist", name, want))
		}
		for _, p := range checks {
			guarded := false
			for _, g := range guards {
				if g < p {
					guarded = true
					break
				}
			}
			if !guarded {
				out = append(out, fmt.Sprintf("%s runs a secret check at %s without a guard call before it", name, fset.Position(p)))
			}
		}
	}
	return out
}

// TestSecretCheckCallSitesAreGuarded walks the handler package and fails on an unguarded or unlisted secret check.
func TestSecretCheckCallSitesAreGuarded(t *testing.T) {
	backendRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)
	dir := filepath.Join(backendRoot, "internal", "api", "handlers")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		require.NoError(t, parseErr)
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok {
				seen[funcDeclName(fn)] = true
			}
		}
		for _, violation := range secretCheckViolations(fset, file) {
			assert.Fail(t, violation)
		}
	}
	for name := range secretCheckCallAllowlist {
		assert.True(t, seen[name], "allowlisted secret check handler %s was not found; update the allowlist", name)
	}
}

// TestSecretCheckViolations_UnguardedCheckIsReported keeps the inventory honest: a handler that runs a break-glass
// verification with no guard call, or with an unlisted name, must produce a violation.
func TestSecretCheckViolations_UnguardedCheckIsReported(t *testing.T) {
	const src = `package handlers

type SecurityHandler struct{}

func (h *SecurityHandler) Enable() {
	_ = services.BreakGlassTokenMatches("", "")
}

func (h *SecurityHandler) Rotate() {
	if allowPasswordAttempt(nil, nil) {
		_ = services.VerifyBreakGlassToken("", "")
	}
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "fixture.go", src, parser.SkipObjectResolution)
	require.NoError(t, err)

	violations := secretCheckViolations(fset, file)
	require.Len(t, violations, 2)
	assert.Contains(t, violations[0], "SecurityHandler.Enable")
	assert.Contains(t, violations[0], "without a guard call")
	assert.Contains(t, violations[1], "SecurityHandler.Rotate")
	assert.Contains(t, violations[1], "not in secretCheckCallAllowlist")
}
