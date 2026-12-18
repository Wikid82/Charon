package testutil

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// guardRule identifies one test-hygiene rule. Rules G1-G5 and G8 are line patterns that TestGuard_ModuleTestsFollowTheOpener
// applies to every test file in the module outside guardExemptDirs. G6 (product code importing test helpers), G7
// (unconditional skips) and G9 (the SQLite driver imported outside the opener and its exception lists) are scans with
// their own walkers.
type guardRule string

const (
	ruleSharedCache guardRule = "G1" // shared-cache DSN literal
	ruleCgoImport   guardRule = "G2" // cgo SQLite driver import
	ruleBareMemory  guardRule = "G3" // bare in-memory DSN
	ruleCgoParams   guardRule = "G4" // cgo-only DSN parameters
	ruleDirectOpen  guardRule = "G5" // sqlite.Open outside the shared helper
	ruleRawDriver   guardRule = "G8" // raw database/sql handle on the production driver, outside the listed exceptions
)

// Patterns are assembled from fragments so this file never contains the literal text it reports.
const (
	sharedCacheMarker = "cache=" + "shared"
	cgoImportLiteral  = `"gorm.io/driver/` + `sqlite"`
	bareMemoryLiteral = `":memory:"`
	namedMemoryPrefix = `"file::memory:`
	directOpenCall    = "sqlite." + "Open("
	testdbExemption   = "// testdb:"
	buildIgnoreLine   = "//go:build " + "ignore"
)

// cgoParams are the cgo-driver DSN parameters that the glebarez driver silently ignores.
var cgoParams = []string{"_busy_timeout=", "_journal_mode=", "_foreign_keys=", "_txlock=", "_mutex="}

// lineRules maps each line rule to its predicate. A predicate sees one physical line of a test file.
var lineRules = map[guardRule]func(line string) bool{
	ruleSharedCache: func(line string) bool { return strings.Contains(line, sharedCacheMarker) },
	ruleCgoImport:   func(line string) bool { return strings.Contains(line, cgoImportLiteral) },
	ruleBareMemory: func(line string) bool {
		return strings.Contains(line, bareMemoryLiteral) || strings.Contains(line, namedMemoryPrefix)
	},
	ruleCgoParams: func(line string) bool {
		for _, p := range cgoParams {
			if strings.Contains(line, p) {
				return true
			}
		}
		return false
	},
	ruleRawDriver: func(line string) bool { return rawDriverHandleCall.MatchString(line) },
	ruleDirectOpen: func(line string) bool {
		return strings.Contains(line, directOpenCall)
	},
}

// rawDriverHandleCall matches a database/sql handle opened on the sqlite driver package, including any import
// alias that contains "sqlite" or starts with "glebarez", so an aliased import cannot hide a handle.
var rawDriverHandleCall = regexp.MustCompile(`sql\.Open\((?i:\w*sqlite\w*|glebarez\w*)\.DriverName|sql\.Open\("sqlite`)

// rawDriverHandleExceptions lists the test files allowed to open a raw database/sql handle (G8). Each one exercises
// the driver or the on-disk file itself (legacy layouts, pragma ordering, locks held by a second handle), which the
// shared opener would normalise. Every other guarded test opens through testutil.OpenMemoryDB, OpenFileDB or OpenFileDBAt.
var rawDriverHandleExceptions = map[string]bool{
	"internal/api/routes/routes_conversion_test.go":           true,
	"internal/database/database_test.go":                      true,
	"internal/database/pending_restore_coverage_test.go":      true,
	"internal/database/pending_restore_process_test.go":       true,
	"internal/database/pending_restore_test.go":               true,
	"internal/services/backup_restore_safe_integrity_test.go": true,
	"internal/services/backup_service_driver_test.go":         true,
	"internal/dbmaint/driver_behavior_test.go":                true,
	"internal/dbmaint/helpers_test.go":                        true,
	"internal/dbmaint/production_test.go":                     true,
	"internal/dbmaint/tmpdir_test.go":                         true,
	"cmd/api/maintenance_sigterm_test.go":                     true,
}

// allLineRules is every line rule. The module-wide scan applies all of them to every test file outside guardExemptDirs.
var allLineRules = []guardRule{ruleSharedCache, ruleCgoImport, ruleBareMemory, ruleCgoParams, ruleDirectOpen, ruleRawDriver}

