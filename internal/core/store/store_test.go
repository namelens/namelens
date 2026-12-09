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
		for _, p := range []string{"libsql://example.turso.io", "LIBSQL://example.turso.io"} {
			cfg := config.StoreConfig{Path: p}
			_, err := buildSQLiteDSN(cfg)
			require.Error(t, err)
		}
	})

	t.Run("PathWithFilePrefix", func(t *testing.T) {
		cfg := config.StoreConfig{Path: "file:./namelens.db"}

		dsn, err := buildSQLiteDSN(cfg)
		require.NoError(t, err)
		require.Equal(t, "file:./namelens.db", dsn)
	})

	t.Run("FileURIAllowlistedParams", func(t *testing.T) {
		cfg := config.StoreConfig{Path: "file:./namelens.db?cache=shared&mode=rwc"}

		dsn, err := buildSQLiteDSN(cfg)
		require.NoError(t, err)
		require.Equal(t, "file:./namelens.db?cache=shared&mode=rwc", dsn)
	})

	t.Run("FileURICanonicalizesScheme", func(t *testing.T) {
		cfg := config.StoreConfig{Path: "FILE:./namelens.db?mode=ro"}

		dsn, err := buildSQLiteDSN(cfg)
		require.NoError(t, err)
		require.Equal(t, "file:./namelens.db?mode=ro", dsn)
	})

	t.Run("FileURIDisallowedParamsRejected", func(t *testing.T) {
		cases := []string{
			"file:./namelens.db?_pragma=journal_mode(DELETE)",
			"file:./namelens.db?_PRAGMA=busy_timeout(1)",
			"file:./namelens.db?MODE=ro",
			"file:./namelens.db?Cache=shared",
			"file:./namelens.db?unknown_param=1",
			"file:./namelens.db#fragment",
			"file://evil.example/namelens.db",
		}
		for _, c := range cases {
			_, err := buildSQLiteDSN(config.StoreConfig{Path: c})
			require.Error(t, err, "expected error for %s", c)
		}
	})

	t.Run("PlainPathEscapesURIDelimiters", func(t *testing.T) {
		dir := t.TempDir()
		raw := dir + "/my?db&_pragma=foreign_keys(0)#frag%20.sqlite"
		dsn, err := buildSQLiteDSN(config.StoreConfig{Path: raw})
		require.NoError(t, err)
		require.NotContains(t, dsn, "?_pragma")
		require.Contains(t, dsn, "%3F")
		require.Contains(t, dsn, "%23")
		require.Contains(t, dsn, "%2520")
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
