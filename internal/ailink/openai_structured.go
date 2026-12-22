package ailink

import (
	"errors"
	"strings"

	"github.com/fulmenhq/gofulmen/schema"
	"github.com/namelens/namelens/internal/ailink/driver"
	"github.com/namelens/namelens/internal/ailink/prompt"
)

func responseFormatForProvider(resolved *ResolvedProvider, def *prompt.Prompt, catalog *schema.Catalog) *driver.ResponseFormat {
	if def == nil {
		return &driver.ResponseFormat{Type: "json_object"}
	}

	if resolved != nil && resolved.Driver != nil && resolved.Driver.Name() == "openai" {
		if schema := openAISchemaForPrompt(def, catalog); len(schema) > 0 {
			name := strings.TrimSpace(def.Config.Slug)
			if name == "" {
				name = "namelens_schema"
			}
			// OpenAI requires name to be alphanumeric/underscore.
			name = strings.NewReplacer("-", "_", ".", "_").Replace(name)
			return &driver.ResponseFormat{
				Type: "json_schema",
				JSONSchema: &driver.JSONSchema{
					Name:   name,
					Strict: true,
					Schema: schema,
				},
			}
		}
	}

	return &driver.ResponseFormat{Type: "json_object"}
}

func isOpenAIUnsupportedSchemaError(err error) bool {
	if err == nil {
		return false
	}
	var perr *driver.ProviderError
	if errors.As(err, &perr) && perr != nil && perr.StatusCode == 400 {
		msg := strings.ToLower(perr.Message)
		return strings.Contains(msg, "json_schema") ||
			strings.Contains(msg, "response_format") ||
			strings.Contains(msg, "text.format") ||
			strings.Contains(msg, "invalid schema")
	}
	return false
}

func fallbackToJSONObject(req *driver.Request) {
	if req == nil {
		return
	}
	if req.ResponseFormat == nil {
		return
	}
	// OpenAI's Responses API forbids combining web_search with json_object mode;
	// clear ResponseFormat so the model returns JSON per the prompt instructions.
	if requestHasOpenAIWebSearch(req) {
		req.ResponseFormat = nil
		return
	}
	req.ResponseFormat = &driver.ResponseFormat{Type: "json_object"}
}

func requestHasOpenAIWebSearch(req *driver.Request) bool {
	return requestHasProviderWebSearch("openai", req)
}

func requestHasProviderWebSearch(driverName string, req *driver.Request) bool {
	if req == nil {
		return false
	}
	if req.SearchParameters != nil {
		for _, src := range req.SearchParameters.Sources {
			switch strings.ToLower(strings.TrimSpace(src.Type)) {
			case "web", "web_search", "live_search":
				return true
			}
		}
	}
	for _, t := range req.Tools {
		switch strings.ToLower(strings.TrimSpace(t.Type)) {
		case "web", "web_search", "live_search":
			return true
		case "web_search_preview":
			if driverName == "openai" {
				return true
			}
		case "web_search_20250305":
			if driverName == "anthropic" {
				return true
			}
		}
	}
	return false
}
