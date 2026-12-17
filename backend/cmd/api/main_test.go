package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil/tmpguard"
	"gorm.io/gorm"
)

func TestMain(m *testing.M) {
	// Force Connect's background integrity check to run synchronously so it
	// completes before t.TempDir() cleanup (os.RemoveAll) runs. Otherwise the
	// check's background SQLite connection can still be reading/writing
	// WAL/SHM files when a test's temp directory is removed, causing
	// intermittent "TempDir RemoveAll cleanup: ... directory not empty"
	// failures (see backend/internal/database/database_test.go's TestMain
	// for the same fix applied to that package's own tests).
	database.SyncIntegrityCheckForTesting()
	os.Exit(tmpguard.Run(m))
}

func TestResetPasswordCommand_Succeeds(t *testing.T) {
	if os.Getenv("CHARON_TEST_RUN_MAIN") == "1" {
		// Child process: emulate CLI args and run main().
		email := os.Getenv("CHARON_TEST_EMAIL")
		newPassword := os.Getenv("CHARON_TEST_NEW_PASSWORD")
		os.Args = []string{"charon", "reset-password", email, newPassword}
		main()
		return
	}

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "data", "test.db")
	// #nosec G301 -- Test fixture directory with standard permissions
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}

	db, err := database.Connect(dbPath)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})
	if err = db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}

	email := "user@example.com"
	user := models.User{UUID: "u-1", Email: email, Name: "User", Role: models.RoleAdmin, Enabled: true}
	user.PasswordHash = "$2a$10$example_hashed_password"
	if err = db.Create(&user).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestResetPasswordCommand_Succeeds") //nolint:gosec // G204: Test subprocess pattern using os.Args[0] is safe
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(),
		"CHARON_TEST_RUN_MAIN=1",
		"CHARON_TEST_EMAIL="+email,
		"CHARON_TEST_NEW_PASSWORD=new-password",
		"CHARON_DB_PATH="+dbPath,
		"CHARON_CADDY_CONFIG_DIR="+filepath.Join(tmp, "caddy"),
		"CHARON_IMPORT_DIR="+filepath.Join(tmp, "imports"),
	)

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected exit 0; err=%v; output=%s", err, string(out))
	}
}

func TestMigrateCommand_Succeeds(t *testing.T) {
	if os.Getenv("CHARON_TEST_RUN_MAIN") == "1" {
		// Child process: emulate CLI args and run main().
		os.Args = []string{"charon", "migrate"}
		main()
		return
	}

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "data", "test.db")
	// #nosec G301 -- Test fixture directory with standard permissions
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}

	// Create database without security tables
	db, err := database.Connect(dbPath)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})
	// Only migrate User table to simulate old database
	if err = db.AutoMigrate(&models.User{}, &models.UptimeHeartbeat{}); err != nil {
		t.Fatalf("automigrate user: %v", err)
	}
	// Legacy databases carry the redundant single-column monitor index.
	if err = db.Exec("CREATE INDEX IF NOT EXISTS idx_uptime_heartbeats_monitor_id ON uptime_heartbeats (monitor_id)").Error; err != nil {
		t.Fatalf("create legacy index: %v", err)
	}

	// Verify security tables don't exist
	if db.Migrator().HasTable(&models.SecurityConfig{}) {
		t.Fatal("SecurityConfig table should not exist yet")
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestMigrateCommand_Succeeds") //nolint:gosec // G204: Test subprocess pattern using os.Args[0] is safe
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(),
		"CHARON_TEST_RUN_MAIN=1",
		"CHARON_DB_PATH="+dbPath,
		"CHARON_CADDY_CONFIG_DIR="+filepath.Join(tmp, "caddy"),
		"CHARON_IMPORT_DIR="+filepath.Join(tmp, "imports"),
	)

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected exit 0; err=%v; output=%s", err, string(out))
	}

	// Reconnect and verify security tables were created
	db2, err := database.Connect(dbPath)
	if err != nil {
		t.Fatalf("reconnect db: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db2.DB()
		_ = sqlDB.Close()
	})

	// The migrate command shares the server's model list, so tables that the old hand-copied list lacked
	// (RedirectionHost, EmergencyToken) must exist too.
	migratedModels := []any{
		&models.SecurityConfig{},
		&models.SecurityDecision{},
		&models.SecurityAudit{},
		&models.SecurityRuleSet{},
		&models.CrowdsecPresetEvent{},
		&models.CrowdsecConsoleEnrollment{},
		&models.RedirectionHost{},
		&models.EmergencyToken{},
	}

	for _, model := range migratedModels {
		if !db2.Migrator().HasTable(model) {
			t.Errorf("Table for %T was not created by migrate command", model)
		}
	}

	if !db2.Migrator().HasIndex(&models.UptimeHeartbeat{}, "idx_heartbeat_monitor_created") {
		t.Error("migrate must build idx_heartbeat_monitor_created")
	}
	if db2.Migrator().HasIndex(&models.UptimeHeartbeat{}, "idx_uptime_heartbeats_monitor_id") {
		t.Error("migrate must drop the redundant idx_uptime_heartbeats_monitor_id")
	}
}