// guardExemptDirs are directories the line rules skip. internal/testutil holds the shared opener and the guard
// fixtures themselves, so it necessarily spells out the patterns the rules look for.
var guardExemptDirs = []string{"internal/testutil/"}

// TestGuard_ModuleTestsFollowTheOpener applies every line rule to every test file in the backend module.
func TestGuard_ModuleTestsFollowTheOpener(t *testing.T) {
	root := backendRoot(t)
	for _, rule := range allLineRules {
		if hits := findRuleHits(t, root, root, rule); len(hits) > 0 {
			t.Errorf("rule %s is violated; offending locations:\n  %s", rule, strings.Join(hits, "\n  "))
		}
	}
}

// backendRoot locates the backend module root (the directory holding go.mod)
// by walking up from this source file.
func backendRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok, "cannot locate source file")
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent, "go.mod not found above %s", file)
		dir = parent
	}
}

// relPath returns path relative to root with forward slashes, for stable "path:line" reports.
func relPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	return filepath.ToSlash(rel)
}

func isTestFile(path string) bool { return strings.HasSuffix(path, "_test.go") }

// walkGoFiles calls visit with the relative path and contents of every file under dir that keep accepts.
func walkGoFiles(t *testing.T, root, dir string, keep func(path string) bool, visit func(rel string, data []byte)) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "testdata" {
			return filepath.SkipDir // fixtures are scanned by their own tests, not as module code
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || !keep(path) {
			return nil
		}
		data, err := os.ReadFile(path) // #nosec G304 G122 -- test-only walk of a fixed in-repo directory
		if err != nil {
			return err
		}
		visit(relPath(root, path), data)
		return nil
	})
	require.NoError(t, err)
}

// findRuleHits returns "path:line" for every line under dir (recursively) in a *_test.go file that rule flags.
func findRuleHits(t *testing.T, root, dir string, rule guardRule) []string {
	t.Helper()
	match, ok := lineRules[rule]
	require.True(t, ok, "rule %s is not a line rule", rule)
	var hits []string
	walkGoFiles(t, root, dir, isTestFile, func(rel string, data []byte) {
		if hasPrefixAny(rel, guardExemptDirs) {
			return
		}
		if rule == ruleRawDriver && rawDriverHandleExceptions[rel] {
			return
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, testdbExemption) {
				continue
			}
			if match(line) {
				hits = append(hits, rel+":"+strconv.Itoa(i+1))
			}
		}
	})
	return hits
}

// testHelperDirs are packages whose only purpose is test support. Product code may not import them.
var testHelperDirs = []string{"internal/testutil/", "internal/caddy/caddymatchtest/", "internal/crowdsec/hubcachetest/"}

// testHelperImports are import-path fragments that only test code may import.
var testHelperImports = []string{"internal/testutil", "internal/caddy/caddymatchtest", "internal/crowdsec/hubcachetest"}

// findProductTestImports (G6) reports every non-test Go file under internal/ and cmd/ that imports the testing
// package or a test-helper package. Files inside the test-helper packages are exempt.
func findProductTestImports(t *testing.T, root string) []string {
	t.Helper()
	var hits []string
	for _, top := range []string{"internal", "cmd"} {
		keep := func(path string) bool { return !isTestFile(path) }
		walkGoFiles(t, root, filepath.Join(root, top), keep, func(rel string, data []byte) {
			if hasPrefixAny(rel, testHelperDirs) {
				return
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, rel, data, parser.ImportsOnly)
			require.NoError(t, err, "parse %s", rel)
			for _, imp := range file.Imports {
				importPath, err := strconv.Unquote(imp.Path.Value)
				require.NoError(t, err)
				if importPath == "testing" || containsAny(importPath, testHelperImports) {
					hits = append(hits, rel+":"+strconv.Itoa(fset.Position(imp.Pos()).Line))
				}
			}
		})
	}
	return hits
}

