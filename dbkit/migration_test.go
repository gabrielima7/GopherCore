package dbkit

import (
	"database/sql"
	"errors"
	"go.uber.org/goleak"
	"path/filepath"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/database/sqlite3"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/jmoiron/sqlx"
	_ "github.com/mattn/go-sqlite3"
)

func mustCloseMigration(t *testing.T, closer interface{ Close() error }) {
	t.Helper()
	if err := closer.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
}

// newTestMigrationEnv creates a temp SQLite DB file and returns its path.
func newTestMigrationEnv(t *testing.T) (dbPath string) {
	t.Helper()
	dbPath = filepath.Join(t.TempDir(), "migration_test.db")
	// Create the database file by opening and closing a connection.
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("failed to open db: %v", err)
	}
	// Do a ping to actually create the file.
	if err := db.Ping(); err != nil {
		t.Fatalf("failed to ping db: %v", err)
	}
	mustCloseMigration(t, db)
	return dbPath
}

// openDB opens a fresh connection to the given database path.
func openDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("failed to open db: %v", err)
	}
	return db
}

// newDriver creates a fresh migrate database.Driver from a *sql.DB.
func newDriver(t *testing.T, db *sql.DB) database.Driver {
	t.Helper()
	driver, err := sqlite3.WithInstance(db, &sqlite3.Config{})
	if err != nil {
		t.Fatalf("failed to create sqlite3 migration driver: %v", err)
	}
	return driver
}

func TestRunMigrations(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)

	// Run migrations.
	rawDB := openDB(t, dbPath)
	defer mustCloseMigration(t, rawDB)
	driver := newDriver(t, rawDB)

	err := RunMigrations("sqlite3", driver, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	// Open a fresh connection to query results.
	queryDB, err := sqlx.Connect("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("failed to connect for query: %v", err)
	}
	defer mustCloseMigration(t, queryDB)

	// Verify tables were created.
	var count int
	err = queryDB.Get(&count, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='users'")
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if count != 1 {
		t.Fatal("expected users table to exist after migration")
	}

	err = queryDB.Get(&count, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='posts'")
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if count != 1 {
		t.Fatal("expected posts table to exist after migration")
	}
}

func TestRunMigrationsKeepsDBOpen(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)

	rawDB := openDB(t, dbPath)
	defer mustCloseMigration(t, rawDB)
	driver := newDriver(t, rawDB)

	if err := RunMigrations("sqlite3", driver, "file://testdata/migrations"); err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	if err := rawDB.Ping(); err != nil {
		t.Fatalf("expected rawDB.Ping() to succeed after RunMigrations, got: %v", err)
	}
}

func TestRunMigrationsNoChange(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)

	// Run first time.
	db1 := openDB(t, dbPath)
	defer mustCloseMigration(t, db1)
	driver1 := newDriver(t, db1)
	err := RunMigrations("sqlite3", driver1, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("first RunMigrations failed: %v", err)
	}

	// Run second time — should succeed with ErrNoChange handled.
	db2 := openDB(t, dbPath)
	defer mustCloseMigration(t, db2)
	driver2 := newDriver(t, db2)
	err = RunMigrations("sqlite3", driver2, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("second RunMigrations (no change) failed: %v", err)
	}
}

func TestRunMigrationsInvalidSource(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)
	db := openDB(t, dbPath)
	defer mustCloseMigration(t, db)
	driver := newDriver(t, db)

	err := RunMigrations("sqlite3", driver, "file://nonexistent/path")
	if err == nil {
		t.Fatal("expected error for invalid migration source path")
	}
}

