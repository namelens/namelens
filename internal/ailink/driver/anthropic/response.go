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
	//
	// Partial-result policy:
	//   - Wire/protocol errors (empty/malformed content or invalid queries) always
	//     fail closed.
	//   - Soft/transient errors (max_uses_exceeded, too_many_requests, unavailable)
	//     fail closed when zero searches succeeded (no grounded results obtained),
	//     but are tolerated when at least one earlier search succeeded so Claude's
	//     final synthesis from partial live results can still be returned.
	lastToolIdx := -1
	succeededSearches := 0
	var hardSearchErrors []string
	var softSearchErrors []string
	for i, block := range resp.Content {
		switch block.Type {
		case "server_tool_use":
			lastToolIdx = i
		case "web_search_tool_result":
			lastToolIdx = i
			code, soft, err := validateWebSearchToolResult(block.Content)
			if err != nil {
				if soft {
					softSearchErrors = append(softSearchErrors, code)
				} else {
					hardSearchErrors = append(hardSearchErrors, code)
				}
			} else {
				succeededSearches++
			}
		}
	}
	if len(hardSearchErrors) > 0 {
		return nil, fmt.Errorf("web_search tool failed: %s", strings.Join(hardSearchErrors, ", "))
	}
	if len(softSearchErrors) > 0 && succeededSearches == 0 {
		return nil, fmt.Errorf("web_search tool failed: %s", strings.Join(softSearchErrors, ", "))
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

func isSoftWebSearchError(code string) bool {
	switch code {
	case "max_uses_exceeded", "too_many_requests", "unavailable":
		return true
	default:
		return false
	}
}

func validateWebSearchToolResult(raw json.RawMessage) (string, bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "empty_result_content", false, fmt.Errorf("empty_result_content")
	}
	var errObj webSearchToolResultError
	if json.Unmarshal(raw, &errObj) == nil && errObj.Type == "web_search_tool_result_error" {
		code := strings.TrimSpace(errObj.ErrorCode)
		if code == "" {
			code = "unknown"
		}
		return code, isSoftWebSearchError(code), fmt.Errorf("%s", code)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return "malformed_result_content", false, fmt.Errorf("malformed_result_content")
	}
	// Empty arrays [] are valid (a search query for a novel name may return zero hits),
	// but every present element must be a valid web_search_result object.
	for _, elem := range items {
		var item webSearchResultItem
		if err := json.Unmarshal(elem, &item); err != nil || item.Type != "web_search_result" {
			return "malformed_result_item", false, fmt.Errorf("malformed_result_item")
		}
	}
	return "", false, nil
}

type jsonCandidate struct {
	raw string
}

// selectFinalJSONText extracts the final JSON payload from joined post-tool text
// blocks in a single full-text scan:
//   - Scans the entire post-tool text (including past any closing code fences)
//   - Fails closed if any JSON-like object (containing '"') is malformed or truncated
//   - Fails closed if multiple valid JSON objects appear in the post-tool text
//     (preventing stale draft fallback or quoted search snippets from being
//     silently selected as the structured response)
//   - Returns the single valid JSON object when exactly one is present.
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
	if len(candidates) > 1 {
		return "", fmt.Errorf("ambiguous multiple JSON objects in response (%d found)", len(candidates))
	}
	return candidates[0].raw, nil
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
