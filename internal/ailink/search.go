package ailink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/fulmenhq/gofulmen/schema"
	"github.com/namelens/namelens/internal/ailink/content"
	"github.com/namelens/namelens/internal/ailink/driver"
	"github.com/namelens/namelens/internal/ailink/prompt"
)

const (
	defaultPromptSlug    = "name-availability"
	defaultTimeout       = 60 * time.Second
	maxTimeout           = 5 * time.Minute
	deepWebSearchMaxUses = 10
)

func resolveWebSearchMaxUses(globalMax, providerMax, toolMax int, depth string) int {
	if providerMax > 0 {
		return providerMax
	}
	if globalMax > 0 {
		return globalMax
	}
	if toolMax > 0 {
		return toolMax
	}
	if strings.EqualFold(strings.TrimSpace(depth), "deep") {
		return deepWebSearchMaxUses
	}
	return 0
}

func parseToolMaxUses(cfg map[string]any) int {
	if len(cfg) == 0 {
		return 0
	}
	v, ok := cfg["max_uses"]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int:
		if n > 0 {
			return n
		}
	case int64:
		if n > 0 {
			return int(n)
		}
	case float64:
		if n >= 1 {
			return int(n)
		}
	}
	return 0
}

// Service coordinates prompt loading, provider selection, and driver execution.
type Service struct {
	Providers *Registry
	Registry  prompt.Registry
	Catalog   *schema.Catalog
}

