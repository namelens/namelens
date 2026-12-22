package openai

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
	_, err := client.Complete(context.Background(), &driver.Request{Model: "test", Messages: []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}}}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "api key")
}

func TestClientRejectsSearchParametersWithoutWebSource(t *testing.T) {
	client := NewClient("", "test-key")
	_, err := client.Complete(context.Background(), &driver.Request{
		Model:    "test",
		Messages: []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}}},
		SearchParameters: &driver.SearchParameters{
			Mode: "auto",
		},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "search_parameters")
}

func TestClientRoutesWebSearchToResponsesAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/responses", r.URL.Path)
		require.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))

		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))
		require.Equal(t, "gpt-4o", payload["model"])

		tools, ok := payload["tools"].([]any)
		require.True(t, ok)
		require.Len(t, tools, 1)
		tool0 := tools[0].(map[string]any)
		require.Equal(t, "web_search", tool0["type"])

		textObj := payload["text"].(map[string]any)
		fmtObj := textObj["format"].(map[string]any)
		require.Equal(t, "json_schema", fmtObj["type"])
		require.Equal(t, "name_availability", fmtObj["name"])
		require.Equal(t, true, fmtObj["strict"])

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "resp_123",
			"status": "completed",
			"output": [
				{"type": "web_search_call", "id": "ws_1"},
				{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "{\"summary\":\"conflict found\",\"risk_level\":\"high\"}"}]}
			],
			"usage": {"input_tokens": 10, "output_tokens": 20, "total_tokens": 30}
		}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key")
	client.HTTPClient = server.Client()

	resp, err := client.Complete(context.Background(), &driver.Request{
		Model: "gpt-4o",
		Messages: []content.Message{
			{Role: "system", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "sys"}}},
			{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "usr"}}},
		},
		SearchParameters: &driver.SearchParameters{
			Mode:            "auto",
			ReturnCitations: true,
			Sources:         []driver.Source{{Type: "web"}, {Type: "x"}},
		},
		ResponseFormat: &driver.ResponseFormat{
			Type: "json_schema",
			JSONSchema: &driver.JSONSchema{
				Name:   "name_availability",
				Strict: true,
				Schema: map[string]any{"type": "object", "additionalProperties": false},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, "stop", resp.FinishReason)
	require.NotNil(t, resp.Usage)
	require.Equal(t, 30, resp.Usage.TotalTokens)
	require.Len(t, resp.Content, 1)
	require.Contains(t, resp.Content[0].Text, "conflict found")
}

func TestClientResponsesRejectsNonCompletedStatus(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "failed with valid json",
			body:    `{"id":"resp_1","status":"failed","error":{"code":"server_error","message":"upstream boom"},"output":[{"type":"message","content":[{"type":"output_text","text":"{\"summary\":\"ok\"}"}]}]}`,
			wantErr: "response failed: upstream boom",
		},
		{
			name:    "incomplete with valid json",
			body:    `{"id":"resp_2","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"{\"summary\":\"ok\"}"}]}]}`,
			wantErr: "response incomplete: max_output_tokens",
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
				Model:            "gpt-4o",
				Messages:         []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "usr"}}}},
				SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}}},
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestClientResponsesRejectsUnsupportedContentBlocks(t *testing.T) {
	client := NewClient("https://example.invalid", "test-key")
	for _, blocks := range [][]content.ContentBlock{
		{{Type: content.ContentTypeText, Text: "hi"}, {Type: "image_url", Text: "img"}},
		{{Type: "application/json", Text: "{}"}},
	} {
		_, err := client.Complete(context.Background(), &driver.Request{
			Model:            "gpt-4o",
			Messages:         []content.Message{{Role: "user", Content: blocks}},
			SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}}},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "unsupported content type")
	}
}

func TestClientResponsesOmitsJSONObjectWithWebSearch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/responses", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))
		_, hasText := payload["text"]
		require.False(t, hasText, "json_object must not be sent alongside web_search on /responses")

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_ok","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"summary\":\"ok\"}"}]}]}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key")
	client.HTTPClient = server.Client()
	resp, err := client.Complete(context.Background(), &driver.Request{
		Model:            "gpt-4o",
		Messages:         []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "usr"}}}},
		SearchParameters: &driver.SearchParameters{Sources: []driver.Source{{Type: "web"}}},
		ResponseFormat:   &driver.ResponseFormat{Type: "json_object"},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
}

func TestClientSendsRequestAndParsesResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/chat/completions", r.URL.Path)
		require.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))

		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))
		_, hasSearchParams := payload["search_parameters"]
		require.False(t, hasSearchParams)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"ok\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key")
	client.HTTPClient = server.Client()

	resp, err := client.Complete(context.Background(), &driver.Request{
		Model: "test-model",
		Messages: []content.Message{
			{Role: "system", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "sys"}}},
			{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "usr"}}},
		},
		ResponseFormat: &driver.ResponseFormat{Type: "json_object"},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, "stop", resp.FinishReason)
	require.NotNil(t, resp.Usage)
	require.Equal(t, 3, resp.Usage.TotalTokens)
	require.Len(t, resp.Content, 1)
	require.True(t, strings.Contains(resp.Content[0].Text, "summary"))
}

func TestClientErrorsOnNon2xx(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("nope"))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key")
	client.HTTPClient = server.Client()

	_, err := client.Complete(context.Background(), &driver.Request{Model: "test", Messages: []content.Message{{Role: "user", Content: []content.ContentBlock{{Type: content.ContentTypeText, Text: "hi"}}}}})
	require.Error(t, err)

	var perr *driver.ProviderError
	require.ErrorAs(t, err, &perr)
	require.Equal(t, 401, perr.StatusCode)
	require.Contains(t, perr.Message, "nope")
}
