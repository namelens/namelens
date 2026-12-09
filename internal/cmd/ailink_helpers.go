package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fulmenhq/gofulmen/pathfinder"
	"github.com/fulmenhq/gofulmen/schema"
	"github.com/namelens/namelens/internal/ailink"
	"github.com/namelens/namelens/internal/ailink/prompt"
	"github.com/namelens/namelens/internal/config"
)

func buildPromptRegistry(cfg *config.Config) (prompt.Registry, error) {
	defaults, err := prompt.LoadDefaults()
	if err != nil {
		return nil, err
	}

	merged := make(map[string]*prompt.Prompt, len(defaults))
	for _, p := range defaults {
		if p == nil {
			continue
		}
		merged[p.Config.Slug] = p
	}

	if cfg != nil {
		dir := strings.TrimSpace(cfg.AILink.PromptsDir)
		if dir != "" {
			overrides, err := prompt.LoadFromDir(dir)
			if err != nil {
				return nil, err
			}
			for _, p := range overrides {
				if p == nil {
					continue
				}
				merged[p.Config.Slug] = p
			}
		}
	}

	prompts := make([]*prompt.Prompt, 0, len(merged))
	for _, p := range merged {
		prompts = append(prompts, p)
	}
	return prompt.NewRegistry(prompts)
}

func buildSchemaCatalog() (*schema.Catalog, error) {
	root, err := findRepoRoot()
	if err == nil {
		return schema.NewCatalog(filepath.Join(root, "schemas")), nil
	}

	// Fallback: use embedded ailink schemas extracted to a temp directory.
	catalog, fallbackErr := ailink.StandaloneSchemaCatalog()
	if fallbackErr != nil {
		return nil, fmt.Errorf("project root not found: %w; embedded fallback failed: %w", err, fallbackErr)
	}
	return catalog, nil
}

func findRepoRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	markers := []string{"go.mod", ".git"}

	// CI-only boundary hint pattern:
	// Treat CI workspace env vars as a boundary hint to prevent escaping container roots.
	isCI := strings.EqualFold(strings.TrimSpace(os.Getenv("GITHUB_ACTIONS")), "true") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("CI")), "true")
	if isCI {
		boundaryKeys := []string{"FULMEN_WORKSPACE_ROOT", "GITHUB_WORKSPACE", "CI_PROJECT_DIR", "WORKSPACE"}
		for _, key := range boundaryKeys {
			boundary := strings.TrimSpace(os.Getenv(key))
			if boundary == "" {
				continue
			}
			boundary = filepath.Clean(boundary)
			if !filepath.IsAbs(boundary) {
				continue
			}
			// #nosec G703 -- CI workspace boundary env var is cleaned, verified absolute, and checked as parent of cwd
			st, err := os.Stat(boundary)
			if err != nil || !st.IsDir() {
				continue
			}
			// Only accept a boundary that contains the start path.
			if rel, err := filepath.Rel(boundary, cwd); err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			rootPath, err := pathfinder.FindRepositoryRoot(cwd, markers,
				pathfinder.WithBoundary(boundary),
				pathfinder.WithMaxDepth(20),
			)
			if err == nil && isNamelensRoot(rootPath) {
				return rootPath, nil
			}
		}
	}

	root, err := pathfinder.FindRepositoryRoot(cwd, markers, pathfinder.WithMaxDepth(10))
	if err != nil {
		return "", fmt.Errorf("project root not found: %w", err)
	}
	if !isNamelensRoot(root) {
		return "", fmt.Errorf("project root %s is not a namelens repository", root)
	}
	return root, nil
}

// isNamelensRoot returns true if the directory contains namelens schema assets.
func isNamelensRoot(root string) bool {
	// #nosec G703 -- root comes from pathfinder.FindRepositoryRoot within bounded cwd/CI workspace
	_, err := os.Stat(filepath.Join(root, "schemas", "ailink", "v0"))
	return err == nil
}
