package ailink

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/fulmenhq/gofulmen/schema"
	"github.com/stretchr/testify/require"

	"github.com/namelens/namelens/internal/ailink/content"
	"github.com/namelens/namelens/internal/ailink/driver"
	"github.com/namelens/namelens/internal/ailink/prompt"
)

type recordingDriver struct {
	name        string
	req         *driver.Request
	resp        *driver.Response
	hadDeadline bool
	deadline    time.Time
}

func (d *recordingDriver) Complete(ctx context.Context, req *driver.Request) (*driver.Response, error) {
	d.req = req
	d.deadline, d.hadDeadline = ctx.Deadline()
	if d.resp != nil {
		return d.resp, nil
	}
	return &driver.Response{Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: `{"summary":"ok"}`}}}, nil
}

func (d *recordingDriver) Name() string { return d.name }

func (d *recordingDriver) Capabilities() driver.Capabilities { return driver.Capabilities{} }

func TestServiceSearchDropsSearchParametersForOfflineDrivers(t *testing.T) {
	drv := &recordingDriver{name: "custom-offline"}

	providers := &Registry{cfg: Config{}}
	providers.cfg.DefaultProvider = "p"
	providers.cfg.Providers = map[string]ProviderInstanceConfig{
		"p": {
			Enabled:     true,
			AIProvider:  "custom-offline",
			Models:      map[string]string{"default": "m"},
			Credentials: []CredentialConfig{{APIKey: "k"}},
		},
	}
	// Registry caches drivers by providerID:credKey. With no credential label and default priority,
	// selectCredential() uses "p0".
	providers.drivers = map[string]driver.Driver{"p:p0": drv}

	promptDef := &prompt.Prompt{Config: prompt.Config{Slug: "name-availability", SystemTemplate: "sys", UserTemplate: "usr", Tools: []prompt.ToolConfig{{Type: "web_search"}}}}
	svc := &Service{Providers: providers, Registry: stubPromptRegistry{prompt: promptDef}}

	resp, err := svc.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "name-availability", UseTools: true})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.NotNil(t, drv.req)
	require.Nil(t, drv.req.SearchParameters)
	require.Nil(t, drv.req.Tools)
}

