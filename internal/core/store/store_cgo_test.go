//go:build cgo

package store

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/namelens/namelens/internal/config"
	"github.com/namelens/namelens/internal/core"
	"github.com/stretchr/testify/require"
)

func TestOpenMemoryStore(t *testing.T) {
	ctx := context.Background()
	for _, driver := range []string{"sqlite", "libsql", ""} {
		t.Run("driver_"+driver, func(t *testing.T) {
			cfg := config.StoreConfig{
				Driver: driver,
				Path:   ":memory:",
			}

			s, err := Open(ctx, cfg)
			require.NoError(t, err)
			require.NotNil(t, s)
			require.Equal(t, "sqlite", s.Driver())
			require.NoError(t, s.Close())
		})
	}
}

func TestOpenPlainPathWithURICharacters(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	literalPath := filepath.Join(dir, "db?_pragma=busy_timeout(1)#frag%20.sqlite")

	s, err := Open(ctx, config.StoreConfig{
		Driver: "sqlite",
		Path:   literalPath,
	})
	require.NoError(t, err)
	defer func() { _ = s.Close() }()

	_, statErr := os.Stat(literalPath)
	require.NoError(t, statErr, "expected literal filename on disk without URI query interpretation")

	var busyTimeout int
	require.NoError(t, s.DB.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout))
	require.GreaterOrEqual(t, busyTimeout, 5000)
}

func TestOpenUppercaseFileURIRemainsReadOnly(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ro.sqlite")

	// Seed a valid SQLite file first.
	rw, err := Open(ctx, config.StoreConfig{Driver: "sqlite", Path: dbPath})
	require.NoError(t, err)
	_, err = rw.DB.ExecContext(ctx, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	require.NoError(t, err)
	require.NoError(t, rw.Close())

	// Uppercase FILE: scheme must canonicalize to file: and enforce mode=ro.
	ro, err := Open(ctx, config.StoreConfig{
		Driver: "sqlite",
		Path:   "FILE:" + dbPath + "?mode=ro",
	})
	require.NoError(t, err)
	defer func() { _ = ro.Close() }()

	_, err = ro.DB.ExecContext(ctx, "INSERT INTO t (id) VALUES (1)")
	require.Error(t, err, "expected write to fail on read-only FILE: URI")
}

func TestConcurrentOpenAndMigrate(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "concurrent.db")

	const workers = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Open(ctx, config.StoreConfig{
				Driver: "sqlite",
				Path:   dbPath,
			})
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = s.Close() }()

			if err := s.Migrate(ctx); err != nil {
				errs <- err
				return
			}
		}()
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err, "concurrent Open+Migrate must not fail with SQLITE_BUSY / 261")
	}
}

func TestConcurrentLegacyMigrateAddsMessageColumn(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	// Seed a legacy check_cache table without the message column.
	seed, err := Open(ctx, config.StoreConfig{Driver: "sqlite", Path: dbPath})
	require.NoError(t, err)
	_, err = seed.DB.ExecContext(ctx, `CREATE TABLE check_cache (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		check_type TEXT NOT NULL,
		tld TEXT,
		available INTEGER,
		status_code INTEGER,
		extra_data TEXT,
		checked_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		UNIQUE(name, check_type, tld)
	);`)
	require.NoError(t, err)
	require.NoError(t, seed.Close())

	const workers = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Open(ctx, config.StoreConfig{Driver: "sqlite", Path: dbPath})
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = s.Close() }()
			if err := s.Migrate(ctx); err != nil {
				errs <- err
			}
		}()
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err, "concurrent legacy Migrate must not fail on duplicate column or SQLITE_BUSY")
	}

	verify, err := Open(ctx, config.StoreConfig{Driver: "sqlite", Path: dbPath})
	require.NoError(t, err)
	defer func() { _ = verify.Close() }()
	exists, err := verify.hasColumn(ctx, "check_cache", "message")
	require.NoError(t, err)
	require.True(t, exists)
}

func TestGetCachedResultPopulatesRequestedAt(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, config.StoreConfig{Driver: "sqlite", Path: ":memory:"})
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	require.NoError(t, s.Migrate(ctx))

	err = s.SetCachedResult(ctx, "example-crate", &core.CheckResult{
		Name:       "example-crate",
		CheckType:  core.CheckTypeCargo,
		Available:  core.AvailabilityAvailable,
		StatusCode: 404,
		Message:    "crate not found",
	}, 5*time.Minute)
	require.NoError(t, err)

	got, err := s.GetCachedResult(ctx, "example-crate", core.CheckTypeCargo, "")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.True(t, got.Provenance.FromCache)
	require.False(t, got.Provenance.RequestedAt.IsZero(), "cached provenance RequestedAt should be populated")
	require.False(t, got.Provenance.ResolvedAt.IsZero(), "cached provenance ResolvedAt should be populated")
	require.False(t, got.Provenance.RequestedAt.Before(got.Provenance.ResolvedAt), "RequestedAt should be at or after cached ResolvedAt")
}
