package anthropic

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/namelens/namelens/internal/ailink/content"
	"github.com/namelens/namelens/internal/ailink/driver"
)

// messagesResponse is the response from the /v1/messages endpoint.
type messagesResponse struct {
	ID           string                 `json:"id"`
	Type         string                 `json:"type"`
	Role         string                 `json:"role"`
	Content      []responseContentBlock `json:"content"`
	Model        string                 `json:"model"`
	StopReason   string                 `json:"stop_reason"`
	StopSequence *string                `json:"stop_sequence,omitempty"`
	Usage        *usage                 `json:"usage,omitempty"`
}

// responseContentBlock represents a content block in the response.
type responseContentBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text,omitempty"`
	Content json.RawMessage `json:"content,omitempty"`
}

type webSearchToolResultError struct {
	Type      string `json:"type"`
	ErrorCode string `json:"error_code,omitempty"`
}

// usage contains token usage statistics.
type usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// toDriverResponse converts an Anthropic response to a driver.Response.
func toDriverResponse(resp *messagesResponse) (*driver.Response, error) {
	if resp == nil {
		return nil, fmt.Errorf("empty response")
	}

	reason := strings.TrimSpace(resp.StopReason)
	if reason == "refusal" {
		return nil, fmt.Errorf("model refused request")
	}
	if reason != "end_turn" && reason != "stop_sequence" {
		return nil, fmt.Errorf("response did not complete: stop_reason=%s", reason)
	}

	// Inspect server-side web_search_tool_result blocks for execution errors or
	// malformed content, and locate the final text segment after the last server
	// tool interaction.
	lastToolIdx := -1
	var searchErrors []string
	for i, block := range resp.Content {
		switch block.Type {
		case "server_tool_use":
			lastToolIdx = i
		case "web_search_tool_result":
			lastToolIdx = i
			if err := validateWebSearchToolResult(block.Content); err != nil {
				searchErrors = append(searchErrors, err.Error())
			}
		}
	}
	if len(searchErrors) > 0 {
		return nil, fmt.Errorf("web_search tool failed: %s", strings.Join(searchErrors, ", "))
	}

	// Extract text blocks only from the final segment after any server tool calls
	// so pre-search narration or provisional JSON cannot masquerade as the final answer.
	var textParts []string
	for i := lastToolIdx + 1; i < len(resp.Content); i++ {
		block := resp.Content[i]
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			textParts = append(textParts, block.Text)
		}
	}

	text, err := selectFinalJSONText(textParts)
	if err != nil {
		return nil, err
	}

	response := &driver.Response{
		Content: []content.ContentBlock{
			{Type: content.ContentTypeText, Text: text},
		},
		FinishReason: mapStopReason(resp.StopReason),
	}

	if resp.Usage != nil {
		response.Usage = &driver.Usage{
			PromptTokens:     resp.Usage.InputTokens,
			CompletionTokens: resp.Usage.OutputTokens,
			TotalTokens:      resp.Usage.InputTokens + resp.Usage.OutputTokens,
		}
	}

	return response, nil
}

type webSearchResultItem struct {
	Type string `json:"type"`
}

func validateWebSearchToolResult(raw json.RawMessage) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return fmt.Errorf("empty_result_content")
	}
	var errObj webSearchToolResultError
	if json.Unmarshal(raw, &errObj) == nil && errObj.Type == "web_search_tool_result_error" {
		code := strings.TrimSpace(errObj.ErrorCode)
		if code == "" {
			code = "unknown"
		}
		return fmt.Errorf("%s", code)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("malformed_result_content")
	}
	// Empty arrays [] are valid (a search query for a novel name may return zero hits),
	// but every present element must be a valid web_search_result object.
	for _, elem := range items {
		var item webSearchResultItem
		if err := json.Unmarshal(elem, &item); err != nil || item.Type != "web_search_result" {
			return fmt.Errorf("malformed_result_item")
		}
	}
	return nil
}

type jsonCandidate struct {
	raw string
}

// selectFinalJSONText extracts the final JSON payload from joined post-tool text
// blocks in a single full-text scan:
//   - Scans the entire post-tool text (including past any closing code fences)
//   - Fails closed if any JSON-like object (containing '"') is malformed or truncated
//   - When a single valid JSON object is present, returns it directly
//   - When multiple valid JSON objects are present, selects the last object that
//     carries structured response/assessment keys (ignoring quoted search snippets
//     such as {"title":"...","summary":"..."}), and fails closed if none match.
func selectFinalJSONText(textParts []string) (string, error) {
	if len(textParts) == 0 {
		return "", nil
	}
	joined := strings.Join(textParts, "\n")
	candidates, malformed := scanJSONCandidates(joined)
	if malformed {
		return "", fmt.Errorf("malformed JSON in response")
	}
	if len(candidates) == 0 {
		return extractJSON(joined), nil
	}
	if len(candidates) == 1 {
		return candidates[0].raw, nil
	}

	// Multiple valid JSON objects present: prefer the last object carrying
	// structured assessment/response keys so neither leading nor trailing quoted
	// search snippets can override a real assessment, while a later prose-prefixed
	// correction wins over an earlier draft assessment.
	for i := len(candidates) - 1; i >= 0; i-- {
		if looksLikeResponseObject(candidates[i].raw) {
			return candidates[i].raw, nil
		}
	}
	return "", fmt.Errorf("ambiguous multiple JSON objects in response without assessment fields")
}