func TestServiceSearchPreservesSearchParametersForAnthropic(t *testing.T) {
	defaults, err := prompt.LoadDefaults()
	require.NoError(t, err)
	reg := mapPromptRegistry{prompts: make(map[string]*prompt.Prompt, len(defaults))}
	for _, p := range defaults {
		reg.prompts[p.Config.Slug] = p
	}
	catalog := schema.NewCatalog(filepath.Join("..", "..", "schemas"))

	newSvc := func() (*Service, *recordingDriver) {
		drv := &recordingDriver{name: "anthropic"}
		providers := &Registry{cfg: Config{DefaultProvider: "p"}}
		providers.cfg.Providers = map[string]ProviderInstanceConfig{
			"p": {
				Enabled:     true,
				AIProvider:  "anthropic",
				Models:      map[string]string{"default": "claude-sonnet-4-6"},
				Credentials: []CredentialConfig{{APIKey: "k"}},
			},
		}
		providers.drivers = map[string]driver.Driver{"p:p0": drv}
		return &Service{Providers: providers, Registry: reg, Catalog: catalog}, drv
	}

	// Live search preserves SearchParameters and rewrites shipped deep X-search instructions.
	svc, drv := newSvc()
	_, err = svc.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "name-availability", Depth: "deep", UseTools: true})
	require.NoError(t, err)
	require.NotNil(t, drv.req.SearchParameters)
	require.NotContains(t, drv.req.Messages[0].Content[0].Text, "x_search")
	require.NotContains(t, drv.req.Messages[1].Content[0].Text, "Search X")

	// UseTools=false takes the offline strip path.
	svc, drv = newSvc()
	_, err = svc.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "name-availability", Depth: "quick", UseTools: false})
	require.NoError(t, err)
	require.Nil(t, drv.req.SearchParameters)
	require.Nil(t, drv.req.Tools)
	require.NotContains(t, drv.req.Messages[0].Content[0].Text, "Use tools extensively")

	// Provider-specific tool alias alignment.
	require.True(t, requestHasProviderWebSearch("anthropic", &driver.Request{Tools: []driver.Tool{{Type: "web_search_20250305"}}}))
	require.False(t, requestHasProviderWebSearch("openai", &driver.Request{Tools: []driver.Tool{{Type: "web_search_20250305"}}}))
	require.True(t, requestHasProviderWebSearch("openai", &driver.Request{Tools: []driver.Tool{{Type: "web_search_preview"}}}))
	require.False(t, requestHasProviderWebSearch("anthropic", &driver.Request{Tools: []driver.Tool{{Type: "web_search_preview"}}}))

	// Prompt declaring [web_search_20250305, x_search] (including whitespace/case variants)
	// preserves web source in SearchParameters across Search and Generate.
	params := buildSearchParams([]prompt.ToolConfig{{Type: " WEB_SEARCH_20250305 "}, {Type: "x_search"}}, true)
	require.NotNil(t, params)
	require.Len(t, params.Sources, 2)
	require.Equal(t, "web", params.Sources[0].Type)

	mixedPrompt := &prompt.Prompt{Config: prompt.Config{
		Slug:           "custom-mixed",
		SystemTemplate: "sys",
		UserTemplate:   "{{name}}",
		Input:          prompt.InputSpec{RequiredVariables: []string{"name"}},
		Tools:          []prompt.ToolConfig{{Type: " WEB_SEARCH_20250305 "}, {Type: "x_search"}},
	}}
	drvSearch := &recordingDriver{name: "anthropic"}
	providersSearch := &Registry{cfg: Config{DefaultProvider: "p"}}
	providersSearch.cfg.Providers = map[string]ProviderInstanceConfig{
		"p": {Enabled: true, AIProvider: "anthropic", Models: map[string]string{"default": "claude-sonnet-4-6"}, Credentials: []CredentialConfig{{APIKey: "k"}}},
	}
	providersSearch.drivers = map[string]driver.Driver{"p:p0": drvSearch}
	svcMixed := &Service{Providers: providersSearch, Registry: stubPromptRegistry{prompt: mixedPrompt}}
	_, err = svcMixed.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "custom-mixed", UseTools: true})
	require.NoError(t, err)
	require.NotNil(t, drvSearch.req.SearchParameters)
	require.Equal(t, "web", drvSearch.req.SearchParameters.Sources[0].Type)

	_, err = svcMixed.Generate(context.Background(), GenerateRequest{PromptSlug: "custom-mixed", Variables: map[string]string{"name": "test"}, UseTools: true})
	require.NoError(t, err)
	require.NotNil(t, drvSearch.req.SearchParameters)
	require.Equal(t, "web", drvSearch.req.SearchParameters.Sources[0].Type)
}

func TestServiceSearchPreservesSearchParametersForOpenAI(t *testing.T) {
	drv := &recordingDriver{name: "openai"}

	providers := &Registry{cfg: Config{}}
	providers.cfg.DefaultProvider = "p"
	providers.cfg.Providers = map[string]ProviderInstanceConfig{
		"p": {
			Enabled:     true,
			AIProvider:  "openai",
			Models:      map[string]string{"default": "gpt-4o"},
			Credentials: []CredentialConfig{{APIKey: "k"}},
		},
	}
	providers.drivers = map[string]driver.Driver{"p:p0": drv}

	promptDef := &prompt.Prompt{Config: prompt.Config{
		Slug:           "name-availability",
		SystemTemplate: "Start with broad x_search for mentions/handles on X, then web_search for domains, trademarks, unofficial sites, news.",
		UserTemplate:   "usr",
		Tools:          []prompt.ToolConfig{{Type: "web_search"}, {Type: "x_search"}},
	}}
	svc := &Service{Providers: providers, Registry: stubPromptRegistry{prompt: promptDef}}

	resp, err := svc.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "name-availability", UseTools: true})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.NotNil(t, drv.req)
	require.NotNil(t, drv.req.SearchParameters)
	require.Len(t, drv.req.SearchParameters.Sources, 2)
	require.Equal(t, "web", drv.req.SearchParameters.Sources[0].Type)
	require.NotContains(t, drv.req.Messages[0].Content[0].Text, "x_search")
	require.Contains(t, drv.req.Messages[0].Content[0].Text, "web_search")
}

type mapPromptRegistry struct {
	prompts map[string]*prompt.Prompt
}

func (m mapPromptRegistry) Get(slug string) (*prompt.Prompt, error) {
	if p, ok := m.prompts[slug]; ok {
		return p, nil
	}
	return nil, errors.New("prompt not found")
}

func (m mapPromptRegistry) List() []*prompt.Prompt {
	out := make([]*prompt.Prompt, 0, len(m.prompts))
	for _, p := range m.prompts {
		out = append(out, p)
	}
	return out
}

