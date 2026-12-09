package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/namelens/namelens/internal/config"
)

const (
	driverSQLite = "sqlite"
	driverLibsql = "libsql" // legacy config alias mapped to local sqlite
)

// Store wraps the database connection for NameLens.
type Store struct {
	DB     *sql.DB
	driver string
}

// Open initializes a store connection using the provided configuration.
func Open(ctx context.Context, cfg config.StoreConfig) (*Store, error) {
	driver := strings.TrimSpace(cfg.Driver)
	if driver == "" || driver == driverLibsql {
		driver = driverSQLite
	}

	if ctx == nil {
		ctx = context.Background()
	}

	switch driver {
	case driverSQLite:
		dsn, err := buildSQLiteDSN(cfg)
		if err != nil {
			return nil, err
		}

		openDSN := withInternalBusyTimeout(dsn)
		db, err := sql.Open(driverSQLite, openDSN)
		if err != nil {
			return nil, fmt.Errorf("open sqlite store: %w", err)
		}

		// SQLite is embedded; keep a single connection per process so busy_timeout
		// and WAL settings apply consistently from the first PingContext onward.
		if isLocalFileDSN(dsn) {
			db.SetMaxOpenConns(1)
			db.SetMaxIdleConns(1)
		}

		if err := retrySQLiteBusy(ctx, 5*time.Second, func(callCtx context.Context) error {
			return db.PingContext(callCtx)
		}); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("ping sqlite store: %w", err)
		}

		if err := configureLocalSQLite(ctx, db, dsn, cfg); err != nil {
			_ = db.Close()
			return nil, err
		}

		return &Store{DB: db, driver: driver}, nil
	default:
		return nil, fmt.Errorf("unsupported store driver: %s", driver)
	}
}

// Close releases database resources.
func (s *Store) Close() error {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.DB.Close()
}

// Driver returns the configured store driver.
func (s *Store) Driver() string {
	if s == nil {
		return ""
	}
	return s.driver
}

// allowedSQLiteURIParams is the explicit allowlist of non-executable SQLite URI
// query parameters permitted on user-supplied file: DSNs. Executable parameters
// such as _pragma are intentionally excluded.
var allowedSQLiteURIParams = map[string]struct{}{
	"cache":     {},
	"mode":      {},
	"immutable": {},
}

func buildSQLiteDSN(cfg config.StoreConfig) (string, error) {
	if strings.TrimSpace(cfg.URL) != "" {
		return "", errors.New("remote store url is not supported by the local sqlite driver")
	}

	path := strings.TrimSpace(cfg.Path)
	if path == "" {
		return "", errors.New("store path is required")
	}

	lower := strings.ToLower(path)
	if strings.HasPrefix(lower, "libsql:") {
		return "", errors.New("remote libsql path is not supported by the local sqlite driver")
	}

	if path == ":memory:" {
		return path, nil
	}

	if strings.HasPrefix(lower, "file:") {
		return validateFileURI(path)
	}

	cleaned := filepath.Clean(path)
	if err := ensureStoreDir(cleaned); err != nil {
		return "", err
	}
	return "file:" + escapeSQLiteURIPath(cleaned), nil
}

func validateFileURI(raw string) (string, error) {
	// Canonicalize scheme to lowercase "file:" because modernc.org/sqlite checks
	// the "file:" prefix case-sensitively.
	canonical := "file:" + raw[len("file:"):]

	parsed, err := url.Parse(canonical)
	if err != nil {
		return "", fmt.Errorf("invalid sqlite file uri: %w", err)
	}
	if parsed.Scheme != "file" {
		return "", fmt.Errorf("unsupported sqlite uri scheme: %s", parsed.Scheme)
	}
	if parsed.Host != "" && parsed.Host != "localhost" {
		return "", fmt.Errorf("unsupported sqlite uri host: %s", parsed.Host)
	}
	if parsed.Fragment != "" {
		return "", errors.New("sqlite file uri fragments are not allowed")
	}

	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return "", fmt.Errorf("invalid sqlite file uri query: %w", err)
	}
	for key := range query {
		// SQLite URI parameter names are case-sensitive; reject non-canonical casing
		// rather than letting SQLite silently ignore parameters like MODE=ro.
		if _, ok := allowedSQLiteURIParams[key]; !ok {
			return "", fmt.Errorf("disallowed sqlite uri query parameter: %s", key)
		}
	}

	localPath, err := extractFilePath(canonical)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(localPath) == "" {
		return "", errors.New("sqlite file uri path is required")
	}
	if localPath != ":memory:" {
		if err := ensureStoreDir(localPath); err != nil {
			return "", err
		}
	}

	return canonical, nil
}