func looksLikeResponseObject(raw string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return false
	}
	for _, key := range []string{
		"risk_level",
		"likely_available",
		"recommendations",
		"mentions",
		"insights",
		"items",
		"candidates",
		"pronunciation",
		"typeability",
		"overall_suitability",
		"brand_assessment",
		"domain_analysis",
		"domains",
		"concepts",
		"directions",
	} {
		if _, ok := fields[key]; ok {
			return true
		}
	}
	return false
}

// scanJSONCandidates scans the entire text for top-level JSON objects without
// short-circuiting on code fences. Harmless braced prose like "{draft}" is
// ignored, while any malformed/truncated object containing '"' sets malformed=true.
func scanJSONCandidates(text string) (candidates []jsonCandidate, malformed bool) {
	depth := 0
	objStart := -1
	inString := false
	escape := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if objStart == -1 {
			if ch == '{' {
				objStart = i
				depth = 1
				inString = false
				escape = false
			}
			continue
		}
		if escape {
			escape = false
			continue
		}
		if ch == '\\' && inString {
			escape = true
			continue
		}
		if ch == '"' {
			inString = !inString
			continue
		}
		if inString {
			continue
		}
		switch ch {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				candidate := text[objStart : i+1]
				if json.Valid([]byte(candidate)) {
					candidates = append(candidates, jsonCandidate{raw: candidate})
				} else if looksLikeJSONAttempt(candidate) {
					malformed = true
				}
				objStart = -1
			}
		}
	}
	if objStart != -1 && looksLikeJSONAttempt(text[objStart:]) {
		malformed = true
	}
	return candidates, malformed
}

func looksLikeJSONAttempt(s string) bool {
	return strings.Contains(s, `"`)
}

// extractJSON finds and extracts JSON content from response text.
// Handles cases where the model includes additional text before or around the JSON,
// such as when the model hallucinates tool calls.
func extractJSON(text string) string {
	text = strings.TrimSpace(text)

	// First, try to extract JSON from a ```json code block
	if idx := strings.Index(text, "```json"); idx != -1 {
		start := idx + 7 // len("```json")
		end := strings.Index(text[start:], "```")
		if end != -1 {
			return strings.TrimSpace(text[start : start+end])
		}
	}

	// Try to find a JSON object in the text
	// Look for the first '{' and match it to the closing '}'
	start := strings.Index(text, "{")
	if start == -1 {
		return stripMarkdownFences(text)
	}

	depth := 0
	inString := false
	escape := false
	for i := start; i < len(text); i++ {
		ch := text[i]
		if escape {
			escape = false
			continue
		}
		if ch == '\\' && inString {
			escape = true
			continue
		}
		if ch == '"' {
			inString = !inString
			continue
		}
		if inString {
			continue
		}
		switch ch {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[start : i+1]
			}
		}
	}

	// Fallback to original behavior
	return stripMarkdownFences(text)
}

// stripMarkdownFences removes markdown code fences (```json ... ``` or ``` ... ```)
// from the beginning and end of text. Anthropic sometimes wraps JSON responses
// in markdown fences despite being instructed not to.
func stripMarkdownFences(text string) string {
	text = strings.TrimSpace(text)

	// Match ```json\n ... \n``` or ``` ... ```
	if strings.HasPrefix(text, "```") {
		// Find first newline after opening fence
		firstNewline := strings.Index(text, "\n")
		if firstNewline != -1 {
			// Strip opening fence line
			text = text[firstNewline+1:]
		}
	}

	// Strip closing fence
	if strings.HasSuffix(text, "```") {
		text = strings.TrimSuffix(text, "```")
		text = strings.TrimSpace(text)
	}

	return text
}

// mapStopReason converts Anthropic stop reasons to standard finish reasons.
func mapStopReason(stopReason string) string {
	switch stopReason {
	case "end_turn":
		return "stop"
	case "max_tokens":
		return "length"
	case "stop_sequence":
		return "stop"
	case "tool_use":
		return "tool_calls"
	default:
		return stopReason
	}
}
