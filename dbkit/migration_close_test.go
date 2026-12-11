package dbkit

import (
	"errors"
	"go.uber.org/goleak"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4/source"
	"github.com/golang-migrate/migrate/v4/source/file"
)

type errCloseSource struct {
	source.Driver
}

func (s *errCloseSource) Close() error {
	_ = s.Driver.Close()
	return errors.New("simulated source close error")
}

func (s *errCloseSource) Open(url string) (source.Driver, error) {
	f := &file.File{}

	// Unprefix our custom scheme
	pathStr := strings.TrimPrefix(url, "errclosefile://")

	// Open it using the standard file source driver mechanism
	d, err := f.Open("file://" + pathStr)
	if err != nil {
		return nil, err
	}
	return &errCloseSource{Driver: d}, nil
}

func init() {
	source.Register("errclosefile", &errCloseSource{})
}

func getSourceURLs(t *testing.T) (string, string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get wd: %v", err)
	}
	path := filepath.Join(wd, "testdata", "migrations")

	if _, err := os.Stat(path); err != nil {
		path = filepath.Join("testdata", "migrations")
	}

	path = filepath.ToSlash(path)

	// In migrate/v4 the file scheme expects the path string.
	// We want to pass an absolute file URL for local filesystem if possible,
	// but on Windows if we format as file:///C:/path, url.Parse sometimes trips or file.Open treats it weirdly.
	// The standard way migrate handles Windows paths is to just prefix `file://` directly to `C:/path`
	// which parses into Opaque rather than Host/Path, OR use relative paths like `file://./testdata`.
	// For robust testing across OSes, using relative paths is safest to avoid Windows drive letter colon issues.

	// Convert to relative if we are already inside the package dir
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(wd, filepath.FromSlash(path))
		if err == nil {
			path = filepath.ToSlash(rel)
		}
	}

	if !strings.HasPrefix(path, ".") && !filepath.IsAbs(path) {
		path = "./" + path
	}

	// Just prefix file:// to whatever the path is.
	// If it's relative like file://./testdata/migrations it works perfectly on all OS.
	// If it's absolute, Windows path parsing with colon might be tricky, so relative is best.

	// However, if we absolutely must pass absolute Windows path, file:///C:/... is technically correct.
	// We'll stick to relative if possible for safety to avoid url.Parse issues in golang-migrate source/file driver.
	if filepath.IsAbs(path) && runtime.GOOS == "windows" {
		// e.g. C:/path -> file:///C:/path
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
	}

	return "file://" + path, "errclosefile://" + path
}

func TestRunMigrations_CloseErrors(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)
	_, errSourceURL := getSourceURLs(t)

	t.Run("Source close error", func(t *testing.T) {
		rawDB := openDB(t, dbPath)
		defer mustCloseMigration(t, rawDB)
		realDriver := newDriver(t, rawDB)

		err := RunMigrations("sqlite3", realDriver, errSourceURL)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if err.Error() != "simulated source close error" {
			t.Fatalf("expected %q, got %q", "simulated source close error", err.Error())
		}
	})
}

func TestRollbackMigrations_CloseErrors(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)
	sourceURL, errSourceURL := getSourceURLs(t)

	t.Run("Source close error", func(t *testing.T) {
		// Pre-apply migrations for the step to work
		rawDBInit := openDB(t, dbPath)
		defer mustCloseMigration(t, rawDBInit)
		initDriver := newDriver(t, rawDBInit)
		if err := RunMigrations("sqlite3", initDriver, sourceURL); err != nil {
			t.Fatalf("failed to init migrations: %v", err)
		}

		rawDB := openDB(t, dbPath)
		defer mustCloseMigration(t, rawDB)
		realDriver := newDriver(t, rawDB)

		err := RollbackMigrations("sqlite3", realDriver, errSourceURL, 1)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if err.Error() != "simulated source close error" {
			t.Fatalf("expected %q, got %q", "simulated source close error", err.Error())
		}
	})
}

func TestGetMigrationVersion_CloseErrors(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("database/sql.(*DB).connectionOpener"))
	dbPath := newTestMigrationEnv(t)
	_, errSourceURL := getSourceURLs(t)

	t.Run("Source close error", func(t *testing.T) {
		rawDB := openDB(t, dbPath)
		defer mustCloseMigration(t, rawDB)
		realDriver := newDriver(t, rawDB)

		_, err := GetMigrationVersion("sqlite3", realDriver, errSourceURL)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if err.Error() != "simulated source close error" {
			t.Fatalf("expected %q, got %q", "simulated source close error", err.Error())
		}
	})
}
