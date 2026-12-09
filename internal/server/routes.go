package server

import (
	"context"
	"os"

	"github.com/fulmenhq/gofulmen/signals"
	"github.com/go-chi/chi/v5"

	"github.com/namelens/namelens/internal/api"
	"github.com/namelens/namelens/internal/appid"
	"github.com/namelens/namelens/internal/mcp"
	"go.uber.org/zap"

	"github.com/namelens/namelens/internal/observability"
	"github.com/namelens/namelens/internal/server/handlers"
)

// registerRoutes registers all HTTP routes
func (s *Server) registerRoutes() {
	// Standard health endpoints per Workhorse §9
	s.router.Get("/health", handlers.HealthHandler)
	s.router.Get("/health/live", handlers.LivenessHandler)
	s.router.Get("/health/ready", handlers.ReadinessHandler)
	s.router.Get("/health/startup", handlers.StartupHandler)

	// Version endpoint
	s.router.Get("/version", handlers.VersionHandler)

	// Metrics endpoint (in server package to access HandleError)
	s.router.Get("/metrics", MetricsHandler)

	// Admin signal endpoint (optional, requires NAMELENS_ADMIN_TOKEN)
	s.registerAdminEndpoint()
}

// registerAPIRoutes registers the control plane API routes
func (s *Server) registerAPIRoutes(authConfig api.AuthConfig) {
	if s.apiServer == nil {
		return
	}
	s.apiServer.SetInferenceDisabledFunc(s.inferenceBreaker.Disabled)

	// Mount API routes with authentication middleware
	s.router.Group(func(r chi.Router) {
		// Apply auth middleware to API routes
		r.Use(api.AuthMiddleware(authConfig))

		// Mount the generated API handlers
		// Note: /health is already handled by existing health handlers
		// So we only mount /v1/* endpoints here
		r.Post("/v1/check", s.apiServer.CheckName)
		r.Post("/v1/compare", s.apiServer.CompareCandidates)
		r.Get("/v1/profiles", s.apiServer.ListProfiles)
		r.Get("/v1/status", s.apiServer.GetStatus)

		// Mount read-only MCP Streamable HTTP endpoint behind the exact same auth middleware
		mcpHandler := mcp.NewHandler(s.apiServer)
		r.Handle("/mcp", mcpHandler)
	})

	logger := observability.ServerLogger
	if logger != nil {
		logger.Info("Control plane API routes registered",
			zap.Bool("auth_required", authConfig.APIKey != ""),
			zap.Bool("localhost_allowed", authConfig.AllowLocalhost))
	}
}

// registerAdminEndpoint optionally registers the admin signal endpoint
func (s *Server) registerAdminEndpoint() {
	// Get admin token from environment (identity-aware)
	ctx := context.Background()
	identity, _ := appid.Get(ctx)
	envPrefix := "WORKHORSE_"
	if identity != nil && identity.EnvPrefix != "" {
		envPrefix = identity.EnvPrefix
	}

	adminToken := os.Getenv(envPrefix + "ADMIN_TOKEN")
	logger := observability.ServerLogger

	if adminToken == "" {
		if logger != nil {
			logger.Debug("Admin signal endpoint disabled (no " + envPrefix + "ADMIN_TOKEN set)")
		}
		return
	}

	// Create HTTP signal handler with bearer token auth and rate limiting
	handler := signals.NewHTTPHandler(signals.HTTPConfig{
		TokenAuth: adminToken,
		RateLimit: 10,  // 10 requests per minute
		RateBurst: 5,   // burst size
		Manager:   nil, // use default global manager
	})

	// Register admin endpoints (signal + live inference circuit breaker, both rate-limited 10/min burst 5)
	inferenceLimiter := newAdminTokenBucket(adminRateLimitPerMinute, adminRateBurst)
	s.router.Post("/admin/signal", handler.ServeHTTP)
	s.router.Get("/admin/inference", s.handleAdminInferenceGet(adminToken, inferenceLimiter))
	s.router.Post("/admin/inference", s.handleAdminInferencePost(adminToken, inferenceLimiter))

	if logger != nil {
		logger.Info("Admin endpoints enabled",
			zap.Strings("paths", []string{"/admin/signal", "/admin/inference"}),
			zap.String("auth", "bearer token"),
			zap.String("rate_limit", "10/min, burst 5"))
		logger.Warn("Admin endpoints enabled - ensure this server is not exposed to public internet")
	}
}
