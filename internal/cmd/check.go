package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"github.com/namelens/namelens/internal/ailink"
	"github.com/namelens/namelens/internal/config"
	"github.com/namelens/namelens/internal/core"
	"github.com/namelens/namelens/internal/core/checker"
	"github.com/namelens/namelens/internal/core/engine"
	"github.com/namelens/namelens/internal/core/store"
	"github.com/namelens/namelens/internal/observability"
	"github.com/namelens/namelens/internal/output"
)

var checkCmd = &cobra.Command{
	Use:   "check <name> [<name>...]",
	Short: "Check name availability",
	Long:  "Check if a name is available across domains, registries, and handles",
	Args:  cobra.ArbitraryArgs,
	RunE:  runCheck,
}

func init() {
	rootCmd.AddCommand(checkCmd)

	checkCmd.Flags().StringSlice("tlds", []string{"com", "dev", "io", "app"}, "TLDs to check")
	checkCmd.Flags().StringSlice("registries", []string{"npm", "pypi", "cargo"}, "Registries to check (npm, pypi, cargo)")
	checkCmd.Flags().StringSlice("handles", []string{"github"}, "Handles to check (github)")
	checkCmd.Flags().String("profile", "", "Use predefined profile")
	checkCmd.Flags().String("names-file", "", "Read names from file (one per line) or '-' for stdin")
	checkCmd.Flags().String("output-format", "table", "Output format: table, json, markdown")
	checkCmd.Flags().String("out", "", "Write output to a file (default stdout)")
	checkCmd.Flags().String("out-dir", "", "Write per-name outputs to a directory")
	checkCmd.Flags().Bool("no-cache", false, "Skip cache lookup")
	checkCmd.Flags().Int("concurrency", 3, "Concurrent checks across names")
	checkCmd.Flags().Bool("expert", false, "Include expert search backend")
	checkCmd.Flags().Bool("expert-bulk", false, "Run one expert request for multiple names (best for shortlists)")
	checkCmd.Flags().Int("expert-bulk-limit", 10, "Max names allowed with --expert-bulk")
	checkCmd.Flags().Int("expert-bulk-fallback-limit", 1, "Max per-name expert fallbacks when bulk response is missing items")
	checkCmd.Flags().String("expert-depth", "quick", "Expert search depth: quick, deep")
	checkCmd.Flags().String("expert-model", "", "Expert model override")
	checkCmd.Flags().String("expert-prompt", "", "Expert prompt slug (defaults to config)")
	checkCmd.Flags().String("provider", "", "Override provider for this run (must match an ailink.providers key)")
	checkCmd.Flags().Bool("phonetics", false, "Analyze pronunciation and typeability")
	checkCmd.Flags().Bool("suitability", false, "Analyze cultural appropriateness")
	checkCmd.Flags().StringSlice("locales", nil, "Locales to analyze (comma-separated)")
	checkCmd.Flags().StringSlice("keyboards", nil, "Keyboard layouts for typeability analysis")
	checkCmd.Flags().String("sensitivity", "", "Suitability sensitivity: minimal, standard, strict")
	checkCmd.Flags().Duration("timeout", 0, "Per-call ailink timeout for expert/phonetics/suitability (e.g. 180s, 3m); overrides ailink.default_timeout from config. 0 = use config default.")
}

