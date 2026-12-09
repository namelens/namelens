package cmd

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fulmenhq/gofulmen/signals"
	"github.com/joho/godotenv"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"go.uber.org/zap"

	"github.com/namelens/namelens/internal/api"
	"github.com/namelens/namelens/internal/config"
	"github.com/namelens/namelens/internal/daemon"
	errwrap "github.com/namelens/namelens/internal/errors"
	"github.com/namelens/namelens/internal/observability"
	"github.com/namelens/namelens/internal/server"
	"github.com/namelens/namelens/internal/server/handlers"
)

var (
	serverPort           int
	serverHost           string
	serverBind           string
	generateKey          bool
	apiKeyFlag           string
	allowUnauthenticated bool
	daemonMode           bool
	envFile              string
)

// signalHealthChecker implements HealthChecker for signal system
type signalHealthChecker struct{}

func (s signalHealthChecker) CheckHealth(ctx context.Context) error {
	// Check if signal system is responsive
	// This is a basic check - in production you might want more sophisticated checks
	return nil // Signal handlers are registered and ready
}

// telemetryHealthChecker ensures telemetry system and exporter are available
type telemetryHealthChecker struct{}

func (telemetryHealthChecker) CheckHealth(ctx context.Context) error {
	if observability.TelemetrySystem == nil || observability.PrometheusExporter == nil {
		return errwrap.NewInternalError("telemetry system not initialized")
	}
	return nil
}

// identityHealthChecker validates app identity metadata
type identityHealthChecker struct {
	binaryName string
	envPrefix  string
	configName string
}

