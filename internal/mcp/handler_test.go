package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/namelens/namelens/internal/api"
	"github.com/namelens/namelens/internal/core"
	"github.com/namelens/namelens/internal/core/engine"
)

type stubDomainChecker struct {
	calls int
}

func (s *stubDomainChecker) Type() core.CheckType     { return core.CheckTypeDomain }
func (s *stubDomainChecker) SupportsName(string) bool { return true }
func (s *stubDomainChecker) Check(_ context.Context, name string) (*core.CheckResult, error) {
	s.calls++
	return &core.CheckResult{
		Name:      name,
		CheckType: core.CheckTypeDomain,
		Available: core.AvailabilityAvailable,
	}, nil
}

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

	t.Run("OriginAndContentTypeEnforcement", func(t *testing.T) {
		// Untrusted Origin rejected with 403
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusForbidden, rec.Code)

		// Trusted loopback Origin allowed
		req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.Header.Set("Origin", "http://localhost:3000")
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)

		// Non-JSON Content-Type rejected with 415
		req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.Header.Set("Content-Type", "text/plain")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnsupportedMediaType, rec.Code)

		// Missing Content-Type rejected with 415
		req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnsupportedMediaType, rec.Code)

		// application/json with charset parameter accepted
		req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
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

		// Notification (omitted id) returns 202 Accepted with empty body
		notifRec := postMCP(t, h, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		require.Equal(t, http.StatusAccepted, notifRec.Code)
		require.Empty(t, notifRec.Body.String())
	})

	t.Run("BatchRequestsAndNotificationOnlyBatches", func(t *testing.T) {
		// Single-element ping batch returns JSON array
		rec := postMCP(t, h, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)
		require.Equal(t, http.StatusOK, rec.Code)
		var arr []jsonRPCResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &arr))
		require.Len(t, arr, 1)
		require.Equal(t, "1", string(arr[0].ID))

		// Mixed batch omits notification response
		rec = postMCP(t, h, `[{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":"b2","method":"ping"}]`)
		require.Equal(t, http.StatusOK, rec.Code)
		arr = nil
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &arr))
		require.Len(t, arr, 1)
		require.Equal(t, `"b2"`, string(arr[0].ID))

		// Notification-only batch returns 202 with empty body
		rec = postMCP(t, h, `[{"jsonrpc":"2.0","method":"notifications/initialized"}]`)
		require.Equal(t, http.StatusAccepted, rec.Code)
		require.Empty(t, rec.Body.String())

		// Invalid batch element returns id:null per JSON-RPC 2.0 spec
		rec = postMCP(t, h, `[{"jsonrpc":"2.0","id":1,"method":"ping"},42]`)
		require.Equal(t, http.StatusOK, rec.Code)
		var rawArr []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rawArr))
		require.Len(t, rawArr, 2)
		require.Equal(t, "1", string(rawArr[0]["id"]))
		idVal, hasID := rawArr[1]["id"]
		require.True(t, hasID, "invalid batch error element must include id:null")
		require.Equal(t, "null", string(idVal))

		// Empty batch rejected with -32600 and id:null
		rec = postMCP(t, h, `[]`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32600`)
		require.Contains(t, rec.Body.String(), `"id":null`)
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

	t.Run("EnvelopeAndIDValidation", func(t *testing.T) {
		// Explicit id:null rejected as -32600 (not silently treated as notification)
		rec := postMCP(t, h, `{"jsonrpc":"2.0","id":null,"method":"ping"}`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32600`)

		// Object id rejected as -32600
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":{},"method":"ping"}`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32600`)

		// Syntactically valid JSON with non-string method classified as -32600 (not -32700)
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":1,"method":12}`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32600`)
		require.Contains(t, rec.Body.String(), `"id":null`)

		// Scalar params rejected as -32600
		for _, payload := range []string{
			`{"jsonrpc":"2.0","id":1,"method":"ping","params":12}`,
			`{"jsonrpc":"2.0","id":1,"method":"ping","params":true}`,
			`{"jsonrpc":"2.0","id":1,"method":"ping","params":"oops"}`,
			`{"jsonrpc":"2.0","id":1,"method":"ping","params":null}`,
		} {
			rec = postMCP(t, h, payload)
			require.Equal(t, http.StatusBadRequest, rec.Code, "payload=%s", payload)
			require.Contains(t, rec.Body.String(), `"code":-32600`, "payload=%s", payload)
		}

		// Trailing JSON rejected as -32700
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":8,"method":"ping"} trailing`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32700`)

		// Oversized body returns 413
		oversized := `{"jsonrpc":"2.0","id":10,"method":"ping","params":"` + strings.Repeat("a", maxMCPBodyBytes+10) + `"}`
		rec = postMCP(t, h, oversized)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)

		// Unknown method returns -32601
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":11,"method":"resources/list"}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32601`)
	})

	t.Run("StructuralArgErrorsReturnInvalidParams", func(t *testing.T) {
		// Unknown tool returns JSON-RPC -32602
		rec := postMCP(t, h, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"register_domain","arguments":{}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32602`)

		// Unknown argument field returns JSON-RPC -32602
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"check_name","arguments":{"name":"infer","unknownField":true}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32602`)

		// Wrong JSON type for argument returns JSON-RPC -32602
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"check_name","arguments":{"name":12}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"code":-32602`)

		// Domain validation error (valid JSON shape, <2 names) returns tool execution isError:true
		rec = postMCP(t, h, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"compare_names","arguments":{"names":["onlyone"]}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"isError":true`)
		require.Contains(t, rec.Body.String(), "at least 2 names")
	})

	t.Run("EmptyArrayOverridesPreserveRESTParity", func(t *testing.T) {
		domainStub := &stubDomainChecker{}
		orch := &engine.Orchestrator{
			Checkers: map[core.CheckType]engine.Checker{
				core.CheckTypeDomain: domainStub,
			},
		}
		parityHandler := NewHandler(api.NewServer(orch, "0.2.7-test"))

		// Explicitly empty tlds:[] with profile:"startup" suppresses domain checks (matching REST)
		rec := postMCP(t, parityHandler, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"check_name","arguments":{"name":"infer","profile":"startup","tlds":[]}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotContains(t, rec.Body.String(), `"isError":true`)
		require.Equal(t, 0, domainStub.calls, "explicit tlds:[] must suppress domain checks")

		// Same parity for compare_names
		rec = postMCP(t, parityHandler, `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"compare_names","arguments":{"names":["infer","vortex"],"profile":"startup","tlds":[]}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotContains(t, rec.Body.String(), `"isError":true`)
		require.Equal(t, 0, domainStub.calls, "explicit tlds:[] must suppress domain checks in compare_names")

		// Omitted tlds uses the profile's default TLDs
		rec = postMCP(t, parityHandler, `{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"check_name","arguments":{"name":"infer","profile":"minimal"}}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Greater(t, domainStub.calls, 0, "omitted tlds must run profile default domain checks")
	})
}
