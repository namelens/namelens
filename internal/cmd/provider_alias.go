package cmd

import (
	"strings"

	"github.com/namelens/namelens/internal/ailink"
)

// providerShortAliases maps ergonomic short provider names to their canonical
// NameLens config instance IDs. Exact keys in cfg.Providers always take
// precedence over these aliases.
var providerShortAliases = map[string]string{
	"xai":       "namelens-xai",
	"openai":    "namelens-openai",
	"anthropic": "namelens-anthropic",
}

// resolveProviderID resolves a CLI --provider value against configured provider
// instances. Exact matches win first; otherwise known short-form aliases
// (xai, openai, anthropic) map to namelens-<slug>.
func resolveProviderID(providers map[string]ailink.ProviderInstanceConfig, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if _, ok := providers[trimmed]; ok {
		return trimmed
	}
	if mapped, ok := providerShortAliases[strings.ToLower(trimmed)]; ok {
		return mapped
	}
	return trimmed
}
