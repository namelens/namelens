package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/namelens/namelens/internal/ailink/content"
	"github.com/namelens/namelens/internal/ailink/driver"
)

func TestClientRequiresAPIKey(t *testing.T) {
	client := NewClient("", "")
	_, err := client.Complete(context.Background(), &driver.Request{
		Model:    "claude-3-haiku-20240307",
		Messages: []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}}},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "api key")
}

func TestClientSendsCorrectHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify Anthropic-specific headers
		require.Equal(t, "/messages", r.URL.Path)
		require.Equal(t, "test-api-key", r.Header.Get("x-api-key"))
		require.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))

		// Should NOT have Authorization header (that's OpenAI style)
		require.Empty(t, r.Header.Get("Authorization"))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "msg_123",
			"type": "message",
			"role": "assistant",
			"content": [{"type": "text", "text": "Hello!"}],
			"model": "claude-3-haiku-20240307",
			"stop_reason": "end_turn",
			"usage": {"input_tokens": 10, "output_tokens": 5}
		}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-api-key")
	client.HTTPClient = server.Client()

	resp, err := client.Complete(context.Background(), &driver.Request{
		Model: "claude-3-haiku-20240307",
		Messages: []content.Message{
			{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
}

func TestClientSendsRequestAndParsesResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))

		// Verify request structure
		require.Equal(t, "claude-3-haiku-20240307", payload["model"])
		require.NotNil(t, payload["max_tokens"])
		require.Equal(t, "You are helpful.", payload["system"])

		messages, ok := payload["messages"].([]any)
		require.True(t, ok)
		require.Len(t, messages, 1)

		msg := messages[0].(map[string]any)
		require.Equal(t, "user", msg["role"])

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "msg_123",
			"type": "message",
			"role": "assistant",
			"content": [{"type": "text", "text": "I can help with that!"}],
			"model": "claude-3-haiku-20240307",
			"stop_reason": "end_turn",
			"usage": {"input_tokens": 15, "output_tokens": 10}
		}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-api-key")
	client.HTTPClient = server.Client()

	resp, err := client.Complete(context.Background(), &driver.Request{
		Model: "claude-3-haiku-20240307",
		Messages: []content.Message{
			{Role: "system", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "You are helpful."}}},
			{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "Help me!"}}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, "stop", resp.FinishReason)
	require.NotNil(t, resp.Usage)
	require.Equal(t, 15, resp.Usage.PromptTokens)
	require.Equal(t, 10, resp.Usage.CompletionTokens)
	require.Equal(t, 25, resp.Usage.TotalTokens)
	require.Len(t, resp.Content, 1)
	require.Contains(t, resp.Content[0].Text, "help with that")
}

func TestClientHandlesMultipleContentBlocks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "msg_456",
			"type": "message",
			"role": "assistant",
			"content": [
				{"type": "text", "text": "First part."},
				{"type": "text", "text": "Second part."}
			],
			"model": "claude-3-haiku-20240307",
			"stop_reason": "end_turn"
		}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-api-key")
	client.HTTPClient = server.Client()

	resp, err := client.Complete(context.Background(), &driver.Request{
		Model: "claude-3-haiku-20240307",
		Messages: []content.Message{
			{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Len(t, resp.Content, 1)
	require.Contains(t, resp.Content[0].Text, "First part.")
	require.Contains(t, resp.Content[0].Text, "Second part.")
}

func TestClientErrorsOnNon2xx(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"Invalid API key"}}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "bad-key")
	client.HTTPClient = server.Client()

	_, err := client.Complete(context.Background(), &driver.Request{
		Model: "claude-3-haiku-20240307",
		Messages: []content.Message{
			{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}},
		},
	})
	require.Error(t, err)

	var perr *driver.ProviderError
	require.ErrorAs(t, err, &perr)
	require.Equal(t, 401, perr.StatusCode)
	require.Contains(t, perr.Message, "authentication_error")
}

func TestClientHandlesMaxTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))

		// Verify custom max_tokens is sent
		maxTokens, ok := payload["max_tokens"].(float64)
		require.True(t, ok)
		require.Equal(t, float64(1000), maxTokens)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "msg_789",
			"type": "message",
			"role": "assistant",
			"content": [{"type": "text", "text": "ok"}],
			"model": "claude-3-haiku-20240307",
			"stop_reason": "end_turn"
		}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-api-key")
	client.HTTPClient = server.Client()

	maxTokens := 1000
	resp, err := client.Complete(context.Background(), &driver.Request{
		Model:     "claude-3-haiku-20240307",
		MaxTokens: &maxTokens,
		Messages: []content.Message{
			{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, "stop", resp.FinishReason)
}

func TestClientName(t *testing.T) {
	client := NewClient("", "key")
	require.Equal(t, "anthropic", client.Name())
}

func TestClientCapabilities(t *testing.T) {
	client := NewClient("", "key")
	caps := client.Capabilities()
	require.True(t, caps.SupportsTools)
	require.False(t, caps.SupportsImages) // Claude doesn't generate images
	require.False(t, caps.SupportsStreaming)
}

func TestClientSendsWebSearchToolAndParsesInterleavedBlocks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/messages", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))
		tools, ok := payload["tools"].([]any)
		require.True(t, ok, "expected tools array in Anthropic request")
		require.Len(t, tools, 1)
		tool0 := tools[0].(map[string]any)
		require.Equal(t, "web_search_20250305", tool0["type"])
		require.Equal(t, "web_search", tool0["name"])
		require.Equal(t, float64(defaultWebSearchMaxUses), tool0["max_uses"])

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "msg_ws_1",
			"type": "message",
			"role": "assistant",
			"stop_reason": "end_turn",
			"content": [
				{"type": "text", "text": "Searching for {draft} info..."},
				{"type": "server_tool_use", "id": "srvtoolu_1", "name": "web_search", "input": {"query": "fulrun"}},
				{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": []},
				{"type": "text", "text": "{\"summary\":\"conflict found\",\"risk_level\":\"high\"}"}
			],
			"usage": {"input_tokens": 100, "output_tokens": 50}
		}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key")
	client.HTTPClient = server.Client()
	resp, err := client.Complete(context.Background(), &driver.Request{
		Model:            "claude-sonnet-4-6",
		Messages:         []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "check fulrun"}}}},
		SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}, {Type: "x"}}},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, "stop", resp.FinishReason)
	require.Len(t, resp.Content, 1)
	require.Equal(t, `{"summary":"conflict found","risk_level":"high"}`, resp.Content[0].Text)
}

func TestClientRejectsNonTerminalStopReasons(t *testing.T) {
	cases := []struct {
		name       string
		stopReason string
		wantErr    string
	}{
		{name: "empty stop_reason", stopReason: "", wantErr: "stop_reason="},
		{name: "refusal", stopReason: "refusal", wantErr: "refused"},
		{name: "pause_turn with valid json", stopReason: "pause_turn", wantErr: "stop_reason=pause_turn"},
		{name: "max_tokens with valid json", stopReason: "max_tokens", wantErr: "stop_reason=max_tokens"},
		{name: "context window exceeded", stopReason: "model_context_window_exceeded", wantErr: "stop_reason=model_context_window_exceeded"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","stop_reason":"` + tc.stopReason + `","content":[{"type":"text","text":"{\"summary\":\"partial\"}"}]}`))
			}))
			defer server.Close()

			client := NewClient(server.URL, "test-key")
			client.HTTPClient = server.Client()
			_, err := client.Complete(context.Background(), &driver.Request{
				Model:    "claude-sonnet-4-6",
				Messages: []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}}},
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestClientIgnoresTrailingHarmlessBracedProseAfterValidAnswer(t *testing.T) {
	for _, trailing := range []string{
		"References use {draft} notation.",
		"Malformed note {not: valid json}",
	} {
		resp, err := toDriverResponse(&messagesResponse{
			StopReason: "end_turn",
			Content: []responseContentBlock{
				{Type: "text", Text: `{"summary":"real answer","risk_level":"low"}`},
				{Type: "text", Text: trailing},
			},
		})
		require.NoError(t, err)
		require.Equal(t, `{"summary":"real answer","risk_level":"low"}`, resp.Content[0].Text)
	}
}

func TestClientRejectsMalformedFinalJSONAfterEarlierValidJSON(t *testing.T) {
	for _, malformed := range []string{
		`{"summary":"truncated`,
		`{"summary": broken}`,
		"```json\n{\"summary\": broken}\n```",
		"Final answer:\n{\"summary\": broken}",
		"Final answer:\n{\"summary\":\"truncated",
	} {
		_, err := toDriverResponse(&messagesResponse{
			StopReason: "end_turn",
			Content: []responseContentBlock{
				{Type: "text", Text: `{"summary":"earlier assessment","risk_level":"low"}`},
				{Type: "text", Text: malformed},
			},
		})
		require.Error(t, err, "expected error for malformed final block: %s", malformed)
		require.Contains(t, err.Error(), "malformed JSON")
	}
}