// Search runs an expert search using a role-selected provider.
func (s *Service) Search(ctx context.Context, req SearchRequest) (*SearchResponse, error) {
	if s == nil || s.Providers == nil {
		return nil, errors.New("ailink provider registry not configured")
	}
	if s.Registry == nil {
		return nil, errors.New("ailink prompt registry not configured")
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errors.New("name is required")
	}

	slug := strings.TrimSpace(req.PromptSlug)
	if slug == "" {
		slug = defaultPromptSlug
	}

	promptDef, err := s.Registry.Get(slug)
	if err != nil {
		return nil, err
	}

	systemPrompt, userPrompt, err := renderPrompt(promptDef, name, req.Depth)
	if err != nil {
		return nil, err
	}

	tools := promptTools(promptDef, req.UseTools)

	// search_parameters is an xAI-specific extension used to enable server-side web/X search.
	// Other providers (e.g. OpenAI) should run without search rather than failing.
	searchParams := buildSearchParams(promptDef.Config.Tools, req.UseTools)

	messages := []content.Message{
		{Role: "system", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: systemPrompt}}},
		{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: userPrompt}}},
	}

	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = slug
	}

	resolved, err := s.Providers.ResolveWithDepth(role, promptDef, req.Model, req.Depth)
	if err != nil {
		return nil, err
	}
	if err := validatePromptProviderCompatibility(s.Providers, promptDef, resolved); err != nil {
		return nil, err
	}

	if searchParams != nil {
		searchParams.MaxUses = resolveWebSearchMaxUses(s.Providers.cfg.WebSearchMaxUses, resolved.Provider.WebSearchMaxUses, searchParams.MaxUses, req.Depth)
	}

	driverReq := &driver.Request{
		Model:            resolved.Model,
		Messages:         messages,
		Tools:            tools,
		SearchParameters: searchParams,
		ResponseFormat:   responseFormatForProvider(resolved, promptDef, s.Catalog),
		PromptSlug:       promptDef.Config.Slug,
	}

	if driverReq.SearchParameters != nil {
		driverReq.Tools = nil // Prefer search_parameters for search-capable drivers; avoid conflicts
	}

	// Live web search is supported on xAI, OpenAI (/v1/responses), and Anthropic
	// (web_search_20250305). Other drivers (or requests without attached search
	// tools) run offline with tool instructions stripped.
	if !driverSupportsWebSearch(resolved.Driver) || (resolved.Driver.Name() != "xai" && !requestHasProviderWebSearch(resolved.Driver.Name(), driverReq)) {
		driverReq.SearchParameters = nil
		driverReq.Tools = nil
		// Strip tool-related instructions from the prompt to prevent hallucination.
		// Models like Claude may hallucinate tool calls when instructed to use tools
		// but no actual tool definitions are provided.
		for i := range driverReq.Messages {
			for j := range driverReq.Messages[i].Content {
				driverReq.Messages[i].Content[j].Text = stripToolInstructions(driverReq.Messages[i].Content[j].Text)
			}
		}
	} else if resolved.Driver.Name() != "xai" {
		// OpenAI and Anthropic support web_search, not x_search; rewrite x_search
		// guidance so the model does not invent X-only tool results.
		for i := range driverReq.Messages {
			for j := range driverReq.Messages[i].Content {
				driverReq.Messages[i].Content[j].Text = stripXSearchInstructions(driverReq.Messages[i].Content[j].Text)
			}
		}
		// OpenAI Responses API forbids json_object alongside web_search.
		if resolved.Driver.Name() == "openai" && driverReq.ResponseFormat != nil && driverReq.ResponseFormat.Type == "json_object" {
			driverReq.ResponseFormat = nil
		}
	}

	duration := s.Providers.cfg.DefaultTimeout
	if duration <= 0 {
		duration = defaultTimeout
	}
	if req.TimeoutSec > 0 {
		duration = time.Duration(req.TimeoutSec) * time.Second
	}
	if duration > maxTimeout {
		duration = maxTimeout
	}

	ctx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()

	resp, err := resolved.Driver.Complete(ctx, driverReq)
	if err != nil {
		// If OpenAI rejects json_schema, retry once with json_object.
		if resolved.Driver.Name() == "openai" && isOpenAIUnsupportedSchemaError(err) {
			fallbackToJSONObject(driverReq)
			resp, err = resolved.Driver.Complete(ctx, driverReq)
			if err != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	raw := extractContent(resp)
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("empty response content")
	}

	outRaw := []byte(raw)
	if resp.Partial {
		outRaw = sanitizePartialRawJSON(outRaw, resp.Warnings)
	}

	parsed, err := decodeSearchResponse([]byte(raw))
	if err != nil {
		return nil, &RawResponseError{Err: err, Raw: json.RawMessage(outRaw)}
	}

	valErr := s.validateResponse(promptDef, []byte(raw))
	if resp.Partial {
		applyPartialSearchSafeguards(parsed, resp.Warnings)
	}

	if valErr != nil {
		// Preserve parsed fields to keep CLI output useful, but still signal schema failure.
		parsed.Raw = append(parsed.Raw[:0], outRaw...)
		parsed.Raw = truncateJSONRaw(parsed.Raw, rawLimit(s.Providers.cfg))
		return parsed, &RawResponseError{Err: valErr, Raw: json.RawMessage(outRaw)}
	}

	if isRawCaptureEnabled(s.Providers.cfg, req.IncludeRaw) {
		parsed.Raw = append(parsed.Raw[:0], outRaw...)
		parsed.Raw = truncateJSONRaw(parsed.Raw, rawLimit(s.Providers.cfg))
	} else {
		parsed.Raw = nil
	}

	return parsed, nil
}

