package cmd

import (
	"testing"

	"github.com/namelens/namelens/internal/ailink"
	"github.com/stretchr/testify/require"
)

func TestResolveProviderID(t *testing.T) {
	providers := map[string]ailink.ProviderInstanceConfig{
		"namelens-xai":       {Enabled: true},
		"namelens-anthropic": {Enabled: true},
		"namelens-openai":    {Enabled: true},
	}

	require.Equal(t, "namelens-xai", resolveProviderID(providers, "xai"))
	require.Equal(t, "namelens-xai", resolveProviderID(providers, "XAI"))
	require.Equal(t, "namelens-xai", resolveProviderID(providers, "namelens-xai"))
	require.Equal(t, "namelens-anthropic", resolveProviderID(providers, "anthropic"))
	require.Equal(t, "namelens-openai", resolveProviderID(providers, "openai"))
	require.Equal(t, "unknown", resolveProviderID(providers, "unknown"))
	require.Equal(t, "", resolveProviderID(providers, "   "))

	// Exact configured instance key wins over alias mapping.
	custom := map[string]ailink.ProviderInstanceConfig{
		"xai":          {Enabled: true},
		"namelens-xai": {Enabled: true},
	}
	require.Equal(t, "xai", resolveProviderID(custom, "xai"))
}

func TestProviderOverrideAcceptsShortAliases(t *testing.T) {
	cfg := ailink.Config{
		DefaultProvider: "namelens-xai",
		Providers: map[string]ailink.ProviderInstanceConfig{
			"namelens-xai":       {Enabled: true},
			"namelens-anthropic": {Enabled: true},
		},
	}

	outGen, err := applyGenerateProviderOverride(cfg, "name-alternatives", "anthropic")
	require.NoError(t, err)
	require.Equal(t, "namelens-anthropic", outGen.Routing["name-alternatives"])

	outCheck, err := applyCheckProviderOverride(cfg, "xai")
	require.NoError(t, err)
	require.Equal(t, "namelens-xai", outCheck.DefaultProvider)

	_, err = applyCheckProviderOverride(cfg, "unknown")
	require.Error(t, err)
	require.Contains(t, err.Error(), `unknown provider "unknown"`)
}
