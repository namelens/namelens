//go:build cgo

package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/namelens/namelens/internal/config"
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
