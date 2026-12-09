package server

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

func TestAdminInferenceCircuitBreaker(t *testing.T) {
	t.Run("DisabledWhenNoAdminToken", func(t *testing.T) {
		t.Setenv("WORKHORSE_ADMIN_TOKEN", "")
		t.Setenv("NAMELENS_ADMIN_TOKEN", "")

		srv := NewWithAPI("localhost", 8080, "0.2.6", api.AuthConfig{}, nil)
		req := httptest.NewRequest(http.MethodGet, "/admin/inference", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("RequiresBearerAuthAndTogglesImmediately", func(t *testing.T) {
		const token = "admin_test_secret_token"
		t.Setenv("WORKHORSE_ADMIN_TOKEN", token)
		t.Setenv("NAMELENS_ADMIN_TOKEN", token)

		srv := NewWithAPI("localhost", 8080, "0.2.6", api.AuthConfig{}, nil)
		require.False(t, srv.InferenceBreaker().Disabled())

		// Unauthenticated GET rejected
		req := httptest.NewRequest(http.MethodGet, "/admin/inference", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code)

		// Wrong bearer token rejected
		req = httptest.NewRequest(http.MethodPost, "/admin/inference", strings.NewReader(`{"disabled":true}`))
		req.Header.Set("Authorization", "Bearer wrong")
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.False(t, srv.InferenceBreaker().Disabled())

		// Valid POST trips breaker immediately
		req = httptest.NewRequest(http.MethodPost, "/admin/inference", strings.NewReader(`{"disabled":true,"reason":"cost spike"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.True(t, srv.InferenceBreaker().Disabled())

		var state InferenceBreakerState
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &state))
		require.True(t, state.Disabled)
		require.Equal(t, "admin_api", state.Source)
		require.Equal(t, "cost spike", state.Reason)

		// Valid GET reflects tripped state
		req = httptest.NewRequest(http.MethodGet, "/admin/inference", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		var got InferenceBreakerState
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.True(t, got.Disabled)

		// Valid POST re-enables immediately
		req = httptest.NewRequest(http.MethodPost, "/admin/inference", strings.NewReader(`{"disabled":false,"reason":"recovered"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.False(t, srv.InferenceBreaker().Disabled())

		// Missing required 'disabled' field rejected
		req = httptest.NewRequest(http.MethodPost, "/admin/inference", strings.NewReader(`{"reason":"missing bool"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("RejectsTrailingJSONWithoutMutation", func(t *testing.T) {
		const token = "admin_test_secret_token"
		t.Setenv("WORKHORSE_ADMIN_TOKEN", token)
		t.Setenv("NAMELENS_ADMIN_TOKEN", token)

		srv := NewWithAPI("localhost", 8080, "0.2.6", api.AuthConfig{}, nil)
		require.False(t, srv.InferenceBreaker().Disabled())

		for _, payload := range []string{
			`{"disabled":true} invalid`,
			`{"disabled":true}{"disabled":false}`,
		} {
			req := httptest.NewRequest(http.MethodPost, "/admin/inference", strings.NewReader(payload))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code, "payload=%s", payload)
			require.False(t, srv.InferenceBreaker().Disabled(), "breaker must not mutate on malformed payload=%s", payload)
		}
	})

	t.Run("EnforcesAdminRateLimit", func(t *testing.T) {
		const token = "admin_test_secret_token"
		t.Setenv("WORKHORSE_ADMIN_TOKEN", token)
		t.Setenv("NAMELENS_ADMIN_TOKEN", token)

		srv := NewWithAPI("localhost", 8080, "0.2.6", api.AuthConfig{}, nil)
		for i := 0; i < 5; i++ {
			req := httptest.NewRequest(http.MethodGet, "/admin/inference", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, "burst request %d should succeed", i)
		}

		req := httptest.NewRequest(http.MethodGet, "/admin/inference", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
	})

	t.Run("APIEnforcesTrippedBreakerImmediately", func(t *testing.T) {
		const token = "admin_test_secret_token"
		t.Setenv("WORKHORSE_ADMIN_TOKEN", token)
		t.Setenv("NAMELENS_ADMIN_TOKEN", token)

		srv := NewWithAPI("localhost", 8080, "0.2.6", api.AuthConfig{AllowLocalhost: true}, &engine.Orchestrator{})

		// Trip breaker live via admin endpoint
		tripReq := httptest.NewRequest(http.MethodPost, "/admin/inference", strings.NewReader(`{"disabled":true,"reason":"emergency"}`))
		tripReq.Header.Set("Authorization", "Bearer "+token)
		tripRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(tripRec, tripReq)
		require.Equal(t, http.StatusOK, tripRec.Code)

		// /v1/check with expert=true is rejected with 503 immediately
		checkReq := httptest.NewRequest(http.MethodPost, "/v1/check", strings.NewReader(`{"name":"infer","expert":true}`))
		checkReq.RemoteAddr = "127.0.0.1:12345"
		checkRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(checkRec, checkReq)
		require.Equal(t, http.StatusServiceUnavailable, checkRec.Code)
		require.Contains(t, checkRec.Body.String(), "inference_disabled")

		// /v1/compare with expert=true is also rejected with 503 immediately
		cmpReq := httptest.NewRequest(http.MethodPost, "/v1/compare", strings.NewReader(`{"names":["infer","vortex"],"expert":true}`))
		cmpReq.RemoteAddr = "127.0.0.1:12345"
		cmpRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(cmpRec, cmpReq)
		require.Equal(t, http.StatusServiceUnavailable, cmpRec.Code)
		require.Contains(t, cmpRec.Body.String(), "inference_disabled")
	})
}