// findUnconditionalSkips (G7) reports, under dir, each test or subtest whose first statement is a t.Skip call,
// and each test file that carries a build-ignore constraint. The skip must sit behind an environment condition.
// Only a skip that is the first statement is caught; a skip after a conditional or inside a helper is not.
// The scan is a tripwire for the common mistake, not a proof that every test is conditional.
func findUnconditionalSkips(t *testing.T, root, dir string) []string {
	t.Helper()
	var hits []string
	walkGoFiles(t, root, dir, isTestFile, func(rel string, data []byte) {
		for i, line := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(line) == buildIgnoreLine {
				hits = append(hits, rel+":"+strconv.Itoa(i+1))
				break
			}
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, rel, data, parser.ParseComments)
		require.NoError(t, err, "parse %s", rel)
		ast.Inspect(file, func(n ast.Node) bool {
			var body *ast.BlockStmt
			switch node := n.(type) {
			case *ast.FuncDecl:
				if strings.HasPrefix(node.Name.Name, "Test") {
					body = node.Body
				}
			case *ast.CallExpr:
				if isSubtestCall(node) {
					body = node.Args[1].(*ast.FuncLit).Body
				}
			}
			if body != nil && len(body.List) > 0 && isSkipStmt(body.List[0]) {
				hits = append(hits, rel+":"+strconv.Itoa(fset.Position(body.List[0].Pos()).Line))
			}
			return true
		})
	})
	return hits
}

// isSubtestCall reports whether call is x.Run(name, func(t *testing.T) {...}).
func isSubtestCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Run" || len(call.Args) != 2 {
		return false
	}
	_, ok = call.Args[1].(*ast.FuncLit)
	return ok
}

// isSkipStmt reports whether stmt is a bare t.Skip, t.Skipf or t.SkipNow call.
func isSkipStmt(stmt ast.Stmt) bool {
	exprStmt, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := exprStmt.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch sel.Sel.Name {
	case "Skip", "Skipf", "SkipNow":
		return true
	}
	return false
}

func hasPrefixAny(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func containsAny(s string, fragments []string) bool {
	for _, f := range fragments {
		if strings.Contains(s, f) {
			return true
		}
	}
	return false
}

func TestGuard_LineRuleFixtures(t *testing.T) {
	cases := []struct {
		name string
		rule guardRule
		line string
		hit  bool
	}{
		{"G1 shared-cache name is flagged", ruleSharedCache, `dsn := "file:x?mode=memory&` + sharedCacheMarker + `"`, true},
		{"G1 memdb name is clean", ruleSharedCache, `dsn := "file:/x?vfs=memdb"`, false},
		{"G2 cgo driver import is flagged", ruleCgoImport, `import "gorm.io/driver/sqlite"`, true},
		{"G2 glebarez import is clean", ruleCgoImport, `import "github.com/glebarez/sqlite"`, false},
		{"G3 bare memory is flagged", ruleBareMemory, `dsn := ":memory:"`, true},
		{"G3 named memory is flagged", ruleBareMemory, `dsn := "file::memory:x"`, true},
		{"G3 memdb is clean", ruleBareMemory, `dsn := "file:/x?vfs=memdb"`, false},
		{"G4 cgo busy timeout is flagged", ruleCgoParams, `dsn := "x.db?_busy_timeout=5000"`, true},
		{"G4 pragma parameter is clean", ruleCgoParams, `dsn := "x.db?_pragma=busy_timeout(5000)"`, false},
		{"G5 direct open is flagged", ruleDirectOpen, `db, _ := gorm.Open(sqlite.Open(dsn), cfg)`, true},
		{"G1 reasoned exemption is clean", ruleSharedCache, `dsn := "file:x?mode=memory&` + sharedCacheMarker + `" // testdb: DSN handling`, false},
		{"G3 reasoned exemption is clean", ruleBareMemory, `dsn := ":memory:" // testdb: DSN handling`, false},
		{"G8 raw driver handle is flagged", ruleRawDriver, `db, _ := sql.Open(sqlite.DriverName, path)`, true},
		{"G8 aliased driver handle is flagged", ruleRawDriver, `db, _ := sql.Open(glebarezsqlite.DriverName, path)`, true},
		{"G8 pragma-free name is clean", ruleRawDriver, `db := testutil.OpenFileDB(t)`, false},
		{"G5 reasoned exemption is clean", ruleDirectOpen, `db, _ := gorm.Open(sqlite.Open(dsn), cfg) // testdb: DSN handling`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			body := "package x\n\nvar a = 1\n" + tc.line + "\n"
			require.NoError(t, os.WriteFile(filepath.Join(root, "case_test.go"), []byte(body), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(root, "notest.go"), []byte(body), 0o600))
			hits := findRuleHits(t, root, root, tc.rule)
			if tc.hit {
				require.Equal(t, []string{"case_test.go:4"}, hits)
			} else {
				require.Empty(t, hits)
			}
		})
	}
}