func TestClientFailsClosedOnAmbiguousMultipleJSONObjects(t *testing.T) {
	cases := []struct {
		name   string
		blocks []responseContentBlock
	}{
		{
			name: "leading quoted hit plus assessment in one block",
			blocks: []responseContentBlock{
				{Type: "text", Text: "Top hit: {\"title\":\"Fulrun\",\"summary\":\"A product\"}\n{\"summary\":\"conflict found\",\"risk_level\":\"high\"}"},
			},
		},
		{
			name: "assessment plus trailing quoted hit in one block",
			blocks: []responseContentBlock{
				{Type: "text", Text: "{\"summary\":\"conflict found\",\"risk_level\":\"high\"}\nSearch hit: {\"title\":\"Fulrun\",\"summary\":\"A product\"}"},
			},
		},
		{
			name: "earlier assessment plus prose-prefixed correction across blocks",
			blocks: []responseContentBlock{
				{Type: "text", Text: `{"summary":"earlier assessment","risk_level":"low"}`},
				{Type: "text", Text: `Final answer: {"summary":"conflict found"}`},
			},
		},
		{
			name: "multiple non-assessment objects",
			blocks: []responseContentBlock{
				{Type: "text", Text: "{\"title\":\"A\",\"summary\":\"hit 1\"}\n{\"title\":\"B\",\"summary\":\"hit 2\"}"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := toDriverResponse(&messagesResponse{
				StopReason: "end_turn",
				Content:    tc.blocks,
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "ambiguous multiple JSON objects")
		})
	}

	// Valid fenced JSON followed by malformed trailing JSON -> fails closed.
	_, err := toDriverResponse(&messagesResponse{
		StopReason: "end_turn",
		Content: []responseContentBlock{
			{Type: "text", Text: "```json\n{\"summary\":\"draft\"}\n```\nFinal: {\"summary\": broken}"},
		},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "malformed JSON")

	// Three-block layout: valid earlier block, malformed prose-prefixed middle block, harmless trailing prose -> fails closed.
	_, err = toDriverResponse(&messagesResponse{
		StopReason: "end_turn",
		Content: []responseContentBlock{
			{Type: "text", Text: `{"summary":"earlier","risk_level":"low"}`},
			{Type: "text", Text: "Final answer:\n{\"summary\": broken}"},
			{Type: "text", Text: "End of report."},
		},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "malformed JSON")
}

func TestClientRejectsWebSearchToolResultError(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name: "too_many_requests",
			body: `{
				"id": "msg_ws_err",
				"type": "message",
				"role": "assistant",
				"stop_reason": "end_turn",
				"content": [
					{"type": "server_tool_use", "id": "srvtoolu_1", "name": "web_search", "input": {"query": "fulrun"}},
					{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": {"type": "web_search_tool_result_error", "error_code": "too_many_requests"}},
					{"type": "text", "text": "{\"summary\":\"looks clear\",\"risk_level\":\"low\"}"}
				]
			}`,
			wantErr: "web_search tool failed: too_many_requests",
		},
		{
			name: "invalid_input fails closed even after prior empty result",
			body: `{
				"id": "msg_ws_invalid",
				"type": "message",
				"role": "assistant",
				"stop_reason": "end_turn",
				"content": [
					{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": []},
					{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_2", "content": {"type": "web_search_tool_result_error", "error_code": "invalid_input"}},
					{"type": "text", "text": "{\"summary\":\"looks clear\",\"risk_level\":\"low\"}"}
				]
			}`,
			wantErr: "web_search tool failed: invalid_input",
		},
		{
			name: "malformed null result content",
			body: `{
				"id": "msg_ws_null",
				"type": "message",
				"role": "assistant",
				"stop_reason": "end_turn",
				"content": [
					{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": null},
					{"type": "text", "text": "{\"summary\":\"looks clear\",\"risk_level\":\"low\"}"}
				]
			}`,
			wantErr: "web_search tool failed: empty_result_content",
		},
		{
			name: "malformed array element in result content",
			body: `{
				"id": "msg_ws_elem",
				"type": "message",
				"role": "assistant",
				"stop_reason": "end_turn",
				"content": [
					{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": [null]},
					{"type": "text", "text": "{\"summary\":\"looks clear\",\"risk_level\":\"low\"}"}
				]
			}`,
			wantErr: "web_search tool failed: malformed_result_item",
		},
		{
			name: "max_uses_exceeded with zero prior succeeded searches fails closed",
			body: `{
				"id": "msg_ws_zero_ok",
				"type": "message",
				"role": "assistant",
				"stop_reason": "end_turn",
				"content": [
					{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": {"type": "web_search_tool_result_error", "error_code": "max_uses_exceeded"}},
					{"type": "text", "text": "{\"summary\":\"looks clear\",\"risk_level\":\"low\"}"}
				]
			}`,
			wantErr: "web_search tool failed: max_uses_exceeded",
		},
		{
			name: "hard malformed error fails closed even after succeeded search",
			body: `{
				"id": "msg_ws_mixed_hard",
				"type": "message",
				"role": "assistant",
				"stop_reason": "end_turn",
				"content": [
					{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": [{"type": "web_search_result", "url": "https://example.com"}]},
					{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_2", "content": [null]},
					{"type": "text", "text": "{\"summary\":\"looks clear\",\"risk_level\":\"low\"}"}
				]
			}`,
			wantErr: "web_search tool failed: malformed_result_item",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			client := NewClient(server.URL, "test-key")
			client.HTTPClient = server.Client()
			_, err := client.Complete(context.Background(), &driver.Request{
				Model:            "claude-sonnet-4-6",
				Messages:         []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "check fulrun"}}}},
				SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}}},
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestBuildMessagesRequestValidation(t *testing.T) {
	tests := []struct {
		name    string
		req     *driver.Request
		wantErr string
	}{
		{
			name:    "nil request",
			req:     nil,
			wantErr: "request is required",
		},
		{
			name:    "empty model",
			req:     &driver.Request{Model: "", Messages: []content.Message{{Role: "user"}}},
			wantErr: "model is required",
		},
		{
			name:    "no messages",
			req:     &driver.Request{Model: "claude-3-haiku-20240307", Messages: nil},
			wantErr: "messages are required",
		},
		{
			name: "only system message",
			req: &driver.Request{
				Model:    "claude-3-haiku-20240307",
				Messages: []content.Message{{Role: "system", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "sys"}}}},
			},
			wantErr: "at least one non-system message",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := buildMessagesRequest(tt.req)
			require.Error(t, err)
			require.True(t, strings.Contains(err.Error(), tt.wantErr), "error %q should contain %q", err.Error(), tt.wantErr)
		})
	}
}