func (i identityHealthChecker) CheckHealth(ctx context.Context) error {
	switch {
	case i.binaryName == "":
		return errwrap.NewConfigInvalidError("app identity missing binary name")
	case i.envPrefix == "":
		return errwrap.NewConfigInvalidError("app identity missing env prefix")
	case i.configName == "":
		return errwrap.NewConfigInvalidError("app identity missing config name")
	}
	return nil
}

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the HTTP server",
	Long: `Start the HTTP server with graceful shutdown support.

The server exposes:
  • Control Plane API at /v1/* for name availability checking
  • Read-only MCP Streamable HTTP endpoint at /mcp (shares /v1/* auth)
  • Health endpoints at /health, /health/live, /health/ready
  • Metrics at /metrics (Prometheus format)

Signal Handling:
  • Ctrl+C (SIGINT) or SIGTERM: Graceful shutdown
  • Ctrl+C twice within 2s: Force quit
  • SIGHUP: Config reload (placeholder - restart recommended)

Environment Files:
  The server automatically loads .env files in this order:
  1. $XDG_CONFIG_HOME/namelens/.env (if exists)
  2. ./.env in current directory (if exists, can override XDG)
  Use --env-file to specify a custom path (disables auto-loading).

Authentication:
  API key required for non-localhost requests when configured.
  Generate a key with: namelens serve --generate-key
  Set via: NAMELENS_CONTROL_PLANE_API_KEY environment variable`,
	RunE: func(cmd *cobra.Command, args []string) error {
		// Handle --generate-key flag
		if generateKey {
			key, err := api.GenerateAPIKey()
			if err != nil {
				return errwrap.WrapInternal(cmd.Context(), err, "failed to generate API key")
			}
			fmt.Printf("Generated API key: %s\n", key)
			fmt.Println("\nSet this key via environment variable:")
			fmt.Println("  export NAMELENS_CONTROL_PLANE_API_KEY=" + key)
			return nil
		}

		// Load environment variables from .env file
		// Priority: --env-file flag > XDG config dir .env > cwd .env
		envFilesLoaded := loadEnvFiles(envFile)
		if len(envFilesLoaded) > 0 && verbose {
			for _, f := range envFilesLoaded {
				fmt.Fprintf(os.Stderr, "Loaded env file: %s\n", f)
			}
		}

		// Parse bind address early if provided (needed for daemon mode)
		if serverBind != "" {
			parts := strings.Split(serverBind, ":")
			if len(parts) == 2 {
				serverHost = parts[0]
				if _, err := fmt.Sscanf(parts[1], "%d", &serverPort); err != nil {
					return errwrap.NewConfigInvalidError("invalid port in --bind address: " + parts[1])
				}
			} else {
				return errwrap.NewConfigInvalidError("invalid --bind format, use host:port")
			}
		}

		// Handle --daemon flag: spawn as background process
		if daemonMode && !daemon.IsDaemon() {
			executable, err := os.Executable()
			if err != nil {
				return errwrap.WrapInternal(cmd.Context(), err, "failed to get executable path")
			}

			// Build args for daemon (exclude --daemon flag)
			daemonArgs := []string{"serve", "--host", serverHost, "--port", fmt.Sprintf("%d", serverPort)}
			if apiKeyFlag != "" {
				daemonArgs = append(daemonArgs, "--api-key", apiKeyFlag)
			}
			if allowUnauthenticated {
				daemonArgs = append(daemonArgs, "--allow-unauthenticated")
			}
			if envFile != "" {
				daemonArgs = append(daemonArgs, "--env-file", envFile)
			}

			pid, err := daemon.StartDaemon(executable, daemonArgs, serverPort)
			if err != nil {
				// Return daemon errors directly - they already have user-friendly messages
				return fmt.Errorf("failed to start daemon: %w", err)
			}

			fmt.Printf("Server started in background (PID %d)\n", pid)
			fmt.Printf("  Port: %d\n", serverPort)
			fmt.Printf("  Stop: namelens serve stop --port %d\n", serverPort)
			fmt.Printf("  Status: namelens serve status --port %d\n", serverPort)
			return nil
		}

		// Get app identity for telemetry namespace
		identity := GetAppIdentity()
		namespace := identity.TelemetryNamespace()

		// Initialize server logger with namespace
		logLevel := viper.GetString("logging.level")
		observability.InitServerLogger(identity.BinaryName, logLevel, namespace)

		// Load API key from environment or flag
		controlPlaneAPIKey := apiKeyFlag
		if controlPlaneAPIKey == "" {
			controlPlaneAPIKey = os.Getenv("NAMELENS_CONTROL_PLANE_API_KEY")
		}

		// Fail-closed: refuse non-loopback bind without API key unless explicitly allowed
		allowUnauthEffective := allowUnauthenticated || parseTruthyEnv(os.Getenv("NAMELENS_ALLOW_UNAUTHENTICATED"))
		if err := validateServeAuthPolicy(serverHost, controlPlaneAPIKey, allowUnauthEffective); err != nil {
			return errwrap.NewConfigInvalidError(err.Error())
		}

		writeTimeout, err := resolveServerWriteTimeout(os.Getenv("NAMELENS_SERVER_WRITE_TIMEOUT"))
		if err != nil {
			return errwrap.NewConfigInvalidError(err.Error())
		}

		// Warn if binding to non-localhost
		if !isLoopbackHost(serverHost) {
			observability.ServerLogger.Warn("Server bound to network interface - exposed to network",
				zap.String("host", serverHost),
				zap.Int("port", serverPort),
				zap.Bool("api_key_configured", controlPlaneAPIKey != ""),
				zap.Bool("allow_unauthenticated", allowUnauthEffective))
			fmt.Fprintf(os.Stderr, "\nWARNING: Server bound to %s:%d - exposed to network\n", serverHost, serverPort)
			fmt.Fprintln(os.Stderr, "         Ensure this host is reachable only on a private network or behind an authenticating proxy")
		}

		metricsPort := viper.GetInt("metrics.port")
		if metricsPort == 0 {
			metricsPort = 9090
		}

		// Initialize metrics with namespace
		if err := observability.InitMetrics(identity.BinaryName, metricsPort, namespace); err != nil {
			observability.ServerLogger.Error("Failed to initialize metrics",
				zap.Error(err))
			return errwrap.WrapInternal(cmd.Context(), err, "metrics initialization failed")
		}

		observability.ServerLogger.Info("Initializing server",
			zap.String("service", identity.BinaryName),
			zap.String("namespace", namespace),
			zap.String("version", versionInfo.Version),
			zap.String("host", serverHost),
			zap.Int("port", serverPort),
			zap.Int("metrics_port", metricsPort),
			zap.Bool("api_key_configured", controlPlaneAPIKey != ""))

		// Initialize health manager
		handlers.InitHealthManager(versionInfo.Version)
		hm := handlers.GetHealthManager()
		hm.RegisterChecker("signal_handlers", signalHealthChecker{})
		hm.RegisterChecker("telemetry", telemetryHealthChecker{})
		hm.RegisterChecker("app_identity", identityHealthChecker{
			binaryName: identity.BinaryName,
			envPrefix:  identity.EnvPrefix,
			configName: identity.ConfigName,
		})

		// Initialize store for the orchestrator
		dataStore, err := openStore(cmd.Context())
		if err != nil {
			return errwrap.WrapDatabaseError(cmd.Context(), err, "failed to open store")
		}
		defer dataStore.Close() // nolint:errcheck // best-effort cleanup; errors logged internally

		// Get config for orchestrator and apply server-side inference kill switch
		cfg := config.GetConfig()
		if parseTruthyEnv(os.Getenv("NAMELENS_DISABLE_INFERENCE")) {
			cfg.Expert.Enabled = false
			observability.ServerLogger.Info("AI inference disabled via NAMELENS_DISABLE_INFERENCE kill switch")
		}

		// Build orchestrator for control plane API
		orchestrator := buildOrchestrator(cfg, dataStore, true)

		// Create server with control plane API configuration
		apiConfig := api.AuthConfig{
			APIKey:         controlPlaneAPIKey,
			AllowLocalhost: true,
		}
		srv := server.NewWithAPI(serverHost, serverPort, versionInfo.Version, apiConfig, orchestrator)
		srv.SetWriteTimeout(writeTimeout)
		if parseTruthyEnv(os.Getenv("NAMELENS_DISABLE_INFERENCE")) {
			srv.InferenceBreaker().Set(true, "env", "NAMELENS_DISABLE_INFERENCE")
		}

		// Set app identity for handlers
		handlers.SetAppIdentity(identity)

		// Get shutdown timeout from config
		shutdownTimeout := viper.GetDuration("server.shutdown_timeout")
		if shutdownTimeout == 0 {
			shutdownTimeout = 10 * time.Second
		}

		// Register graceful shutdown handlers (LIFO order - last registered, first executed)
		// Handler 1: Flush logger (executed last)
		signals.OnShutdown(func(ctx context.Context) error {
			observability.ServerLogger.Info("Flushing logger...")
			if err := observability.ServerLogger.Sync(); err != nil {
				// Sync errors are often benign (stdout/stderr already closed)
				observability.ServerLogger.Warn("Logger sync returned error (may be benign)",
					zap.Error(err))
			}
			return nil
		})

		// Handler 2: Shutdown HTTP server (executed first)
		signals.OnShutdown(func(ctx context.Context) error {
			observability.ServerLogger.Info("Shutting down HTTP server...")
			shutdownCtx, cancel := context.WithTimeout(ctx, shutdownTimeout)
			defer cancel()

			if err := srv.Shutdown(shutdownCtx); err != nil {
				return errwrap.WrapInternal(ctx, err, "server shutdown failed")
			}

			observability.ServerLogger.Info("HTTP server stopped gracefully")
			return nil
		})

		// Register config reload handler (SIGHUP)
		signals.OnReload(func(ctx context.Context) error {
			observability.ServerLogger.Info("Received SIGHUP: attempting config reload")

			// Attempt to reload configuration
			if err := viper.ReadInConfig(); err != nil {
				if _, ok := err.(viper.ConfigFileNotFoundError); ok {
					observability.ServerLogger.Info("No config file found - using defaults and environment variables")
					return nil
				}
				observability.ServerLogger.Error("Failed to reload config file",
					zap.String("file", viper.ConfigFileUsed()),
					zap.Error(err))
				return errwrap.WrapConfigInvalid(ctx, err, "config reload failed")
			}

			observability.ServerLogger.Info("Configuration reloaded successfully",
				zap.String("file", viper.ConfigFileUsed()))

			// TODO: Add hooks for components that need to react to config changes
			// - Update log levels if changed
			// - Update metrics configuration if changed
			// - Notify other components of config changes

			return nil
		})

		// Enable double-tap force quit (Ctrl+C within 2 seconds)
		if err := signals.EnableDoubleTap(signals.DoubleTapConfig{
			Window:  2 * time.Second,
			Message: "Press Ctrl+C again within 2 seconds to force quit",
		}); err != nil {
			observability.ServerLogger.Warn("Failed to enable double-tap force quit",
				zap.Error(err))
		}

		// Start server in background goroutine
		errChan := make(chan error, 1)
		go func() {
			observability.ServerLogger.Info("Starting HTTP server...",
				zap.String("host", serverHost),
				zap.Int("port", serverPort))
			if err := srv.Start(); err != nil && err != http.ErrServerClosed {
				errChan <- err
			}
		}()

		// Start signal listener in background
		go func() {
			if err := signals.Listen(cmd.Context()); err != nil {
				observability.ServerLogger.Error("Signal handler error", zap.Error(err))
				errChan <- err
			}
		}()

		// Wait for error or shutdown completion
		if err := <-errChan; err != nil {
			return errwrap.WrapInternal(cmd.Context(), err, "server error")
		}

		return nil
	},
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.Trim(strings.ToLower(host), "[]"))
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func parseTruthyEnv(val string) bool {
	switch strings.TrimSpace(strings.ToLower(val)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func validateServeAuthPolicy(host, apiKey string, allowUnauth bool) error {
	if isLoopbackHost(host) {
		return nil
	}
	if strings.TrimSpace(apiKey) != "" || allowUnauth {
		return nil
	}
	return fmt.Errorf("refusing to bind non-loopback host %q without API key; set NAMELENS_CONTROL_PLANE_API_KEY or pass --allow-unauthenticated (private network only)", host)
}

func resolveServerWriteTimeout(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return server.DefaultWriteTimeout, nil
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid NAMELENS_SERVER_WRITE_TIMEOUT %q: %w", raw, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("NAMELENS_SERVER_WRITE_TIMEOUT must be positive, got %s", d)
	}
	return d, nil
}

// loadEnvFiles loads environment variables from .env files.
// If envFileFlag is set, only that file is loaded.
// Otherwise, loads from XDG config dir and current working directory.
// Returns the list of files that were successfully loaded.
func loadEnvFiles(envFileFlag string) []string {
	var loaded []string

	if envFileFlag != "" {
		// Explicit file specified - load only that
		if err := godotenv.Load(envFileFlag); err == nil {
			loaded = append(loaded, envFileFlag)
		}
		return loaded
	}

	// Try XDG config dir first: ~/.config/namelens/.env
	configDir := filepath.Dir(config.DefaultConfigPath())
	if configDir != "" {
		xdgEnv := filepath.Join(configDir, ".env")
		if _, err := os.Stat(xdgEnv); err == nil {
			if err := godotenv.Load(xdgEnv); err == nil {
				loaded = append(loaded, xdgEnv)
			}
		}
	}

	// Then try current working directory (can override XDG)
	cwdEnv := ".env"
	if _, err := os.Stat(cwdEnv); err == nil {
		if err := godotenv.Load(cwdEnv); err == nil {
			loaded = append(loaded, cwdEnv)
		}
	}

	return loaded
}

func init() {
	rootCmd.AddCommand(serveCmd)

	serveCmd.Flags().StringVar(&serverHost, "host", "localhost", "server host")
	serveCmd.Flags().IntVarP(&serverPort, "port", "p", 8080, "server port")
	serveCmd.Flags().StringVar(&serverBind, "bind", "", "bind address (host:port, overrides --host and --port)")
	serveCmd.Flags().BoolVar(&generateKey, "generate-key", false, "generate a new API key and exit")
	serveCmd.Flags().StringVar(&apiKeyFlag, "api-key", "", "API key for control plane authentication")
	serveCmd.Flags().BoolVar(&allowUnauthenticated, "allow-unauthenticated", false, "allow non-loopback bind without API key (private network / tailnet only)")
	serveCmd.Flags().BoolVarP(&daemonMode, "daemon", "d", false, "run server in background (daemon mode)")
	serveCmd.Flags().StringVarP(&envFile, "env-file", "e", "", "load environment variables from file")

	_ = viper.BindPFlag("server.host", serveCmd.Flags().Lookup("host"))
	_ = viper.BindPFlag("server.port", serveCmd.Flags().Lookup("port"))
}