func TestServiceOpenAIRewritesShippedDeepPromptAndOmitsJSONObjectForOpenSchemas(t *testing.T) {
	defaults, err := prompt.LoadDefaults()
	require.NoError(t, err)
	reg := mapPromptRegistry{prompts: make(map[string]*prompt.Prompt, len(defaults))}
	for _, p := range defaults {
		reg.prompts[p.Config.Slug] = p
	}
	catalog := schema.NewCatalog(filepath.Join("..", "..", "schemas"))

	newSvc := func() (*Service, *recordingDriver) {
		drv := &recordingDriver{name: "openai"}
		providers := &Registry{cfg: Config{DefaultProvider: "p"}}
		providers.cfg.Providers = map[string]ProviderInstanceConfig{
			"p": {
				Enabled:     true,
				AIProvider:  "openai",
				Models:      map[string]string{"default": "gpt-4o"},
				Credentials: []CredentialConfig{{APIKey: "k"}},
			},
		}
		providers.drivers = map[string]driver.Driver{"p:p0": drv}
		return &Service{Providers: providers, Registry: reg, Catalog: catalog}, drv
	}

	// 1) Shipped name-availability deep prompt: no x_search or "Search X" left.
	svc, drv := newSvc()
	_, err = svc.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "name-availability", Depth: "deep", UseTools: true})
	require.NoError(t, err)
	require.NotContains(t, drv.req.Messages[0].Content[0].Text, "x_search")
	require.NotContains(t, drv.req.Messages[1].Content[0].Text, "Search X")

	// 2) Open-extension prompts (brand-proposal, domain-content) with web_search omit json_object before first hop.
	for _, tc := range []struct {
		slug string
		vars map[string]string
	}{
		{slug: "brand-proposal", vars: map[string]string{"name": "test"}},
		{slug: "domain-content", vars: map[string]string{"name": "example.com"}},
	} {
		svc, drv = newSvc()
		_, err = svc.Generate(context.Background(), GenerateRequest{PromptSlug: tc.slug, Variables: tc.vars, UseTools: true})
		require.NoError(t, err)
		require.Nil(t, drv.req.ResponseFormat, "prompt %s should omit json_object when OpenAI web_search is active", tc.slug)
	}

	// 3) UseTools=false on OpenAI runs offline stripToolInstructions.
	svc, drv = newSvc()
	_, err = svc.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "name-availability", Depth: "quick", UseTools: false})
	require.NoError(t, err)
	require.Nil(t, drv.req.SearchParameters)
	require.Nil(t, drv.req.Tools)
	require.NotContains(t, drv.req.Messages[0].Content[0].Text, "Use tools extensively")
}