// Generate runs a generation prompt with arbitrary variables.
func (s *Service) Generate(ctx context.Context, req GenerateRequest) (*GenerateResponse, error) {
	if s == nil || s.Providers == nil {
		return nil, errors.New("ailink provider registry not configured")
	}
	if s.Registry == nil {
		return nil, errors.New("ailink prompt registry not configured")
	}

	slug := strings.TrimSpace(req.PromptSlug)
	if slug == "" {
		return nil, errors.New("prompt slug is required")
	}

	promptDef, err := s.Registry.Get(slug)
	if err != nil {
		return nil, err
	}

	// Validate required variables
	for _, required := range promptDef.Config.Input.RequiredVariables {
		if val, ok := req.Variables[required]; !ok || strings.TrimSpace(val) == "" {
			return nil, fmt.Errorf("required variable %q not provided", required)
		}
	}

	depth := strings.TrimSpace(req.Depth)
	if depth == "" {
		depth = "quick"
	}

	systemPrompt, userPrompt, err := renderPromptWithVars(promptDef, req.Variables, depth)
	if err != nil {
		return nil, err
	}

	tools := promptTools(promptDef, req.UseTools)

	// search_parameters is an xAI-specific extension used to enable server-side web/X search.
	// Other providers (e.g. OpenAI) should run without search rather than failing.
	searchParams := buildSearchParams(promptDef.Config.Tools, req.UseTools)

	messages := []content.Message{
		{Role: "system", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: systemPrompt}}},
		{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: userPrompt}}},
	}

	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = slug
	}

	resolved, err := s.Providers.ResolveWithDepth(role, promptDef, req.Model, depth)
	if err != nil {
		return nil, err
	}
	if err := validatePromptProviderCompatibility(s.Providers, promptDef, resolved); err != nil {
		return nil, err
	}

	if searchParams != nil {
		searchParams.MaxUses = resolveWebSearchMaxUses(s.Providers.cfg.WebSearchMaxUses, resolved.Provider.WebSearchMaxUses, searchParams.MaxUses, req.Depth)
	}

	driverReq := &driver.Request{
		Model:            resolved.Model,
		Messages:         messages,
		Tools:            tools,
		SearchParameters: searchParams,
		ResponseFormat:   responseFormatForProvider(resolved, promptDef, s.Catalog),
		PromptSlug:       promptDef.Config.Slug,
	}

	if driverReq.SearchParameters != nil {
		driverReq.Tools = nil
	}

	// Live web search is supported on xAI, OpenAI (/v1/responses), and Anthropic
	// (web_search_20250305). Other drivers (or requests without attached search
	// tools) run offline with tool instructions stripped.
	if !driverSupportsWebSearch(resolved.Driver) || (resolved.Driver.Name() != "xai" && !requestHasProviderWebSearch(resolved.Driver.Name(), driverReq)) {
		driverReq.SearchParameters = nil
		driverReq.Tools = nil
		// Strip tool-related instructions from the prompt to prevent hallucination.
		// Models like Claude may hallucinate tool calls when instructed to use tools
		// but no actual tool definitions are provided.
		for i := range driverReq.Messages {
			for j := range driverReq.Messages[i].Content {
				driverReq.Messages[i].Content[j].Text = stripToolInstructions(driverReq.Messages[i].Content[j].Text)
			}
		}
	} else if resolved.Driver.Name() != "xai" {
		// OpenAI and Anthropic support web_search, not x_search; rewrite x_search
		// guidance so the model does not invent X-only tool results.
		for i := range driverReq.Messages {
			for j := range driverReq.Messages[i].Content {
				driverReq.Messages[i].Content[j].Text = stripXSearchInstructions(driverReq.Messages[i].Content[j].Text)
			}
		}
		// OpenAI Responses API forbids json_object alongside web_search.
		if resolved.Driver.Name() == "openai" && driverReq.ResponseFormat != nil && driverReq.ResponseFormat.Type == "json_object" {
			driverReq.ResponseFormat = nil
		}
	}

	duration := s.Providers.cfg.DefaultTimeout
	if duration <= 0 {
		duration = defaultTimeout
	}
	if req.TimeoutSec > 0 {
		duration = time.Duration(req.TimeoutSec) * time.Second
	}
	if duration > maxTimeout {
		duration = maxTimeout
	}

	ctx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()

	resp, err := resolved.Driver.Complete(ctx, driverReq)
	if err != nil {
		// If OpenAI rejects json_schema, retry once with json_object.
		if resolved.Driver.Name() == "openai" && isOpenAIUnsupportedSchemaError(err) {
			fallbackToJSONObject(driverReq)
			resp, err = resolved.Driver.Complete(ctx, driverReq)
			if err != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	raw := extractContent(resp)
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("empty response content")
	}

	valErr := s.validateResponse(promptDef, []byte(raw))
	outRaw := []byte(raw)
	if resp.Partial {
		outRaw = sanitizePartialRawJSON(outRaw, resp.Warnings)
	}
	if valErr != nil {
		return nil, &RawResponseError{Err: valErr, Raw: json.RawMessage(outRaw)}
	}

	response := &GenerateResponse{
		Raw:      json.RawMessage(outRaw),
		Partial:  resp.Partial,
		Warnings: append([]string(nil), resp.Warnings...),
	}
	if isRawCaptureEnabled(s.Providers.cfg, req.IncludeRaw) {
		response.Raw = truncateJSONRaw(response.Raw, rawLimit(s.Providers.cfg))
	}

	return response, nil
}

