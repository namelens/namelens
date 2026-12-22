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

	// Inspect server-side web_search_tool_result blocks for execution errors and
	// locate the final text segment after the last server tool interaction.
	lastToolIdx := -1
	succeededSearches := 0
	var searchErrors []string
	var maxUsesErrors []string
	for i, block := range resp.Content {
		switch block.Type {
		case "server_tool_use":
			lastToolIdx = i
		case "web_search_tool_result":
			lastToolIdx = i
			var errObj webSearchToolResultError
			if len(block.Content) > 0 && json.Unmarshal(block.Content, &errObj) == nil && errObj.Type == "web_search_tool_result_error" {
				code := strings.TrimSpace(errObj.ErrorCode)
				if code == "" {
					code = "unknown"
				}
				if code == "max_uses_exceeded" {
					maxUsesErrors = append(maxUsesErrors, code)
				} else {
					searchErrors = append(searchErrors, code)
				}
			} else {
				succeededSearches++
			}
		}
	}
	if len(searchErrors) > 0 {
		return nil, fmt.Errorf("web_search tool failed: %s", strings.Join(searchErrors, ", "))
	}
	if len(maxUsesErrors) > 0 && succeededSearches == 0 {
		return nil, fmt.Errorf("web_search tool failed: %s", strings.Join(maxUsesErrors, ", "))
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

// selectFinalJSONText extracts the final JSON payload from post-tool text blocks.
// It fails closed if a trailing block clearly attempts to emit JSON that is
// malformed, prefers standalone JSON/fenced-JSON blocks over inline prose
// snippets, and avoids falling back to earlier blocks over a broken final answer.
func selectFinalJSONText(textParts []string) (string, error) {
	if len(textParts) == 0 {
		return "", nil
	}
	if len(textParts) == 1 {
		return extractJSON(textParts[0]), nil
	}

	// Check the last block first: if it looks like a standalone JSON attempt
	// (starts with '{' or contains a ```json fence) but is malformed, fail closed
	// rather than silently falling back to an earlier assessment block.
	last := strings.TrimSpace(textParts[len(textParts)-1])
	if looksLikeStandaloneJSONAttempt(last) {
		candidate := extractJSON(last)
		if !strings.HasPrefix(candidate, "{") || !json.Valid([]byte(candidate)) {
			return "", fmt.Errorf("malformed JSON in final response block")
		}
		return candidate, nil
	}

	// Prefer the last standalone JSON (or ```json fenced) block so trailing prose
	// containing inline quoted JSON objects cannot override the assessment.
	for i := len(textParts) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(textParts[i])
		if !looksLikeStandaloneJSONAttempt(trimmed) {
			continue
		}
		candidate := extractJSON(trimmed)
		if strings.HasPrefix(candidate, "{") && json.Valid([]byte(candidate)) {
			return candidate, nil
		}
		return "", fmt.Errorf("malformed JSON in response block")
	}

	// Fallback: scan backward for any valid JSON object, then joined text.
	for i := len(textParts) - 1; i >= 0; i-- {
		candidate := extractJSON(textParts[i])
		if strings.HasPrefix(candidate, "{") && json.Valid([]byte(candidate)) {
			return candidate, nil
		}
	}
	return extractJSON(strings.Join(textParts, "\n")), nil
}

func looksLikeStandaloneJSONAttempt(trimmed string) bool {
	return strings.HasPrefix(trimmed, "{") ||
		strings.Contains(trimmed, "```json") ||
		(strings.HasPrefix(trimmed, "```") && strings.Contains(trimmed, "{"))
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