func TestStartupVerification_MissingTables(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "data", "test.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}

	// Create database without security tables
	db, err := database.Connect(dbPath)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	// Only migrate User table to simulate old database
	if err = db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("automigrate user: %v", err)
	}

	// Verify security tables don't exist
	if db.Migrator().HasTable(&models.SecurityConfig{}) {
		t.Fatal("SecurityConfig table should not exist yet")
	}

	// Close and reopen to simulate startup scenario
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()

	db, err = database.Connect(dbPath)
	if err != nil {
		t.Fatalf("reconnect db: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})

	// Simulate startup verification logic from main.go
	securityModels := []any{
		&models.SecurityConfig{},
		&models.SecurityDecision{},
		&models.SecurityAudit{},
		&models.SecurityRuleSet{},
		&models.CrowdsecPresetEvent{},
		&models.CrowdsecConsoleEnrollment{},
	}

	missingTables := false
	for _, model := range securityModels {
		if !db.Migrator().HasTable(model) {
			missingTables = true
			t.Logf("Missing table for model %T", model)
		}
	}

	if !missingTables {
		t.Fatal("Expected to find missing tables but all were present")
	}

	// Run auto-migration (simulating startup verification logic)
	if err := db.AutoMigrate(securityModels...); err != nil {
		t.Fatalf("failed to migrate security tables: %v", err)
	}

	// Verify all tables now exist
	for _, model := range securityModels {
		if !db.Migrator().HasTable(model) {
			t.Errorf("Table for %T was not created by auto-migration", model)
		}
	}
}

func TestMain_MigrateCommand_InProcess(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "data", "test.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}

	db, err := database.Connect(dbPath)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})
	if err = db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("automigrate user: %v", err)
	}

	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })

	t.Setenv("CHARON_DB_PATH", dbPath)
	t.Setenv("CHARON_CADDY_CONFIG_DIR", filepath.Join(tmp, "caddy"))
	t.Setenv("CHARON_IMPORT_DIR", filepath.Join(tmp, "imports"))
	os.Args = []string{"charon", "migrate"}

	main()

	db2, err := database.Connect(dbPath)
	if err != nil {
		t.Fatalf("reconnect db: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db2.DB()
		_ = sqlDB.Close()
	})

	// The migrate command shares the server's model list, so tables that the old hand-copied list lacked
	// (RedirectionHost, EmergencyToken) must exist too.
	migratedModels := []any{
		&models.SecurityConfig{},
		&models.SecurityDecision{},
		&models.SecurityAudit{},
		&models.SecurityRuleSet{},
		&models.CrowdsecPresetEvent{},
		&models.CrowdsecConsoleEnrollment{},
		&models.RedirectionHost{},
		&models.EmergencyToken{},
	}

	for _, model := range migratedModels {
		if !db2.Migrator().HasTable(model) {
			t.Errorf("Table for %T was not created by migrate command", model)
		}
	}
}

func TestMain_ResetPasswordCommand_InProcess(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "data", "test.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}

	db, err := database.Connect(dbPath)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})
	if err = db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}

	email := "user@example.com"
	user := models.User{UUID: "u-1", Email: email, Name: "User", Role: models.RoleAdmin, Enabled: true}
	user.PasswordHash = "$2a$10$example_hashed_password"
	user.FailedLoginAttempts = 3
	if err = db.Create(&user).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })

	t.Setenv("CHARON_DB_PATH", dbPath)
	t.Setenv("CHARON_CADDY_CONFIG_DIR", filepath.Join(tmp, "caddy"))
	t.Setenv("CHARON_IMPORT_DIR", filepath.Join(tmp, "imports"))
	os.Args = []string{"charon", "reset-password", email, "new-password"}

	main()

	var updated models.User
	if err := db.Where("email = ?", email).First(&updated).Error; err != nil {
		t.Fatalf("fetch updated user: %v", err)
	}
	if updated.PasswordHash == "$2a$10$example_hashed_password" {
		t.Fatal("expected password hash to be updated")
	}
	if updated.FailedLoginAttempts != 0 {
		t.Fatalf("expected failed login attempts reset to 0, got %d", updated.FailedLoginAttempts)
	}
}

