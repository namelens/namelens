package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/namelens/namelens/internal/api"
	"github.com/namelens/namelens/internal/core/engine"
)

func TestMCPRouteSharesAuthAndCircuitBreaker(t *testing.T) {
	const (
		apiKey     = "nl_mcp_test_api_key"
		adminToken = "admin_mcp_test_token"
	)
	t.Setenv("WORKHORSE_ADMIN_TOKEN", adminToken)
	t.Setenv("NAMELENS_ADMIN_TOKEN", adminToken)

	srv := NewWithAPI("localhost", 8080, "0.2.7-test", api.AuthConfig{
		APIKey:         apiKey,
		AllowLocalhost: true,
	}, &engine.Orchestrator{})

	pingBody := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	// Unauthenticated remote caller is rejected with 401
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(pingBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "100.64.0.10:54321"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// Untrusted Origin from localhost is STILL rejected with 403 even with AllowLocalhost=true
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(pingBody))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// Valid Bearer token succeeds
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(pingBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "100.64.0.10:54321"
	req.Header.Set("Authorization", "Bearer "+apiKey)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Valid X-API-Key succeeds
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(pingBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "100.64.0.10:54321"
	req.Header.Set("X-API-Key", apiKey)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Trip live inference breaker via /admin/inference
	tripReq := httptest.NewRequest(http.MethodPost, "/admin/inference", strings.NewReader(`{"disabled":true,"reason":"test"}`))
	tripReq.Header.Set("Authorization", "Bearer "+adminToken)
	tripRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(tripRec, tripReq)
	require.Equal(t, http.StatusOK, tripRec.Code)

	// MCP get_status reflects tripped breaker immediately
	statusReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_status"}}`))
	statusReq.Header.Set("Content-Type", "application/json")
	statusReq.RemoteAddr = "100.64.0.10:54321"
	statusReq.Header.Set("Authorization", "Bearer "+apiKey)
	statusRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(statusRec, statusReq)
	require.Equal(t, http.StatusOK, statusRec.Code)
	require.Contains(t, statusRec.Body.String(), `"inference_disabled":true`)

	// MCP check_name with expert=true is rejected immediately by breaker
	checkReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check_name","arguments":{"name":"infer","expert":true}}}`))
	checkReq.Header.Set("Content-Type", "application/json")
	checkReq.RemoteAddr = "100.64.0.10:54321"
	checkReq.Header.Set("Authorization", "Bearer "+apiKey)
	checkRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(checkRec, checkReq)
	require.Equal(t, http.StatusOK, checkRec.Code)
	require.Contains(t, checkRec.Body.String(), `"isError":true`)
	require.Contains(t, checkRec.Body.String(), "circuit breaker")
}