func runCheck(cmd *cobra.Command, args []string) error {
	namesFile, err := cmd.Flags().GetString("names-file")
	if err != nil {
		return err
	}
	names, err := resolveNames(args, namesFile)
	if err != nil {
		return err
	}

	tlds, err := cmd.Flags().GetStringSlice("tlds")
	if err != nil {
		return err
	}

	registries, err := cmd.Flags().GetStringSlice("registries")
	if err != nil {
		return err
	}

	handles, err := cmd.Flags().GetStringSlice("handles")
	if err != nil {
		return err
	}

	profileName, err := cmd.Flags().GetString("profile")
	if err != nil {
		return err
	}

	noCache, err := cmd.Flags().GetBool("no-cache")
	if err != nil {
		return err
	}
	concurrency, err := cmd.Flags().GetInt("concurrency")
	if err != nil {
		return err
	}
	if concurrency < 1 {
		return errors.New("concurrency must be at least 1")
	}
	expertEnabled, err := cmd.Flags().GetBool("expert")
	if err != nil {
		return err
	}
	expertDepth, err := cmd.Flags().GetString("expert-depth")
	if err != nil {
		return err
	}
	expertModel, err := cmd.Flags().GetString("expert-model")
	if err != nil {
		return err
	}
	expertPrompt, err := cmd.Flags().GetString("expert-prompt")
	if err != nil {
		return err
	}
	expertBulk, err := cmd.Flags().GetBool("expert-bulk")
	if err != nil {
		return err
	}
	expertBulkLimit, err := cmd.Flags().GetInt("expert-bulk-limit")
	if err != nil {
		return err
	}
	expertBulkFallbackLimit, err := cmd.Flags().GetInt("expert-bulk-fallback-limit")
	if err != nil {
		return err
	}
	if expertBulkFallbackLimit < 0 {
		return errors.New("expert-bulk-fallback-limit must be 0 or greater")
	}
	phoneticsEnabled, err := cmd.Flags().GetBool("phonetics")
	if err != nil {
		return err
	}
	suitabilityEnabled, err := cmd.Flags().GetBool("suitability")
	if err != nil {
		return err
	}
	localesRaw, err := cmd.Flags().GetStringSlice("locales")
	if err != nil {
		return err
	}
	keyboardsRaw, err := cmd.Flags().GetStringSlice("keyboards")
	if err != nil {
		return err
	}
	sensitivity, err := cmd.Flags().GetString("sensitivity")
	if err != nil {
		return err
	}
	providerOverride, err := cmd.Flags().GetString("provider")
	if err != nil {
		return err
	}
	timeoutFlag, err := cmd.Flags().GetDuration("timeout")
	if err != nil {
		return err
	}
	timeoutSec := timeoutFlagToSec(timeoutFlag)

	ctx := cmd.Context()
	startedAt := time.Now()
	store, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer store.Close() // nolint:errcheck // best-effort cleanup; errors logged internally

	cfg := config.GetConfig()
	if cfg == nil {
		return errors.New("config not loaded")
	}

	if strings.TrimSpace(providerOverride) != "" {
		ailinkCfg, err := applyCheckProviderOverride(cfg.AILink, providerOverride)
		if err != nil {
			return err
		}
		cfg.AILink = ailinkCfg
	}

	// Show guidance about AI backend if not configured
	showExpertGuidanceWarning(cfg.AILink, nil)

	profile, err := resolveProfile(ctx, store, profileName, tlds, registries, handles)
	if err != nil {
		return err
	}
	if strings.TrimSpace(profileName) != "" {
		profile = applyProfileTargetOverrides(
			profile,
			tlds,
			registries,
			handles,
			cmd.Flags().Changed("tlds"),
			cmd.Flags().Changed("registries"),
			cmd.Flags().Changed("handles"),
		)
	}
	if len(profile.TLDs) == 0 && len(profile.Registries) == 0 && len(profile.Handles) == 0 {
		return errors.New("at least one check target is required")
	}

	orchestrator := buildOrchestrator(cfg, store, !noCache)

	locales := normalizeInputList(localesRaw)
	keyboards := normalizeInputList(keyboardsRaw)

	var (
		bulkAttempted    bool
		bulkExpertByName map[string]*ailink.SearchResponse
		bulkFatalErr     *ailink.SearchError
		fallbackMu       sync.Mutex
		fallbackExecMu   sync.Mutex
		fallbackRemain   = expertBulkFallbackLimit
		fallbackSeq      int // Tracks ordering for staggered backoff after bulk.
		bulkCompletedAt  time.Time
	)
	if (expertEnabled || cfg.Expert.Enabled) && expertBulk && len(names) > 1 {
		bulkAttempted = true
		if expertBulkLimit <= 0 {
			expertBulkLimit = 10
		}
		if len(names) > expertBulkLimit {
			return fmt.Errorf("--expert-bulk supports up to %d names (got %d)", expertBulkLimit, len(names))
		}
		bulkExpertByName, bulkFatalErr = runExpertBulk(ctx, cfg, store, names, expertDepth, expertModel, expertPrompt, timeoutSec, !noCache)
		if bulkExpertByName == nil {
			bulkExpertByName = map[string]*ailink.SearchResponse{}
		}
		if bulkFatalErr != nil {
			observability.CLILogger.Warn("Expert bulk request failed",
				zap.String("code", bulkFatalErr.Code),
				zap.String("message", bulkFatalErr.Message),
				zap.Int("names", len(names)),
			)
		}
		bulkCompletedAt = time.Now()
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type checkJob struct {
		index int
		name  string
	}

	batches := make([]*core.BatchResult, len(names))
	jobs := make(chan checkJob)

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	setErr := func(err error) {
		if err == nil {
			return
		}
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	worker := func() {
		defer wg.Done()
		for job := range jobs {
			if ctx.Err() != nil {
				return
			}

			name := job.name
			results, err := orchestrator.Check(ctx, name, profile)
			if err != nil {
				setErr(err)
				return
			}

			var (
				expertResult    *ailink.SearchResponse
				expertError     *ailink.SearchError
				phoneticsResult json.RawMessage
				phoneticsError  *ailink.SearchError
				suitabilityRaw  json.RawMessage
				suitabilityErr  *ailink.SearchError
			)
			if expertEnabled || cfg.Expert.Enabled {
				if expertBulk && bulkAttempted {
					expertResult = bulkExpertByName[expertBulkKey(name)]
					if expertResult == nil {
						fallbackMu.Lock()
						canFallback := fallbackRemain > 0
						if canFallback {
							fallbackRemain--
						}
						fallbackMu.Unlock()

						if canFallback {
							// Queue fallback requests into a serialized lane with post-bulk cooldown.
							fallbackMu.Lock()
							seq := fallbackSeq
							fallbackSeq++
							fallbackMu.Unlock()

							targetStart := bulkCompletedAt.Add(expertBulkFallbackInitialCooldown + time.Duration(seq)*expertBulkFallbackSpacing)
							if delay := time.Until(targetStart); delay > 0 {
								observability.CLILogger.Info("Expert fallback scheduled",
									zap.String("name", name),
									zap.Int("fallback_seq", seq),
									zap.Duration("delay", delay),
								)
							}

							if cancelErr := waitForFallbackSlot(ctx, targetStart); cancelErr != nil {
								// Tag the slot with the cancel error and fall
								// through to summarizeResults so every requested
								// name still gets a populated batches[job.index].
								expertError = cancelErr
							} else {
								fallbackExecMu.Lock()
								expertResult, expertError = runExpertWithRetry(ctx, cfg, store, name, expertDepth, expertModel, expertPrompt, timeoutSec, !noCache)
								fallbackExecMu.Unlock()
								if expertError != nil {
									observability.CLILogger.Warn("Expert fallback failed",
										zap.String("name", name),
										zap.String("code", expertError.Code),
										zap.String("message", expertError.Message),
									)
								}
							}
						} else {
							if bulkFatalErr != nil {
								expertError = bulkFatalErr
							} else {
								expertError = &ailink.SearchError{Code: "AILINK_BULK_MISSING_ITEM", Message: "expert bulk response missing item for name"}
							}
						}
					}
				} else {
					expertResult, expertError = runExpert(ctx, cfg, store, name, expertDepth, expertModel, expertPrompt, timeoutSec, !noCache)
				}
			}
			if phoneticsEnabled {
				vars := map[string]string{"name": name}
				if len(locales) > 0 {
					vars["locales"] = strings.Join(locales, ", ")
				}
				if len(keyboards) > 0 {
					vars["keyboards"] = strings.Join(keyboards, ", ")
				}
				phoneticsResult, phoneticsError = runAnalysis(ctx, cfg, store, "name-phonetics", name, expertDepth, expertModel, vars, timeoutSec, !noCache)
			}
			if suitabilityEnabled {
				vars := map[string]string{"name": name}
				if len(locales) > 0 {
					vars["locales"] = strings.Join(locales, ", ")
				}
				if trimmed := strings.TrimSpace(sensitivity); trimmed != "" {
					vars["sensitivity_level"] = trimmed
				}
				suitabilityRaw, suitabilityErr = runAnalysis(ctx, cfg, store, "name-suitability", name, expertDepth, expertModel, vars, timeoutSec, !noCache)
			}

			batches[job.index] = summarizeResults(name, results, expertResult, expertError, phoneticsResult, phoneticsError, suitabilityRaw, suitabilityErr)
		}
	}

	if concurrency > len(names) {
		concurrency = len(names)
	}
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go worker()
	}

enqueue:
	for i, name := range names {
		select {
		case <-ctx.Done():
			break enqueue
		case jobs <- checkJob{index: i, name: name}:
		}
	}
	close(jobs)
	wg.Wait()

	if firstErr != nil {
		return firstErr
	}

	format, err := resolveOutputFormat(cmd)
	if err != nil {
		return err
	}
	outPath, outDir, err := resolveOutputTargets(cmd)
	if err != nil {
		return err
	}

	var rendered string
	if len(batches) == 1 {
		rendered, err = output.NewFormatter(format).FormatBatch(batches[0])
	} else {
		rendered, err = output.FormatBatchList(format, batches)
	}
	if err != nil {
		return err
	}

	ext := outputExtension(format)
	if outDir != "" {
		outDir, err := ensureOutDir(outDir)
		if err != nil {
			return err
		}

		indexRendered := rendered
		if len(batches) == 1 {
			indexRendered, err = output.FormatBatchList(format, batches)
			if err != nil {
				return err
			}
		}

		indexPath := filepath.Join(outDir, fmt.Sprintf("check.index.%s", ext))
		indexSink, err := openSink(indexPath)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprint(indexSink.writer, indexRendered); err != nil {
			_ = indexSink.close()
			return err
		}
		if err := indexSink.close(); err != nil {
			return err
		}

		formatter := output.NewFormatter(format)
		for _, batch := range batches {
			if batch == nil {
				continue
			}
			fileName := sanitizeFilename(batch.Name)
			path := filepath.Join(outDir, fmt.Sprintf("%s.check.%s", fileName, ext))
			sink, err := openSink(path)
			if err != nil {
				return err
			}

			var content string
			if format == output.FormatJSON {
				payload, err := json.MarshalIndent(batch, "", "  ")
				if err != nil {
					_ = sink.close()
					return err
				}
				content = string(payload)
			} else {
				content, err = formatter.FormatBatch(batch)
				if err != nil {
					_ = sink.close()
					return err
				}
			}

			if strings.TrimSpace(content) != "" {
				if _, err := fmt.Fprint(sink.writer, content); err != nil {
					_ = sink.close()
					return err
				}
			}
			if err := sink.close(); err != nil {
				return err
			}
		}
	} else {
		sink, err := openSink(outPath)
		if err != nil {
			return err
		}
		if strings.TrimSpace(rendered) != "" {
			if !strings.HasSuffix(rendered, "\n") {
				rendered += "\n"
			}
			if _, err := fmt.Fprint(sink.writer, rendered); err != nil {
				_ = sink.close()
				return err
			}
		}
		if err := sink.close(); err != nil {
			return err
		}
		if format != output.FormatJSON && (outPath == "" || outPath == "-") {
			totalCount := 0
			for _, batch := range batches {
				if batch == nil {
					continue
				}
				totalCount += batch.Total
			}
			logThroughput(totalCount, startedAt)

			// Show tip about --expert if AI is configured but not used
			showExpertTip(cfg.AILink, expertEnabled || cfg.Expert.Enabled, nil)
		}
	}

	return nil
}

// applyCheckProviderOverride redirects all AILink resolution for this run to
// the supplied provider by overriding default_provider and clearing routing
// entries so role-routed prompts also follow the override. Errors when the
// provider key is unknown or disabled.
func applyCheckProviderOverride(cfg ailink.Config, providerID string) (ailink.Config, error) {
	providerID = resolveProviderID(cfg.Providers, providerID)
	if providerID == "" {
		return cfg, nil
	}
	providerCfg, ok := cfg.Providers[providerID]
	if !ok {
		return cfg, fmt.Errorf("unknown provider %q (valid: %s)", providerID, strings.Join(configuredProviderIDs(cfg.Providers), ", "))
	}
	if !providerCfg.Enabled {
		return cfg, fmt.Errorf("provider %q is disabled", providerID)
	}
	out := cfg
	out.DefaultProvider = providerID
	out.Routing = cloneRoutingMap(cfg.Routing)
	for role := range out.Routing {
		out.Routing[role] = providerID
	}
	return out, nil
}

func validateName(name string) error {
	if len(name) < 1 || len(name) > 63 {
		return errors.New("name must be 1-63 characters")
	}

	matched, err := regexp.MatchString(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`, name)
	if err != nil {
		return fmt.Errorf("name validation failed: %w", err)
	}
	if !matched {
		return errors.New("name must be lowercase alphanumeric with optional hyphens")
	}

	return nil
}

func normalizeTLDs(values []string) []string {
	seen := make(map[string]struct{})
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			tld := strings.ToLower(strings.TrimSpace(part))
			tld = strings.TrimPrefix(tld, ".")
			if tld == "" {
				continue
			}
			seen[tld] = struct{}{}
		}
	}

	result := make([]string, 0, len(seen))
	for tld := range seen {
		result = append(result, tld)
	}
	if len(result) == 0 {
		return nil
	}

	sort.Strings(result)
	return result
}

func resolveGitHubToken() string {
	if token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); token != "" {
		return token
	}
	return strings.TrimSpace(os.Getenv("NAMELENS_GITHUB_TOKEN"))
}

func logThroughput(count int, startedAt time.Time) {
	if count <= 0 {
		return
	}
	elapsed := time.Since(startedAt)
	if elapsed <= 0 {
		return
	}
	rate := float64(count) / elapsed.Seconds()
	observability.CLILogger.Info(
		"Check throughput",
		zap.Int("checks", count),
		zap.Duration("elapsed", elapsed),
		zap.Float64("rate_per_sec", rate),
	)
}

func buildOrchestrator(cfg *config.Config, store *store.Store, useCache bool) *engine.Orchestrator {
	limiter := &engine.RateLimiter{Store: store}
	limiter.ApplyOverrides(cfg.RateLimits)
	limiter.ApplySafetyMargin(cfg.RateLimitMargin)

	cachePolicy := checker.CachePolicy{
		AvailableTTL: cfg.Cache.AvailableTTL,
		TakenTTL:     cfg.Cache.TakenTTL,
		ErrorTTL:     cfg.Cache.ErrorTTL,
	}

	domainChecker := &checker.DomainChecker{
		Store:       store,
		ToolVersion: versionInfo.Version,
		Limiter:     limiter,
		CachePolicy: cachePolicy,
		UseCache:    useCache,
		WhoisCfg: checker.WhoisFallbackConfig{
			Enabled:           cfg.Domain.WhoisFallback.Enabled,
			TLDs:              cfg.Domain.WhoisFallback.TLDs,
			RequireExplicit:   cfg.Domain.WhoisFallback.RequireExplicit,
			CacheTTL:          cfg.Domain.WhoisFallback.CacheTTL,
			Timeout:           cfg.Domain.WhoisFallback.Timeout,
			Servers:           cfg.Domain.WhoisFallback.Servers,
			AvailablePatterns: cfg.Domain.WhoisFallback.AvailablePatterns,
			TakenPatterns:     cfg.Domain.WhoisFallback.TakenPatterns,
		},
		DNSCfg: checker.DNSFallbackConfig{
			Enabled:  cfg.Domain.DNSFallback.Enabled,
			CacheTTL: cfg.Domain.DNSFallback.CacheTTL,
			Timeout:  cfg.Domain.DNSFallback.Timeout,
		},
	}
	npmChecker := &checker.NPMChecker{
		Store:       store,
		ToolVersion: versionInfo.Version,
		Limiter:     limiter,
		CachePolicy: cachePolicy,
		UseCache:    useCache,
	}
	pypiChecker := &checker.PyPIChecker{
		Store:       store,
		ToolVersion: versionInfo.Version,
		Limiter:     limiter,
		CachePolicy: cachePolicy,
		UseCache:    useCache,
	}
	cargoChecker := &checker.CargoChecker{
		Store:       store,
		ToolVersion: versionInfo.Version,
		Limiter:     limiter,
		CachePolicy: cachePolicy,
		UseCache:    useCache,
	}
	githubChecker := &checker.GitHubChecker{
		Store:       store,
		ToolVersion: versionInfo.Version,
		Limiter:     limiter,
		Token:       resolveGitHubToken(),
		CachePolicy: cachePolicy,
		UseCache:    useCache,
	}

	return &engine.Orchestrator{
		Checkers: map[core.CheckType]engine.Checker{
			core.CheckTypeDomain: domainChecker,
		},
		RegistryCheckers: map[string]engine.Checker{
			"npm":   npmChecker,
			"pypi":  pypiChecker,
			"cargo": cargoChecker,
		},
		HandleCheckers: map[string]engine.Checker{
			"github": githubChecker,
		},
	}
}

func summarizeResults(name string, results []*core.CheckResult, expert *ailink.SearchResponse, expertErr *ailink.SearchError, phonetics json.RawMessage, phoneticsErr *ailink.SearchError, suitability json.RawMessage, suitabilityErr *ailink.SearchError) *core.BatchResult {
	canonicalName := canonicalBatchName(name, results)
	total := 0
	score := 0
	unknown := 0
	for _, result := range results {
		if result == nil {
			continue
		}
		// Count unknown/unsupported separately - they shouldn't affect the score denominator
		if result.Available == core.AvailabilityUnknown || result.Available == core.AvailabilityUnsupported {
			unknown++
			continue
		}
		total++
		if result.Available == core.AvailabilityAvailable {
			score++
		}
	}

	return &core.BatchResult{
		Name:             canonicalName,
		Results:          results,
		Score:            score,
		Total:            total,
		Unknown:          unknown,
		CompletedAt:      time.Now().UTC(),
		AILink:           expert,
		AILinkError:      expertErr,
		Expert:           core.NewExpertDigest(canonicalName, results, expert, expertErr),
		Phonetics:        phonetics,
		PhoneticsError:   phoneticsErr,
		Suitability:      suitability,
		SuitabilityError: suitabilityErr,
	}
}

func canonicalBatchName(name string, results []*core.CheckResult) string {
	normalized := strings.ToLower(strings.TrimSpace(name))
	inferred := inferredBatchName(results)

	switch {
	case normalized == "":
		return inferred
	case inferred == "":
		return normalized
	case normalized == inferred:
		return normalized
	case batchNameAppearsInResults(normalized, results):
		return normalized
	default:
		return inferred
	}
}

func batchNameAppearsInResults(name string, results []*core.CheckResult) bool {
	for _, result := range results {
		if resultNameCandidate(result) == name {
			return true
		}
	}
	return false
}

func inferredBatchName(results []*core.CheckResult) string {
	counts := make(map[string]int)
	order := make([]string, 0, len(results))
	for _, result := range results {
		candidate := resultNameCandidate(result)
		if candidate == "" {
			continue
		}
		if _, exists := counts[candidate]; !exists {
			order = append(order, candidate)
		}
		counts[candidate]++
	}

	best := ""
	bestCount := 0
	for _, candidate := range order {
		if count := counts[candidate]; count > bestCount {
			best = candidate
			bestCount = count
		}
	}
	return best
}

func resultNameCandidate(result *core.CheckResult) string {
	if result == nil {
		return ""
	}

	name := strings.ToLower(strings.TrimSpace(result.Name))
	if name == "" {
		return ""
	}

	if result.CheckType == core.CheckTypeGitHub {
		name = strings.TrimPrefix(name, "@")
	}

	if result.CheckType == core.CheckTypeDomain {
		tld := strings.ToLower(strings.TrimSpace(result.TLD))
		if tld != "" {
			suffix := "." + tld
			if strings.HasSuffix(name, suffix) && len(name) > len(suffix) {
				return strings.TrimSuffix(name, suffix)
			}
		}
		if label, _, ok := strings.Cut(name, "."); ok && label != "" {
			return label
		}
	}

	return name
}

func runExpert(ctx context.Context, cfg *config.Config, store *store.Store, name, depth, modelOverride, promptOverride string, timeoutSec int, useCache bool) (*ailink.SearchResponse, *ailink.SearchError) {
	if cfg == nil {
		return nil, &ailink.SearchError{Code: "AILINK_DISABLED", Message: "config not loaded"}
	}

	promptSlug := strings.TrimSpace(promptOverride)
	if promptSlug == "" {
		promptSlug = strings.TrimSpace(cfg.Expert.DefaultPrompt)
	}
	if promptSlug == "" {
		promptSlug = "name-availability"
	}

	depth = strings.ToLower(strings.TrimSpace(depth))
	if depth == "" {
		depth = "quick"
	}

	registry, err := buildPromptRegistry(cfg)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to load prompts", Details: err.Error()}
	}
	promptDef, err := registry.Get(promptSlug)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_PROMPT_NOT_FOUND", Message: err.Error()}
	}

	providers := ailink.NewRegistry(cfg.AILink)
	role := strings.TrimSpace(cfg.Expert.Role)
	if role == "" {
		role = promptSlug
	}

	resolved, err := providers.Resolve(role, promptDef, modelOverride)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to resolve provider", Details: err.Error()}
	}
	if strings.TrimSpace(resolved.Credential.APIKey) == "" {
		return nil, &ailink.SearchError{Code: "AILINK_NO_API_KEY", Message: "provider api key not configured", Details: resolved.ProviderID}
	}

	cacheTTL := cfg.AILink.CacheTTL
	if useCache && store != nil && cacheTTL > 0 {
		entry, err := store.GetExpertCache(ctx, name, promptSlug, resolved.Model, resolved.BaseURL, depth)
		if err != nil {
			observability.CLILogger.Warn("Expert cache lookup failed", zap.Error(err))
		} else if entry != nil {
			response, err := decodeCachedExpert(entry.ResponseJSON)
			if err == nil {
				return response, nil
			}
			observability.CLILogger.Warn("Expert cache decode failed", zap.Error(err))
		}
	}

	catalog, err := buildSchemaCatalog()
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to load schemas", Details: err.Error()}
	}

	service := &ailink.Service{
		Providers: providers,
		Registry:  registry,
		Catalog:   catalog,
	}

	response, err := service.Search(ctx, ailink.SearchRequest{
		Role:       role,
		Name:       name,
		PromptSlug: promptSlug,
		Depth:      depth,
		Model:      modelOverride,
		UseTools:   true,
		TimeoutSec: timeoutSec,
	})
	if err != nil {
		return nil, mapExpertError(err)
	}

	if response.Partial {
		observability.CLILogger.Warn("Expert search returned partial results; skipping cache",
			zap.String("name", name),
			zap.Strings("warnings", response.Warnings))
	} else if useCache && store != nil && cacheTTL > 0 {
		raw := strings.TrimSpace(string(response.Raw))
		if raw == "" {
			payload, err := json.Marshal(response)
			if err == nil {
				raw = string(payload)
			}
		}
		if raw != "" {
			if err := store.SetExpertCache(ctx, name, promptSlug, resolved.Model, resolved.BaseURL, depth, raw, cacheTTL); err != nil {
				observability.CLILogger.Warn("Expert cache write failed", zap.Error(err))
			}
		}
	}

	return response, nil
}

const (
	expertRateLimitMaxAttempts        = 3
	expertRateLimitBaseBackoff        = 2 * time.Second
	expertRateLimitMaxBackoff         = 8 * time.Second
	expertRateLimitJitterWindow       = 600 * time.Millisecond
	expertBulkFallbackInitialCooldown = 2 * time.Second
	expertBulkFallbackSpacing         = 1500 * time.Millisecond
)

// runExpertWithRetry wraps runExpert with a single retry on rate-limit (429) errors.
// This handles the burst pattern where fallback requests fire immediately after a bulk request.
func runExpertWithRetry(ctx context.Context, cfg *config.Config, store *store.Store, name, depth, modelOverride, promptOverride string, timeoutSec int, useCache bool) (*ailink.SearchResponse, *ailink.SearchError) {
	for attempt := 1; attempt <= expertRateLimitMaxAttempts; attempt++ {
		resp, searchErr := runExpert(ctx, cfg, store, name, depth, modelOverride, promptOverride, timeoutSec, useCache)
		if searchErr == nil || searchErr.Code != "AILINK_PROVIDER_RATE_LIMIT" {
			return resp, searchErr
		}
		if attempt == expertRateLimitMaxAttempts {
			observability.CLILogger.Warn("Expert fallback exhausted rate-limit retries",
				zap.String("name", name),
				zap.Int("attempts", attempt),
			)
			return resp, searchErr
		}

		delay := rateLimitRetryDelay(name, attempt)
		observability.CLILogger.Warn("Expert fallback rate-limited; retrying",
			zap.String("name", name),
			zap.Int("attempt", attempt),
			zap.Int("max_attempts", expertRateLimitMaxAttempts),
			zap.Duration("backoff", delay),
		)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return resp, searchErr
		}
	}
	return nil, &ailink.SearchError{Code: "AILINK_PROVIDER_ERROR", Message: "provider request failed"}
}

func rateLimitRetryDelay(name string, attempt int) time.Duration {
	backoff := expertRateLimitBaseBackoff * (1 << (attempt - 1))
	if backoff > expertRateLimitMaxBackoff {
		backoff = expertRateLimitMaxBackoff
	}
	seed := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", name, attempt)))
	jitter := time.Duration(seed[0]) * expertRateLimitJitterWindow / 255
	return backoff + jitter
}

func runExpertBulk(ctx context.Context, cfg *config.Config, store *store.Store, names []string, depth, modelOverride, promptOverride string, timeoutSec int, useCache bool) (map[string]*ailink.SearchResponse, *ailink.SearchError) {
	if cfg == nil {
		return nil, &ailink.SearchError{Code: "AILINK_DISABLED", Message: "config not loaded"}
	}

	promptSlug := strings.TrimSpace(promptOverride)
	if promptSlug == "" {
		promptSlug = "name-availability-bulk"
	}

	depth = strings.ToLower(strings.TrimSpace(depth))
	if depth == "" {
		depth = "quick"
	}

	registry, err := buildPromptRegistry(cfg)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to load prompts", Details: err.Error()}
	}
	promptDef, err := registry.Get(promptSlug)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_PROMPT_NOT_FOUND", Message: err.Error()}
	}

	providers := ailink.NewRegistry(cfg.AILink)
	role := strings.TrimSpace(cfg.Expert.Role)
	if role == "" {
		role = promptSlug
	}

	resolved, err := providers.Resolve(role, promptDef, modelOverride)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to resolve provider", Details: err.Error()}
	}
	if strings.TrimSpace(resolved.Credential.APIKey) == "" {
		return nil, &ailink.SearchError{Code: "AILINK_NO_API_KEY", Message: "provider api key not configured", Details: resolved.ProviderID}
	}

	cacheTTL := cfg.AILink.CacheTTL
	cacheVars := map[string]string{"names": strings.Join(names, ","), "prompt": promptSlug}
	cacheSlug := analysisCacheKey(promptSlug, cacheVars)
	if useCache && store != nil && cacheTTL > 0 {
		entry, err := store.GetExpertCache(ctx, "__bulk__", cacheSlug, resolved.Model, resolved.BaseURL, depth)
		if err != nil {
			observability.CLILogger.Warn("Expert bulk cache lookup failed", zap.Error(err))
		} else if entry != nil {
			var cached ailink.BulkSearchResponse
			jsonErr := json.Unmarshal([]byte(entry.ResponseJSON), &cached)
			if jsonErr == nil {
				return bulkItemsToMap(cached.Items), nil
			}
			observability.CLILogger.Warn("Expert bulk cache decode failed", zap.Error(jsonErr))
		}
	}

	catalog, err := buildSchemaCatalog()
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to load schemas", Details: err.Error()}
	}

	service := &ailink.Service{Providers: providers, Registry: registry, Catalog: catalog}

	bulk, err := service.SearchBulk(ctx, ailink.BulkSearchRequest{
		Role:       role,
		Names:      names,
		PromptSlug: promptSlug,
		Depth:      depth,
		Model:      modelOverride,
		UseTools:   true,
		TimeoutSec: timeoutSec,
	})
	if err != nil && (bulk == nil || len(bulk.Items) == 0) {
		return nil, mapExpertError(err)
	}
	if err != nil {
		observability.CLILogger.Warn("Expert bulk response failed schema validation; using partial results", zap.Error(err))
	}

	out := bulkItemsToMap(bulk.Items)

	if bulk.Partial {
		observability.CLILogger.Warn("Expert bulk search returned partial results; skipping cache",
			zap.Strings("warnings", bulk.Warnings))
	} else if useCache && store != nil && cacheTTL > 0 {
		raw := strings.TrimSpace(string(bulk.Raw))
		if raw == "" {
			payload, err := json.Marshal(bulk)
			if err == nil {
				raw = string(payload)
			}
		}
		if raw != "" {
			if err := store.SetExpertCache(ctx, "__bulk__", cacheSlug, resolved.Model, resolved.BaseURL, depth, raw, cacheTTL); err != nil {
				observability.CLILogger.Warn("Expert bulk cache write failed", zap.Error(err))
			}
		}
	}

	return out, nil
}

func runAnalysis(ctx context.Context, cfg *config.Config, store *store.Store, promptSlug, name, depth, modelOverride string, variables map[string]string, timeoutSec int, useCache bool) (json.RawMessage, *ailink.SearchError) {
	if cfg == nil {
		return nil, &ailink.SearchError{Code: "AILINK_DISABLED", Message: "config not loaded"}
	}

	promptSlug = strings.TrimSpace(promptSlug)
	if promptSlug == "" {
		return nil, &ailink.SearchError{Code: "AILINK_PROMPT_NOT_FOUND", Message: "prompt slug is required"}
	}

	depth = strings.ToLower(strings.TrimSpace(depth))
	if depth == "" {
		depth = "quick"
	}

	cleaned := make(map[string]string, len(variables)+1)
	for key, value := range variables {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		cleaned[key] = trimmed
	}
	if strings.TrimSpace(name) != "" {
		cleaned["name"] = strings.TrimSpace(name)
	}

	registry, err := buildPromptRegistry(cfg)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to load prompts", Details: err.Error()}
	}
	promptDef, err := registry.Get(promptSlug)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_PROMPT_NOT_FOUND", Message: err.Error()}
	}

	providers := ailink.NewRegistry(cfg.AILink)
	role := promptSlug

	resolved, err := providers.Resolve(role, promptDef, modelOverride)
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to resolve provider", Details: err.Error()}
	}
	if strings.TrimSpace(resolved.Credential.APIKey) == "" {
		return nil, &ailink.SearchError{Code: "AILINK_NO_API_KEY", Message: "provider api key not configured", Details: resolved.ProviderID}
	}

	cacheTTL := cfg.AILink.CacheTTL
	cacheSlug := analysisCacheKey(promptSlug, cleaned)
	if useCache && store != nil && cacheTTL > 0 {
		entry, err := store.GetExpertCache(ctx, name, cacheSlug, resolved.Model, resolved.BaseURL, depth)
		if err != nil {
			observability.CLILogger.Warn("Expert cache lookup failed", zap.Error(err))
		} else if entry != nil {
			return json.RawMessage(entry.ResponseJSON), nil
		}
	}

	catalog, err := buildSchemaCatalog()
	if err != nil {
		return nil, &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "failed to load schemas", Details: err.Error()}
	}

	service := &ailink.Service{
		Providers: providers,
		Registry:  registry,
		Catalog:   catalog,
	}

	response, err := service.Generate(ctx, ailink.GenerateRequest{
		Role:       role,
		PromptSlug: promptSlug,
		Variables:  cleaned,
		Depth:      depth,
		Model:      modelOverride,
		UseTools:   true,
		TimeoutSec: timeoutSec,
	})
	if err != nil {
		return nil, mapExpertError(err)
	}

	if response.Partial {
		observability.CLILogger.Warn("Expert analysis returned partial results; skipping cache",
			zap.String("name", name),
			zap.Strings("warnings", response.Warnings))
	} else if useCache && store != nil && cacheTTL > 0 {
		raw := strings.TrimSpace(string(response.Raw))
		if raw != "" {
			if err := store.SetExpertCache(ctx, name, cacheSlug, resolved.Model, resolved.BaseURL, depth, raw, cacheTTL); err != nil {
				observability.CLILogger.Warn("Expert cache write failed", zap.Error(err))
			}
		}
	}

	return response.Raw, nil
}

func analysisCacheKey(promptSlug string, variables map[string]string) string {
	if promptSlug == "" || len(variables) == 0 {
		return promptSlug
	}

	keys := make([]string, 0, len(variables))
	for key := range variables {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for _, key := range keys {
		sb.WriteString(key)
		sb.WriteByte('=')
		sb.WriteString(variables[key])
		sb.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return fmt.Sprintf("%s:%x", promptSlug, sum[:8])
}

func mapExpertError(err error) *ailink.SearchError {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &ailink.SearchError{Code: "AILINK_TIMEOUT", Message: "expert request timed out"}
	}

	if mapped := ailink.MapProviderError(err); mapped != nil {
		return mapped
	}

	message := err.Error()
	switch {
	case strings.Contains(message, "schema validation failed"):
		return &ailink.SearchError{Code: "AILINK_VALIDATION_ERROR", Message: "expert response failed schema validation (try again with --trace <file> to capture the raw payload)", Details: message}
	case strings.Contains(message, "prompt") && strings.Contains(message, "not found"):
		return &ailink.SearchError{Code: "AILINK_PROMPT_NOT_FOUND", Message: message}
	default:
		return &ailink.SearchError{Code: "AILINK_API_ERROR", Message: "expert request failed", Details: message}
	}
}

func decodeCachedExpert(raw string) (*ailink.SearchResponse, error) {
	var parsed ailink.SearchResponse
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, err
	}
	parsed.Raw = append(parsed.Raw[:0], raw...)
	return &parsed, nil
}

func resolveProfile(ctx context.Context, store interface {
	GetProfile(context.Context, string) (*core.ProfileRecord, error)
}, profileName string, tlds, registries, handles []string) (core.Profile, error) {
	name := strings.TrimSpace(profileName)
	if name == "" {
		return core.Profile{
			Name:       "custom",
			TLDs:       normalizeTLDs(tlds),
			Registries: normalizeList(registries),
			Handles:    normalizeList(handles),
		}, nil
	}

	record, err := store.GetProfile(ctx, name)
	if err != nil {
		return core.Profile{}, err
	}
	if record != nil {
		record.Profile.TLDs = normalizeTLDs(record.Profile.TLDs)
		record.Profile.Registries = normalizeList(record.Profile.Registries)
		record.Profile.Handles = normalizeList(record.Profile.Handles)
		return record.Profile, nil
	}

	if profile, ok := core.FindBuiltInProfile(name); ok {
		profile.TLDs = normalizeTLDs(profile.TLDs)
		profile.Registries = normalizeList(profile.Registries)
		profile.Handles = normalizeList(profile.Handles)
		return *profile, nil
	}

	return core.Profile{}, fmt.Errorf("profile %q not found", name)
}

func applyProfileTargetOverrides(profile core.Profile, tlds, registries, handles []string, tldsChanged, registriesChanged, handlesChanged bool) core.Profile {
	if tldsChanged {
		profile.TLDs = normalizeTLDs(tlds)
	}
	if registriesChanged {
		profile.Registries = normalizeList(registries)
	}
	if handlesChanged {
		profile.Handles = normalizeList(handles)
	}
	return profile
}

func normalizeList(values []string) []string {
	seen := make(map[string]struct{})
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			item := strings.ToLower(strings.TrimSpace(part))
			if item == "" {
				continue
			}
			seen[item] = struct{}{}
		}
	}

	result := make([]string, 0, len(seen))
	for item := range seen {
		result = append(result, item)
	}
	if len(result) == 0 {
		return nil
	}

	sort.Strings(result)
	return result
}

func normalizeInputList(values []string) []string {
	seen := make(map[string]struct{})
	result := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			item := strings.TrimSpace(part)
			if item == "" {
				continue
			}
			key := strings.ToLower(item)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			result = append(result, item)
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}
