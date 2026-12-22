package ailink

import (
	"encoding/json"
	"os"
	"sort"
	"strings"

	"github.com/fulmenhq/gofulmen/schema"
	"github.com/namelens/namelens/internal/ailink/prompt"
)

func openAISchemaForPrompt(def *prompt.Prompt, catalog *schema.Catalog) map[string]any {
	if def == nil {
		return nil
	}
	// Prompts that reuse the shared search-response base schema while requesting
	// additional prompt-specific top-level sections rely on open additionalProperties.
	// Closing them for OpenAI strict json_schema would prevent those sections from
	// being emitted, so leave them on non-strict JSON formatting.
	if usesOpenExtensionSchema(def) {
		return nil
	}
	schemaDef := def.Config.ResponseSchema
	if len(schemaDef) == 0 {
		return nil
	}

	// Prompts commonly reference schemas by $ref (e.g. "ailink/v0/name-phonetics-response").
	// OpenAI cannot resolve these IDs; expand them to an inline schema document.
	ref, ok := schemaDef["$ref"].(string)
	if !ok || strings.TrimSpace(ref) == "" {
		return normalizeOpenAIStrictSchema(schemaDef)
	}

	ref = strings.TrimSpace(ref)
	if catalog == nil {
		return nil
	}

	desc, err := catalog.GetSchema(ref)
	if err != nil {
		return nil
	}
	payload, err := os.ReadFile(desc.Path)
	if err != nil {
		return nil
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil
	}
	return normalizeOpenAIStrictSchema(decoded)
}

// normalizeOpenAIStrictSchema deep-clones a JSON Schema and enforces OpenAI
// strict structured-output constraints:
//   - every object node declares "additionalProperties": false
//   - every object node with "properties" lists all property keys in "required"
//   - top-level "$schema" / "$id" meta-keywords are stripped
func normalizeOpenAIStrictSchema(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return src
	}
	var cloned map[string]any
	if err := json.Unmarshal(raw, &cloned); err != nil {
		return src
	}
	delete(cloned, "$schema")
	delete(cloned, "$id")
	normalizeOpenAISchemaNode(cloned)
	return cloned
}

func normalizeOpenAISchemaNode(node map[string]any) {
	if node == nil {
		return
	}

	// OpenAI strict json_schema only accepts a specific set of string formats
	// (rejects e.g. "uri"). Strip unsupported format hints while preserving
	// local schema validation against the full original schema.
	if fmtVal, ok := node["format"].(string); ok && !isOpenAISupportedFormat(fmtVal) {
		delete(node, "format")
	}

	if isObjectSchema(node) {
		node["additionalProperties"] = false
		if props, ok := node["properties"].(map[string]any); ok {
			keys := make([]string, 0, len(props))
			for k, v := range props {
				keys = append(keys, k)
				if child, ok := v.(map[string]any); ok {
					normalizeOpenAISchemaNode(child)
				}
			}
			sort.Strings(keys)
			req := make([]any, len(keys))
			for i, k := range keys {
				req[i] = k
			}
			node["required"] = req
		}
	}

	if items, ok := node["items"].(map[string]any); ok {
		normalizeOpenAISchemaNode(items)
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		if list, ok := node[key].([]any); ok {
			for _, item := range list {
				if child, ok := item.(map[string]any); ok {
					normalizeOpenAISchemaNode(child)
				}
			}
		}
	}
	for _, defKey := range []string{"$defs", "definitions"} {
		if defs, ok := node[defKey].(map[string]any); ok {
			for _, v := range defs {
				if child, ok := v.(map[string]any); ok {
					normalizeOpenAISchemaNode(child)
				}
			}
		}
	}
}

func isObjectSchema(node map[string]any) bool {
	if t, ok := node["type"].(string); ok && t == "object" {
		return true
	}
	_, hasProps := node["properties"].(map[string]any)
	return hasProps
}

func usesOpenExtensionSchema(def *prompt.Prompt) bool {
	if def == nil {
		return false
	}
	switch strings.TrimSpace(def.Config.Slug) {
	case "brand-proposal", "domain-content":
		return true
	default:
		return false
	}
}

func isOpenAISupportedFormat(format string) bool {
	switch strings.TrimSpace(format) {
	case "date-time", "time", "date", "duration", "email", "hostname", "ipv4", "ipv6", "uuid":
		return true
	default:
		return false
	}
}