func TestServiceGenerateRejectsShortDomainFinderWithoutLiveSearchDriver(t *testing.T) {
	for _, tc := range []struct {
		name     string
		slug     string
		toolType string
	}{
		{name: "web_search by slug", slug: "short-domain-finder", toolType: "web_search"},
		{name: "web_search_20250305 by slug", slug: "short-domain-finder", toolType: "web_search_20250305"},
		{name: "web_search_preview by schema ref", slug: "custom-finder", toolType: "web_search_preview"},
		{name: "web alias by schema ref", slug: "custom-finder", toolType: "web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drv := &recordingDriver{name: "custom-offline"}

			providers := &Registry{cfg: Config{}}
			providers.cfg.Providers = map[string]ProviderInstanceConfig{
				"namelens-offline": {
					Enabled:     true,
					AIProvider:  "custom-offline",
					Models:      map[string]string{"default": "offline-model"},
					Credentials: []CredentialConfig{{APIKey: "k"}},
				},
				"namelens-xai": {
					Enabled:     true,
					AIProvider:  "xai",
					Models:      map[string]string{"default": "grok-4-1-fast-reasoning"},
					Credentials: []CredentialConfig{{APIKey: "k"}},
				},
			}
			providers.cfg.DefaultProvider = "namelens-offline"
			providers.drivers = map[string]driver.Driver{"namelens-offline:p0": drv}

			promptDef := &prompt.Prompt{Config: prompt.Config{
				Slug:           tc.slug,
				SystemTemplate: "sys",
				UserTemplate:   "{{name}}",
				Input: prompt.InputSpec{
					RequiredVariables: []string{"name"},
				},
				Tools:          []prompt.ToolConfig{{Type: tc.toolType}},
				ResponseSchema: map[string]any{"$ref": "ailink/v0/short-domain-finder-response"},
			}}
			svc := &Service{Providers: providers, Registry: stubPromptRegistry{prompt: promptDef}}

			resp, err := svc.Generate(context.Background(), GenerateRequest{
				PromptSlug: tc.slug,
				Variables:  map[string]string{"name": "qswrangler"},
				UseTools:   true,
			})
			require.Nil(t, resp)
			require.Error(t, err)
			require.Contains(t, err.Error(), `requires web_search tool support`)
			require.Contains(t, err.Error(), `selected provider "namelens-offline"`)
			require.Contains(t, err.Error(), `use --provider namelens-xai`)
			require.Nil(t, drv.req, "request should fail before provider call")
		})
	}

	// x_search-only required-search prompt must also be rejected on Anthropic (no web source).
	t.Run("x_search-only rejected on anthropic in Search and Generate", func(t *testing.T) {
		drv := &recordingDriver{name: "anthropic"}
		providers := &Registry{cfg: Config{DefaultProvider: "namelens-anthropic"}}
		providers.cfg.Providers = map[string]ProviderInstanceConfig{
			"namelens-anthropic": {Enabled: true, AIProvider: "anthropic", Models: map[string]string{"default": "claude-sonnet-4-6"}, Credentials: []CredentialConfig{{APIKey: "k"}}},
			"namelens-xai":       {Enabled: true, AIProvider: "xai", Models: map[string]string{"default": "grok-4-1-fast-reasoning"}, Credentials: []CredentialConfig{{APIKey: "k"}}},
		}
		providers.drivers = map[string]driver.Driver{"namelens-anthropic:p0": drv}
		promptDef := &prompt.Prompt{Config: prompt.Config{
			Slug:           "short-domain-finder",
			SystemTemplate: "sys",
			UserTemplate:   "{{name}}",
			Input:          prompt.InputSpec{RequiredVariables: []string{"name"}},
			Tools:          []prompt.ToolConfig{{Type: " X_SEARCH "}},
			ResponseSchema: map[string]any{"$ref": "ailink/v0/short-domain-finder-response"},
		}}
		svc := &Service{Providers: providers, Registry: stubPromptRegistry{prompt: promptDef}}

		_, err := svc.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "short-domain-finder", UseTools: true})
		require.Error(t, err)
		require.Contains(t, err.Error(), "requires web_search tool support")
		require.Nil(t, drv.req)

		_, err = svc.Generate(context.Background(), GenerateRequest{PromptSlug: "short-domain-finder", Variables: map[string]string{"name": "test"}, UseTools: true})
		require.Error(t, err)
		require.Contains(t, err.Error(), "requires web_search tool support")
		require.Nil(t, drv.req)
	})
}

type stubPromptRegistry struct {
	prompt *prompt.Prompt
}

func (s stubPromptRegistry) Get(slug string) (*prompt.Prompt, error) { return s.prompt, nil }
func (s stubPromptRegistry) List() []*prompt.Prompt                  { return []*prompt.Prompt{s.prompt} }

func TestServiceValidateResponseBrandPlanSchemaRef(t *testing.T) {
	svc := &Service{Catalog: schema.NewCatalog(filepath.Join("..", "..", "schemas"))}
	def := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "brand-plan",
			ResponseSchema: map[string]any{"$ref": "ailink/v0/brand-plan-response"},
		},
	}

	err := svc.validateResponse(def, []byte(`{"summary":"launch plan ready"}`))
	require.NoError(t, err)
}

func TestServiceValidateResponseBrandPlanSchemaRefRejectsMissingNestedFields(t *testing.T) {
	svc := &Service{Catalog: schema.NewCatalog(filepath.Join("..", "..", "schemas"))}
	def := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "brand-plan",
			ResponseSchema: map[string]any{"$ref": "ailink/v0/brand-plan-response"},
		},
	}

	invalid := `{
		"summary":"launch plan ready",
		"mentions":[
			{"source":"web"}
		]
	}`

	err := svc.validateResponse(def, []byte(invalid))
	require.Error(t, err)
	require.Contains(t, err.Error(), "response schema validation failed")
}

func TestServiceValidateResponseSearchBulkSchemaRef(t *testing.T) {
	svc := &Service{Catalog: schema.NewCatalog(filepath.Join("..", "..", "schemas"))}
	def := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "name-availability-bulk",
			ResponseSchema: map[string]any{"$ref": "ailink/v0/search-bulk-response"},
		},
	}

	valid := `{
		"items":[
			{"name":"alpha","summary":"clear","risk_level":"low"}
		]
	}`
	err := svc.validateResponse(def, []byte(valid))
	require.NoError(t, err)
}

