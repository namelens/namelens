package server

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/namelens/namelens/internal/observability"
)

const (
	maxAdminBodyBytes       = 4096
	adminRateLimitPerMinute = 10.0
	adminRateBurst          = 5.0
)

type adminTokenBucket struct {
	mu       sync.Mutex
	tokens   float64
	burst    float64
	ratePerS float64
	last     time.Time
}

func newAdminTokenBucket(perMinute, burst float64) *adminTokenBucket {
	return &adminTokenBucket{
		tokens:   burst,
		burst:    burst,
		ratePerS: perMinute / 60.0,
		last:     time.Now(),
	}
}

func (tb *adminTokenBucket) Allow() bool {
	if tb == nil {
		return true
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(tb.last).Seconds()
	if elapsed > 0 {
		tb.tokens += elapsed * tb.ratePerS
		if tb.tokens > tb.burst {
			tb.tokens = tb.burst
		}
		tb.last = now
	}
	if tb.tokens < 1.0 {
		return false
	}
	tb.tokens -= 1.0
	return true
}

// InferenceBreakerState describes the current state of the live inference
// circuit breaker.
type InferenceBreakerState struct {
	Disabled  bool      `json:"disabled"`
	Source    string    `json:"source"`
	Reason    string    `json:"reason,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// InferenceBreaker is a thread-safe live circuit breaker for AI backend
// inference calls. It can be tripped at startup via NAMELENS_DISABLE_INFERENCE
// or toggled live via POST /admin/inference.
type InferenceBreaker struct {
	mu    sync.RWMutex
	state InferenceBreakerState
}

// NewInferenceBreaker creates a breaker initialized in the enabled state.
func NewInferenceBreaker() *InferenceBreaker {
	return &InferenceBreaker{
		state: InferenceBreakerState{
			Disabled:  false,
			Source:    "default",
			UpdatedAt: time.Now().UTC(),
		},
	}
}

// Disabled reports whether AI inference is currently disabled.
func (b *InferenceBreaker) Disabled() bool {
	if b == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.state.Disabled
}

// State returns a snapshot of the breaker state.
func (b *InferenceBreaker) State() InferenceBreakerState {
	if b == nil {
		return InferenceBreakerState{Source: "default"}
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.state
}

// Set updates the breaker state immediately and returns the new snapshot.
func (b *InferenceBreaker) Set(disabled bool, source, reason string) InferenceBreakerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.state = InferenceBreakerState{
		Disabled:  disabled,
		Source:    source,
		Reason:    strings.TrimSpace(reason),
		UpdatedAt: time.Now().UTC(),
	}
	return b.state
}

func adminBearerAuthorized(r *http.Request, expectedToken string) bool {
	if expectedToken == "" {
		return false
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(parts[1]), []byte(expectedToken)) == 1
}

type adminInferenceToggleRequest struct {
	Disabled *bool  `json:"disabled"`
	Reason   string `json:"reason,omitempty"`
}

func (s *Server) handleAdminInferenceGet(adminToken string, limiter *adminTokenBucket) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !adminBearerAuthorized(r, adminToken) {
			writeAdminJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if !limiter.Allow() {
			writeAdminJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
			return
		}
		writeAdminJSON(w, http.StatusOK, s.inferenceBreaker.State())
	}
}

func (s *Server) handleAdminInferencePost(adminToken string, limiter *adminTokenBucket) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !adminBearerAuthorized(r, adminToken) {
			writeAdminJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if !limiter.Allow() {
			writeAdminJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxAdminBodyBytes+1))
		if err != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
			return
		}
		if len(body) > maxAdminBodyBytes {
			writeAdminJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
			return
		}

		dec := json.NewDecoder(strings.NewReader(string(body)))
		dec.DisallowUnknownFields()
		var req adminInferenceToggleRequest
		if err := dec.Decode(&req); err != nil || req.Disabled == nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON body must include boolean field 'disabled'"})
			return
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			writeAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "request body must contain a single JSON object"})
			return
		}

		state := s.inferenceBreaker.Set(*req.Disabled, "admin_api", req.Reason)
		if observability.ServerLogger != nil {
			observability.ServerLogger.Warn("Live inference circuit breaker updated",
				zap.Bool("disabled", state.Disabled),
				zap.String("source", state.Source),
				zap.String("reason", state.Reason))
		}
		writeAdminJSON(w, http.StatusOK, state)
	}
}

func writeAdminJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
