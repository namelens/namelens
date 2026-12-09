package cmd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/namelens/namelens/internal/server"
)

func TestValidateServeAuthPolicy(t *testing.T) {
	require.NoError(t, validateServeAuthPolicy("localhost", "", false))
	require.NoError(t, validateServeAuthPolicy("127.0.0.1", "", false))
	require.NoError(t, validateServeAuthPolicy("::1", "", false))
	require.NoError(t, validateServeAuthPolicy("[::1]", "", false))

	// Non-loopback without API key and without explicit opt-in must fail closed.
	require.Error(t, validateServeAuthPolicy("0.0.0.0", "", false))
	require.Error(t, validateServeAuthPolicy("", "", false))
	require.Error(t, validateServeAuthPolicy("100.64.0.1", "", false))

	// Non-loopback with API key or explicit --allow-unauthenticated succeeds.
	require.NoError(t, validateServeAuthPolicy("0.0.0.0", "nlcp_test", false))
	require.NoError(t, validateServeAuthPolicy("0.0.0.0", "", true))
	require.NoError(t, validateServeAuthPolicy("100.64.0.1", "", true))
}

func TestResolveServerWriteTimeout(t *testing.T) {
	d, err := resolveServerWriteTimeout("")
	require.NoError(t, err)
	require.Equal(t, server.DefaultWriteTimeout, d)

	d, err = resolveServerWriteTimeout("300s")
	require.NoError(t, err)
	require.Equal(t, 300*time.Second, d)

	_, err = resolveServerWriteTimeout("0s")
	require.Error(t, err)

	_, err = resolveServerWriteTimeout("-5s")
	require.Error(t, err)

	_, err = resolveServerWriteTimeout("not-a-duration")
	require.Error(t, err)
}

func TestParseTruthyEnv(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE", "yes", "on", " True "} {
		require.True(t, parseTruthyEnv(v), "expected true for %q", v)
	}
	for _, v := range []string{"", "0", "false", "no", "off", "random"} {
		require.False(t, parseTruthyEnv(v), "expected false for %q", v)
	}
}