func escapeSQLiteURIPath(cleaned string) string {
	slashed := filepath.ToSlash(cleaned)
	parts := strings.Split(slashed, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func extractFilePath(dsn string) (string, error) {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("invalid store path: %w", err)
	}

	if parsed.Path != "" {
		return strings.TrimPrefix(parsed.Path, "//"), nil
	}

	return strings.TrimPrefix(parsed.Opaque, "//"), nil
}

func configureLocalSQLite(ctx context.Context, db *sql.DB, dsn string, cfg config.StoreConfig) error {
	if db == nil {
		return errors.New("store connection is nil")
	}
	if strings.TrimSpace(cfg.URL) != "" {
		return nil
	}
	if dsn == ":memory:" {
		return nil
	}
	if !strings.HasPrefix(strings.ToLower(dsn), "file:") {
		return nil
	}

	// SQLite is embedded; keep a single connection and use WAL to reduce lock contention.
	// This makes concurrent CLI checks behave predictably.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if ctx == nil {
		ctx = context.Background()
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var busyTimeout int
	if err := retrySQLiteBusy(ctx, 5*time.Second, func(callCtx context.Context) error {
		return db.QueryRowContext(callCtx, "PRAGMA busy_timeout=5000").Scan(&busyTimeout)
	}); err != nil {
		return fmt.Errorf("set busy timeout: %w", err)
	}

	var journalMode string
	if err := retrySQLiteBusy(ctx, 5*time.Second, func(callCtx context.Context) error {
		return db.QueryRowContext(callCtx, "PRAGMA journal_mode").Scan(&journalMode)
	}); err != nil {
		return fmt.Errorf("read journal mode: %w", err)
	}
	if strings.Contains(strings.ToLower(journalMode), "wal") {
		return nil
	}

	if err := retrySQLiteBusy(ctx, 5*time.Second, func(callCtx context.Context) error {
		return db.QueryRowContext(callCtx, "PRAGMA journal_mode=WAL").Scan(&journalMode)
	}); err != nil {
		if isSQLiteBusyError(err) {
			// Best-effort: if another process holds the lock past the timeout, don't fail the CLI.
			return nil
		}
		return fmt.Errorf("enable WAL mode: %w", err)
	}

	return nil
}

func isLocalFileDSN(dsn string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(dsn)), "file:")
}

// withInternalBusyTimeout appends an internal busy_timeout pragma to a
// validated local file: DSN so modernc.org/sqlite configures busy_timeout on
// every opened connection (including the initial PingContext). User-supplied
// _pragma parameters remain rejected by validateFileURI before this point.
func withInternalBusyTimeout(dsn string) string {
	if !isLocalFileDSN(dsn) {
		return dsn
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "_pragma=busy_timeout(5000)"
}

func isSQLiteBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy")
}

// retrySQLiteBusy retries transient SQLite lock/WAL-recovery errors (including
// SQLITE_BUSY_RECOVERY / 261, which SQLite does not retry via busy_timeout)
// using bounded backoff within maxWait.
func retrySQLiteBusy(ctx context.Context, maxWait time.Duration, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	retryCtx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()

	for attempt := 0; ; attempt++ {
		err := fn(retryCtx)
		if err == nil {
			return nil
		}
		if !isSQLiteBusyError(err) {
			return err
		}
		if retryCtx.Err() != nil {
			return err
		}

		sleep := 50 * time.Millisecond
		switch {
		case attempt >= 5:
			sleep = 250 * time.Millisecond
		case attempt >= 2:
			sleep = 100 * time.Millisecond
		}

		timer := time.NewTimer(sleep)
		select {
		case <-retryCtx.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
	}
}

func ensureStoreDir(path string) error {
	if strings.TrimSpace(path) == "" || path == ":memory:" {
		return nil
	}

	dir := filepath.Dir(filepath.Clean(path))
	if dir == "." || dir == string(filepath.Separator) {
		return nil
	}

	// #nosec G301 -- data directories use 0755 for multi-user access compatibility
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create store directory: %w", err)
	}
	return nil
}