func TestGuard_ProductTestImportsFixtures(t *testing.T) {
	cases := []struct {
		name string
		path string
		src  string
		hit  bool
	}{
		{"testing import in product code", "internal/svc/helper.go", "package svc\n\nimport \"testing\"\n", true},
		{"helper package import in cmd", "cmd/api/main.go", "package main\n\nimport _ \"example.test/internal/testutil\"\n", true},
		{"testing import in a test file is clean", "internal/svc/helper_test.go", "package svc\n\nimport \"testing\"\n", false},
		{"testing import inside a helper package is clean", "internal/testutil/helpers.go", "package testutil\n\nimport \"testing\"\n", false},
		{"product code without test imports is clean", "internal/svc/clean.go", "package svc\n\nimport \"fmt\"\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, "internal"), 0o750))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "cmd"), 0o750))
			full := filepath.Join(root, filepath.FromSlash(tc.path))
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
			require.NoError(t, os.WriteFile(full, []byte(tc.src), 0o600))
			hits := findProductTestImports(t, root)
			if tc.hit {
				require.Equal(t, []string{tc.path + ":3"}, hits)
			} else {
				require.Empty(t, hits)
			}
		})
	}
}

func TestGuard_UnconditionalSkipFixtures(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "test skipping as its first statement is flagged",
			src:  "package x\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tt.Skip(\"never\")\n}\n",
			want: []string{"case_test.go:6"},
		},
		{
			name: "subtest skipping as its first statement is flagged",
			src:  "package x\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tt.Run(\"sub\", func(t *testing.T) {\n\t\tt.Skipf(\"never %d\", 1)\n\t})\n}\n",
			want: []string{"case_test.go:7"},
		},
		{
			name: "skip behind an environment condition is clean",
			src:  "package x\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {\n\tif testing.Short() {\n\t\tt.Skip(\"short\")\n\t}\n}\n",
		},
		{
			name: "skip after a guard statement is clean",
			src:  "package x\n\nimport \"testing\"\n\nfunc TestD(t *testing.T) {\n\tif testing.Short() {\n\t\treturn\n\t}\n\tt.Skip(\"never\")\n}\n",
		},
		{
			name: "build-ignore constraint is flagged",
			src:  "//go:build ignore\n\npackage x\n",
			want: []string{"case_test.go:1"},
		},
		{
			name: "skip in a non-test helper is clean",
			src:  "package x\n\nimport \"testing\"\n\nfunc helper(t *testing.T) {\n\tt.Skip(\"x\")\n}\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "case_test.go"), []byte(tc.src), 0o600))
			hits := findUnconditionalSkips(t, root, root)
			if len(tc.want) == 0 {
				require.Empty(t, hits)
			} else {
				require.Equal(t, tc.want, hits)
			}
		})
	}
}

// TestGuard_RawDriverExceptionsAreUsed keeps rawDriverHandleExceptions honest: every listed file must still open a
// raw handle, so a file that is migrated drops out of the list instead of staying exempt.
func TestGuard_RawDriverExceptionsAreUsed(t *testing.T) {
	root := backendRoot(t)
	for rel := range rawDriverHandleExceptions {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) // #nosec G304 -- fixed in-repo path from the exception list
		require.NoError(t, err, "raw driver exception %s is missing", rel)
		require.True(t, rawDriverHandleCall.Match(data), "raw driver exception %s does not open a raw handle; drop the entry", rel)
	}
}

// TestGuard_ProductCodeHasNoTestImports (G6) keeps test-only packages and the testing package out of product code
// under internal/ and cmd/, across the whole backend module.
func TestGuard_ProductCodeHasNoTestImports(t *testing.T) {
	root := backendRoot(t)
	if hits := findProductTestImports(t, root); len(hits) > 0 {
		t.Errorf("rule G6 is violated; product code imports test-only packages:\n  %s", strings.Join(hits, "\n  "))
	}
}

