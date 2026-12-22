package openai

import (
	"fmt"
	"strings"

	"github.com/namelens/namelens/internal/ailink/content"
	"github.com/namelens/namelens/internal/ailink/driver"
)

type chatCompletionRequest struct {
	Model          string           `json:"model"`
	Messages       []chatMessage    `json:"messages"`
	Tools          []map[string]any `json:"tools,omitempty"`
	ResponseFormat *responseFormat  `json:"response_format,omitempty"`
	Temperature    *float64         `json:"temperature,omitempty"`
	MaxTokens      *int             `json:"max_tokens,omitempty"`
}

type chatMessage struct {
	Role    string      `json:"role"`
	Content interface{} `json:"content"`
}

type responseFormat struct {
	Type       string            `json:"type"`
	JSONSchema *responseJSONSpec `json:"json_schema,omitempty"`
}

type responseJSONSpec struct {
	Name   string         `json:"name"`
	Strict bool           `json:"strict"`
	Schema map[string]any `json:"schema"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// responsesAPIRequest is for OpenAI's /v1/responses endpoint (used for web_search).
type responsesAPIRequest struct {
	Model           string                  `json:"model"`
	Input           []responsesInputMessage `json:"input"`
	Tools           []responsesTool         `json:"tools,omitempty"`
	Text            *responsesTextInput     `json:"text,omitempty"`
	Temperature     *float64                `json:"temperature,omitempty"`
	MaxOutputTokens *int                    `json:"max_output_tokens,omitempty"`
}

type responsesInputMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responsesTool struct {
	Type string `json:"type"`
}

type responsesTextInput struct {
	Format *responsesTextFormat `json:"format,omitempty"`
}

// responsesTextFormat uses the flat Responses API format where name/strict/schema
// sit directly on format (unlike /v1/chat/completions response_format.json_schema).
type responsesTextFormat struct {
	Type   string         `json:"type"`
	Name   string         `json:"name,omitempty"`
	Strict bool           `json:"strict,omitempty"`
	Schema map[string]any `json:"schema,omitempty"`
}

// useResponsesAPI returns true when the request asks for server-side web search.
func useResponsesAPI(req *driver.Request) bool {
	return len(extractOpenAIWebSearchTools(req)) > 0
}

func extractOpenAIWebSearchTools(req *driver.Request) []responsesTool {
	if req == nil {
		return nil
	}
	wantWeb := false
	if req.SearchParameters != nil {
		for _, src := range req.SearchParameters.Sources {
			switch strings.ToLower(strings.TrimSpace(src.Type)) {
			case "web", "web_search", "live_search":
				wantWeb = true
			}
		}
	}
	for _, t := range req.Tools {
		switch strings.ToLower(strings.TrimSpace(t.Type)) {
		case "web", "web_search", "live_search", "web_search_preview":
			wantWeb = true
		}
	}
	if !wantWeb {
		return nil
	}
	return []responsesTool{{Type: "web_search"}}
}

func buildResponsesRequest(req *driver.Request) (*responsesAPIRequest, error) {
	if req == nil {
		return nil, fmt.Errorf("request is required")
	}
	if strings.TrimSpace(req.Model) == "" {
		return nil, fmt.Errorf("model is required")
	}
	if len(req.Messages) == 0 {
		return nil, fmt.Errorf("messages are required")
	}

	input := make([]responsesInputMessage, 0, len(req.Messages))
	for _, msg := range req.Messages {
		text, err := extractTextContent(msg.Content)
		if err != nil {
			return nil, err
		}
		input = append(input, responsesInputMessage{
			Role:    msg.Role,
			Content: text,
		})
	}

	payload := &responsesAPIRequest{
		Model:           req.Model,
		Input:           input,
		Tools:           extractOpenAIWebSearchTools(req),
		Temperature:     req.Temperature,
		MaxOutputTokens: req.MaxTokens,
	}

	if req.ResponseFormat != nil {
		// OpenAI's Responses API forbids combining web_search with json_object mode.
		// Only attach text.format when using json_schema or when no web_search tool is active.
		if req.ResponseFormat.Type != "json_object" || len(payload.Tools) == 0 {
			format := &responsesTextFormat{Type: req.ResponseFormat.Type}
			if req.ResponseFormat.JSONSchema != nil {
				format.Name = req.ResponseFormat.JSONSchema.Name
				format.Strict = req.ResponseFormat.JSONSchema.Strict
				format.Schema = req.ResponseFormat.JSONSchema.Schema
			}
			payload.Text = &responsesTextInput{Format: format}
		}
	}

	return payload, nil
}

func extractTextContent(blocks []content.ContentBlock) (string, error) {
	var parts []string
	for _, block := range blocks {
		if block.Type != content.ContentTypeText {
			return "", fmt.Errorf("unsupported content type: %s", block.Type)
		}
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n"), nil
}

func buildChatRequest(req *driver.Request) (*chatCompletionRequest, error) {
	if req == nil {
		return nil, fmt.Errorf("request is required")
	}
	if strings.TrimSpace(req.Model) == "" {
		return nil, fmt.Errorf("model is required")
	}
	if req.SearchParameters != nil {
		// SearchParameters are an xAI-specific extension. They should not be sent to OpenAI.
		return nil, fmt.Errorf("search_parameters are not supported by openai driver")
	}

	messages, err := convertMessages(req.Messages)
	if err != nil {
		return nil, err
	}

	payload := &chatCompletionRequest{
		Model:          req.Model,
		Messages:       messages,
		Tools:          flattenTools(req.Tools),
		Temperature:    req.Temperature,
		MaxTokens:      req.MaxTokens,
		ResponseFormat: nil,
	}
	if req.ResponseFormat != nil {
		payload.ResponseFormat = &responseFormat{Type: req.ResponseFormat.Type}
		if req.ResponseFormat.JSONSchema != nil {
			payload.ResponseFormat.JSONSchema = &responseJSONSpec{
				Name:   req.ResponseFormat.JSONSchema.Name,
				Strict: req.ResponseFormat.JSONSchema.Strict,
				Schema: req.ResponseFormat.JSONSchema.Schema,
			}
		}
	}

	return payload, nil
}

func convertMessages(messages []content.Message) ([]chatMessage, error) {
	if len(messages) == 0 {
		return nil, fmt.Errorf("messages are required")
	}
	result := make([]chatMessage, 0, len(messages))
	for _, msg := range messages {
		contentValue, err := convertContent(msg.Content)
		if err != nil {
			return nil, err
		}
		result = append(result, chatMessage{Role: msg.Role, Content: contentValue})
	}
	return result, nil
}

func flattenTools(tools []driver.Tool) []map[string]any {
	if len(tools) == 0 {
		return nil
	}
	result := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		flat := map[string]any{"type": t.Type}
		for k, v := range t.Config {
			flat[k] = v
		}
		result = append(result, flat)
	}
	return result
}

func convertContent(blocks []content.ContentBlock) (interface{}, error) {
	if len(blocks) == 0 {
		return "", nil
	}
	if len(blocks) == 1 && blocks[0].Type == content.ContentTypeText {
		return blocks[0].Text, nil
	}

	converted := make([]contentBlock, 0, len(blocks))
	for _, block := range blocks {
		if block.Type != content.ContentTypeText {
			return nil, fmt.Errorf("unsupported content type: %s", block.Type)
		}
		converted = append(converted, contentBlock{Type: "text", Text: block.Text})
	}
	return converted, nil
}
