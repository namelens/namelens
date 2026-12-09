package cmd

import (
	"testing"
	"time"

	"github.com/namelens/namelens/internal/ailink"
	"github.com/stretchr/testify/require"
)

func TestIsBootstrapStale(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	maxAge := 30 * 24 * time.Hour

	require.True(t, isBootstrapStale(time.Time{}, now, maxAge), "zero timestamp must be treated as stale")
	require.True(t, isBootstrapStale(now.Add(-61*24*time.Hour), now, maxAge), "61-day-old bootstrap must be stale")
	require.False(t, isBootstrapStale(now.Add(-5*24*time.Hour), now, maxAge), "5-day-old bootstrap must be fresh")
}

func TestFormatConfiguredProvidersRedactsCredentials(t *testing.T) {
	cfg := ailink.Config{
		DefaultProvider: "namelens-xai",
		Providers: map[string]ailink.ProviderInstanceConfig{
			"namelens-xai": {
				Enabled:    true,
				AIProvider: "xai",
				Models:     map[string]string{"default": "grok-4.7"},
				Credentials: []ailink.CredentialConfig{
					{Enabled: true, Label: "default", APIKey: "xai-super-secret-token"},
				},
			},
			"namelens-anthropic": {
				Enabled:    false,
				AIProvider: "anthropic",
				Models:     map[string]string{"default": "claude-sonnet-5-5", "fast": "claude-haiku-5-5"},
			},
		},
	}

	lines := formatConfiguredProviders(cfg)
	require.Len(t, lines, 2)
	require.Equal(t, "provider namelens-anthropic (anthropic, disabled): models: default=claude-sonnet-5-5, fast=claude-haiku-5-5", lines[0])
	require.Equal(t, "provider namelens-xai (xai, enabled) [default]: models: default=grok-4.7", lines[1])
	for _, line := range lines {
		require.NotContains(t, line, "super-secret-token")
	}
}