// TestGuard_NoUnconditionalSkips (G7) keeps every skip behind an environment condition and rejects build-ignore
// constraints on test files, across the whole backend module. It catches first-statement skips only (see
// findUnconditionalSkips).
func TestGuard_NoUnconditionalSkips(t *testing.T) {
	root := backendRoot(t)
	if hits := findUnconditionalSkips(t, root, root); len(hits) > 0 {
		t.Errorf("rule G7 is violated; unconditional skips or build-ignored test files:\n  %s", strings.Join(hits, "\n  "))
	}
}

// driverImportPaths are the SQLite driver packages whose import a test file may hold only through the exceptions
// below. An aliased import of the production driver would hide it from a check on the package name, so G9 matches the
// imported package path instead.
var driverImportPaths = map[string]bool{
	"github.com/glebarez/sqlite": true,
	"gorm.io/driver/sqlite":      true,
}

// dialectorOnlyImports (G9) lists test files that import the driver to wrap a connection the test already owns in a
// GORM handle. Their only driver use must be sqlite.Dialector{Conn: ...}; any other selector on the driver package
// (sqlite.Open, a DSN-built dialector, a type assertion) is a violation.
var dialectorOnlyImports = map[string]string{
	"internal/api/handlers/database_maintenance_handler_test.go": "wraps the handler's existing *sql.DB in a GORM handle",
	"internal/dbmaint/state_test.go":                             "wraps the connection the test helper opened in a GORM handle",
	"internal/dbmaint/convert_test.go":                           "wraps the connection the test opened in a GORM handle with prepared statements",
}

// driverImportSpecs returns the import specs of file that name a SQLite driver package.
func driverImportSpecs(file *ast.File) []*ast.ImportSpec {
	var specs []*ast.ImportSpec
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err == nil && driverImportPaths[path] {
			specs = append(specs, spec)
		}
	}
	return specs
}

// importName is the identifier a file uses for an import: its alias, or the last element of its path.
func importName(spec *ast.ImportSpec) string {
	if spec.Name != nil {
		return spec.Name.Name
	}
	path, _ := strconv.Unquote(spec.Path.Value)
	return path[strings.LastIndex(path, "/")+1:]
}

// isQualifiedIdent reports whether expr is the selector pkg.name.
func isQualifiedIdent(expr ast.Expr, pkg, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg && sel.Sel.Name == name
}

// driverUseViolations returns the position of every selector on the package name that is not the type of a
// composite literal carrying a Conn key, which is the only driver use a dialectorOnlyImports file may make.
func driverUseViolations(file *ast.File, pkg string) []token.Pos {
	allowed := map[ast.Expr]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok || !isQualifiedIdent(lit.Type, pkg, "Dialector") {
			return true
		}
		for _, el := range lit.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Conn" {
					allowed[lit.Type] = true
				}
			}
		}
		return true
	})
	var bad []token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == pkg && !allowed[sel] {
			bad = append(bad, sel.Pos())
		}
		return true
	})
	return bad
}

// findDriverImports (G9) reports, under dir, each test file that imports a SQLite driver package without being
// exempt. Files in guardExemptDirs and rawDriverHandleExceptions are exempt; a file in dialectorOnlyImports is
// reported only for driver uses other than sqlite.Dialector{Conn: ...}.
func findDriverImports(t *testing.T, root, dir string) []string {
	t.Helper()
	var hits []string
	walkGoFiles(t, root, dir, isTestFile, func(rel string, data []byte) {
		if hasPrefixAny(rel, guardExemptDirs) || rawDriverHandleExceptions[rel] {
			return
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, rel, data, parser.ParseComments)
		if err != nil {
			hits = append(hits, rel+": "+err.Error())
			return
		}
		specs := driverImportSpecs(file)
		if len(specs) == 0 {
			return
		}
		if _, listed := dialectorOnlyImports[rel]; !listed {
			hits = append(hits, rel+":"+strconv.Itoa(fset.Position(specs[0].Pos()).Line))
			return
		}
		for _, spec := range specs {
			for _, pos := range driverUseViolations(file, importName(spec)) {
				hits = append(hits, rel+":"+strconv.Itoa(fset.Position(pos).Line))
			}
		}
	})
	return hits
}