func TestMain_DefaultStartupGracefulShutdown_Subprocess(t *testing.T) {
	if os.Getenv("CHARON_TEST_RUN_MAIN_SERVER") == "1" {
		os.Args = []string{"charon"}
		signalPort := os.Getenv("CHARON_TEST_SIGNAL_PORT")

		go func() {
			if signalPort != "" {
				_ = waitForTCPReady("127.0.0.1:"+signalPort, serverReadyTimeout)
			}
			process, err := os.FindProcess(os.Getpid())
			if err == nil {
				_ = process.Signal(syscall.SIGTERM)
			}
		}()

		main()
		return
	}

	tmp := newShortTempDir(t)
	dbPath := filepath.Join(tmp, "data", "test.db")
	httpPort, err := findFreeTCPPort()
	if err != nil {
		t.Fatalf("find free http port: %v", err)
	}
	err = os.MkdirAll(filepath.Dir(dbPath), 0o750)
	if err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestMain_DefaultStartupGracefulShutdown_Subprocess") //nolint:gosec // G204: Test subprocess pattern using os.Args[0] is safe
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(),
		"CHARON_TEST_RUN_MAIN_SERVER=1",
		"CHARON_DB_PATH="+dbPath,
		"CHARON_HTTP_PORT="+httpPort,
		"CHARON_TEST_SIGNAL_PORT="+httpPort,
		"CHARON_EMERGENCY_SERVER_ENABLED=false",
		"CHARON_CADDY_CONFIG_DIR="+filepath.Join(tmp, "caddy"),
		"CHARON_IMPORT_DIR="+filepath.Join(tmp, "imports"),
		"CHARON_IMPORT_CADDYFILE="+filepath.Join(tmp, "imports", "does-not-exist", "Caddyfile"),
		"CHARON_FRONTEND_DIR="+filepath.Join(tmp, "frontend", "dist"),
	)

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected startup/shutdown to exit 0; err=%v; output=%s", err, string(out))
	}
}

func TestMain_DefaultStartupGracefulShutdown_InProcess(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "data", "test.db")
	httpPort, err := findFreeTCPPort()
	if err != nil {
		t.Fatalf("find free http port: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}

	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })

	t.Setenv("CHARON_DB_PATH", dbPath)
	t.Setenv("CHARON_HTTP_PORT", httpPort)
	t.Setenv("CHARON_EMERGENCY_SERVER_ENABLED", "false")
	t.Setenv("CHARON_CADDY_CONFIG_DIR", filepath.Join(tmp, "caddy"))
	t.Setenv("CHARON_IMPORT_DIR", filepath.Join(tmp, "imports"))
	t.Setenv("CHARON_IMPORT_CADDYFILE", filepath.Join(tmp, "imports", "does-not-exist", "Caddyfile"))
	t.Setenv("CHARON_FRONTEND_DIR", filepath.Join(tmp, "frontend", "dist"))
	os.Args = []string{"charon"}

	// The gate is installed in main: the healthcheck and the maintenance status
	// must be answered by the running server before it is stopped.
	type probe struct {
		path   string
		status int
		body   string
		err    error
	}
	probes := make(chan []probe, 1)
	go func() {
		_ = waitForTCPReady("127.0.0.1:"+httpPort, serverReadyTimeout)
		var results []probe
		for _, path := range []string{"/api/v1/health", "/api/v1/maintenance/status"} {
			p := probe{path: path}
			resp, err := http.Get("http://127.0.0.1:" + httpPort + path) //nolint:noctx,gosec // local test server on a free port
			if err != nil {
				p.err = err
			} else {
				raw, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				p.status, p.body = resp.StatusCode, string(raw)
			}
			results = append(results, p)
		}
		probes <- results
		process, err := os.FindProcess(os.Getpid())
		if err == nil {
			_ = process.Signal(syscall.SIGTERM)
		}
	}()

	main()

	for _, p := range <-probes {
		if p.err != nil || p.status != http.StatusOK {
			t.Errorf("GET %s: status=%d err=%v", p.path, p.status, p.err)
		}
		if p.path == "/api/v1/maintenance/status" && !strings.Contains(p.body, `"phase":"idle"`) {
			t.Errorf("status body = %q, want the idle phase", p.body)
		}
	}
}

func findFreeTCPPort() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen free port: %w", err)
	}
	defer func() {
		_ = listener.Close()
	}()

	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return "", fmt.Errorf("unexpected listener addr type: %T", listener.Addr())
	}

	return fmt.Sprintf("%d", addr.Port), nil
}

// serverReadyTimeout bounds the wait for main() to bind its listener before the
// test sends SIGTERM. The signal handler is installed just before the bind, so a
// signal sent after a timed-out wait kills the test binary instead of stopping
// the server. Startup under -race on a loaded runner can take well over ten
// seconds, so the bound is generous.
const serverReadyTimeout = 60 * time.Second

func waitForTCPReady(address string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond) //nolint:gosec // G704: address is a local httptest listener
		if err == nil {
			_ = conn.Close()
			return nil
		}

		time.Sleep(25 * time.Millisecond)
	}

	return fmt.Errorf("timed out waiting for TCP readiness at %s", address)
}

func TestDropRedundantMonitorIndex_FailureIsNonFatal(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "data", "test.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}
	db, err := database.Connect(dbPath)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})

	// Simulate the drop failing: reject any DROP INDEX statement.
	if err = db.Callback().Raw().Before("gorm:raw").Register("test:fail_drop_index", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "DROP INDEX") {
			_ = tx.AddError(errors.New("simulated drop failure"))
		}
	}); err != nil {
		t.Fatalf("register callback: %v", err)
	}

	// Must return (warn and continue) rather than terminating the process.
	dropRedundantMonitorIndex(db)
}