// timeoutSearchHarness assembles a Service backed by recordingDriver so the
// timeout-propagation tests can inspect the context.Deadline the driver
// observes. The fixture mirrors TestServiceSearchDropsSearchParametersForNonXAI
// shape; only the driver's recording fields are interrogated.
func timeoutSearchHarness(t *testing.T, configDefault time.Duration) (*Service, *recordingDriver) {
	t.Helper()
	drv := &recordingDriver{name: "openai"}
	providers := &Registry{cfg: Config{DefaultProvider: "p", DefaultTimeout: configDefault}}
	providers.cfg.Providers = map[string]ProviderInstanceConfig{
		"p": {
			Enabled:     true,
			AIProvider:  "openai",
			Models:      map[string]string{"default": "m"},
			Credentials: []CredentialConfig{{APIKey: "k"}},
		},
	}
	providers.drivers = map[string]driver.Driver{"p:p0": drv}
	promptDef := &prompt.Prompt{Config: prompt.Config{
		Slug:           "name-availability",
		SystemTemplate: "sys",
		UserTemplate:   "usr",
	}}
	return &Service{Providers: providers, Registry: stubPromptRegistry{prompt: promptDef}}, drv
}

func TestServiceSearchHonorsRequestTimeoutSec(t *testing.T) {
	svc, drv := timeoutSearchHarness(t, 60*time.Second)

	before := time.Now()
	_, err := svc.Search(context.Background(), SearchRequest{
		Name:       "test",
		PromptSlug: "name-availability",
		TimeoutSec: 5,
	})
	require.NoError(t, err)

	require.True(t, drv.hadDeadline, "driver context should have a deadline")
	remaining := time.Until(drv.deadline)
	// Deadline should be ~5s out (the request's TimeoutSec), not ~60s (the
	// config default). Allow a 1s slack for test execution overhead in
	// either direction.
	require.LessOrEqual(t, remaining, 6*time.Second, "deadline farther than request timeout suggests override didn't apply")
	require.GreaterOrEqual(t, remaining, 4*time.Second, "deadline closer than request timeout suggests aggressive clamp")
	// Sanity-check that the deadline was set after our before-call timestamp.
	require.True(t, drv.deadline.After(before), "deadline must be in the future relative to test start")
}

func TestServiceSearchFallsBackToConfigDefaultWhenTimeoutSecZero(t *testing.T) {
	// Pick a config default that's distinguishable from the package
	// defaultTimeout constant (60s) so a regression that loses the config
	// path is caught.
	svc, drv := timeoutSearchHarness(t, 30*time.Second)

	_, err := svc.Search(context.Background(), SearchRequest{
		Name:       "test",
		PromptSlug: "name-availability",
		TimeoutSec: 0,
	})
	require.NoError(t, err)

	require.True(t, drv.hadDeadline)
	remaining := time.Until(drv.deadline)
	require.LessOrEqual(t, remaining, 31*time.Second, "deadline should track config default, not package fallback")
	require.GreaterOrEqual(t, remaining, 29*time.Second, "deadline should be ~config default")
}

func TestServiceGenerateHonorsRequestTimeoutSec(t *testing.T) {
	svc, drv := timeoutSearchHarness(t, 60*time.Second)

	_, err := svc.Generate(context.Background(), GenerateRequest{
		PromptSlug: "name-availability",
		Variables:  map[string]string{"name": "alpha"},
		TimeoutSec: 7,
	})
	require.NoError(t, err)

	require.True(t, drv.hadDeadline)
	remaining := time.Until(drv.deadline)
	require.LessOrEqual(t, remaining, 8*time.Second)
	require.GreaterOrEqual(t, remaining, 6*time.Second)
}

// TestServiceSearchRequestTimeoutOverridesShorterConfigDefault is the v0.2.5
// PR-2 regression guard for the direction that matters most in practice:
// a user passing `--timeout` longer than the configured default must produce
// a deadline that matches the request, not the (shorter) config default.
// Pre-PR-2 this case bypassed the user's intent because the call sites in
// `internal/cmd/check.go` left TimeoutSec at zero unconditionally; the
// service-layer override logic was already correct in isolation but never
// exercised.
func TestServiceSearchRequestTimeoutOverridesShorterConfigDefault(t *testing.T) {
	// Config default: 30s. Request: 90s. Expect ~90s, not ~30s.
	svc, drv := timeoutSearchHarness(t, 30*time.Second)

	_, err := svc.Search(context.Background(), SearchRequest{
		Name:       "test",
		PromptSlug: "name-availability",
		TimeoutSec: 90,
	})
	require.NoError(t, err)

	require.True(t, drv.hadDeadline)
	remaining := time.Until(drv.deadline)
	require.LessOrEqual(t, remaining, 91*time.Second, "deadline should track the request timeout (90s), not the shorter config default (30s)")
	require.GreaterOrEqual(t, remaining, 89*time.Second)
}