// TestGuard_DriverImportsFollowTheOpener (G9) keeps the SQLite driver out of test files that do not own a connection,
// across the whole backend module, including aliased imports.
func TestGuard_DriverImportsFollowTheOpener(t *testing.T) {
	root := backendRoot(t)
	if hits := findDriverImports(t, root, root); len(hits) > 0 {
		t.Errorf("rule G9 is violated; test files import the SQLite driver outside the opener:\n  %s", strings.Join(hits, "\n  "))
	}
}

// TestGuard_DialectorImportExceptionsAreUsed keeps dialectorOnlyImports honest: each listed file must still import
// the driver, so a migrated file drops out of the list instead of staying exempt.
func TestGuard_DialectorImportExceptionsAreUsed(t *testing.T) {
	root := backendRoot(t)
	for rel := range dialectorOnlyImports {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) // #nosec G304 -- fixed in-repo path from the exception list
		require.NoError(t, err, "dialector exception %s is missing", rel)
		file, err := parser.ParseFile(token.NewFileSet(), rel, data, parser.ImportsOnly)
		require.NoError(t, err, "dialector exception %s does not parse", rel)
		require.NotEmpty(t, driverImportSpecs(file), "dialector exception %s does not import the driver; drop the entry", rel)
	}
}

func TestGuard_DriverImportFixtures(t *testing.T) {
	const driverImport = `import "github.com/glebarez/sqlite"`
	cases := []struct {
		name string
		path string
		src  string
		want []string
	}{
		{
			name: "driver import in an unexempt test file is flagged",
			path: "internal/svc/case_test.go",
			src:  "package svc\n\n" + driverImport + "\n\nvar _ = sqlite.Open(\"x\")\n",
			want: []string{"internal/svc/case_test.go:3"},
		},
		{
			name: "aliased driver import is flagged under the alias",
			path: "internal/svc/case_test.go",
			src:  "package svc\n\nimport gl \"github.com/glebarez/sqlite\"\n\nvar _ = gl.Open(\"x\")\n",
			want: []string{"internal/svc/case_test.go:3"},
		},
		{
			name: "gorm driver import is flagged",
			path: "internal/svc/case_test.go",
			src:  "package svc\n\nimport _ \"gorm.io/driver/sqlite\"\n",
			want: []string{"internal/svc/case_test.go:3"},
		},
		{
			name: "driver import in the opener package is clean",
			path: "internal/testutil/case_test.go",
			src:  "package testutil\n\n" + driverImport + "\n",
		},
		{
			name: "driver import in a raw-handle exception is clean",
			path: "internal/database/database_test.go",
			src:  "package database\n\n" + driverImport + "\n\nvar _ = sqlite.Open(\"x\")\n",
		},
		{
			name: "dialector-only file with a Conn dialector is clean",
			path: "internal/dbmaint/state_test.go",
			src:  "package dbmaint\n\n" + driverImport + "\n\nvar _ = sqlite.Dialector{Conn: nil}\n",
		},
		{
			name: "dialector-only file that opens by DSN is flagged",
			path: "internal/dbmaint/state_test.go",
			src:  "package dbmaint\n\n" + driverImport + "\n\nvar _ = sqlite.Open(\"x\")\n",
			want: []string{"internal/dbmaint/state_test.go:5"},
		},
		{
			name: "dialector without a Conn key is flagged",
			path: "internal/dbmaint/state_test.go",
			src:  "package dbmaint\n\n" + driverImport + "\n\nvar _ = sqlite.Dialector{DSN: \"x\"}\n",
			want: []string{"internal/dbmaint/state_test.go:5"},
		},
		{
			name: "non-test file is not this rule",
			path: "internal/svc/case.go",
			src:  "package svc\n\n" + driverImport + "\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			full := filepath.Join(root, filepath.FromSlash(tc.path))
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
			require.NoError(t, os.WriteFile(full, []byte(tc.src), 0o600))
			hits := findDriverImports(t, root, root)
			if len(tc.want) == 0 {
				require.Empty(t, hits)
			} else {
				require.Equal(t, tc.want, hits)
			}
		})
	}
}
