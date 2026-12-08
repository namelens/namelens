package store

import (
	"testing"

	"github.com/namelens/namelens/internal/config"
	"github.com/stretchr/testify/require"
)

func TestBuildSQLiteDSN(t *testing.T) {
	t.Run("RemoteURLRejected", func(t *testing.T) {
		cfg := config.StoreConfig{
			URL:       "libsql://example.turso.io",
			AuthToken: "token123",
		}

		_, err := buildSQLiteDSN(cfg)
		require.Error(t, err)
	})

	t.Run("RemoteLibsqlPathRejected", func(t *testing.T) {
		cfg := config.StoreConfig{
			Path: "libsql://example.turso.io",
		}

		_, err := buildSQLiteDSN(cfg)
		require.Error(t, err)
	})

	t.Run("PathWithFilePrefix", func(t *testing.T) {
		cfg := config.StoreConfig{Path: "file:./namelens.db"}

		dsn, err := buildSQLiteDSN(cfg)
		require.NoError(t, err)
		require.Equal(t, "file:./namelens.db", dsn)
	})

	t.Run("PathMissing", func(t *testing.T) {
		cfg := config.StoreConfig{}

		_, err := buildSQLiteDSN(cfg)
		require.Error(t, err)
	})

	t.Run("MemoryPath", func(t *testing.T) {
		cfg := config.StoreConfig{Path: ":memory:"}

		dsn, err := buildSQLiteDSN(cfg)
		require.NoError(t, err)
		require.Equal(t, ":memory:", dsn)
	})
}