func TestResolveWebSearchMaxUses(t *testing.T) {
	if got := resolveWebSearchMaxUses(0, 0, 0, "quick"); got != 0 {
		t.Fatalf("expected 0 for unset quick depth, got %d", got)
	}
	if got := resolveWebSearchMaxUses(0, 0, 0, "deep"); got != deepWebSearchMaxUses {
		t.Fatalf("expected %d for deep depth, got %d", deepWebSearchMaxUses, got)
	}
	if got := resolveWebSearchMaxUses(0, 0, 2, "deep"); got != 2 {
		t.Fatalf("expected tool-level override 2, got %d", got)
	}
	if got := resolveWebSearchMaxUses(7, 0, 2, "deep"); got != 7 {
		t.Fatalf("expected global override 7, got %d", got)
	}
	if got := resolveWebSearchMaxUses(7, 12, 2, "quick"); got != 12 {
		t.Fatalf("expected provider override 12, got %d", got)
	}

	// Verify buildSearchParams preserves tool-level max_uses for both Search and Generate.
	params := buildSearchParams([]prompt.ToolConfig{
		{Type: "web_search", Config: map[string]any{"max_uses": 2}},
	}, true)
	if params == nil || params.MaxUses != 2 {
		t.Fatalf("expected buildSearchParams to preserve tool max_uses=2, got %+v", params)
	}
}

func TestServicePreservesToolMaxUsesAndDowngradesPartialResponses(t *testing.T) {
	promptDef := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "name-availability",
			SystemTemplate: "sys",
			UserTemplate:   "usr {{name}}",
			Tools: []prompt.ToolConfig{
				{Type: "web_search", Config: map[string]any{"max_uses": 2}},
			},
		},
	}

	newSvc := func(resp *driver.Response) (*Service, *recordingDriver) {
		drv := &recordingDriver{name: "anthropic", resp: resp}
		providers := &Registry{cfg: Config{DefaultProvider: "p"}}
		providers.cfg.Providers = map[string]ProviderInstanceConfig{
			"p": {
				Enabled:     true,
				AIProvider:  "anthropic",
				Models:      map[string]string{"default": "claude-sonnet-4-6"},
				Credentials: []CredentialConfig{{APIKey: "k"}},
			},
		}
		providers.drivers = map[string]driver.Driver{"p:p0": drv}
		return &Service{Providers: providers, Registry: stubPromptRegistry{prompt: promptDef}}, drv
	}

	// Both Search and Generate must preserve prompt tool-level max_uses=2 even after clearing Tools.
	svc, drv := newSvc(&driver.Response{
		Content:  []content.ContentBlock{{Type: content.ContentTypeText, Text: `{"summary":"looks clear","risk_level":"low","likely_available":true}`}},
		Partial:  true,
		Warnings: []string{"web_search partial: max_uses_exceeded after 1 grounded search(es)"},
	})
	searchResp, err := svc.Search(context.Background(), SearchRequest{Name: "test", PromptSlug: "name-availability", UseTools: true})
	require.NoError(t, err)
	require.NotNil(t, drv.req)
	require.NotNil(t, drv.req.SearchParameters)
	require.Equal(t, 2, drv.req.SearchParameters.MaxUses)
	require.True(t, searchResp.Partial)
	require.Len(t, searchResp.Warnings, 1)
	require.Equal(t, "unknown", searchResp.RiskLevel)
	require.Nil(t, searchResp.LikelyAvailable)

	genSvc, genDrv := newSvc(&driver.Response{
		Content:  []content.ContentBlock{{Type: content.ContentTypeText, Text: `{"summary":"ok"}`}},
		Partial:  true,
		Warnings: []string{"web_search partial: max_uses_exceeded after 1 grounded search(es)"},
	})
	genResp, err := genSvc.Generate(context.Background(), GenerateRequest{
		PromptSlug: "name-availability",
		Variables:  map[string]string{"name": "test"},
		UseTools:   true,
	})
	require.NoError(t, err)
	require.NotNil(t, genDrv.req)
	require.NotNil(t, genDrv.req.SearchParameters)
	require.Equal(t, 2, genDrv.req.SearchParameters.MaxUses)
	require.True(t, genResp.Partial)
	require.Len(t, genResp.Warnings, 1)
}