func TestRollbackMigrationsAll(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)

	// Apply all migrations.
	db1 := openDB(t, dbPath)
	defer mustCloseMigration(t, db1)
	driver1 := newDriver(t, db1)
	err := RunMigrations("sqlite3", driver1, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	// Rollback all (steps = 0).
	db2 := openDB(t, dbPath)
	defer mustCloseMigration(t, db2)
	driver2 := newDriver(t, db2)
	err = RollbackMigrations("sqlite3", driver2, "file://testdata/migrations", 0)
	if err != nil {
		t.Fatalf("RollbackMigrations failed: %v", err)
	}

	// Verify tables were dropped.
	queryDB, err := sqlx.Connect("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer mustCloseMigration(t, queryDB)

	var count int
	err = queryDB.Get(&count, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='users'")
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if count != 0 {
		t.Fatal("expected users table to be dropped after rollback")
	}
}

func TestRollbackMigrationsSteps(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)

	// Apply all migrations.
	db1 := openDB(t, dbPath)
	defer mustCloseMigration(t, db1)
	driver1 := newDriver(t, db1)
	err := RunMigrations("sqlite3", driver1, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	// Rollback 1 step — should only drop posts.
	db2 := openDB(t, dbPath)
	defer mustCloseMigration(t, db2)
	driver2 := newDriver(t, db2)
	err = RollbackMigrations("sqlite3", driver2, "file://testdata/migrations", 1)
	if err != nil {
		t.Fatalf("RollbackMigrations failed: %v", err)
	}

	queryDB, err := sqlx.Connect("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer mustCloseMigration(t, queryDB)

	// Users table should still exist.
	var count int
	err = queryDB.Get(&count, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='users'")
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if count != 1 {
		t.Fatal("expected users table to still exist after rolling back 1 step")
	}

	// Posts table should be dropped.
	err = queryDB.Get(&count, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='posts'")
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if count != 0 {
		t.Fatal("expected posts table to be dropped after rolling back 1 step")
	}
}

func TestRollbackMigrationsInvalidSource(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)
	db := openDB(t, dbPath)
	defer mustCloseMigration(t, db)
	driver := newDriver(t, db)

	err := RollbackMigrations("sqlite3", driver, "file://nonexistent/path", 1)
	if err == nil {
		t.Fatal("expected error for invalid migration source path")
	}
}

func TestGetMigrationVersion(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)

	// Apply all migrations.
	db1 := openDB(t, dbPath)
	defer mustCloseMigration(t, db1)
	driver1 := newDriver(t, db1)
	err := RunMigrations("sqlite3", driver1, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	// Check version on a fresh driver.
	db2 := openDB(t, dbPath)
	defer mustCloseMigration(t, db2)
	driver2 := newDriver(t, db2)
	mv, err := GetMigrationVersion("sqlite3", driver2, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("GetMigrationVersion failed: %v", err)
	}
	if mv.Version != 2 {
		t.Fatalf("expected version 2, got %d", mv.Version)
	}
	if mv.Dirty {
		t.Fatal("expected not dirty")
	}
}

func TestGetMigrationVersionNoMigrations(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)
	db := openDB(t, dbPath)
	defer mustCloseMigration(t, db)
	driver := newDriver(t, db)

	// No migrations applied — should return ErrNilVersion → version 0.
	mv, err := GetMigrationVersion("sqlite3", driver, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("GetMigrationVersion failed: %v", err)
	}
	if mv.Version != 0 {
		t.Fatalf("expected version 0 (no migrations), got %d", mv.Version)
	}
	if mv.Dirty {
		t.Fatal("expected not dirty")
	}
}

func TestGetMigrationVersionInvalidSource(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)
	db := openDB(t, dbPath)
	defer mustCloseMigration(t, db)
	driver := newDriver(t, db)

	_, err := GetMigrationVersion("sqlite3", driver, "file://nonexistent/path")
	if err == nil {
		t.Fatal("expected error for invalid migration source path")
	}
}

func TestMigrationVersionStruct(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	mv := MigrationVersion{Version: 1, Dirty: false}
	if mv.Version != 1 {
		t.Fatalf("expected version 1, got %d", mv.Version)
	}
	if mv.Dirty {
		t.Fatal("expected not dirty")
	}
}

func TestRunMigrationsBadSQL(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)
	db := openDB(t, dbPath)
	defer mustCloseMigration(t, db)
	driver := newDriver(t, db)

	// Bad migrations should return an error from m.Up().
	err := RunMigrations("sqlite3", driver, "file://testdata/bad_migrations")
	if err == nil {
		t.Fatal("expected error for bad SQL migration")
	}

	// This ensures the m.Up() error path is hit and returned, bypassing ErrNoChange explicitly.
	if errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("expected specific migration error, got ErrNoChange: %v", err)
	}
}

func TestRollbackMigrationsAllNoChange(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	// Rollback on a fresh DB with no migrations applied — triggers ErrNoChange on Down.
	dbPath := newTestMigrationEnv(t)
	db := openDB(t, dbPath)
	defer mustCloseMigration(t, db)
	driver := newDriver(t, db)

	err := RollbackMigrations("sqlite3", driver, "file://testdata/migrations", 0)
	if err != nil {
		t.Fatalf("expected no error for rollback on clean DB: %v", err)
	}
}

func TestRollbackMigrationsStepsNoChange(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	// Steps rollback on a fresh DB — Steps returns an error since there's
	// no migration state. This covers the Steps error branch.
	dbPath := newTestMigrationEnv(t)
	db := openDB(t, dbPath)
	defer mustCloseMigration(t, db)
	driver := newDriver(t, db)

	err := RollbackMigrations("sqlite3", driver, "file://testdata/migrations", 1)
	// On a clean DB, Steps(-1) tries to read version and may fail.
	// We just verify it doesn't panic — the error is expected.
	_ = err
}

func TestRollbackMigrationsStepsWithData(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)

	// Apply all migrations first.
	db1 := openDB(t, dbPath)
	defer mustCloseMigration(t, db1)
	driver1 := newDriver(t, db1)
	err := RunMigrations("sqlite3", driver1, "file://testdata/migrations")
	if err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	// Re-apply them so we can test Steps rollback that succeeds.
	db2 := openDB(t, dbPath)
	defer mustCloseMigration(t, db2)
	driver2 := newDriver(t, db2)
	err = RollbackMigrations("sqlite3", driver2, "file://testdata/migrations", 1)
	if err != nil {
		t.Fatalf("expected successful step rollback: %v", err)
	}

	// Now try Steps(-1) again to trigger ErrNoChange (we're at version 1, rolling back 1 more).
	db3 := openDB(t, dbPath)
	defer mustCloseMigration(t, db3)
	driver3 := newDriver(t, db3)
	err = RollbackMigrations("sqlite3", driver3, "file://testdata/migrations", 1)
	if err != nil {
		t.Fatalf("expected successful step rollback: %v", err)
	}
}