func applyPartialSearchSafeguards(parsed *SearchResponse, warnings []string) {
	if parsed == nil {
		return
	}
	parsed.Partial = true
	if len(warnings) > 0 {
		parsed.Warnings = append([]string(nil), warnings...)
	}
	if strings.TrimSpace(parsed.RiskLevel) == "" || strings.EqualFold(strings.TrimSpace(parsed.RiskLevel), "low") {
		parsed.RiskLevel = "unknown"
	}
	if parsed.LikelyAvailable != nil && *parsed.LikelyAvailable {
		parsed.LikelyAvailable = nil
	}
}

// sanitizePartialRawJSON downgrades optimistic availability/risk verdicts
// recursively inside a partial JSON payload (matching keys case-insensitively
// to match encoding/json decoding semantics) and annotates the top-level object
// with canonical partial=true and warnings so downstream raw-JSON consumers
// cannot present a budget-capped search as a completed low-risk clearance.
func sanitizePartialRawJSON(raw []byte, warnings []string) []byte {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return raw
	}
	sanitizePartialMap(root)
	// Remove any case-variant partial/warnings keys before writing canonical ones.
	for k := range root {
		if strings.EqualFold(k, "partial") || strings.EqualFold(k, "warnings") {
			delete(root, k)
		}
	}
	root["partial"] = true
	if len(warnings) > 0 {
		root["warnings"] = append([]string(nil), warnings...)
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		return raw
	}
	return encoded
}