func TestServicePartialSanitizationAcrossGenerateAndSchemaRecovery(t *testing.T) {
	catalog := schema.NewCatalog(filepath.Join("..", "..", "schemas"))

	newSvc := func(promptDef *prompt.Prompt, resp *driver.Response) *Service {
		drv := &recordingDriver{name: "anthropic", resp: resp}
		providers := &Registry{cfg: Config{DefaultProvider: "p"}}
		providers.cfg.Providers = map[string]ProviderInstanceConfig{
			"p": {
				Enabled:     true,
				AIProvider:  "anthropic",
				Models:      map[string]string{"default": "claude-sonnet-4-6"},
				Credentials: []CredentialConfig{{APIKey: "k"}},
			},
		}
		providers.drivers = map[string]driver.Driver{"p:p0": drv}
		return &Service{Providers: providers, Registry: stubPromptRegistry{prompt: promptDef}, Catalog: catalog}
	}

	// 1. Partial Generate sanitizes Raw JSON (nested items + top-level) and annotates partial/warnings.
	genPrompt := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "brand-proposal",
			SystemTemplate: "sys",
			UserTemplate:   "usr {{name}}",
			Tools:          []prompt.ToolConfig{{Type: "web_search"}},
		},
	}
	genSvc := newSvc(genPrompt, &driver.Response{
		Content: []content.ContentBlock{{
			Type: content.ContentTypeText,
			Text: `{"summary":"looks clear","risk_level":"low","likely_available":true,"items":[{"name":"alpha","risk_level":"low","likely_available":true},{"name":"beta","risk_level":"high","likely_available":false}]}`,
		}},
		Partial:  true,
		Warnings: []string{"web_search partial: max_uses_exceeded after 1 grounded search(es)"},
	})
	genResp, err := genSvc.Generate(context.Background(), GenerateRequest{
		PromptSlug: "brand-proposal",
		Variables:  map[string]string{"name": "alpha"},
		UseTools:   true,
	})
	require.NoError(t, err)
	require.True(t, genResp.Partial)
	require.Contains(t, string(genResp.Raw), `"partial":true`)
	require.Contains(t, string(genResp.Raw), `max_uses_exceeded`)
	require.NotContains(t, string(genResp.Raw), `"risk_level":"low"`)
	require.NotContains(t, string(genResp.Raw), `"likely_available":true`)
	require.Contains(t, string(genResp.Raw), `"risk_level":"high"`)

	// 2. Single-search schema-failure recovery still applies partial safeguards.
	searchPrompt := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "name-availability",
			SystemTemplate: "sys",
			UserTemplate:   "usr {{name}}",
			ResponseSchema: map[string]any{"$ref": "ailink/v0/search-response"},
			Tools:          []prompt.ToolConfig{{Type: "web_search"}},
		},
	}
	searchSvc := newSvc(searchPrompt, &driver.Response{
		Content: []content.ContentBlock{{
			Type: content.ContentTypeText,
			// Invalid mentions[0].source enum triggers schema validation error, returning recovered parsed + error.
			Text: `{"summary":"looks clear","risk_level":"low","likely_available":true,"mentions":[{"source":"invalid-enum","description":"x"}]}`,
		}},
		Partial:  true,
		Warnings: []string{"web_search partial: max_uses_exceeded after 1 grounded search(es)"},
	})
	recoveredSearch, err := searchSvc.Search(context.Background(), SearchRequest{Name: "alpha", PromptSlug: "name-availability", UseTools: true})
	require.Error(t, err)
	require.NotNil(t, recoveredSearch)
	require.True(t, recoveredSearch.Partial)
	require.Len(t, recoveredSearch.Warnings, 1)
	require.Equal(t, "unknown", recoveredSearch.RiskLevel)
	require.Nil(t, recoveredSearch.LikelyAvailable)

	// 3. Bulk schema-failure recovery applies partial safeguards and downgrades low/available items.
	bulkPrompt := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "name-availability-bulk",
			SystemTemplate: "sys",
			UserTemplate:   "usr {{names}}",
			ResponseSchema: map[string]any{"$ref": "ailink/v0/search-response"},
			Tools:          []prompt.ToolConfig{{Type: "web_search"}},
		},
	}
	bulkSvc := newSvc(bulkPrompt, &driver.Response{
		Content: []content.ContentBlock{{
			Type: content.ContentTypeText,
			// Missing top-level "summary" triggers schema error; lenient decoder recovers items.
			Text: `{"items":[{"name":"alpha","summary":"looks clear","risk_level":"low","likely_available":true}]}`,
		}},
		Partial:  true,
		Warnings: []string{"web_search partial: max_uses_exceeded after 1 grounded search(es)"},
	})
	recoveredBulk, err := bulkSvc.SearchBulk(context.Background(), BulkSearchRequest{
		Names:      []string{"alpha"},
		PromptSlug: "name-availability-bulk",
		UseTools:   true,
	})
	require.Error(t, err)
	require.NotNil(t, recoveredBulk)
	require.True(t, recoveredBulk.Partial)
	require.NotEmpty(t, recoveredBulk.Warnings)
	require.Len(t, recoveredBulk.Items, 1)
	require.Equal(t, "unknown", recoveredBulk.Items[0].RiskLevel)
	require.Nil(t, recoveredBulk.Items[0].LikelyAvailable)
}

