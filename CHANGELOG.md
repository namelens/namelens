# Changelog

All notable changes to this project will be documented in this file.

The format is based on Keep a Changelog, and this project adheres to Semantic
Versioning.

## [0.2.9] - 2026-12-22

Live web-search parity across OpenAI and Anthropic expert backends alongside xAI
(PRs #23–#24).

### Added

- **Anthropic live web search (`web_search_20250305`)** (#24): enabled
  `SupportsTools` and attached Anthropic's server-side `web_search_20250305`
  tool (bounded to `max_uses=3`) on web-search-enabled Messages API requests.
  Added fail-closed validation for terminal `stop_reason` (`end_turn` or
  `stop_sequence`), `web_search_tool_result` errors and malformed result items,
  and ambiguous or malformed multi-object post-tool JSON responses
- **OpenAI Responses API live web search** (#23): routed web-search-enabled
  OpenAI requests to `POST /v1/responses` with the `web_search` tool and flat
  `text.format` schema configuration while keeping non-search requests on
  `/v1/chat/completions`; rejects non-completed response statuses (`failed`,
  `incomplete`) and unsupported non-text content blocks

### Fixed

- **OpenAI strict JSON schema normalization** (#23): normalized expanded JSON
  schemas recursively (`additionalProperties: false`, complete `required`
  arrays, and stripping unsupported format keywords such as `uri`) to eliminate
  first-attempt HTTP 400 fallbacks while preserving open-extension formatting
  for `brand-proposal` and `domain-content` and omitting `json_object` when
  `web_search` is active
- **Cross-provider search dispatch & prompt hygiene** (#23, #24): enabled
  `openai` and `anthropic` alongside `xai` in `driverSupportsWebSearch`, rewrote
  `x_search` prompt instructions to `web_search` guidance on live
  OpenAI/Anthropic calls (retaining offline tool stripping when `UseTools` is
  false), aligned provider-specific web-search tool aliases, normalized
  `tool.Type` lookups in `buildSearchParams` and `hasSearchTools`, and required
  a web-search source for non-xAI required-search prompts

## [0.2.8] - 2026-12-14

Standalone release binary linkage fix and CLI output/flag ergonomics polish from
PR #21.

### Fixed

- **Standalone release binaries (`sysprims` static linkage)** (#21): dropped
  `-tags sysprims_shared` across `Makefile`, CI,
  `.github/workflows/release.yml`, `deploy/Dockerfile`, and
  `test/integration/standalone_binary_test.go` so downloaded Linux and macOS
  release binaries (including `sfetch --install`) run without requiring a
  separate `libsysprims_ffi` shared library. Linux binaries still require glibc;
  published macOS binaries target Apple Silicon only
- **Release and integration linkage checks** (#21): reject dynamic
  `sysprims`/`docprims` dependencies and embedded runtime search paths; also
  reject missing libraries on Linux and selected non-system paths on macOS.
  Release `version` smoke-check failures now stop the build
- **`namelens review` missing phonetics & suitability output** (#21): fixed
  variable shadowing in `internal/cmd/review.go` that dropped `name-phonetics`
  and `name-suitability` results from markdown and table output
- **`brand-proposal` prompt summary placeholder** (#21): clarified the `summary`
  field instruction in `internal/ailink/prompt/prompts/brand-proposal.md`
- **`namelens check --profile` explicit flag overrides** (#21): explicit
  `--tlds`, `--registries`, and `--handles` flags now override the selected
  profile's corresponding target list instead of being silently ignored
- **`namelens check` table trailing newline** (#21): ensured table output ends
  with a newline so subsequent log output does not attach to the table border
- **Cache-hit provenance timestamp** (#21): `Store.GetCachedResult` now
  populates `Provenance.RequestedAt` with the current request time while
  preserving the cached observation timestamp in `Provenance.ResolvedAt`

## [0.2.7] - 2026-12-11

Release provenance & staged publishing conformance, private server hardening,
live inference circuit breaker, credential-free deployment recipes, and
read-only MCP Streamable HTTP support across PRs #15–#18.

### Added

- **Committed release signing identity & anchor verification** (#15): committed
  OpenPGP (`docs/security/release-signing-keys.asc`) and Ed25519 minisign
  (`docs/security/namelens-minisign.pub`) public keys alongside Decernor anchor
  files (`keys/expected-fingerprints.{txt,ndjson}`), `config/release/*` policy
  pins, SHA-pinned GitHub Actions, explicit `NAMELENS_NAMELENS_RELEASE_TAG`
  version guards, and declared-only release asset checksums
- **Read-only release CI & staged pre-publish ceremony** (#16): switched
  `.github/workflows/release.yml` to read-only `contents: read` with
  attempt-qualified build artifacts (`-a<attempt>`) and added maintainer-side
  staged verification, dual OpenPGP + minisign signing, pinned draft/asset
  upload, pre-publish verification, and immutable release publishing scripts
  (`scripts/release-*.sh`, `RELEASE_CHECKLIST.md`,
  `docs/security/decisions/PDR-0008-PDR-0010-release-conformance.md`)
- **Bearer auth & fail-closed non-loopback policy** (#17): control-plane
  middleware now accepts `Authorization: Bearer <token>` alongside `X-API-Key`
  (rejecting malformed `Authorization` headers and conflicting credentials);
  `namelens serve` refuses non-loopback binds without an API key unless
  `--allow-unauthenticated` / `NAMELENS_ALLOW_UNAUTHENTICATED=1` is explicitly
  configured
- **Live inference circuit breaker & startup kill switch** (#17): added
  `NAMELENS_DISABLE_INFERENCE` startup kill switch and bearer-authenticated,
  rate-limited `GET`/`POST /admin/inference` endpoints (behind
  `NAMELENS_ADMIN_TOKEN`) wired directly into `/v1/check`, `/v1/compare`, and
  `/mcp`
- **Credential-free `deploy/` N-recipes layout** (#17): added shared multi-stage
  `deploy/Dockerfile` (bundling `libsysprims_ffi.so`, non-root `runtime` default
  target, and `fly-tailscale` target), recursive `.dockerignore`,
  `deploy/.env.example`, and initial `deploy/recipes/fly-tailscale/` private
  tailnet-only recipe
- **Read-only MCP Streamable HTTP endpoint (`/mcp`)** (#18): added stateless
  JSON-RPC 2.0 `POST /mcp` handler (`initialize`, `notifications/initialized`,
  `ping`, `tools/list`, `tools/call`, and batch requests) exposing four
  read-only tools (`check_name`, `compare_names`, `list_profiles`, `get_status`)
  behind the shared `/v1/*` `AuthMiddleware` and live inference circuit breaker,
  with MCP `2025-03-26` `Origin` and `application/json` `Content-Type`
  enforcement

### Changed

- **Go toolchain security patch** (#20): bumped `go.mod` and `deploy/Dockerfile`
  to Go `1.27.5`, clearing `GO-2026-7038`, `GO-2026-7039`, `GO-2026-7049`,
  `GO-2026-7051`, and `GO-2026-7052`
- **Server HTTP `WriteTimeout`** (#17): raised default `WriteTimeout` from `30s`
  to `240s`, configurable via `NAMELENS_SERVER_WRITE_TIMEOUT`

## [0.2.6] - 2026-12-09

Toolchain & dependency catch-up, pure-Go SQLite migration, checker honesty
fixes, diagnostic improvements, and CLI ergonomics across PRs #10–#13.

### Added

- **Short-form provider aliases**: `--provider` on `check`, `generate`, and
  `setup` now accepts `xai`, `openai`, and `anthropic` alongside full provider
  IDs (`namelens-xai`, `namelens-openai`, `namelens-anthropic`)
- **Expanded `namelens doctor` diagnostics**: checks RDAP bootstrap cache
  staleness (`--bootstrap-max-age`, `--strict`), prints a non-secret summary of
  configured AI providers and models, and handles `file:` SQLite URI database
  paths
- **`namelens batch --no-cache` and `-f`/`--file`**: bypass cache lookups in
  batch runs and pass the names file via flag or positional argument
- **Schema-aware candidate sanitization in `namelens generate`**: drops
  malformed or undecodable candidate entries (such as embedded spaces or
  conflicting case-alias JSON keys), logs dropped names to stderr, validates and
  synchronizes `top_recommendations` against surviving candidates (including
  dot-separated domain hacks and `domain`-shaped recommendations for
  `short-domain-finder`), and returns an error if all candidates fail validation

### Fixed

- **Concurrent SQLite startup and migration locks**: configures `busy_timeout`
  and single-connection pooling before `PingContext`, retries transient
  `SQLITE_BUSY` / `SQLITE_BUSY_RECOVERY` errors with bounded backoff during open
  and migration, and tolerates concurrent `ALTER TABLE ADD COLUMN` races
- **RDAP / WHOIS availability honesty**: adds `.io`/`.dev`/`.app` fallback
  overrides, detects aggregator 404 redirects using canonical hostnames and
  final response URLs, falls back to WHOIS on RDAP error/429/unknown while
  reusing valid cached WHOIS entries, and checks WHOIS taken markers before
  availability substrings
- **Anthropic default `max_tokens` ceiling**: increased from `4096` to `16384`
  to prevent truncated deep responses
- **HTTP middleware hygiene**: removed deprecated `chi` `middleware.RealIP` in
  `internal/server/server.go`
- **SQLite DSN validation**: hardened `file:` URI path validation (rejecting
  injected `_pragma` query parameters, fragments, and non-localhost hosts)

### Changed

- **Go toolchain & dependencies**: bumped `go.mod` to Go `1.26.11`, updated CI
  and release workflows to track `go-version-file: go.mod` and
  `ghcr.io/fulmenhq/goneat-tools-runner-glibc:v0.5.19`, bumped `goneat` to
  `v0.6.11`, and refreshed Go dependencies (`gofulmen v0.3.6`,
  `sysprims v0.4.0`, `docprims v0.1.4`, `chi/v5 v5.5.0`, `openrdap v0.10.2`,
  `cobra v1.10.2`, `zap v1.28.0`, `go-pretty v6.9.4`, `testify v1.12.1`,
  `golang.org/x/*`) — clearing all reported dependency vulnerabilities
- **Local SQLite driver**: replaced `github.com/tursodatabase/go-libsql` with
  pure-Go `modernc.org/sqlite` while retaining `driver: libsql` as a local
  configuration alias
- **Default AI model configuration**: refreshed default model definitions in
  `config/namelens/v0/namelens-defaults.yaml` (and embedded copy), `setup`, and
  `doctor init` (with `expert.enabled: false` in `doctor init`)
- **Suitability prompt guidance**: added anti-descriptiveness scoring rule in
  `name-suitability.md`

## [0.2.5] - 2026-05-29

Theme: **make `--expert` trustworthy.** JSON parity with markdown, calls that
don't time out under realistic loads, bulk-fallback that actually delivers
expert data, and `--timeout` coverage on every user-invoked AI call. Surfaced by
the 2026-05-08 recipekit dogfood session; landed across four PRs.

### Added

- **`--timeout` flag on every AI-invoking command**: `check`, `generate`, `mark`
  (covers both text-prompt and image-generation legs), `compare`, and `review`
  all accept `--timeout <duration>` (e.g. `--timeout 240s`, `--timeout 4m`).
  Overrides `ailink.default_timeout` for that invocation; `0` = use config
  default. Same help-text shape across the five commands
- **JSON `expert` field on `check` output**: `--output-format json` now includes
  the synthesized expert digest (`risk`, `notes`, raw payload) alongside the
  existing `ailink`/`ailink_error` fields. Parity with the markdown renderer.
  JSON-consuming agents and pipelines can now read trademark/conflict
  intelligence directly
- **`internal/core/expert.go`** as the single source of truth for the
  expert-digest synthesis. The markdown renderer in `internal/output/notes.go`
  was the only producer pre-v0.2.5; both markdown and JSON now consume the same
  `NewExpertDigest()` synthesizer
- **`expertBulkKey` / `bulkItemsToMap` helpers** centralizing the name
  canonicalization used by lookup, live-merge, and cache paths in
  `--expert-bulk`. Replaces three inconsistent keyings that silently dropped
  fallback merges

### Fixed

- **`--expert-bulk` silent merge miss on mixed-case names**: lookup used raw
  input, live bulk map used lower/trimmed item names, and the cached bulk map
  used raw item names — three different keys in three places, so
  `Expert fallback scheduled` could log for a name and the response could still
  contain `expert: null` for that name. Centralized canonicalization via
  `expertBulkKey` closes the gap
- **`--expert-bulk` ctx-cancel slot-drop**: Ctrl-C during the fallback cooldown
  previously produced a missing batch slot (nil entry) rather than an
  error-tagged entry, breaking downstream consumers that assumed every requested
  name had a slot. `waitForFallbackSlot` now returns `AILINK_FALLBACK_CANCELED`
  and falls through to the standard `summarizeResults` write path so every
  requested name has a populated result row
- **Anthropic deep `generate` and `check --expert-bulk` over ~10 names timing
  out at 60s**: `ailink.default_timeout` raised from `60s` to `180s` in
  `config/namelens/v0/namelens-defaults.yaml` and the embedded copy. The
  registry-level driver clamp (`client.Timeout = maxTimeout`) no longer
  re-clamps service deadlines longer than the default — service-set deadlines
  now flow through to the underlying HTTP client honoring the per-call
  `--timeout` value
- **`mark` text-leg honors `--timeout`**: the existing `--timeout` flag on
  `mark` (added in PR-2 / #6) previously only bounded the image-generation call.
  PR-4 (#8) threads it through `runReviewGenerate` into the text-prompt leg too,
  closing the `review` brand-mode silent-prompt evidence from prodmktg dogfood
- **`compare` and `review` deadline coverage**: `runReviewGenerate` (the shared
  helper backing `compare`'s phonetics/suitability legs, `mark`'s text-prompt
  leg, and `review`'s three stitched-prompt sites) now accepts `timeoutSec` and
  threads it into `service.Generate` so every caller's `--timeout` reaches the
  underlying ailink call uniformly

### Changed

- **`ailink.default_timeout`**: `60s` → `180s` in
  `config/namelens/v0/namelens-defaults.yaml:47` and
  `internal/config/embedded/namelens/v0/namelens-defaults.yaml`. Default better
  matches the realistic time budget for Anthropic deep `generate` and multi-name
  `--expert-bulk` calls observed in dogfooding
- **`mark --timeout` help text**: now reads "Per-call ailink timeout applied to
  both the mark-prompt text leg and each image-generation call" to reflect the
  convergence — the flag now bounds both legs rather than only the image leg

## [0.2.4] - 2026-05-05

### Added

- **`namelens check --provider <id>`**: provider override flag for `check`,
  bringing it to parity with the equivalent flag on `generate`. Same validation
  pattern (unknown / disabled provider keys fail with the list of valid IDs).
  Surfaced as a CLI ergonomics gap during a dogfood naming session
- **`make pr-final` strict local gate**: mirrors the same checks CI enforces
  (auto-format + `goneat assess --check --categories format,lint,security` at
  `--fail-on medium`) so contributors can catch CI surprises locally before
  pushing PR updates. Documented in `AGENTS.md` and `RELEASE_CHECKLIST.md`
- **`name-offconcept` prompt**: new hard-decorrelated name generator for cases
  where `name-alternatives` produces too-correlated candidates
- **Configurable context budgets** for `generate`: `--description-budget` and
  `--scan-budget` flags cap how much description / scanned-file content is
  injected into the prompt
- **`.yamlfmt` and `.yamllint` configuration files** at repo root, with
  `pad_line_comments: 2` set explicitly to align goneat / yamlfmt / yamllint on
  YAML comment-padding and prevent CI oscillation

### Fixed

- **Expert prompt loading outside git repos (B13)**: `check --expert` failed
  with "failed to load prompts" when run from outside a git repository. Embedded
  prompt and response schemas via `go:embed` with temp-directory extraction
  fallback, following the config layer's `standaloneAssetsRoot()` pattern
- **Expert bulk rate-limit burst (B14)**: First name in multi-name `--expert`
  batch occasionally got "provider request failed" due to rate-limit burst.
  Post-bulk fallback requests now serialized with 2s initial cooldown, 1.5s
  spacing, mutex-serialized execution, and exponential backoff retry (2s/4s/8s
  base, up to 3 attempts) with deterministic per-name jitter
- **`make api-generate` idempotency**: oapi-codegen overwrote
  `internal/api/openapi.gen.go` and dropped the `// #nosec G101` suppression
  every regen, leaving `check-api` permanently dirty. Now re-injected via a perl
  post-step so the file is byte-stable across regenerations
- **Config layer repo-root validation** before using filesystem assets,
  preventing nil-path errors in standalone deployments
- **xAI driver: structured output preserved on tool calls**, fixing a regression
  where tool-call responses lost the response schema
- **AILink: short-domain tool mismatch fails fast** instead of silently
  returning incomplete results
- **`generate` renders prompt-specific structured output** matching the invoked
  prompt's schema (previously fell back to a generic shape for some prompt
  slugs)
- **Lint cleanup (QF1012)**: Replaced `WriteString(fmt.Sprintf(...))` with
  `fmt.Fprintf()` across output formatting code
- **errcheck cleanup in `internal/cmd/generate.go`**: ~80 unchecked
  `fmt.Fprintf`/`Fprintln` calls in the result renderers refactored through a
  small `errWriter` helper that captures the first write error. Public
  signatures unchanged so existing tests still drive the renderers via
  `bytes.Buffer`
- **Security hardening (G115, G101)**: Added integer overflow bounds checks on
  uint64→int64 timestamp conversions, int→uint16 port conversions, and
  int→uint32 PID conversions in daemon lifecycle code; suppressed G101 false
  positive on generated OpenAPI constant
- **Vulnerability dependencies cleared**: Go toolchain pinned to `1.26.2` via
  `toolchain` directive in `go.mod` (clears 11 stdlib CVEs including
  `CVE-2026-27143` critical); `golang.org/x/image` bumped `v0.35.0` → `v0.38.0`
  to clear `GHSA-44p7-9xx4-hf2g`. Post-bump `goneat dependencies --vuln` returns
  0 findings

### Changed

- **CI runner image** bumped `goneat-tools-runner-glibc` `v0.3.1` → `v0.4.0` (Go
  1.26.2, bundled `golangci-lint v2.12.1`). Removed the redundant
  `golangci/golangci-lint-action@v7` install step that previously shadowed the
  bundled binary
- **Local hooks regenerated without guardian intercept**: pre-commit and
  pre-push no longer prompt for browser approval. The team is moving from
  microteam direct-push to a PR-based workflow with branch protection on the
  remote replacing the local approval prompt. The user-level guardian config at
  `~/.goneat/guardian/config.yaml` is unchanged so other repos keep their
  existing protections
- **Documentation**: new "Choosing a provider for `--expert`" section in
  `docs/ailink/README.md` explaining provider capability divergence — Grok
  web-searches by default, Claude does not, so a user defaulting to Anthropic
  for `--expert` gets confident-but-shallow verdicts that can miss recent or
  niche conflicts
- **Prompt cleanups**: brand-plan, brand-proposal, and name-alternatives prompts
  generalized to reduce template-bound output

## [0.2.3] - 2026-02-23

### Added

- **Brand context for review** (`--context-file`, `--scan-dir`) passes product
  context through to brand-plan and brand-proposal analyses, replacing generic
  AI guesses with context-aware brand assessments
- **Provider override for generate** (`--provider`) enables invocation-scoped
  provider selection without changing global routing — useful for A/B testing
  across AI backends
- **OSS profile** for registry-and-handle-only checks (npm, pypi, cargo, github)
  — skips domain noise for open-source projects
- Review phonetics passthrough: `--locales` and `--keyboards` flags for
  international phonetic analysis

### Fixed

- Expert NAME column in `check` output shows the checked name instead of
  "ailink" (B3 initial fix, B11 regression fix)
- xAI/Grok internal citation markup (`<grok:render>`, `<argument>` tags)
  stripped from response text before display (B5)
- `brand-plan` prompt no longer fails schema validation via `generate` and
  `review` — response schema matching corrected for non-search prompts (B12)
- Check command defaults widened: bare `namelens check <name>` now covers
  .com/.dev/.io/.app domains, npm/pypi/cargo registries, and GitHub handle (B6)
- Standalone binary works outside repository directories — embedded config
  defaults and schema assets used as fallback when project-root discovery fails
- Deep generation (`--depth=deep`) produces less correlated candidates by using
  broader naming strategies
- Slice aliasing bug in profile lookup: returned profiles no longer share
  backing arrays with global built-in definitions

### Changed

- Markdown documentation reformatted for consistent table and line wrapping

## [0.2.2] - 2026-02-20

### Changed

- Anthropic model tiers updated: default and reasoning to `claude-sonnet-4-6`,
  fast to `claude-haiku-4-5-20251001`
- OpenAI reasoning tier added: `o3` for `--depth=deep` workloads

## [0.2.1] - 2026-02-14

### Added

- **Setup wizard** (`namelens setup`) for interactive AI backend configuration
  - Provider selection: xAI (Grok), OpenAI (GPT), Anthropic (Claude)
  - Secure no-echo API key input
  - Layered connection testing (DNS/TCP/TLS/HTTP auth)
  - Config merge preserves existing providers and custom model tiers
  - Non-interactive mode with `--provider`, `--api-key`, `--no-test` flags
  - Respects `--config` global flag for custom config paths
- **Server daemon mode** for background operation
  - `namelens serve --daemon` starts server in background
  - `namelens serve stop` gracefully stops running server
  - `namelens serve status` checks server status and uptime
  - `namelens serve cleanup` kills orphaned processes on port
  - PID files stored in XDG data directory (`~/.local/share/namelens/run/`)
- **Environment file support** for server configuration
  - `--env-file` flag to load custom .env file
  - Auto-loads `$XDG_CONFIG_HOME/namelens/.env` if present
  - Auto-loads `./.env` from current directory (overrides XDG)
- **Control Plane HTTP API** for remote access
  - REST API at `/v1/*` for name availability checking
  - `POST /v1/check` - Check name availability
  - `POST /v1/compare` - Compare multiple candidates
  - `GET /v1/status` - Provider and rate limit status
  - `GET /v1/profiles` - List available profiles
  - API key authentication (localhost without key header bypasses; incorrect
    keys rejected even from localhost)
  - `namelens serve --generate-key` creates secure API keys
- **Anthropic Claude driver** for AILink provider system
  - Direct HTTP integration with Anthropic Messages API
  - Supports Claude Sonnet 4.5 as default model
  - Enables deep analysis and conflict-aware name generation

### Fixed

- Health endpoint response now returns proper HealthCheck objects with `status`
  field (`pass`, `fail`, `warn`) matching the OpenAPI schema
- API error responses now use consistent lowercase snake_case error codes
  (`bad_request`, `not_found`, etc.) across all endpoints
- Invalid profile names in `/v1/check` now return 400 Bad Request instead of
  silently falling back to the minimal profile
- Localhost requests with an incorrect API key are now properly rejected when a
  key is configured (previously bypassed validation)
- Auth middleware now rejects localhost bypass when proxy forwarding headers
  (`X-Forwarded-For`, `X-Real-IP`, `Forwarded`) are present, preventing spoofed
  localhost auth bypass through reverse proxies
- AILink trace file is now properly flushed on exit
- Setup wizard respects `--config` global flag for custom config paths
- Setup config merge preserves custom model tiers when updating provider keys
- Piped input to setup wizard no longer loses data between prompts
- Anthropic expert check no longer fails when model returns tool-call
  hallucinations outside the expected schema (returned generic "provider request
  failed")
- Anthropic generate responses no longer truncated (content block extraction now
  handles array-of-blocks correctly for longer outputs)
- Expert mode "no AI backend configured" warning now correctly detects
  configured providers (previously fired even with working backend)
- xAI image responses preserve original MIME type instead of forcing default
- Anthropic provider capabilities (supported features) corrected in registry
- Server `serve stop` hardened for clean shutdown; API auth edge cases resolved

### Changed

- Build system now uses `-tags sysprims_shared` for CGO compatibility
- PID files moved from `~/.namelens/` to XDG-compliant
  `~/.local/share/namelens/run/`

### Dependencies

- Updated `github.com/fulmenhq/gofulmen` v0.3.0 → v0.3.3 (fixes version
  reporting in `--extended` output)
- Updated `github.com/fulmenhq/crucible` v0.4.2 → v0.4.9
- Updated `github.com/3leaps/sysprims` v0.1.10 → v0.1.11 (dynamic library fix)
- Added `github.com/joho/godotenv` v1.5.1 for .env file loading
- Added `golang.org/x/term` v0.39.0 for secure terminal input
- Go directive updated 1.25.1 → 1.25.5

## [0.2.0] - 2026-02-01

### Added

- **Brand mark generation** for visual identity exploration
  - `namelens mark` command generates logo/mark directions and images
  - Routes text generation (mark directions) and image generation separately
  - Supports `--color` flag with modes: `monochrome`, `brand`, `vibrant`
  - Supports `--description` and `--audience` for better context
  - Supports `--background transparent` for compositing-ready output
  - Outputs WebP, PNG, or JPEG in configurable sizes
- **Thumbnail utility** for agent-friendly image sharing
  - `namelens image thumb` produces JPEG/PNG thumbnails from mark images
  - Supports WebP, PNG, and JPEG input formats
  - Configurable max size (64-1024px) and output format
- **Bulk expert analysis** for efficient multi-name screening
  - `namelens check <names> --expert --expert-bulk` analyzes up to 10 names in a
    single AI call
  - `--expert-bulk-limit` flag to control batch size (default: 10)
  - Significantly reduces API costs and latency for shortlist triage
- **Concurrent domain checks** for faster batch operations
  - `--concurrency` flag enables parallel domain/registry checks (default: 3)
  - Reduces total check time for multiple names
  - Configurable concurrency level based on rate limit tolerance
- **Context command** for corpus generation and prompt preparation
  - `namelens context <dir>` scans directories and generates structured corpus
  - Supports JSON, markdown, and prompt output formats
  - File classification by type (readme, architecture, decisions, planning)
  - Budget-aware content allocation for AI prompt optimization
  - Pipeline-friendly: pipe output directly to `namelens generate --corpus=-`
- **AILink request/response tracing** for debugging and transparency
  - `--trace <file>` flag captures full provider interactions to NDJSON
  - Includes request body, response, timing, and token usage
  - Essential for debugging provider issues and auditing AI calls
- **AI backend status check** in doctor command
  - `namelens doctor` now validates AI provider configuration
  - Reports provider health, model availability, and credential status
  - Clear guidance when AI backend is not configured
- **Expert mode guidance** in check and compare commands
  - Helpful hints when running without `--expert` flag
  - Explains benefits of comprehensive analysis vs basic availability
- OpenAI GPT Image model support for image generation
  - Recommended backend for brand mark generation
  - Better instruction following and cleaner output than legacy models
- xAI image generation support (experimental)
  - grok-2-image model available but limited (no size/aspect control)
  - Documented as experimental in known-issues.md
- Separate image provider routing via `brand-mark-image` role
  - Allows different providers for text vs image generation
- Brand mark prompt with color mode support and text-free enforcement

### Changed

- Domain prompts updated with improved context extraction support
- xAI driver updated to use Responses API with enhanced tracing support
- AILink now supports image-only provider configurations
  - Providers no longer require `models.default` for image-only routing
- Updated `.env.example` with GPT Image and image provider routing examples

### Fixed

- Effective break statement in concurrent check enqueue loop (context
  cancellation now properly stops all workers)
- Schema validation error messages now include `--trace` hint for debugging

### Security

- Updated golang.org/x/crypto v0.9.0 → v0.47.0 (addresses GHSA-v778-237x-gjrc
  critical, GHSA-hcg3-q754-cr77 high)
- Updated golang.org/x/net v0.10.0 → v0.48.0 (addresses GHSA-4374-p667-p6c8
  high)
- Updated golang.org/x/sys v0.36.0 → v0.40.0
- Updated github.com/stretchr/testify v1.4.0 → v1.11.1 (removes yaml.v2
  transitive)
- Updated github.com/alecthomas/units to latest (removes yaml.v2 transitive)
- Added SDR-001 documenting scanner false positives from openrdap's declared
  requirements

## [0.1.3] - 2026-01-14

### Added

- `namelens compare` command for side-by-side candidate screening with
  availability, risk, phonetics, and suitability scores
- Cargo/crates.io registry checker for Rust crate availability
- `--mode=quick` flag for `review` command to enable fast screening workflows
- Standardized output sinks with `--out` and `--out-dir` flags across commands
- Multi-name input support via `--names-file` flag for check command
- Compare command documentation in user guide

### Fixed

- Domain checker now routes .app and .dev TLDs via Google RDAP for reliable
  availability checks
- SQLite store tolerates lock during WAL mode setup, improving initialization
  reliability
- Review command now honors `--include-raw` flag on failure paths

### Changed

- Developer profile now includes cargo registry alongside npm and pypi
- Updated documentation to reflect crates.io support across all registry
  references

## [0.1.2] - 2026-01-11

### Fixed

- Release workflow: Add explicit GITHUB_TOKEN to all artifact upload steps for
  reliable authentication in new GitHub organizations

## [0.1.1] - 2026-01-07

### Added

- `namelens rate-limit list` command to inspect stored rate limit state
- `namelens rate-limit reset` command to clear persisted rate limits
- Rate limit filtering by endpoint (exact match) or prefix
- Dry-run mode (`--dry-run`) for rate limit reset operations
- JSON output format for rate limit commands (`--output=json`)

### Fixed

- SQLite "database is locked" errors during batch checks by enabling WAL mode,
  busy timeout, and single-connection serialization for local libsql stores

### Changed

- CI: Updated macOS runner from deprecated macos-13 to macos-15-intel

## [0.1.0] - 2026-01-04

### Added

- Domain availability checks via RDAP bootstrap with caching and rate limits
- Optional WHOIS/DNS fallback for TLDs without RDAP
- Registry checks for npm, PyPI, and GitHub
- Expert analysis via AILink prompt library (xAI/Grok driver)
- AILink provider instances with multi-credential selection and role routing
- Generate command for AI-powered naming ideation
- Phonetics and suitability analysis prompts
- Built-in profiles: startup, developer, website, minimal, web3
- Tri-state availability reporting (available/taken/unknown)
- Batch checks with table/json/markdown output formats
- CLI diagnostics: envinfo, doctor, and AILink connectivity checks