func sanitizePartialMap(m map[string]any) {
	if m == nil {
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for _, k := range keys {
		v := m[k]
		switch {
		case strings.EqualFold(k, "risk_level"):
			if riskStr, ok := v.(string); ok {
				trimmed := strings.TrimSpace(riskStr)
				if trimmed == "" || strings.EqualFold(trimmed, "low") {
					delete(m, k)
					m["risk_level"] = "unknown"
					continue
				}
			}
		case strings.EqualFold(k, "likely_available"):
			if avail, ok := v.(bool); ok && avail {
				delete(m, k)
				continue
			}
		}
		sanitizePartialValue(v)
	}
}

func sanitizePartialValue(v any) {
	switch node := v.(type) {
	case map[string]any:
		sanitizePartialMap(node)
	case []any:
		for _, elem := range node {
			sanitizePartialValue(elem)
		}
	}
}

func promptTools(def *prompt.Prompt, enabled bool) []driver.Tool {
	if def == nil || !enabled {
		return nil
	}
	if len(def.Config.Tools) == 0 {
		return nil
	}

	tools := make([]driver.Tool, 0, len(def.Config.Tools))
	for _, tool := range def.Config.Tools {
		tools = append(tools, driver.Tool{Type: tool.Type, Config: tool.Config})
	}
	return tools
}

func driverSupportsWebSearch(drv driver.Driver) bool {
	if drv == nil {
		return false
	}
	switch drv.Name() {
	case "xai", "openai", "anthropic":
		return true
	default:
		return false
	}
}

func validatePromptProviderCompatibility(registry *Registry, def *prompt.Prompt, resolved *ResolvedProvider) error {
	if !promptRequiresLiveSearchProvider(def) {
		return nil
	}
	if resolved == nil || resolved.Driver == nil {
		return nil
	}
	if resolved.Driver.Name() == "xai" {
		return nil
	}
	if driverSupportsWebSearch(resolved.Driver) && hasWebSearchTools(def.Config.Tools) {
		return nil
	}

	suggestion := "configure an xAI, OpenAI, or Anthropic provider"
	if providerID := suggestedXAIProviderID(registry); providerID != "" {
		suggestion = fmt.Sprintf("use --provider %s", providerID)
	}

	return fmt.Errorf("prompt %q requires web_search tool support; selected provider %q cannot satisfy it in this integration. %s", def.Config.Slug, resolved.ProviderID, suggestion)
}

func hasWebSearchTools(tools []prompt.ToolConfig) bool {
	for _, tool := range tools {
		switch strings.ToLower(strings.TrimSpace(tool.Type)) {
		case "web", "web_search", "live_search", "web_search_preview", "web_search_20250305":
			return true
		}
	}
	return false
}

func promptRequiresLiveSearchProvider(def *prompt.Prompt) bool {
	if def == nil {
		return false
	}
	if !hasSearchTools(def.Config.Tools) {
		return false
	}

	// Most search-backed prompts can still run in an offline fallback mode on
	// non-xAI providers. short-domain-finder depends on live search to satisfy its
	// stricter response contract, so fail fast with guidance instead of surfacing a
	// later schema validation error.
	if strings.TrimSpace(def.Config.Slug) == "short-domain-finder" {
		return true
	}
	return promptResponseSchemaRef(def) == "ailink/v0/short-domain-finder-response"
}

func promptResponseSchemaRef(def *prompt.Prompt) string {
	if def == nil || len(def.Config.ResponseSchema) == 0 {
		return ""
	}
	ref, _ := def.Config.ResponseSchema["$ref"].(string)
	return strings.TrimSpace(ref)
}

func hasSearchTools(tools []prompt.ToolConfig) bool {
	for _, tool := range tools {
		switch strings.ToLower(strings.TrimSpace(tool.Type)) {
		case "web", "web_search", "x_search", "live_search", "web_search_preview", "web_search_20250305":
			return true
		}
	}
	return false
}

func suggestedXAIProviderID(registry *Registry) string {
	if registry == nil {
		return ""
	}
	ids := make([]string, 0, len(registry.cfg.Providers))
	for providerID, providerCfg := range registry.cfg.Providers {
		if !providerCfg.Enabled {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(providerCfg.AIProvider), "xai") {
			ids = append(ids, providerID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	sort.Strings(ids)
	return ids[0]
}

// buildSearchParams maps search-specific tools to xAI search_parameters.
func buildSearchParams(tools []prompt.ToolConfig, enabled bool) *driver.SearchParameters {
	if !enabled || len(tools) == 0 {
		return nil
	}
	params := &driver.SearchParameters{
		Mode:            "auto",
		ReturnCitations: true,
	}
	sourceMap := map[string]string{
		"web":                 "web",
		"web_search":          "web",
		"x_search":            "x",
		"live_search":         "web",
		"web_search_preview":  "web",
		"web_search_20250305": "web",
	}
	for _, tool := range tools {
		if srcType, ok := sourceMap[strings.ToLower(strings.TrimSpace(tool.Type))]; ok {
			params.Sources = append(params.Sources, driver.Source{Type: srcType})
			if srcType == "web" && params.MaxUses <= 0 {
				params.MaxUses = parseToolMaxUses(tool.Config)
			}
		}
	}
	if len(params.Sources) == 0 {
		return nil
	}
	return params
}

func renderPrompt(def *prompt.Prompt, name, depth string) (string, string, error) {
	if def == nil {
		return "", "", errors.New("prompt is required")
	}
	vars := map[string]string{
		"name":  name,
		"input": name,
	}
	if depth != "" {
		vars["depth"] = depth
	}

	system := applyVars(def.Config.SystemTemplate, vars)
	user := ""
	if depth != "" {
		if variant, ok := def.Config.DepthVariants[depth]; ok {
			user = variant
		}
	}
	if user == "" {
		user = def.Config.UserTemplate
	}
	if user == "" {
		user = "{{input}}"
	}
	user = applyVars(user, vars)

	if strings.TrimSpace(system) == "" {
		return "", "", errors.New("system prompt is required")
	}
	return system, user, nil
}

func applyVars(template string, vars map[string]string) string {
	result := template
	for key, value := range vars {
		result = strings.ReplaceAll(result, "{{"+key+"}}", value)
	}
	return result
}

// applyConditionals handles {{#if var}}content{{else}}fallback{{/if}} blocks.
// If the variable exists and is non-empty, the content is included; otherwise the fallback is used.
func applyConditionals(template string, vars map[string]string) string {
	result := template
	for {
		start := strings.Index(result, "{{#if")
		if start == -1 {
			break
		}
		tagEnd := strings.Index(result[start:], "}}")
		if tagEnd == -1 {
			break
		}
		tagEnd += start

		varName := strings.TrimSpace(result[start+len("{{#if") : tagEnd])
		blockStart := tagEnd + 2

		elseStart, elseEnd, endStart, endEnd := findConditionalBlock(result, blockStart)
		if endStart == -1 {
			break
		}

		ifContent := result[blockStart:endStart]
		elseContent := ""
		if elseStart != -1 {
			ifContent = result[blockStart:elseStart]
			elseContent = result[elseEnd:endStart]
		}

		value, exists := vars[varName]
		replacement := elseContent
		if exists && strings.TrimSpace(value) != "" {
			replacement = ifContent
		}

		result = result[:start] + replacement + result[endEnd:]
	}
	return result
}

func findConditionalBlock(input string, start int) (int, int, int, int) {
	depth := 0
	elseStart := -1
	elseEnd := -1

	pos := start
	for {
		openIdx := strings.Index(input[pos:], "{{")
		if openIdx == -1 {
			return -1, -1, -1, -1
		}
		openIdx += pos

		closeIdx := strings.Index(input[openIdx:], "}}")
		if closeIdx == -1 {
			return -1, -1, -1, -1
		}
		closeIdx += openIdx

		tag := strings.TrimSpace(input[openIdx+2 : closeIdx])
		switch {
		case tag == "#if" || strings.HasPrefix(tag, "#if "):
			depth++
		case tag == "/if":
			if depth == 0 {
				return elseStart, elseEnd, openIdx, closeIdx + 2
			}
			depth--
		case tag == "else" && depth == 0 && elseStart == -1:
			elseStart = openIdx
			elseEnd = closeIdx + 2
		}

		pos = closeIdx + 2
	}
}

// renderPromptWithVars renders a prompt template with arbitrary variables and conditionals.
func renderPromptWithVars(def *prompt.Prompt, vars map[string]string, depth string) (string, string, error) {
	if def == nil {
		return "", "", errors.New("prompt is required")
	}

	// Apply conditionals first, then variable substitution
	system := applyConditionals(def.Config.SystemTemplate, vars)
	system = applyVars(system, vars)

	user := ""
	if depth != "" {
		if variant, ok := def.Config.DepthVariants[depth]; ok {
			user = variant
		}
	}
	if user == "" {
		user = def.Config.UserTemplate
	}
	if user == "" {
		user = "{{concept}}" // Default for generate prompts
	}
	user = applyConditionals(user, vars)
	user = applyVars(user, vars)

	if strings.TrimSpace(system) == "" {
		return "", "", errors.New("system prompt is required")
	}
	return system, user, nil
}

func extractContent(resp *driver.Response) string {
	if resp == nil {
		return ""
	}
	if len(resp.Content) == 0 {
		return ""
	}
	parts := make([]string, 0, len(resp.Content))
	for _, block := range resp.Content {
		parts = append(parts, block.Text)
	}
	return strings.Join(parts, "\n")
}

func decodeSearchResponse(raw []byte) (*SearchResponse, error) {
	var parsed SearchResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if isEmptySearchResponse(parsed) {
		parsed.Raw = append(parsed.Raw[:0], raw...)
	}
	return &parsed, nil
}

func isEmptySearchResponse(resp SearchResponse) bool {
	if strings.TrimSpace(resp.Summary) != "" {
		return false
	}
	if strings.TrimSpace(resp.RiskLevel) != "" {
		return false
	}
	if resp.LikelyAvailable != nil {
		return false
	}
	if resp.Confidence != nil {
		return false
	}
	if len(resp.Insights) > 0 {
		return false
	}
	if len(resp.Mentions) > 0 {
		return false
	}
	if len(resp.Recommendations) > 0 {
		return false
	}
	return true
}

func (s *Service) validateResponse(def *prompt.Prompt, payload []byte) error {
	if def == nil {
		return nil
	}
	if len(def.Config.ResponseSchema) == 0 {
		return nil
	}
	if ref, ok := def.Config.ResponseSchema["$ref"].(string); ok && ref != "" {
		catalog := s.Catalog
		if catalog == nil {
			return errors.New("schema catalog not configured")
		}
		diagnostics, err := catalog.ValidateDataByID(ref, payload)
		if err != nil {
			return err
		}
		if len(diagnostics) > 0 {
			return fmt.Errorf("response schema validation failed: %s", diagnostics[0].Message)
		}
		return nil
	}

	schemaBytes, err := json.Marshal(def.Config.ResponseSchema)
	if err != nil {
		return fmt.Errorf("encode response schema: %w", err)
	}
	validator, err := schema.NewValidator(schemaBytes)
	if err != nil {
		return fmt.Errorf("compile response schema: %w", err)
	}
	diagnostics, err := validator.ValidateJSON(payload)
	if err != nil {
		return err
	}
	if len(diagnostics) > 0 {
		return fmt.Errorf("response schema validation failed: %s", diagnostics[0].Message)
	}
	return nil
}

// stripToolInstructions removes tool-related instructions from prompts when tools
// are not available. This prevents models like Claude from hallucinating tool calls
// when they see tool instructions but no actual tool definitions are provided.
// stripXSearchInstructions rewrites x_search and X-only search instructions for
// providers (like OpenAI) that support web_search but not x_search, preventing
// the model from fabricating X-tool results.
func stripXSearchInstructions(text string) string {
	replacer := strings.NewReplacer(
		"Start with broad x_search for mentions/handles on X, then web_search for domains, trademarks, unofficial sites, news.",
		"Use web_search for domains, trademarks, social/X mentions visible on the web, unofficial sites, and news (do not invent X results you did not observe via web_search).",
		"Search X deeply for handles/projects/mentions (including variations),",
		"Search the web deeply for handles, projects, and social/X mentions visible on the web (including variations; do not invent X results not observed via web_search),",
		"real-time internet and X ecosystem research",
		"real-time web research",
		"x_search",
		"web_search",
	)
	return replacer.Replace(text)
}

func stripToolInstructions(text string) string {
	// Remove lines containing tool-related instructions
	lines := strings.Split(text, "\n")
	var filtered []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		// Skip lines that instruct the model to use tools
		if strings.Contains(trimmed, "Use tools extensively") {
			continue
		}
		if strings.Contains(trimmed, "using available tools") {
			line = strings.Replace(line, " using available tools", "", 1)
		}
		filtered = append(filtered, line)
	}
	return strings.Join(filtered, "\n")
}