func TestServicePartialSanitizationCaseVariantsAndDecodeErrors(t *testing.T) {
	catalog := schema.NewCatalog(filepath.Join("..", "..", "schemas"))

	newSvc := func(promptDef *prompt.Prompt, resp *driver.Response) *Service {
		drv := &recordingDriver{name: "anthropic", resp: resp}
		providers := &Registry{cfg: Config{DefaultProvider: "p"}}
		providers.cfg.Providers = map[string]ProviderInstanceConfig{
			"p": {
				Enabled:     true,
				AIProvider:  "anthropic",
				Models:      map[string]string{"default": "claude-sonnet-4-6"},
				Credentials: []CredentialConfig{{APIKey: "k"}},
			},
		}
		providers.drivers = map[string]driver.Driver{"p:p0": drv}
		return &Service{Providers: providers, Registry: stubPromptRegistry{prompt: promptDef}, Catalog: catalog}
	}

	// 1. Case-variant keys (Risk_Level / Likely_Available) are downgraded and canonicalized in Generate Raw.
	genPrompt := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "brand-proposal",
			SystemTemplate: "sys",
			UserTemplate:   "usr {{name}}",
			Tools:          []prompt.ToolConfig{{Type: "web_search"}},
		},
	}
	genSvc := newSvc(genPrompt, &driver.Response{
		Content: []content.ContentBlock{{
			Type: content.ContentTypeText,
			Text: `{"summary":"looks clear","Risk_Level":"low","Likely_Available":true}`,
		}},
		Partial:  true,
		Warnings: []string{"web_search partial: max_uses_exceeded after 1 grounded search(es)"},
	})
	genResp, err := genSvc.Generate(context.Background(), GenerateRequest{
		PromptSlug: "brand-proposal",
		Variables:  map[string]string{"name": "alpha"},
		UseTools:   true,
	})
	require.NoError(t, err)
	require.Contains(t, string(genResp.Raw), `"partial":true`)
	require.Contains(t, string(genResp.Raw), `"risk_level":"unknown"`)
	require.NotContains(t, string(genResp.Raw), "Risk_Level")
	require.NotContains(t, string(genResp.Raw), "Likely_Available")

	// 2. Decode failure on partial Search response still sanitizes RawResponseError.Raw.
	searchPrompt := &prompt.Prompt{
		Config: prompt.Config{
			Slug:           "name-availability",
			SystemTemplate: "sys",
			UserTemplate:   "usr {{name}}",
			Tools:          []prompt.ToolConfig{{Type: "web_search"}},
		},
	}
	searchSvc := newSvc(searchPrompt, &driver.Response{
		Content: []content.ContentBlock{{
			Type: content.ContentTypeText,
			Text: `{"summary":"looks clear","confidence":"high","risk_level":"low","likely_available":true}`,
		}},
		Partial:  true,
		Warnings: []string{"web_search partial: max_uses_exceeded after 1 grounded search(es)"},
	})
	_, err = searchSvc.Search(context.Background(), SearchRequest{Name: "alpha", PromptSlug: "name-availability", UseTools: true})
	require.Error(t, err)
	var rawErr *RawResponseError
	require.True(t, errors.As(err, &rawErr))
	require.Contains(t, string(rawErr.Raw), `"partial":true`)
	require.Contains(t, string(rawErr.Raw), `"risk_level":"unknown"`)
	require.NotContains(t, string(rawErr.Raw), `"likely_available":true`)
}