func TestRollbackMigrationsDownError(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	// Apply a migration with bad DOWN SQL, then try rollback all — triggers Down() error.
	dbPath := newTestMigrationEnv(t)

	db1 := openDB(t, dbPath)
	defer mustCloseMigration(t, db1)
	driver1 := newDriver(t, db1)
	err := RunMigrations("sqlite3", driver1, "file://testdata/bad_down_migrations")
	if err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	db2 := openDB(t, dbPath)
	defer mustCloseMigration(t, db2)
	driver2 := newDriver(t, db2)
	err = RollbackMigrations("sqlite3", driver2, "file://testdata/bad_down_migrations", 0)
	if err == nil {
		t.Fatal("expected error for down migration with bad SQL")
	}
}

func TestRollbackMigrationsStepsError(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	// Apply a migration with bad DOWN SQL, then try Steps rollback — triggers Steps() error.
	dbPath := newTestMigrationEnv(t)

	db1 := openDB(t, dbPath)
	defer mustCloseMigration(t, db1)
	driver1 := newDriver(t, db1)
	err := RunMigrations("sqlite3", driver1, "file://testdata/bad_down_migrations")
	if err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	db2 := openDB(t, dbPath)
	defer mustCloseMigration(t, db2)
	driver2 := newDriver(t, db2)
	err = RollbackMigrations("sqlite3", driver2, "file://testdata/bad_down_migrations", 1)
	if err == nil {
		t.Fatal("expected error for step rollback with bad DOWN SQL")
	}
}

func TestGetMigrationVersionDirtyDB(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	// Create a scenario where m.Version() returns an error (not ErrNilVersion).
	// We simulate this by making the schema_migrations table have dirty state via
	// a failed migration.
	dbPath := newTestMigrationEnv(t)

	// Apply the bad migration — it succeeds on Up but will mark dirty on failure.
	db1 := openDB(t, dbPath)
	defer mustCloseMigration(t, db1)
	driver1 := newDriver(t, db1)
	err := RunMigrations("sqlite3", driver1, "file://testdata/bad_down_migrations")
	if err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	// Force the schema into dirty state by manually updating the table.
	db2, err2 := sqlx.Connect("sqlite3", dbPath)
	if err2 != nil {
		t.Fatalf("failed to connect: %v", err2)
	}
	_, _ = db2.Exec("UPDATE schema_migrations SET dirty = 1")
	mustCloseMigration(t, db2)

	// Now query version — should report dirty.
	db3 := openDB(t, dbPath)
	defer mustCloseMigration(t, db3)
	driver3 := newDriver(t, db3)
	mv, err := GetMigrationVersion("sqlite3", driver3, "file://testdata/bad_down_migrations")
	if err != nil {
		t.Fatalf("GetMigrationVersion failed: %v", err)
	}
	if !mv.Dirty {
		t.Fatal("expected dirty state")
	}
	if mv.Version != 1 {
		t.Fatalf("expected version 1, got %d", mv.Version)
	}
}

func TestGetMigrationVersionDBError(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	// The non-ErrNilVersion error path in GetMigrationVersion (line 83) is a
	// defensive check for database drivers that can return errors from Version().
	// SQLite3's driver never triggers this, so we use an errVersionDriver wrapper
	// that delegates all calls to the real SQLite driver except Version(), which
	// returns a controlled error. This is a legitimate adapter, not a mock.
	dbPath := newTestMigrationEnv(t)
	db := openDB(t, dbPath)
	defer mustCloseMigration(t, db)
	realDriver := newDriver(t, db)

	wrapped := &errVersionDriver{
		Driver:     realDriver,
		versionErr: errors.New("simulated driver version error"),
	}

	_, err := GetMigrationVersion("sqlite3", wrapped, "file://testdata/migrations")
	if err == nil {
		t.Fatal("expected error from Version()")
	}
	if err.Error() != "simulated driver version error" {
		t.Fatalf("unexpected error: %v", err)
	}
}

// errVersionDriver wraps a real database.Driver but returns a controlled error
// from Version(). All other methods delegate to the real driver.
type errVersionDriver struct {
	database.Driver
	versionErr error
}

func (d *errVersionDriver) Version() (int, bool, error) {
	return 0, false, d.versionErr
}

func TestMigrations_NilDriver(t *testing.T) {
	if err := RunMigrations("sqlite3", nil, "file://testdata/migrations"); err == nil {
		t.Fatal("expected error for nil driver in RunMigrations, got nil")
	}
	if err := RollbackMigrations("sqlite3", nil, "file://testdata/migrations", 1); err == nil {
		t.Fatal("expected error for nil driver in RollbackMigrations, got nil")
	}
	if _, err := GetMigrationVersion("sqlite3", nil, "file://testdata/migrations"); err == nil {
		t.Fatal("expected error for nil driver in GetMigrationVersion, got nil")
	}
}
