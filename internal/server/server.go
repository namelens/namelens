package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"

	"github.com/namelens/namelens/internal/api"
	"github.com/namelens/namelens/internal/core/engine"
	apperrors "github.com/namelens/namelens/internal/errors"
	"github.com/namelens/namelens/internal/observability"
	"github.com/namelens/namelens/internal/server/handlers"
	servermw "github.com/namelens/namelens/internal/server/middleware"
)

// DefaultWriteTimeout accommodates long-running naming checks and expert calls.
const DefaultWriteTimeout = 240 * time.Second

// Server represents the HTTP server
type Server struct {
	router           *chi.Mux
	server           *http.Server
	host             string
	port             int
	writeTimeout     time.Duration
	inferenceBreaker *InferenceBreaker
	apiServer        *api.Server
}

// New creates a new HTTP server instance (without control plane API)
func New(host string, port int) *Server {
	return NewWithAPI(host, port, "", api.AuthConfig{}, nil)
}

// NewWithAPI creates a new HTTP server instance with control plane API
func NewWithAPI(host string, port int, version string, authConfig api.AuthConfig, orchestrator *engine.Orchestrator) *Server {
	r := chi.NewRouter()

	// Our custom middleware in correct order (RequestID → Metrics → Logging → Recovery).
	// Do not use chi's deprecated middleware.RealIP (vulnerable to X-Forwarded-For/X-Real-IP spoofing).
	r.Use(servermw.RequestID)      // 1. Request ID (early for correlation)
	r.Use(servermw.RequestMetrics) // 2. Metrics (measure everything)
	r.Use(servermw.ErrorHandler)   // 3. Error handling (after metrics)
	r.Use(servermw.Recovery)       // 4. Panic recovery (outermost)

	// Chi's Recoverer is redundant since we have our own Recovery middleware
	// r.Use(middleware.Recoverer)

	// Standardized error responses using centralized HandleError
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		// Use gofulmen error envelope for 404 - correlation ID extracted from request context
		err := apperrors.NewNotFoundError("The requested resource was not found")
		HandleError(w, req, err)
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		// Use gofulmen error envelope for 405 - correlation ID extracted from request context
		err := apperrors.NewMethodNotAllowedError("The requested method is not allowed for this resource")
		HandleError(w, req, err)
	})

	// Create API server with orchestrator for control plane operations
	var apiServer *api.Server
	if orchestrator != nil {
		apiServer = api.NewServer(orchestrator, version)
	}

	s := &Server{
		router:           r,
		host:             host,
		port:             port,
		writeTimeout:     DefaultWriteTimeout,
		inferenceBreaker: NewInferenceBreaker(),
		apiServer:        apiServer,
	}

	// Ensure handlers use the centralized error responder
	handlers.SetHTTPErrorResponder(HandleError)

	// Register routes (including control plane API)
	s.registerRoutes()
	s.registerAPIRoutes(authConfig)

	return s
}

// InferenceBreaker returns the server's live AI inference circuit breaker.
func (s *Server) InferenceBreaker() *InferenceBreaker {
	return s.inferenceBreaker
}

// SetWriteTimeout overrides the HTTP server write timeout (must be > 0).
func (s *Server) SetWriteTimeout(d time.Duration) {
	if d > 0 {
		s.writeTimeout = d
	}
}

// WriteTimeout returns the configured HTTP server write timeout.
func (s *Server) WriteTimeout() time.Duration {
	if s.writeTimeout <= 0 {
		return DefaultWriteTimeout
	}
	return s.writeTimeout
}

// Start starts the HTTP server
func (s *Server) Start() error {
	addr := fmt.Sprintf("%s:%d", s.host, s.port)

	s.server = &http.Server{
		Addr:         addr,
		Handler:      s.router,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: s.WriteTimeout(),
		IdleTimeout:  120 * time.Second,
	}

	observability.ServerLogger.Info("Starting HTTP server",
		zap.String("host", s.host),
		zap.Int("port", s.port),
		zap.String("addr", addr))

	return s.server.ListenAndServe()
}

// Shutdown gracefully shuts down the HTTP server
func (s *Server) Shutdown(ctx context.Context) error {
	observability.ServerLogger.Info("Shutting down HTTP server")
	return s.server.Shutdown(ctx)
}

// Handler exposes the underlying router for testing and instrumentation
func (s *Server) Handler() http.Handler {
	return s.router
}

// Port returns the server port for testing
func (s *Server) Port() int {
	return s.port
}
