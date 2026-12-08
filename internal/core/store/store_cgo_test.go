//go:build cgo

package store

import (
	"context"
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