func TestStripMarkdownFences(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "no fences",
			input: `{"key": "value"}`,
			want:  `{"key": "value"}`,
		},
		{
			name:  "json fence",
			input: "```json\n{\"key\": \"value\"}\n```",
			want:  `{"key": "value"}`,
		},
		{
			name:  "plain fence",
			input: "```\n{\"key\": \"value\"}\n```",
			want:  `{"key": "value"}`,
		},
		{
			name:  "fence with whitespace",
			input: "  ```json\n{\"key\": \"value\"}\n```  ",
			want:  `{"key": "value"}`,
		},
		{
			name:  "nested content preserved",
			input: "```json\n{\"code\": \"```nested```\"}\n```",
			want:  `{"code": "` + "```nested```" + `"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stripMarkdownFences(tt.input)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestClientStripsMarkdownFencesFromResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Simulate Anthropic wrapping JSON in markdown fences
		_, _ = w.Write([]byte(`{
			"id": "msg_123",
			"type": "message",
			"role": "assistant",
			"content": [{"type": "text", "text": "` + "```json\\n{\\\"name\\\": \\\"test\\\"}\\n```" + `"}],
			"model": "claude-sonnet-4-6",
			"stop_reason": "end_turn"
		}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-api-key")
	client.HTTPClient = server.Client()

	resp, err := client.Complete(context.Background(), &driver.Request{
		Model: "claude-sonnet-4-6",
		Messages: []content.Message{
			{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Len(t, resp.Content, 1)
	// Should have stripped the markdown fences
	require.Equal(t, `{"name": "test"}`, resp.Content[0].Text)
}

func TestExtractJSON(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "plain json object",
			input: `{"name": "test"}`,
			want:  `{"name": "test"}`,
		},
		{
			name:  "json in markdown fence",
			input: "```json\n{\"name\": \"test\"}\n```",
			want:  `{"name": "test"}`,
		},
		{
			name:  "tool call junk before json",
			input: "<function_calls>\n<invoke name=\"web_search\">\n</invoke>\n</function_calls>\n{\"name\": \"test\"}",
			want:  `{"name": "test"}`,
		},
		{
			name:  "text before json",
			input: "Here is the result:\n\n{\"name\": \"test\", \"nested\": {\"key\": \"value\"}}",
			want:  `{"name": "test", "nested": {"key": "value"}}`,
		},
		{
			name:  "nested json objects",
			input: "{\"outer\": {\"inner\": \"value\"}}",
			want:  `{"outer": {"inner": "value"}}`,
		},
		{
			name:  "json with braces in strings",
			input: `{"text": "not a {brace} here", "name": "test"}`,
			want:  `{"text": "not a {brace} here", "name": "test"}`,
		},
		{
			name:  "json with escaped quotes",
			input: `{"text": "he said \"hello\"", "name": "test"}`,
			want:  `{"text": "he said \"hello\"", "name": "test"}`,
		},
		{
			name:  "no json returns original",
			input: "just plain text",
			want:  "just plain text",
		},
		{
			name:  "empty object",
			input: "prefix {} suffix",
			want:  `{}`,
		},
		{
			name:  "multiple objects gets first - known limitation",
			input: "{\"first\": 1} some text {\"second\": 2}",
			want:  `{"first": 1}`,
		},
		{
			// NOTE: This test documents the "first object wins" behavior.
			// If Claude outputs an earlier {...} pattern, extractJSON will capture it.
			// This is acceptable because:
			// 1. The prompt demands "Respond EXCLUSIVELY in this JSON structure"
			// 2. The real issue (tool hallucinations) don't contain unquoted { characters
			// 3. String content with braces is handled by the inString check
			name:  "fake object before real json - documents first object wins limitation",
			input: "I searched for {query} and found:\n\n{\"name\": \"test\", \"risk\": \"low\"}",
			want:  "{query}",
		},
		{
			name:  "realistic tool hallucination with full json",
			input: "<function_calls>\n<invoke name=\"web_search\">\n<parameter name=\"query\">gotcreds</parameter>\n</invoke>\n</function_calls>\n\n{\"summary\": \"Available\", \"risk_level\": \"low\", \"mentions\": []}",
			want:  `{"summary": "Available", "risk_level": "low", "mentions": []}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractJSON(tt.input)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestClientWebSearchMaxUsesParameterization(t *testing.T) {
	cases := []struct {
		name          string
		clientMaxUses int
		req           *driver.Request
		wantMaxUses   int
	}{
		{
			name:          "default when unset",
			clientMaxUses: 0,
			req: &driver.Request{
				Model:            "claude-sonnet-4-6",
				Messages:         []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "check"}}}},
				SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}}},
			},
			wantMaxUses: defaultWebSearchMaxUses,
		},
		{
			name:          "client override applies when request unset",
			clientMaxUses: 8,
			req: &driver.Request{
				Model:            "claude-sonnet-4-6",
				Messages:         []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "check"}}}},
				SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}}},
			},
			wantMaxUses: 8,
		},
		{
			name:          "tool config max_uses overrides client default",
			clientMaxUses: 8,
			req: &driver.Request{
				Model:    "claude-sonnet-4-6",
				Messages: []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "check"}}}},
				Tools: []driver.Tool{{
					Type:   "web_search",
					Config: map[string]any{"max_uses": 9},
				}},
			},
			wantMaxUses: 9,
		},
		{
			name:          "request SearchParameters.MaxUses takes highest precedence",
			clientMaxUses: 8,
			req: &driver.Request{
				Model:            "claude-sonnet-4-6",
				Messages:         []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "check"}}}},
				SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}}, MaxUses: 12},
				Tools: []driver.Tool{{
					Type:   "web_search",
					Config: map[string]any{"max_uses": 9},
				}},
			},
			wantMaxUses: 12,
		},
		{
			name:          "clamped to maxWebSearchMaxUses",
			clientMaxUses: 99,
			req: &driver.Request{
				Model:            "claude-sonnet-4-6",
				Messages:         []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "check"}}}},
				SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}}, MaxUses: 50},
			},
			wantMaxUses: maxWebSearchMaxUses,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := buildMessagesRequestWithMaxUses(tc.req, tc.clientMaxUses)
			require.NoError(t, err)
			require.Len(t, payload.Tools, 1)
			require.Equal(t, tc.wantMaxUses, payload.Tools[0].MaxUses)
		})
	}
}

func TestClientAcceptsPartialWebSearchResultsOnMaxUsesExceeded(t *testing.T) {
	t.Run("max_uses_exceeded_after_grounded_hits_sets_partial_and_warnings", func(t *testing.T) {
		resp, err := toDriverResponse(&messagesResponse{
			StopReason: "end_turn",
			Content: []responseContentBlock{
				{Type: "server_tool_use"},
				{Type: "web_search_tool_result", Content: json.RawMessage(`[{"type":"web_search_result","url":"https://example.com"}]`)},
				{Type: "server_tool_use"},
				{Type: "web_search_tool_result", Content: json.RawMessage(`{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}`)},
				{Type: "text", Text: `{"summary":"partial findings","risk_level":"medium"}`},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.True(t, resp.Partial)
		require.Len(t, resp.Warnings, 1)
		require.Contains(t, resp.Warnings[0], "max_uses_exceeded")
		require.Equal(t, `{"summary":"partial findings","risk_level":"medium"}`, resp.Content[0].Text)
	})

	t.Run("max_uses_exceeded_after_empty_result_fails_closed", func(t *testing.T) {
		_, err := toDriverResponse(&messagesResponse{
			StopReason: "end_turn",
			Content: []responseContentBlock{
				{Type: "server_tool_use"},
				{Type: "web_search_tool_result", Content: json.RawMessage(`[]`)},
				{Type: "server_tool_use"},
				{Type: "web_search_tool_result", Content: json.RawMessage(`{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}`)},
				{Type: "text", Text: `{"summary":"no hits found","risk_level":"low"}`},
			},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "web_search tool failed: max_uses_exceeded")
	})

	t.Run("max_uses_exceeded_before_later_grounded_hits_fails_closed", func(t *testing.T) {
		_, err := toDriverResponse(&messagesResponse{
			StopReason: "end_turn",
			Content: []responseContentBlock{
				{Type: "server_tool_use"},
				{Type: "web_search_tool_result", Content: json.RawMessage(`{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}`)},
				{Type: "server_tool_use"},
				{Type: "web_search_tool_result", Content: json.RawMessage(`[{"type":"web_search_result","url":"https://example.com"}]`)},
				{Type: "text", Text: `{"summary":"later hit","risk_level":"medium"}`},
			},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "web_search tool failed: max_uses_exceeded")
	})

	for _, hardCode := range []string{"too_many_requests", "unavailable"} {
		t.Run(hardCode+"_fails_closed_even_after_grounded_hits", func(t *testing.T) {
			_, err := toDriverResponse(&messagesResponse{
				StopReason: "end_turn",
				Content: []responseContentBlock{
					{Type: "server_tool_use"},
					{Type: "web_search_tool_result", Content: json.RawMessage(`[{"type":"web_search_result","url":"https://example.com"}]`)},
					{Type: "server_tool_use"},
					{Type: "web_search_tool_result", Content: json.RawMessage(`{"type":"web_search_tool_result_error","error_code":"` + hardCode + `"}`)},
					{Type: "text", Text: `{"summary":"partial findings","risk_level":"medium"}`},
				},
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "web_search tool failed: "+hardCode)
		})
	}

	for _, badText := range []string{"", "Plain prose without JSON."} {
		t.Run("partial_requires_valid_post_tool_json", func(t *testing.T) {
			contentBlocks := []responseContentBlock{
				{Type: "server_tool_use"},
				{Type: "web_search_tool_result", Content: json.RawMessage(`[{"type":"web_search_result","url":"https://example.com"}]`)},
				{Type: "server_tool_use"},
				{Type: "web_search_tool_result", Content: json.RawMessage(`{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}`)},
			}
			if badText != "" {
				contentBlocks = append(contentBlocks, responseContentBlock{Type: "text", Text: badText})
			}
			_, err := toDriverResponse(&messagesResponse{
				StopReason: "end_turn",
				Content:    contentBlocks,
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "missing JSON payload in partial response")
		})
	}
}
