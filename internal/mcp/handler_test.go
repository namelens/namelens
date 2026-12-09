package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/namelens/namelens/internal/api"
	"github.com/namelens/namelens/internal/core/engine"
)

func postMCP(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestMCPProtocolAndReadOnlyTools(t *testing.T) {
	apiSrv := api.NewServer(&engine.Orchestrator{}, "0.2.7-test")
	h := NewHandler(apiSrv)

	t.Run("MethodNotAllowedForGET", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
		require.Equal(t, http.MethodPost, rec.Header().Get("Allow"))
	})

	t.Run("InitializeAndNotifications", func(t *testing.T) {
		rec := postMCP(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

		var resp struct {
			JSONRPC string `json:"jsonrpc"`
			ID      int    `json:"id"`
			Result  struct {
				ProtocolVersion string `json:"protocolVersion"`
				ServerInfo      struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"serverInfo"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Equal(t, "2.0", resp.JSONRPC)
		require.Equal(t, 1, resp.ID)
		require.Equal(t, "2024-11-05", resp.Result.ProtocolVersion)
		require.Equal(t, "namelens", resp.Result.ServerInfo.Name)
		require.Equal(t, "0.2.7-test", resp.Result.ServerInfo.Version)

		// Notification without id returns 202 Accepted with empty body
		notifRec := postMCP(t, h, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		require.Equal(t, http.StatusAccepted, notifRec.Code)
		require.Empty(t, notifRec.Body.String())
	})

	t.Run("Ping", func(t *testing.T) {
		rec := postMCP(t, h, `{"jsonrpc":"2.0","id":"p1","method":"ping"}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"id":"p1"`)
		require.Contains(t, rec.Body.String(), `"result":{}`)
	})

	t.Run("ToolsListContainsOnlyReadOnlyTools", func(t *testing.T) {
		rec := postMCP(t, h, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		require.Equal(t, http.StatusOK, rec.Code)

		var resp struct {
			Result struct {
				Tools []toolDefinition `json:"tools"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Result.Tools, 4)

		names := make([]string, 0, len(resp.Result.Tools))
		for _, tool := range resp.Result.Tools {
			names = append(names, tool.Name)
			require.True(t, tool.Annotations.ReadOnlyHint, "tool %s must be readOnly", tool.Name)
			require.False(t, tool.Annotations.DestructiveHint, "tool %s must not be destructive", tool.Name)
		}
		require.ElementsMatch(t, []string{"check_name", "compare_names", "list_profiles", "get_status"}, names)
	})

	t.Run("ListProfilesAndGetStatus", func(t *testing.T) {
		rec := postMCP(t, h, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_profiles","arguments":{}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"minimal"`)
		require.NotContains(t, rec.Body.String(), `"isError":true`)

		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_status"}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"0.2.7-test"`)
		require.Contains(t, rec.Body.String(), `"inference_disabled":false`)
	})

	t.Run("ValidationAndUnknownFields", func(t *testing.T) {
		// Unknown tool returns JSON-RPC -32602
		rec := postMCP(t, h, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"register_domain","arguments":{}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32602`)

		// Unknown argument field rejected as tool error
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"check_name","arguments":{"name":"infer","unknownField":true}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"isError":true`)

		// Compare with <2 names rejected as tool error
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"compare_names","arguments":{"names":["onlyone"]}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"isError":true`)
		require.Contains(t, rec.Body.String(), "at least 2 names")
	})

	t.Run("MalformedAndOversizedBodies", func(t *testing.T) {
		// Trailing JSON rejected
		rec := postMCP(t, h, `{"jsonrpc":"2.0","id":8,"method":"ping"} trailing`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32700`)

		// Wrong jsonrpc version rejected
		rec = postMCP(t, h, `{"jsonrpc":"1.0","id":9,"method":"ping"}`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32600`)

		// Oversized body returns 413
		oversized := `{"jsonrpc":"2.0","id":10,"method":"ping","params":"` + strings.Repeat("a", maxMCPBodyBytes+10) + `"}`
		rec = postMCP(t, h, oversized)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)

		// Unknown method returns -32601
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":11,"method":"resources/list"}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32601`)
	})
}
