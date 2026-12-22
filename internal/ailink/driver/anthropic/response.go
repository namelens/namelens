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
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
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

	if reason := strings.TrimSpace(resp.StopReason); reason != "" && reason != "end_turn" && reason != "stop_sequence" {
		if reason == "refusal" {
			return nil, fmt.Errorf("model refused request")
		}
		return nil, fmt.Errorf("response did not complete: stop_reason=%s", reason)
	}

	// Extract text content from response blocks (skipping server_tool_use and
	// web_search_tool_result blocks emitted during server-side web search).
	var textParts []string
	for _, block := range resp.Content {
		if block.Type == "text" && block.Text != "" {
			textParts = append(textParts, block.Text)
		}
	}

	// Prefer extracting a valid JSON object from the last text block that
	// contains one (server-side web search often emits pre-search narration
	// blocks before tool use, and trailing prose may contain non-JSON braces).
	text := ""
	for i := len(textParts) - 1; i >= 0; i-- {
		candidate := extractJSON(textParts[i])
		if strings.HasPrefix(candidate, "{") && json.Valid([]byte(candidate)) {
			text = candidate
			break
		}
	}
	if text == "" && len(textParts) > 0 {
		text = extractJSON(strings.Join(textParts, "\n"))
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
