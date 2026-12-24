package database

import (
	"context"
	crand "crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apimgr/cairnbin/src/model"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

var ErrPasteNotFound = errors.New("paste not found")

// SecurityReportEncryptionMu serializes encrypted report submissions with key
// rotation so no report can be sealed under an outgoing key between re-encryption and key installation.
var SecurityReportEncryptionMu sync.Mutex

var lastRateLimitCleanup atomic.Int64

// APITokenRecord represents a stored resource-owner token row (PART 11).
// The raw token is never stored — only the SHA-256 hex digest.
type APITokenRecord struct {
	ID            int64
	PublicID      string
	OwnerID       string
	Kind          string
	Scope         string
	Name          string
	TokenPrefix   string
	TokenSuffix   string
	TokenEnc      string
	ResourceType  string
	ResourceID    string
	CreatedAt     time.Time
	ExpiresAt     *time.Time
	LastUsedAt    *time.Time
	RevokedAt     *time.Time
	RevokedReason string
}

// TaskState holds the persistent state for a single scheduler task.
type TaskState struct {
	TaskID   string    `json:"task_id"`
	TaskName string    `json:"task_name"`
	Schedule string    `json:"schedule"`
	LastRun  time.Time `json:"last_run"`
	// "pending" | "running" | "success" | "failed" | "skipped" | "interrupted"
	LastStatus string    `json:"last_status"`
	LastError  string    `json:"last_error"`
	NextRun    time.Time `json:"next_run"`
	RunCount   int64     `json:"run_count"`
	FailCount  int64     `json:"fail_count"`
	Enabled    bool      `json:"enabled"`
	LockedBy   string    `json:"-"`
	LockedAt   time.Time `json:"-"`
}

// TaskHistory records a single execution event.
type TaskHistory struct {
	TaskID     string    `json:"task_id"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Status     string    `json:"status"`
	ErrorMsg   string    `json:"error_msg"`
	DurationMS int64     `json:"duration_ms"`
}

// DB is the database interface for paste and scheduler operations.
type DB interface {
	Close() error
	Type() string
	Ping() error

	// Paste operations
	CreatePaste(paste *model.Paste) error
	GetPasteByID(id string) (*model.Paste, error)
	GetPublicPastes(page, limit int) ([]model.PasteListItem, int, error)
	SearchPublicPastes(page, limit int, search, sortBy, order string, pasteType ...string) ([]model.PasteListItem, int, error)
	IncrementViewsAndCheckBurn(id string) (views int, burned bool, err error)
	DeletePaste(id string) error
	DeletePasteByToken(id, deleteTokenHash string) error
	DeleteExpiredPastes() (int64, error)
	DeleteBurnedPastes() (int64, error)

	// Scheduler operations (PART 18)
	UpsertSchedulerTask(t *TaskState) error
	GetSchedulerTask(taskID string) (*TaskState, error)
	ListSchedulerTasks() ([]*TaskState, error)
	UpdateTaskRun(taskID, lockOwner string, lastRun time.Time, status, lastError string, runCount, failCount int64, nextRun time.Time) error
	SetTaskEnabled(taskID string, enabled bool) error
	RecordTaskHistory(h *TaskHistory) error
	ListTaskHistory(taskID string, limit int) ([]*TaskHistory, error)

	// API token operations (PART 11).
	// CreateAPIToken stores a new resource-owner token. tokenHash is the
	// SHA-256 hex digest; tokenPrefix is the first 12 chars of the raw token.
	CreateAPIToken(tokenHash, tokenPrefix, resourceType, resourceID string, expiresAt *time.Time) error
	// VerifyAPIToken checks that tokenHash is active and belongs to the given
	// resource, then updates last_used_at. Returns an error if invalid/revoked.
	VerifyAPIToken(tokenHash [32]byte, resourceType, resourceID string) error
	// ValidateAPIToken checks that tokenHash is active for the given resource_type
	// (any resource_id). Used when reusing a token on paste creation.
	ValidateAPIToken(tokenHash [32]byte, resourceType string) error
	// RevokeAPIToken marks the token with the given prefix as revoked.
	RevokeAPIToken(prefix, reason string) error
	// ListAPITokens returns all non-revoked token records (token_hash omitted).
	ListAPITokens() ([]*APITokenRecord, error)
	// GetAPITokenByPrefix returns the non-revoked token record matching prefix,
	// used to resolve the resource a --maintenance data/token command targets.
	GetAPITokenByPrefix(prefix string) (*APITokenRecord, error)
	HasAPITokenPrefix(prefix string) (bool, error)
	// DeleteExpiredAPITokens removes rows that are expired or revoked.
	DeleteExpiredAPITokens() (int64, error)
	// FindResourceIDByToken reverse-looks-up the resource a token grants
	// access to (see implementation doc comment for details).
	FindResourceIDByToken(tokenHash [32]byte, resourceType string) (string, error)
	// App secrets — server-wide HMAC / signing keys stored in the DB (PART 11).
	// EnsureAppSecret returns the raw bytes for key, generating 32 random bytes on
	// first call. The value is stored base64-encoded and never returned in API responses.
	EnsureAppSecret(key string) ([]byte, error)

	// CountPastes returns the total number of pastes stored (for healthz stats).
	CountPastes() (int64, error)

	// Coordinated-disclosure security reports (PART 11). Report bodies are
	// encrypted at rest; only sanitized triage metadata is stored in the clear.
	CreateSecurityReport(r *SecurityReport) error
	GetSecurityReport(trackingID string) (*SecurityReport, error)
	ListSecurityReports(status string) ([]*SecurityReport, error)
	UpdateSecurityReportMetadata(trackingID string, update SecurityReportUpdate) (string, error)
	UpdateSecurityReportStatus(trackingID, status, maintainerComment string) error
	ListDisclosedSecurityReports() ([]*SecurityReport, error)
	MarkSecurityReportTokenUsed(trackingID string, at time.Time) (bool, error)

	// Project PGP keypair metadata (PART 11 → GPG Keypair Management). The keys
	// themselves live on disk; only fingerprint/expiry/publish state is stored.
	GetSecurityKeypair() (*SecurityKeypair, error)
	UpsertSecurityKeypair(kp *SecurityKeypair) error
}

// TemporaryIPBlockStore persists automatic IP blocks across server restarts.
type TemporaryIPBlockStore interface {
	LoadTemporaryIPBlocks(now time.Time) ([]model.IPBlock, error)
	UpsertTemporaryIPBlock(block model.IPBlock) error
	DeleteTemporaryIPBlock(ip string) error
}

var _ TemporaryIPBlockStore = (*SQLiteDB)(nil)

// RateLimitDB stores abuse counters for deployments using the server database
// as their configured counter backend.
type RateLimitDB interface {
	CheckRateLimit(key string, now time.Time, limit int, window time.Duration) (bool, time.Duration, error)
	RateLimitExceeded(key string, now time.Time, limit int, window time.Duration) (bool, error)
}

// ServerStateDB stores non-secret values that must survive process restarts.
type ServerStateDB interface {
	PutServerStateIfAbsent(key, value string) error
	GetServerState(key string) (string, bool, error)
	SetServerState(key, value string) error
}

// OwnerDB provides the owner and linked-token lifecycle without expanding the
// general database contract used by services that do not manage credentials.
type OwnerDB interface {
	ListAllAPITokens() ([]*APITokenRecord, error)
	PurgeIdleOwners(days int) (int64, error)
	GetOwnerDefaultVisibility(ownerID string) (int, error)
	SetOwnerDefaultVisibility(ownerID string, visibility int) error
	CreatePasteWithPrimaryToken(paste *model.Paste, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error
	CreateOwnerWithPrimaryToken(ownerID, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error
	GetOwnerTokenByHash(tokenHash [32]byte) (*APITokenRecord, error)
	GetOwnerTokenByHashReadOnly(tokenHash [32]byte) (*APITokenRecord, error)
	GetOwnerTokenByID(ownerID string, id int64) (*APITokenRecord, error)
	GetOwnerTokenByPublicID(ownerID, publicID string) (*APITokenRecord, error)
	CreateLinkedToken(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc string, expiresAt *time.Time, maxActive int) (int64, error)
	ListOwnerTokens(ownerID string) ([]*APITokenRecord, error)
	RotateOwnerToken(ownerID string, id int64, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error
	UpdateOwnerToken(ownerID string, id int64, name string, expiresAt *time.Time, maxActive int) error
	RevokeOwnerToken(ownerID string, id int64) error
	DeleteOwner(ownerID string) (tokenCount, resourceCount int64, err error)
	MergeOwners(sourceOwnerID, targetOwnerID, sourcePrimaryName string, maxActive int) (resourceCount, tokenCount int64, err error)
	CountOwnerResources(ownerID string) (int64, error)
	ConsumeTokenViewNonce(nonce string, expiresAt time.Time) (bool, error)
	DeleteExpiredTokenViewNonces() (int64, error)
	CreateLinkedTokenWithScope(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc, scope string, expiresAt *time.Time, maxActive int) (int64, error)
}

// GetOwnerTokenByHashReadOnly validates an active token without touching
// token or owner activity timestamps.
func (s *SQLiteDB) GetOwnerTokenByHashReadOnly(tokenHash [32]byte) (*APITokenRecord, error) {
	hashHex := hex.EncodeToString(tokenHash[:])
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rec := &APITokenRecord{}
	var stored string
	var expires, lastUsed, revoked sql.NullInt64
	var created int64
	err := s.readDB.QueryRowContext(ctx, `SELECT id, public_id, owner_id, kind, scope, COALESCE(name,''), token_prefix, token_suffix, token_enc, resource_type, resource_id, token_hash, created_at, expires_at, last_used_at, revoked_at FROM api_tokens WHERE token_hash = ?`, hashHex).Scan(&rec.ID, &rec.PublicID, &rec.OwnerID, &rec.Kind, &rec.Scope, &rec.Name, &rec.TokenPrefix, &rec.TokenSuffix, &rec.TokenEnc, &rec.ResourceType, &rec.ResourceID, &stored, &created, &expires, &lastUsed, &revoked)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(stored), []byte(hashHex)) != 1 || revoked.Valid || (expires.Valid && expires.Int64 <= time.Now().Unix()) {
		return nil, fmt.Errorf("token not found")
	}
	rec.CreatedAt = time.Unix(created, 0)
	if expires.Valid {
		t := time.Unix(expires.Int64, 0)
		rec.ExpiresAt = &t
	}
	if lastUsed.Valid {
		t := time.Unix(lastUsed.Int64, 0)
		rec.LastUsedAt = &t
	}
	if revoked.Valid {
		t := time.Unix(revoked.Int64, 0)
		rec.RevokedAt = &t
	}
	return rec, nil
}

// OwnerPasteLister provides paginated private and public resources for one
// authenticated owner without widening the database contract for other users.
type OwnerPasteLister interface {
	SearchOwnerPastes(ownerID string, page, limit int, search, sortBy, order string, pasteTypes ...string) ([]model.PasteListItem, int, error)
	SearchRecentPastes(ownerID string, page, limit int, search, sortBy, order string, pasteTypes ...string) ([]model.PasteListItem, int, error)
}

// Query timeout constants per PART 10.
const (
	// dbReadTimeout is for simple SELECT queries.
	dbReadTimeout = 5 * time.Second
	// dbWriteTimeout is for INSERT, UPDATE, DELETE.
	dbWriteTimeout = 10 * time.Second
	// dbAuditMirrorTimeout bounds the best-effort mirror after the file is synced.
	dbAuditMirrorTimeout = 2 * time.Second
	// dbTxTimeout bounds a whole multi-statement transaction, BeginTx through
	// Commit/Rollback, rather than a single statement.
	dbTxTimeout = 30 * time.Second
	// dbComplexTimeout is for multi-step or JOIN queries.
	dbComplexTimeout = 15 * time.Second
	// dbBulkTimeout is for bulk delete operations.
	dbBulkTimeout = 60 * time.Second
	// dbMigrationTimeout is for schema creation and idempotent ALTER TABLE statements at startup.
	dbMigrationTimeout = 5 * time.Minute
)

// dbCtx returns a context with the given timeout rooted at Background.
func dbCtx(timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), timeout)
}

// SQLiteDB implements DB for SQLite.
type SQLiteDB struct {
	db                *instrumentedSQLDB
	readDB            *instrumentedSQLDB
	driver            string
	schemaReady       atomic.Bool
	schemaMigrationMu sync.Mutex
	schemaErr         atomic.Pointer[schemaFailure]
	databaseAnomaly   atomic.Pointer[schemaFailure]
	activityMu        sync.Mutex
	activity          map[int64]tokenActivity
	activityStop      chan struct{}
	activityDone      chan struct{}
	activityCloseOnce sync.Once
	rateMu            sync.Mutex
	rateLimits        map[string]rateLimitActivity
	rateDirty         map[string]rateLimitActivity
}

// WriteTx exposes only transaction operations supported by the store layer.
type WriteTx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*instrumentedSQLRows, error)
	QueryRowContext(context.Context, string, ...any) *instrumentedSQLRow
}

// Write runs a bounded, retryable SQLite write transaction.
func (s *SQLiteDB) Write(ctx context.Context, fn func(WriteTx) error) error {
	return s.WriteWithTimeout(ctx, dbWriteTimeout, fn)
}

// WriteWithTimeout supports the bounded five-minute encryption rotations in PART 11.
func (s *SQLiteDB) WriteWithTimeout(ctx context.Context, timeout time.Duration, fn func(WriteTx) error) error {
	if s.driver != "sqlite" {
		ctx, cancel := context.WithTimeout(ctx, dbTxTimeout)
		defer cancel()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err := fn(tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	return s.db.WriteWithTimeout(ctx, timeout, func(tx *instrumentedSQLTx) error { return fn(tx) })
}

type schemaFailure struct{ err error }

// PoolConfig mirrors server.database.pool from server.yml (AI.md PART 10). It
// lives here rather than being imported from the config package so the database
// layer stays free of a dependency on configuration parsing.
type PoolConfig struct {
	MaxOpen     int
	MaxIdle     int
	MaxLifetime time.Duration
	MaxIdleTime time.Duration
}

// DefaultPool returns the default pool sizing from AI.md PART 10.
func DefaultPool() PoolConfig {
	return PoolConfig{
		MaxOpen:     25,
		MaxIdle:     5,
		MaxLifetime: 5 * time.Minute,
		MaxIdleTime: time.Minute,
	}
}

// NewDatabase creates a database connection using the default pool settings.
func NewDatabase(dbType, path string) (DB, error) {
	return NewDatabaseWithPool(dbType, path, DefaultPool())
}

// NewDatabaseWithPool creates a database connection with explicit pool sizing,
// as configured under server.database.pool, without a remote auth token.
func NewDatabaseWithPool(dbType, path string, pool PoolConfig) (DB, error) {
	return NewDatabaseWithToken(dbType, path, "", pool)
}

// NewDatabaseWithToken creates a database connection, passing token through to
// drivers that authenticate against a remote server. The sqlite driver ignores
// it; the libsql driver passes it as a connector option, never in the URL.
// Driver aliases follow AI.md PART 3: sqlite/sqlite2/sqlite3 and libsql/turso.
func NewDatabaseWithToken(dbType, path, token string, pool PoolConfig) (DB, error) {
	return NewDatabaseWithTLS(dbType, path, token, pool, RemoteTLSFiles{})
}

// NewDatabaseWithTLS opens the selected driver using configured database TLS files.
func NewDatabaseWithTLS(dbType, path, token string, pool PoolConfig, tlsFiles RemoteTLSFiles) (DB, error) {
	db, err := newDatabaseWithToken(dbType, path, token, pool, tlsFiles)
	if db == nil && err != nil {
		db = newUnavailableDB(err, func() (DB, error) {
			return newDatabaseWithToken(dbType, path, token, pool, tlsFiles)
		})
	}
	return db, err
}

func newDatabaseWithToken(dbType, path, token string, pool PoolConfig, tlsFiles RemoteTLSFiles) (DB, error) {
	var db *SQLiteDB
	var err error
	normalized := normalizeDriver(dbType)
	switch normalized {
	case "libsql":
		db, err = newLibSQLDB(path, token, pool)
	case "pgx", "mysql", "sqlserver":
		db, err = newRemoteSQLDB(normalized, path, pool, tlsFiles)
	case "sqlite":
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(path)), "file:") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(path)), "sqlite:") {
			path, err = ResolveSQLitePath(path, "")
			if err != nil {
				return nil, err
			}
		}
		db, err = newSQLiteDB(path, pool)
	default:
		return nil, fmt.Errorf("unsupported database driver %q", strings.TrimSpace(dbType))
	}
	if db == nil {
		return nil, err
	}
	return db, err
}

func newSQLiteDB(path string, pool PoolConfig) (*SQLiteDB, error) {
	if !filepath.IsAbs(path) || strings.Contains(path, "://") || strings.HasPrefix(path, "file:") {
		return nil, fmt.Errorf("SQLite open requires a resolved absolute file path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}

	if pool.MaxOpen <= 0 {
		pool = DefaultPool()
	}
	base := "file:" + path
	pragmas := "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	writeDB, err := sql.Open("sqlite", base+pragmas+"&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	readDB, err := sql.Open("sqlite", base+pragmas+"&_pragma=query_only(1)")
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("open sqlite read handle: %w", err)
	}

	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	writeDB.SetConnMaxLifetime(0)
	readDB.SetMaxOpenConns(pool.MaxOpen)
	readDB.SetMaxIdleConns(pool.MaxIdle)
	readDB.SetConnMaxLifetime(pool.MaxLifetime)
	readDB.SetConnMaxIdleTime(pool.MaxIdleTime)
	writer := &instrumentedSQLDB{DB: writeDB, driver: "sqlite", retryWrites: true}
	reader := &instrumentedSQLDB{DB: readDB, driver: "sqlite"}
	store := &SQLiteDB{db: writer, readDB: reader, driver: "sqlite"}
	writer.anomaly = &store.databaseAnomaly
	reader.anomaly = &store.databaseAnomaly
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = writer.PingContext(checkCtx)
	if err == nil {
		err = reader.PingContext(checkCtx)
	}
	var journalMode string
	if err == nil {
		err = writer.QueryRowContext(checkCtx, "PRAGMA journal_mode").Scan(&journalMode)
		if err == nil && !strings.EqualFold(journalMode, "wal") {
			err = fmt.Errorf("SQLite journal mode is %q, want WAL", journalMode)
		}
	}
	checkCancel()
	if err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return store, fmt.Errorf("database connection check: %w", err)
	}
	if err := ensureSchema(writeDB); err != nil {
		store.setSchemaError(err)
		return store, err
	}
	store.schemaReady.Store(true)
	store.startActivityFlusher()
	return store, nil
}

func ensureSchema(db *sql.DB) error {
	return ensureSchemaDriver(db, "sqlite")
}

func ensureSchemaDriver(db *sql.DB, driver string) error {
	ctx, cancel := dbCtx(dbMigrationTimeout)
	defer cancel()
	return ensureSchemaContextDriver(ctx, db, driver)
}

func migrateLegacySecurityKeypair(ctx context.Context, db *sql.DB, driver string) error {
	var exists bool
	var err error
	switch normalizeDriver(driver) {
	case "sqlite", "libsql":
		err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'security_keypair')`).Scan(&exists)
	case "pgx":
		err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'srv_security_keypair')`).Scan(&exists)
	case "mysql":
		err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = 'srv_security_keypair')`).Scan(&exists)
	case "sqlserver":
		err = db.QueryRowContext(ctx, `SELECT CASE WHEN OBJECT_ID(N'dbo.srv_security_keypair', N'U') IS NULL THEN 0 ELSE 1 END`).Scan(&exists)
	default:
		return fmt.Errorf("unsupported database driver %q", driver)
	}
	if err != nil || !exists {
		return err
	}
	legacyTable := "security_keypair"
	metadataTable := "security_pgp_key_metadata"
	switch normalizeDriver(driver) {
	case "libsql":
		metadataTable = "srv_security_pgp_key_metadata"
	case "pgx", "mysql":
		legacyTable = "srv_security_keypair"
		metadataTable = "srv_security_pgp_key_metadata"
	case "sqlserver":
		legacyTable = "dbo.srv_security_keypair"
		metadataTable = "dbo.srv_security_pgp_key_metadata"
	}
	statement := fmt.Sprintf(`INSERT INTO %s
		(id, fingerprint, created_at, expires_at, last_rotated_at, keyservers_published, revoked)
		SELECT id, fingerprint, created_at, expires_at, last_rotated_at,
			CASE WHEN keyservers_published = '' THEN '[]' ELSE keyservers_published END,
			%s
		FROM %s WHERE id = 1 AND fingerprint <> ''
		AND NOT EXISTS (SELECT 1 FROM %s WHERE id = 1)`, metadataTable, legacySecurityKeypairRevokedExpression(driver), legacyTable, metadataTable)
	statement = adaptSchemaStatement(statement, driver)
	return schemaWrite(ctx, db, driver, func(tx *instrumentedSQLTx) error {
		var err error
		if normalizeDriver(driver) == "libsql" {
			_, err = tx.ExecContextRawIdentifiers(ctx, statement)
		} else {
			_, err = tx.ExecContext(ctx, statement)
		}
		return err
	})
}

func legacySecurityKeypairRevokedExpression(driver string) string {
	if normalizeDriver(driver) == "pgx" {
		return `CASE WHEN lower(CAST(revoked AS TEXT)) IN ('1', 'true', 't') THEN TRUE ELSE FALSE END`
	}
	return `CASE WHEN revoked <> 0 THEN TRUE ELSE FALSE END`
}

func ensureSchemaContextDriver(ctx context.Context, db *sql.DB, driver string) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS pastes (
			id               TEXT PRIMARY KEY,
			owner_id         TEXT NOT NULL DEFAULT '',
			title            TEXT NOT NULL DEFAULT 'Untitled',
			author           TEXT NOT NULL DEFAULT '',
			author_email     TEXT NOT NULL DEFAULT '',
			author_url       TEXT NOT NULL DEFAULT '',
			content          TEXT NOT NULL,
			language         TEXT NOT NULL DEFAULT 'text',
			content_type     TEXT NOT NULL DEFAULT '',
			visibility       INTEGER NOT NULL DEFAULT 0,
			expires_at       DATETIME,
			burn_after       INTEGER NOT NULL DEFAULT 0,
			delete_token_hash TEXT NOT NULL DEFAULT '',
			views            INTEGER NOT NULL DEFAULT 0,
			created_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_pastes_visibility   ON pastes(visibility)`,
		`CREATE INDEX IF NOT EXISTS idx_pastes_created_at   ON pastes(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_pastes_expires_at   ON pastes(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_pastes_burn_after   ON pastes(burn_after)`,
		`CREATE TABLE IF NOT EXISTS ip_blocks (
			ip            TEXT PRIMARY KEY,
			reason        TEXT NOT NULL,
			blocked_at    INTEGER NOT NULL,
			expires_at    INTEGER NOT NULL,
			offense_count INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ip_blocks_expires_at ON ip_blocks(expires_at)`,

		// Scheduler persistent state (PART 18).
		`CREATE TABLE IF NOT EXISTS scheduler_tasks (
			id           TEXT PRIMARY KEY,
			name         TEXT NOT NULL,
			schedule     TEXT NOT NULL,
			last_run     INTEGER,
			last_status  TEXT,
			last_error   TEXT,
			next_run     INTEGER,
			run_count    INTEGER NOT NULL DEFAULT 0,
			fail_count   INTEGER NOT NULL DEFAULT 0,
			enabled      INTEGER NOT NULL DEFAULT 1,
			locked_by    TEXT,
			locked_at    INTEGER
		)`,
		`CREATE TABLE IF NOT EXISTS scheduler_history (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id      TEXT NOT NULL,
			started_at   INTEGER NOT NULL,
			finished_at  INTEGER,
			status       TEXT NOT NULL,
			error        TEXT,
			duration_ms  INTEGER
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sched_history_task ON scheduler_history(task_id)`,

		// App-level server secrets (PART 11): installation_secret, cookie_signing_key,
		// csrf_token_secret. 32 bytes each, stored base64-encoded. Never returned
		// in any API response; always included in backups.
		`CREATE TABLE IF NOT EXISTS app_secrets (
			key        TEXT PRIMARY KEY,
			value      TEXT NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS server_state (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,

		// Rate limiting: sliding-window counters per IP/key (PART 11).
		`CREATE TABLE IF NOT EXISTS rate_limits (
			key          TEXT PRIMARY KEY,
			count        INTEGER NOT NULL DEFAULT 1,
			prev_count   INTEGER NOT NULL DEFAULT 0,
			window_start INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
			updated_at   INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_rate_limits_window ON rate_limits(window_start)`,

		// Audit log: config changes, security events, request log (PART 11).
		`CREATE TABLE IF NOT EXISTS audit_log (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			timestamp   INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
			level       TEXT NOT NULL DEFAULT 'info',
			category    TEXT NOT NULL,
			action      TEXT NOT NULL,
			actor_ip    TEXT,
			target_type TEXT,
			target_id   TEXT,
			details     TEXT,
			success     INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_timestamp ON audit_log(timestamp)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_category  ON audit_log(category)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_actor_ip  ON audit_log(actor_ip)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_target    ON audit_log(target_type, target_id)`,

		// Backup history and metadata (PART 21).
		`CREATE TABLE IF NOT EXISTS backups (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			filename   TEXT NOT NULL UNIQUE,
			filepath   TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			type       TEXT NOT NULL DEFAULT 'auto',
			created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
			checksum   TEXT,
			notes      TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_backups_created ON backups(created_at)`,

		// API tokens: server-generated resource-owner tokens (PART 11).
		// The server.token (server.yml) is NOT stored here — validated directly from config.
		`CREATE TABLE IF NOT EXISTS api_tokens (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			public_id     TEXT NOT NULL DEFAULT '',
			owner_id      TEXT NOT NULL DEFAULT '',
			kind          TEXT NOT NULL DEFAULT 'primary',
			scope         TEXT NOT NULL DEFAULT 'read-write',
			name          TEXT,
			token_hash    TEXT NOT NULL UNIQUE,
			token_prefix  TEXT NOT NULL,
			token_suffix  TEXT NOT NULL DEFAULT '',
			token_enc     TEXT NOT NULL DEFAULT '',
			resource_type TEXT NOT NULL,
			resource_id   TEXT NOT NULL,
			created_at    INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
			expires_at    INTEGER,
			last_used_at  INTEGER,
			revoked_at    INTEGER,
			revoked_reason TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_hash     ON api_tokens(token_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_prefix   ON api_tokens(token_prefix)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_resource ON api_tokens(resource_type, resource_id)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_active   ON api_tokens(revoked_at) WHERE revoked_at IS NULL`,
		`CREATE TABLE IF NOT EXISTS owners (
			id           TEXT PRIMARY KEY,
			created_at   INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
			last_seen_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
			default_visibility INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS token_view_nonces (
			nonce      TEXT PRIMARY KEY,
			expires_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_token_view_nonces_expiry ON token_view_nonces(expires_at)`,

		// Coordinated-disclosure security reports (PART 11). The vulnerability
		// content lives only in encrypted_body (PGP or AES-256-GCM); the other
		// columns hold sanitized triage metadata with no PII or report detail.
		`CREATE TABLE IF NOT EXISTS security_reports (
			tracking_id        TEXT PRIMARY KEY,
			id_window          INTEGER NOT NULL,
			status             TEXT NOT NULL DEFAULT 'received',
			severity           TEXT NOT NULL DEFAULT '',
			component          TEXT NOT NULL DEFAULT '',
			encrypted_body     BLOB NOT NULL,
			contact_enc        BLOB NOT NULL,
			researcher_language TEXT NOT NULL DEFAULT 'en',
			cve_requested      INTEGER NOT NULL DEFAULT 0,
			enc_method         TEXT NOT NULL DEFAULT 'aes-256-gcm',
			credit_preference  TEXT NOT NULL DEFAULT 'no',
			credit_name        TEXT,
			token_hash         TEXT NOT NULL DEFAULT '',
			maintainer_comment TEXT NOT NULL DEFAULT '',
			disclosure_days    INTEGER NOT NULL DEFAULT 90,
			disclosure_date    DATE,
			cve_id             TEXT NOT NULL DEFAULT '',
			created_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			disclosed_at       DATETIME,
			closed_at          DATETIME,
			token_last_used    DATETIME
		)`,
		`CREATE INDEX IF NOT EXISTS idx_secreports_status  ON security_reports(status)`,
		`CREATE INDEX IF NOT EXISTS idx_secreports_created ON security_reports(created_at)`,
		`CREATE TABLE IF NOT EXISTS security_thanks (
			tracking_id TEXT PRIMARY KEY,
			credit TEXT NOT NULL,
			handle TEXT,
			visible INTEGER NOT NULL DEFAULT 1,
			severity TEXT NOT NULL,
			disclosed_on DATE NOT NULL,
			component TEXT NOT NULL DEFAULT ''
		)`,

		// Project PGP keypair metadata (PART 11 → GPG Keypair Management). Single
		// row (id = 1); the key material lives on disk, never in the DB. The
		// keyservers_published column holds a JSON array of {url, published_at}.
		`CREATE TABLE IF NOT EXISTS security_pgp_key_metadata (
			id                   INTEGER PRIMARY KEY CHECK (id = 1),
			fingerprint          VARCHAR(40) NOT NULL,
			created_at           DATETIME NOT NULL,
			expires_at           DATETIME,
			last_rotated_at      DATETIME,
			keyservers_published TEXT NOT NULL DEFAULT '[]',
			revoked              BOOLEAN NOT NULL DEFAULT FALSE
		)`,
	}

	// Schema updates — idempotent; ignore "already exists" errors.
	updates := []string{
		`ALTER TABLE pastes ADD COLUMN owner_id TEXT NOT NULL DEFAULT ''`,
		// devel: Lenpaste compatibility metadata; these columns preserve author fields without exposing them in the canonical API.
		`ALTER TABLE pastes ADD COLUMN author TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pastes ADD COLUMN author_email TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pastes ADD COLUMN author_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pastes ADD COLUMN burn_after INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE pastes ADD COLUMN delete_token_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pastes ADD COLUMN content_type TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pastes ADD COLUMN is_link INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE security_reports ADD COLUMN token_last_used DATETIME`,
		`ALTER TABLE security_reports ADD COLUMN closed_at DATETIME`,
		`ALTER TABLE security_reports ADD COLUMN id_window INTEGER`,
		`ALTER TABLE security_reports ADD COLUMN disclosure_date DATE`,
		`ALTER TABLE security_reports ADD COLUMN cve_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE security_reports ADD COLUMN contact_enc BLOB`,
		`ALTER TABLE security_reports ADD COLUMN researcher_language TEXT NOT NULL DEFAULT 'en'`,
		`ALTER TABLE security_reports ADD COLUMN cve_requested INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE api_tokens ADD COLUMN owner_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE api_tokens ADD COLUMN kind TEXT NOT NULL DEFAULT 'primary'`,
		`ALTER TABLE api_tokens ADD COLUMN scope TEXT NOT NULL DEFAULT 'read-write'`,
		`ALTER TABLE api_tokens ADD COLUMN name TEXT`,
		`ALTER TABLE api_tokens ADD COLUMN token_enc TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE api_tokens ADD COLUMN token_suffix TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE api_tokens ADD COLUMN public_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE api_tokens ADD COLUMN rotated_at INTEGER`,
		`ALTER TABLE owners ADD COLUMN default_visibility INTEGER NOT NULL DEFAULT 0`,
	}

	var secondary []string
	for _, s := range stmts {
		if isSecondarySchemaStatement(s) {
			secondary = append(secondary, s)
			continue
		}
		if err := schemaExec(ctx, db, driver, s); err != nil {
			return schemaStatementError(s, err)
		}
	}
	for _, s := range updates {
		if err := applySchemaColumnAddition(ctx, db, s, driver); err != nil {
			return err
		}
	}
	if err := widenMSSQLSecurityCreditName(ctx, db, driver); err != nil {
		return fmt.Errorf("schema migration table security_reports column credit_name: %w", err)
	}
	if err := migrateLegacySecurityKeypair(ctx, db, driver); err != nil {
		return fmt.Errorf("schema migration table security_pgp_key_metadata: %w", err)
	}
	if err := backfillSecurityReportWindows(ctx, db, driver); err != nil {
		return fmt.Errorf("schema migration table security_reports column id_window: %w", err)
	}
	if err := normalizeSecurityReportStatuses(ctx, db, driver); err != nil {
		return fmt.Errorf("schema migration table security_reports status: %w", err)
	}
	if err := backfillSecurityThanks(ctx, db, driver); err != nil {
		return fmt.Errorf("schema migration table security_thanks: %w", err)
	}
	if err := migrateSchedulerSchema(ctx, db, driver); err != nil {
		return fmt.Errorf("schema migration table scheduler_tasks/scheduler_history statement migrateSchedulerSchema: %w", err)
	}
	if err := ensureRateLimitPreviousCount(ctx, db, driver); err != nil {
		return fmt.Errorf("schema migration table rate_limits statement ensureRateLimitPreviousCount: %w", err)
	}
	rows, err := db.QueryContext(ctx, rewriteDatabaseIdentifiers(`SELECT id FROM api_tokens WHERE public_id = ''`, driver))
	if err != nil {
		return schemaStatementError(`SELECT id FROM api_tokens WHERE public_id = ''`, err)
	}
	var legacyPublicIDs []any
	for rows.Next() {
		var id any
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return schemaStatementError(`SELECT id FROM api_tokens WHERE public_id = ''`, err)
		}
		legacyPublicIDs = append(legacyPublicIDs, id)
	}
	if err := rows.Close(); err != nil {
		return schemaStatementError(`SELECT id FROM api_tokens WHERE public_id = ''`, err)
	}
	if err := rows.Err(); err != nil {
		return schemaStatementError(`SELECT id FROM api_tokens WHERE public_id = ''`, err)
	}
	for _, id := range legacyPublicIDs {
		if err := schemaExec(ctx, db, driver, `UPDATE api_tokens SET public_id = ? WHERE id = ?`, uuid.NewString(), id); err != nil {
			return schemaStatementError(`UPDATE api_tokens SET public_id = ? WHERE id = ?`, err)
		}
	}
	if err := migrateLegacyOwners(ctx, db, driver); err != nil {
		return fmt.Errorf("schema migration table owners/api_tokens/pastes statement migrateLegacyOwners: %w", err)
	}
	statement := `UPDATE api_tokens SET scope = 'global' WHERE kind = 'primary'`
	if err := schemaExec(ctx, db, driver, statement); err != nil {
		return schemaStatementError(statement, err)
	}
	statement = `INSERT OR IGNORE INTO owners(id) VALUES ('system')`
	if err := schemaExec(ctx, db, driver, statement); err != nil {
		return schemaStatementError(statement, err)
	}
	publicUUID := `lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',(random() & 3) + 1,1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))`
	if err := removeObsoletePrimaryIndex(ctx, db, driver); err != nil {
		return schemaStatementError("DROP obsolete api_tokens primary index", err)
	}
	for _, statement := range append(secondary, `CREATE INDEX IF NOT EXISTS idx_sched_history_started ON scheduler_history(started_at)`, `CREATE INDEX IF NOT EXISTS idx_api_tokens_owner ON api_tokens(owner_id)`, `CREATE UNIQUE INDEX IF NOT EXISTS idx_api_tokens_public_id ON api_tokens(public_id) WHERE public_id <> ''`, `CREATE TRIGGER IF NOT EXISTS trg_api_tokens_public_id AFTER INSERT ON api_tokens WHEN NEW.public_id = '' BEGIN UPDATE api_tokens SET public_id = `+publicUUID+` WHERE id = NEW.id; END`, `CREATE UNIQUE INDEX IF NOT EXISTS idx_api_tokens_owner_name ON api_tokens(owner_id, name) WHERE kind = 'linked' AND name IS NOT NULL`, `CREATE UNIQUE INDEX IF NOT EXISTS idx_api_tokens_primary ON api_tokens(owner_id) WHERE kind = 'primary' AND revoked_at IS NULL`) {
		if isRemoteDriver(driver) && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(statement)), "CREATE TRIGGER ") {
			continue
		}
		if err := applySchemaSecondary(ctx, db, statement, driver); err != nil {
			return schemaStatementError(statement, err)
		}
	}

	return nil
}

func widenMSSQLSecurityCreditName(ctx context.Context, db *sql.DB, driver string) error {
	if normalizeDriver(driver) != "sqlserver" {
		return nil
	}
	table := databaseObjectName("security_reports", driver)
	var dataType string
	var maxLength sql.NullInt64
	var nullable string
	err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, IS_NULLABLE
		FROM INFORMATION_SCHEMA.COLUMNS
		WHERE TABLE_SCHEMA = 'dbo' AND TABLE_NAME = N'%s' AND COLUMN_NAME = 'credit_name'`, table)).
		Scan(&dataType, &maxLength, &nullable)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if mssqlCreditNameColumnIsTarget(dataType, maxLength) {
		return nil
	}
	nullSpec := "NULL"
	if strings.EqualFold(nullable, "NO") {
		nullSpec = "NOT NULL"
	}
	_, err = db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE dbo.%s ALTER COLUMN credit_name NVARCHAR(200) %s", table, nullSpec))
	return err
}

func mssqlCreditNameColumnIsTarget(dataType string, maxLength sql.NullInt64) bool {
	return strings.EqualFold(dataType, "nvarchar") && maxLength.Valid && maxLength.Int64 == 200
}

// PutServerStateIfAbsent atomically initializes persistent state without extending existing deadlines.
func (s *SQLiteDB) PutServerStateIfAbsent(key, value string) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `INSERT INTO server_state(key,value) VALUES(?,?) ON CONFLICT(key) DO NOTHING`, key, value)
	return err
}

// GetServerState reads one persistent state value.
func (s *SQLiteDB) GetServerState(key string) (string, bool, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var value string
	err := s.readDB.QueryRowContext(ctx, `SELECT value FROM server_state WHERE key=?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return value, err == nil, err
}

// SetServerState persists a non-secret value, replacing the prior value atomically.
func (s *SQLiteDB) SetServerState(key, value string) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `INSERT INTO server_state(key,value,updated_at) VALUES(?,?,CURRENT_TIMESTAMP) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=CURRENT_TIMESTAMP`, key, value)
	return err
}

// InsertAuditMirror writes the queryable audit row after the file log is synced.
func (s *SQLiteDB) InsertAuditMirror(timestamp int64, level, category, action, actorIP, targetType, targetID, details string, success bool) error {
	ctx, cancel := dbCtx(dbAuditMirrorTimeout)
	defer cancel()
	switch level {
	case "warn":
		level = "warning"
	case "critical":
		level = "security"
	}
	var ip, targetTypeValue, targetIDValue any
	if actorIP != "" {
		ip = actorIP
	}
	if targetType != "" {
		targetTypeValue = targetType
	}
	if targetID != "" {
		targetIDValue = targetID
	}
	successValue := 0
	if success {
		successValue = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO audit_log(timestamp,level,category,action,actor_ip,target_type,target_id,details,success) VALUES(?,?,?,?,?,?,?,?,?)`, timestamp, level, category, action, ip, targetTypeValue, targetIDValue, details, successValue)
	return err
}

// DeleteAuditMirrorBefore removes queryable audit mirror rows older than cutoff.
func (s *SQLiteDB) DeleteAuditMirrorBefore(cutoff time.Time) (int64, error) {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	var deleted int64
	err := s.Write(ctx, func(tx WriteTx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM audit_log WHERE timestamp < ?`, cutoff.UTC().Unix())
		if err != nil {
			return err
		}
		deleted, err = result.RowsAffected()
		return err
	})
	return deleted, err
}

func isSecondarySchemaStatement(statement string) bool {
	statement = strings.ToUpper(strings.TrimSpace(statement))
	return strings.HasPrefix(statement, "CREATE INDEX ") || strings.HasPrefix(statement, "CREATE UNIQUE INDEX ") || strings.HasPrefix(statement, "CREATE TRIGGER ")
}

func applySchemaSecondary(ctx context.Context, db *sql.DB, statement, driver string) error {
	if isRemoteDriver(driver) && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(statement)), "CREATE TRIGGER ") {
		return nil
	}
	if normalizeDriver(driver) == "mysql" {
		match := createIndex.FindStringSubmatch(statement)
		if match != nil {
			index, table := databaseObjectName(match[2], driver), databaseObjectName(match[3], driver)
			if match[2] == "idx_api_tokens_primary" {
				return ensureMySQLActivePrimaryConstraint(ctx, db, table, index)
			}
			var exists int
			err := db.QueryRowContext(ctx, `SELECT 1 FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ? LIMIT 1`, table, index).Scan(&exists)
			if err == nil {
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("check database index: %w", err)
			}
			statement = regexp.MustCompile(`(?i)\s+IF\s+NOT\s+EXISTS`).ReplaceAllString(statement, "")
			if where := strings.Index(strings.ToUpper(statement), " WHERE "); where >= 0 {
				statement = statement[:where]
			}
			return schemaExec(ctx, db, driver, statement)
		}
	}
	return schemaExec(ctx, db, driver, statement)
}

func mysqlActivePrimaryDDL(table, index string) (string, string) {
	column := databaseObjectName("api_tokens_primary_owner_id", "mysql")
	return fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s VARCHAR(191) GENERATED ALWAYS AS (CASE WHEN kind = 'primary' AND revoked_at IS NULL THEN owner_id ELSE NULL END) STORED", table, column),
		fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s(%s)", index, table, column)
}

func removeObsoletePrimaryIndex(ctx context.Context, db *sql.DB, driver string) error {
	driver = normalizeDriver(driver)
	oldIndex := databaseObjectName("idx_api_tokens_owner_primary", driver)
	table := databaseObjectName("api_tokens", driver)
	switch driver {
	case "mysql":
		var exists int
		err := db.QueryRowContext(ctx, `SELECT 1 FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ? LIMIT 1`, table, oldIndex).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = db.ExecContext(ctx, fmt.Sprintf("DROP INDEX %s ON %s", oldIndex, table))
		return err
	case "sqlserver":
		_, err := db.ExecContext(ctx, fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'%s' AND object_id = OBJECT_ID(N'dbo.%s')) DROP INDEX %s ON dbo.%s", oldIndex, table, oldIndex, table))
		return err
	case "pgx", "sqlite", "libsql":
		_, err := db.ExecContext(ctx, "DROP INDEX IF EXISTS "+oldIndex)
		return err
	default:
		return nil
	}
}

func ensureMySQLActivePrimaryConstraint(ctx context.Context, db *sql.DB, table, index string) error {
	column := databaseObjectName("api_tokens_primary_owner_id", "mysql")
	var exists int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ? LIMIT 1`, table, column).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		addColumn, _ := mysqlActivePrimaryDDL(table, index)
		if _, err = db.ExecContext(ctx, addColumn); err != nil && !isAlreadyExists(err) {
			return fmt.Errorf("add generated active-primary key: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("check generated active-primary key: %w", err)
	}
	err = db.QueryRowContext(ctx, `SELECT 1 FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ? LIMIT 1`, table, index).Scan(&exists)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check active-primary index: %w", err)
	}
	_, createIndex := mysqlActivePrimaryDDL(table, index)
	if _, err := db.ExecContext(ctx, createIndex); err != nil && !isAlreadyExists(err) {
		return fmt.Errorf("create active-primary index: %w", err)
	}
	return nil
}

func applySchemaColumnAddition(ctx context.Context, db *sql.DB, statement, driver string) error {
	statement = rewriteDatabaseIdentifiers(statement, driver)
	fields := strings.Fields(statement)
	if len(fields) < 6 || !strings.EqualFold(fields[0], "ALTER") || !strings.EqualFold(fields[1], "TABLE") || !strings.EqualFold(fields[3], "ADD") || !strings.EqualFold(fields[4], "COLUMN") {
		return fmt.Errorf("schema migration table unknown statement %q: unsupported column migration", statement)
	}
	table, column := strings.Trim(fields[2], "`\"[];"), strings.Trim(fields[5], "`\"[];")
	columns, err := sqliteTableColumns(ctx, db, table, driver)
	if err != nil {
		return err
	}
	if columns[column] {
		return nil
	}
	statement = adaptColumnAddition(statement, driver)
	if err := schemaExec(ctx, db, driver, statement); err != nil && !isAlreadyExists(err) {
		return schemaStatementError(statement, err)
	}
	return nil
}

func backfillSecurityReportWindows(ctx context.Context, db *sql.DB, driver string) error {
	return schemaWrite(ctx, db, driver, func(tx *instrumentedSQLTx) error {
		rows, err := tx.QueryContext(ctx, `SELECT tracking_id, created_at FROM security_reports WHERE id_window IS NULL`)
		if err != nil {
			return err
		}
		type legacyReport struct {
			id      string
			created string
		}
		var reports []legacyReport
		for rows.Next() {
			var report legacyReport
			if err := rows.Scan(&report.id, &report.created); err != nil {
				_ = rows.Close()
				return err
			}
			reports = append(reports, report)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, report := range reports {
			created, err := parseStoredTimestamp(report.created)
			if err != nil {
				return fmt.Errorf("report %s has unparseable created_at", report.id)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE security_reports SET id_window=? WHERE tracking_id=? AND id_window IS NULL`, created.Unix()/172800, report.id); err != nil {
				return err
			}
		}
		return nil
	})
}

func normalizeSecurityReportStatuses(ctx context.Context, db *sql.DB, driver string) error {
	return schemaWrite(ctx, db, driver, func(tx *instrumentedSQLTx) error {
		_, err := tx.ExecContext(ctx, `UPDATE security_reports SET status = CASE status
			WHEN 'Received' THEN 'received'
			WHEN 'Triaged' THEN 'triaged'
			WHEN 'Confirmed' THEN 'confirmed'
			WHEN 'Patching' THEN 'patching'
			WHEN 'Disclosed' THEN 'disclosed'
			WHEN 'Won''t Fix' THEN 'wont_fix'
			ELSE status END`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE security_reports SET credit_preference = 'anon' WHERE credit_preference = 'anonymous'`)
		return err
	})
}

func backfillSecurityThanks(ctx context.Context, db *sql.DB, driver string) error {
	return schemaWrite(ctx, db, driver, func(tx *instrumentedSQLTx) error {
		anonymousCount := `(SELECT COUNT(*) FROM security_reports AS older
				WHERE older.status = 'disclosed' AND older.credit_preference = 'anon'
				AND (older.disclosed_at < r.disclosed_at OR (older.disclosed_at = r.disclosed_at AND older.tracking_id <= r.tracking_id)))`
		anonymousCredit := `'Anonymous Researcher #' || ` + anonymousCount
		disclosedDate := `DATE(COALESCE(r.disclosed_at, r.updated_at))`
		switch normalizeDriver(driver) {
		case "pgx":
			anonymousCredit = `'Anonymous Researcher #' || CAST(` + anonymousCount + ` AS TEXT)`
		case "mysql":
			anonymousCredit = `CONCAT('Anonymous Researcher #', ` + anonymousCount + `)`
		case "sqlserver":
			anonymousCredit = `'Anonymous Researcher #' + CAST(` + anonymousCount + ` AS NVARCHAR(20))`
			disclosedDate = `CAST(COALESCE(r.disclosed_at, r.updated_at) AS DATE)`
		}
		selectSQL := `SELECT r.tracking_id AS tracking_id,
				CASE WHEN r.credit_preference = 'anon' THEN ` + anonymousCredit + ` ELSE r.credit_name END AS credit,
				CASE WHEN r.credit_preference = 'handle' THEN r.credit_name ELSE NULL END AS handle,
				1 AS visible, r.severity AS severity, ` + disclosedDate + ` AS disclosed_on, r.component AS component
			FROM security_reports AS r
			WHERE r.status = 'disclosed' AND r.credit_preference IN ('name', 'handle', 'anon')`
		statement := `INSERT OR IGNORE INTO security_thanks
			(tracking_id, credit, handle, visible, severity, disclosed_on, component) ` + selectSQL + ` ORDER BY r.disclosed_at, r.tracking_id`
		switch normalizeDriver(driver) {
		case "pgx":
			statement = `INSERT INTO security_thanks (tracking_id, credit, handle, visible, severity, disclosed_on, component) ` + selectSQL + ` ORDER BY r.disclosed_at, r.tracking_id ON CONFLICT (tracking_id) DO NOTHING`
		case "mysql":
			statement = `INSERT IGNORE INTO security_thanks (tracking_id, credit, handle, visible, severity, disclosed_on, component) ` + selectSQL + ` ORDER BY r.disclosed_at, r.tracking_id`
		case "sqlserver":
			columns := []string{"tracking_id", "credit", "handle", "visible", "severity", "disclosed_on", "component"}
			source := make([]string, len(columns))
			for i, column := range columns {
				source[i] = "source." + column
			}
			statement = `MERGE security_thanks AS target USING (` + selectSQL + `) AS source ON target.tracking_id = source.tracking_id WHEN NOT MATCHED THEN INSERT (` + strings.Join(columns, ",") + `) VALUES (` + strings.Join(source, ",") + `);`
		}
		_, err := tx.ExecContext(ctx, statement)
		return err
	})
}

func parseStoredTimestamp(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp")
}

func schemaStatementError(statement string, cause error) error {
	table := "unknown"
	fields := strings.Fields(strings.TrimSpace(statement))
	if len(fields) >= 2 {
		verb := strings.ToUpper(fields[0])
		if verb == "CREATE" {
			objectType := strings.ToUpper(strings.Join(fields[:min(len(fields), 3)], " "))
			if strings.Contains(objectType, "INDEX") || strings.Contains(objectType, "TRIGGER") {
				for i, field := range fields {
					if strings.EqualFold(field, "ON") && i+1 < len(fields) {
						table = fields[i+1]
						break
					}
				}
			} else {
				for i, field := range fields {
					if strings.EqualFold(field, "EXISTS") && i+1 < len(fields) {
						table = fields[i+1]
						break
					}
				}
			}
		} else if verb == "ALTER" || verb == "INSERT" || verb == "DELETE" {
			for i, field := range fields {
				if (strings.EqualFold(field, "TABLE") || strings.EqualFold(field, "INTO") || strings.EqualFold(field, "FROM")) && i+1 < len(fields) {
					table = fields[i+1]
					break
				}
			}
		} else if verb == "UPDATE" {
			table = fields[1]
		}
	}
	table = strings.Trim(table, "`\"[];")
	return fmt.Errorf("schema migration table %s statement %q: %w", table, strings.Join(fields, " "), cause)
}

func ensureRateLimitPreviousCount(ctx context.Context, db *sql.DB, driver string) error {
	columns, err := sqliteTableColumns(ctx, db, "rate_limits", driver)
	if err != nil {
		return err
	}
	if columns["prev_count"] {
		return nil
	}
	statement := `ALTER TABLE rate_limits ADD COLUMN prev_count INTEGER NOT NULL DEFAULT 0`
	if err := schemaExec(ctx, db, driver, adaptColumnAddition(statement, driver)); err != nil && !isAlreadyExists(err) {
		return fmt.Errorf("schema migration table rate_limits statement %q: %w", statement, err)
	}
	return nil
}

// migrateLegacyOwners upgrades resource-bound tokens to stable anonymous owners.
// Each legacy token becomes the primary token for its former resource; existing
// paste rows retain access through the newly assigned owner_id.
func migrateLegacyOwners(ctx context.Context, db *sql.DB, driver string) error {
	statement := `SELECT id, resource_type, resource_id FROM api_tokens WHERE owner_id = ''`
	rows, err := db.QueryContext(ctx, rewriteDatabaseIdentifiers(statement, driver))
	if err != nil {
		return fmt.Errorf("schema migration table api_tokens statement %q: %w", statement, err)
	}
	type legacyToken struct {
		id           int64
		resourceType string
		resourceID   string
	}
	var records []legacyToken
	for rows.Next() {
		var rec legacyToken
		if err := rows.Scan(&rec.id, &rec.resourceType, &rec.resourceID); err != nil {
			_ = rows.Close()
			return fmt.Errorf("schema migration table api_tokens statement %q: %w", statement, err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("schema migration table api_tokens statement %q: %w", statement, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("schema migration table api_tokens statement %q: %w", statement, err)
	}
	for _, rec := range records {
		ownerID := fmt.Sprintf("legacy-%d", rec.id)
		err := schemaWrite(ctx, db, driver, func(tx *instrumentedSQLTx) error {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO owners(id) VALUES (?)`, ownerID); err != nil {
				return schemaStatementError(`INSERT OR IGNORE INTO owners(id) VALUES (?)`, err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET owner_id = ?, kind = 'primary', resource_type = 'owner', resource_id = ? WHERE id = ?`, ownerID, ownerID, rec.id); err != nil {
				return schemaStatementError(`UPDATE api_tokens SET owner_id = ?, kind = 'primary', resource_type = 'owner', resource_id = ? WHERE id = ?`, err)
			}
			if rec.resourceType == "paste" {
				if _, err := tx.ExecContext(ctx, `UPDATE pastes SET owner_id = ? WHERE id = ? AND owner_id = ''`, ownerID, rec.resourceID); err != nil {
					return schemaStatementError(`UPDATE pastes SET owner_id = ? WHERE id = ? AND owner_id = ''`, err)
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("schema migration table api_tokens statement migrateLegacyOwners: %w", err)
		}
	}
	return nil
}

// Close closes the database connection.
func (s *SQLiteDB) Close() error {
	s.stopActivityFlusher()
	if s.readDB == s.db {
		return s.db.Close()
	}
	var checkpointErr error
	if s.driver == "sqlite" {
		_, checkpointErr = s.db.ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	readErr := s.readDB.Close()
	writeErr := s.db.Close()
	return errors.Join(checkpointErr, readErr, writeErr)
}

// SnapshotTo writes a transactionally consistent SQLite snapshot to path,
// including committed pages that still reside in the source WAL file.
func (s *SQLiteDB) SnapshotTo(path string) error {
	if s.driver != "" && s.driver != "sqlite" {
		return fmt.Errorf("SQLite snapshot is unavailable for the %s driver", s.driver)
	}
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("SQLite snapshot path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create snapshot directory: %w", err)
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("snapshot destination already exists: %s", path)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check snapshot destination: %w", err)
	}
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("create SQLite snapshot: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("secure SQLite snapshot: %w", err)
	}
	return nil
}

// Type returns the database type name.
func (s *SQLiteDB) Type() string {
	if s.driver == "" {
		return "sqlite"
	}
	return s.driver
}

// Ping verifies the database connection is alive.
func (s *SQLiteDB) Ping() error {
	if failure := s.schemaErr.Load(); failure != nil {
		return fmt.Errorf("schema migration pending: %w", failure.err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	err := s.db.PingContext(ctx)
	if err == nil {
		err = s.readDB.PingContext(ctx)
	}
	cancel()
	if err != nil {
		return err
	}
	if !s.schemaReady.Load() {
		s.schemaMigrationMu.Lock()
		defer s.schemaMigrationMu.Unlock()
		if failure := s.schemaErr.Load(); failure != nil {
			return fmt.Errorf("schema migration pending: %w", failure.err)
		}
		if s.schemaReady.Load() {
			return nil
		}
		migrationCtx, migrationCancel := dbCtx(dbMigrationTimeout)
		defer migrationCancel()
		if err := ensureSchemaContextDriver(migrationCtx, s.db.DB, s.driver); err != nil {
			s.setSchemaError(err)
			return err
		}
		s.schemaReady.Store(true)
		s.startActivityFlusher()
	}
	return nil
}

func (s *SQLiteDB) setSchemaError(err error) {
	if err != nil {
		s.schemaErr.Store(&schemaFailure{err: err})
	}
}

// CheckRateLimit updates the in-memory SQLite rate counter and queues it for
// the periodic persistence flush.
func (s *SQLiteDB) CheckRateLimit(key string, now time.Time, limit int, window time.Duration) (bool, time.Duration, error) {
	if key == "" || limit <= 0 || window <= 0 {
		return false, 0, fmt.Errorf("invalid rate limit parameters")
	}
	if s.driver != "sqlite" {
		return s.checkRateLimitPersistent(key, now, limit, window)
	}
	_, _, err := s.getRateLimitActivity(key)
	if err != nil {
		return false, 0, err
	}
	s.rateMu.Lock()
	entry, loaded := s.rateLimits[key]
	if !loaded {
		entry.windowStart = now.Unix()
	}
	entry, allowed, retryAfter := advanceRateLimit(entry, now, limit, window)
	s.rateLimits[key] = entry
	s.rateDirty[key] = entry
	s.rateMu.Unlock()
	if allowed {
		return true, 0, nil
	}
	return false, retryAfter, nil
}

func advanceRateLimit(entry rateLimitActivity, now time.Time, limit int, window time.Duration) (rateLimitActivity, bool, time.Duration) {
	nowUnix := now.Unix()
	windowSeconds := int64(window / time.Second)
	if nowUnix >= entry.windowStart+windowSeconds {
		if nowUnix < entry.windowStart+2*windowSeconds {
			entry.previous = entry.count
		} else {
			entry.previous = 0
		}
		entry.count = 0
		if nowUnix < entry.windowStart+2*windowSeconds {
			entry.windowStart += windowSeconds
		} else {
			entry.windowStart = nowUnix
		}
	}
	elapsed := nowUnix - entry.windowStart
	weight := 1 - float64(elapsed)/float64(windowSeconds)
	if weight < 0 {
		weight = 0
	}
	allowed := float64(entry.previous)*weight+float64(entry.count) < float64(limit)
	if allowed {
		entry.count++
	}
	entry.updatedAt = nowUnix
	if allowed {
		return entry, true, 0
	}
	return entry, false, time.Duration(windowSeconds-elapsed) * time.Second
}

func (s *SQLiteDB) checkRateLimitPersistent(key string, now time.Time, limit int, window time.Duration) (bool, time.Duration, error) {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	var allowed bool
	var retryAfter time.Duration
	err := s.Write(ctx, func(tx WriteTx) error {
		var entry rateLimitActivity
		if err := tx.QueryRowContext(ctx, `SELECT count, prev_count, window_start, updated_at FROM rate_limits WHERE key = ?`, key).Scan(&entry.count, &entry.previous, &entry.windowStart, &entry.updatedAt); err != nil {
			if err != sql.ErrNoRows {
				return err
			}
			entry.windowStart = now.Unix()
		}
		entry, allowed, retryAfter = advanceRateLimit(entry, now, limit, window)
		_, err := tx.ExecContext(ctx, `INSERT INTO rate_limits(key,count,prev_count,window_start,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(key) DO UPDATE SET count=excluded.count, prev_count=excluded.prev_count, window_start=excluded.window_start, updated_at=excluded.updated_at`, key, entry.count, entry.previous, entry.windowStart, entry.updatedAt)
		return err
	})
	if err != nil {
		return false, 0, err
	}
	if allowed {
		return true, 0, nil
	}
	return false, retryAfter, nil
}

// RateLimitExceeded checks a persisted weighted window without consuming a
// request. It is used to keep a failed-authentication lockout active for
// otherwise-valid credentials from the same source IP.
func (s *SQLiteDB) RateLimitExceeded(key string, now time.Time, limit int, window time.Duration) (bool, error) {
	if key == "" || limit <= 0 || window <= 0 {
		return false, fmt.Errorf("invalid rate limit parameters")
	}
	if s.driver == "sqlite" {
		entry, loaded, err := s.getRateLimitActivity(key)
		if err != nil {
			return false, err
		}
		if !loaded {
			return false, nil
		}
		_, allowed, _ := advanceRateLimit(entry, now, limit, window)
		return !allowed, nil
	}
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var count, previous int
	var start int64
	err := s.readDB.QueryRowContext(ctx, `SELECT count, prev_count, window_start FROM rate_limits WHERE key = ?`, key).Scan(&count, &previous, &start)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	windowSeconds := int64(window / time.Second)
	if now.Unix() >= start+windowSeconds {
		if now.Unix() >= start+2*windowSeconds {
			return false, nil
		}
		start += windowSeconds
		previous, count = count, 0
	}
	elapsed := now.Unix() - start
	weight := 1 - float64(elapsed)/float64(windowSeconds)
	if weight < 0 {
		weight = 0
	}
	return float64(previous)*weight+float64(count) >= float64(limit), nil
}

// CreatePaste inserts a new paste.
func (s *SQLiteDB) CreatePaste(p *model.Paste) error {
	preparePaste(p)
	ctx, cancel := dbCtx(dbTxTimeout)
	defer cancel()
	return s.Write(ctx, func(tx WriteTx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pastes
			(id, owner_id, title, author, author_email, author_url, content, language, content_type, visibility, is_link, expires_at, burn_after, delete_token_hash, views, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.OwnerID, p.Title, p.Author, p.AuthorEmail, p.AuthorURL, p.Content, p.Language, p.ContentType, p.Visibility, p.IsLink, p.ExpiresAt,
			p.BurnAfter, p.DeleteTokenHash, p.Views, p.CreatedAt, p.UpdatedAt,
		); err != nil {
			return err
		}
		if p.OwnerID != "" {
			_, err := tx.ExecContext(ctx, `UPDATE owners SET default_visibility = ? WHERE id = ?`, p.Visibility, p.OwnerID)
			return err
		}
		return nil
	})
}

func preparePaste(p *model.Paste) {
	now := time.Now()
	p.CreatedAt = now
	p.UpdatedAt = now
	if p.Language == "" && !p.IsLink {
		p.Language = "text"
	}
}

// CreatePasteWithPrimaryToken atomically creates a paste, its anonymous owner,
// and the owner's primary token row.
func (s *SQLiteDB) CreatePasteWithPrimaryToken(p *model.Paste, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error {
	preparePaste(p)
	ctx, cancel := dbCtx(dbTxTimeout)
	defer cancel()
	return s.Write(ctx, func(tx WriteTx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pastes (id, owner_id, title, author, author_email, author_url, content, language, content_type, visibility, is_link, expires_at, burn_after, delete_token_hash, views, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, p.OwnerID, p.Title, p.Author, p.AuthorEmail, p.AuthorURL, p.Content, p.Language, p.ContentType, p.Visibility, p.IsLink, p.ExpiresAt, p.BurnAfter, p.DeleteTokenHash, p.Views, p.CreatedAt, p.UpdatedAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO owners(id, default_visibility) VALUES (?, ?)`, p.OwnerID, p.Visibility); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO api_tokens(public_id, owner_id, kind, scope, token_hash, token_prefix, token_suffix, token_enc, resource_type, resource_id) VALUES (?, ?, 'primary', 'global', ?, ?, ?, ?, 'owner', ?)`, uuid.NewString(), p.OwnerID, tokenHash, tokenPrefix, tokenSuffix, tokenEnc, p.OwnerID)
		return err
	})
}

// GetPasteByID retrieves a paste by ID without touching views.
func (s *SQLiteDB) GetPasteByID(id string) (*model.Paste, error) {
	p := &model.Paste{}
	var expiresAt sql.NullTime

	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	err := s.readDB.QueryRowContext(ctx,
		`SELECT id, owner_id, title, author, author_email, author_url, content, language, content_type, visibility, is_link, expires_at, burn_after, delete_token_hash, views, created_at, updated_at
		 FROM pastes WHERE id = ?`, id,
	).Scan(&p.ID, &p.OwnerID, &p.Title, &p.Author, &p.AuthorEmail, &p.AuthorURL, &p.Content, &p.Language, &p.ContentType, &p.Visibility, &p.IsLink,
		&expiresAt, &p.BurnAfter, &p.DeleteTokenHash, &p.Views, &p.CreatedAt, &p.UpdatedAt)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if expiresAt.Valid {
		p.ExpiresAt = &expiresAt.Time
	}
	return p, nil
}

// GetPublicPastes returns paginated public (visibility=0) non-expired pastes.
func (s *SQLiteDB) GetPublicPastes(page, limit int) ([]model.PasteListItem, int, error) {
	if page < 1 {
		page = 1
	}
	// Defense-in-depth: callers already clamp, but guard against a non-positive
	// limit reaching the query so LIMIT can never be zero or negative.
	if limit < 1 {
		limit = 1
	}
	offset := (page - 1) * limit
	now := time.Now()

	ctx, cancel := dbCtx(dbComplexTimeout)
	defer cancel()

	var total int
	err := s.readDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pastes WHERE visibility = 0 AND (expires_at IS NULL OR expires_at > ?)`,
		now,
	).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	rows, err := s.readDB.QueryContext(ctx,
		`SELECT id, title, language, content_type, views, expires_at, burn_after, created_at
		 FROM pastes
		 WHERE visibility = 0 AND (expires_at IS NULL OR expires_at > ?)
		 ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		now, limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	var items []model.PasteListItem
	for rows.Next() {
		var item model.PasteListItem
		var expiresAt sql.NullTime
		if err := rows.Scan(&item.ID, &item.Title, &item.Language, &item.ContentType, &item.Views, &expiresAt, &item.BurnAfter, &item.CreatedAt); err != nil {
			return nil, 0, err
		}
		if expiresAt.Valid {
			item.ExpiresAt = &expiresAt.Time
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

// publicPasteSortColumns allow-lists the ORDER BY column for
// SearchPublicPastes — column names can never be parameterized, so any
// caller-supplied sort key must be resolved through this map rather than
// interpolated directly into SQL.
var publicPasteSortColumns = map[string]string{
	"date":  "created_at",
	"name":  "title",
	"title": "title",
	"views": "views",
	"id":    "id",
}

// SearchPublicPastes returns paginated public (visibility=0) non-expired
// pastes, optionally filtered by a search term matched against id, title,
// and content, and sorted by an allow-listed column. sortBy and order fall
// back to "date"/"desc" (the same ordering GetPublicPastes always used) for
// any empty or unrecognized value — never an error, since these come
// straight off a query string.
func (s *SQLiteDB) SearchPublicPastes(page, limit int, search, sortBy, order string, pasteTypes ...string) ([]model.PasteListItem, int, error) {
	return s.searchPastes("", page, limit, search, sortBy, order, false, pasteTypes...)
}

// SearchOwnerPastes returns an owner's non-expired resources, including
// unlisted pastes, with the same filters and stable pagination as public lists.
func (s *SQLiteDB) SearchOwnerPastes(ownerID string, page, limit int, search, sortBy, order string, pasteTypes ...string) ([]model.PasteListItem, int, error) {
	if strings.TrimSpace(ownerID) == "" {
		return nil, 0, fmt.Errorf("owner ID is required")
	}
	return s.searchPastes(ownerID, page, limit, search, sortBy, order, false, pasteTypes...)
}

// SearchRecentPastes returns public pastes and the authenticated owner's
// unlisted pastes in one consistently sorted result set.
func (s *SQLiteDB) SearchRecentPastes(ownerID string, page, limit int, search, sortBy, order string, pasteTypes ...string) ([]model.PasteListItem, int, error) {
	return s.searchPastes(ownerID, page, limit, search, sortBy, order, true, pasteTypes...)
}

func (s *SQLiteDB) searchPastes(ownerID string, page, limit int, search, sortBy, order string, includeOwned bool, pasteTypes ...string) ([]model.PasteListItem, int, error) {
	if page < 1 {
		page = 1
	}
	// Defense-in-depth: callers already clamp, but guard against a non-positive
	// limit reaching the query so LIMIT can never be zero or negative.
	if limit < 1 {
		limit = 1
	}
	offset := (page - 1) * limit
	now := time.Now()

	column, ok := publicPasteSortColumns[strings.ToLower(strings.TrimSpace(sortBy))]
	if !ok {
		column = "created_at"
	}
	direction := "DESC"
	if strings.EqualFold(strings.TrimSpace(order), "asc") {
		direction = "ASC"
	}

	search = strings.TrimSpace(search)

	ctx, cancel := dbCtx(dbComplexTimeout)
	defer cancel()

	where := `WHERE visibility = 0 AND (expires_at IS NULL OR expires_at > ?)`
	args := []interface{}{now}
	if ownerID != "" && includeOwned {
		where = `WHERE (visibility = 0 OR owner_id = ?) AND (expires_at IS NULL OR expires_at > ?)`
		args = []interface{}{ownerID, now}
	} else if ownerID != "" {
		where = `WHERE owner_id = ? AND (expires_at IS NULL OR expires_at > ?)`
		args = []interface{}{ownerID, now}
	}
	if search != "" {
		where += ` AND (id LIKE ? ESCAPE '\' OR title LIKE ? ESCAPE '\' OR content LIKE ? ESCAPE '\')`
		term := "%" + escapeLikeTerm(search) + "%"
		args = append(args, term, term, term)
	}
	if len(pasteTypes) > 0 {
		switch strings.ToLower(strings.TrimSpace(pasteTypes[0])) {
		case "text":
			where += ` AND (content_type = '' OR content_type LIKE 'text/%')`
		case "image", "audio", "video":
			where += ` AND content_type LIKE ?`
			args = append(args, strings.ToLower(strings.TrimSpace(pasteTypes[0]))+`/%`)
		case "file":
			where += ` AND content_type <> '' AND content_type NOT LIKE 'text/%' AND content_type NOT LIKE 'image/%' AND content_type NOT LIKE 'audio/%' AND content_type NOT LIKE 'video/%'`
		}
	}

	var total int
	countArgs := append([]interface{}{}, args...)
	err := s.readDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pastes `+where, countArgs...,
	).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	// column/direction come only from the allow-list above, never from raw
	// caller input, so this interpolation cannot inject SQL.
	query := `SELECT id, title, language, content_type, views, expires_at, burn_after, created_at, owner_id
		 FROM pastes ` + where + ` ORDER BY ` + column + ` ` + direction + `, id ASC LIMIT ? OFFSET ?`
	rows, err := s.readDB.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	var items []model.PasteListItem
	for rows.Next() {
		var item model.PasteListItem
		var pasteOwnerID string
		var expiresAt sql.NullTime
		if err := rows.Scan(&item.ID, &item.Title, &item.Language, &item.ContentType, &item.Views, &expiresAt, &item.BurnAfter, &item.CreatedAt, &pasteOwnerID); err != nil {
			return nil, 0, err
		}
		item.Owned = ownerID != "" && pasteOwnerID == ownerID
		if expiresAt.Valid {
			item.ExpiresAt = &expiresAt.Time
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

// escapeLikeTerm escapes SQLite LIKE wildcard characters (%, _, and the
// escape character itself) in user-supplied search input so a search term
// like "50%" or "a_b" is matched literally instead of as a wildcard pattern.
func escapeLikeTerm(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	s = strings.ReplaceAll(s, "_", `\_`)
	return s
}

// IncrementViewsAndCheckBurn atomically increments the view counter and, when
// the paste has burn-after-N-reads enabled and the new count reaches the
// threshold, deletes it in the same transaction. SQLite serializes writers at
// the file level, so the increment+check+delete sequence below cannot
// interleave with a concurrent call for the same id — closing the
// check-then-act race a separate read + increment + in-memory compare would
// have (multiple concurrent readers all passing a stale threshold check).
// Returns the paste's new view count and whether it was burned (deleted).
func (s *SQLiteDB) IncrementViewsAndCheckBurn(id string) (views int, burned bool, err error) {
	ctx, cancel := dbCtx(dbTxTimeout)
	defer cancel()
	err = s.Write(ctx, func(tx WriteTx) error {
		if normalizeDriver(s.driver) != "sqlite" && normalizeDriver(s.driver) != "libsql" {
			var currentViews, burnAfter int
			lockQuery := `SELECT views, burn_after FROM pastes WHERE id = ?`
			switch normalizeDriver(s.driver) {
			case "pgx", "mysql":
				lockQuery += ` FOR UPDATE`
			case "sqlserver":
				lockQuery = `SELECT views, burn_after FROM pastes WITH (UPDLOCK, ROWLOCK) WHERE id = ?`
			}
			if err := tx.QueryRowContext(ctx, lockQuery, id).Scan(&currentViews, &burnAfter); err != nil {
				if err == sql.ErrNoRows {
					return ErrPasteNotFound
				}
				return err
			}
			views = currentViews + 1
			if _, err := tx.ExecContext(ctx, `UPDATE pastes SET views = ?, updated_at = ? WHERE id = ?`, views, time.Now(), id); err != nil {
				return err
			}
			if burnAfter > 0 && views >= burnAfter {
				if _, err := tx.ExecContext(ctx, `DELETE FROM pastes WHERE id = ?`, id); err != nil {
					return err
				}
				burned = true
			}
			return nil
		}
		var burnAfter int
		if err := tx.QueryRowContext(ctx,
			`UPDATE pastes SET views = views + 1, updated_at = ? WHERE id = ? RETURNING views, burn_after`,
			time.Now(), id,
		).Scan(&views, &burnAfter); err != nil {
			if err == sql.ErrNoRows {
				return ErrPasteNotFound
			}
			return err
		}
		if burnAfter > 0 && views >= burnAfter {
			if _, err := tx.ExecContext(ctx, `DELETE FROM pastes WHERE id = ?`, id); err != nil {
				return err
			}
			burned = true
		}
		return nil
	})
	return views, burned, err
}

// LoadTemporaryIPBlocks removes expired rows and returns active automatic IP
// blocks from the persistent server database.
func (s *SQLiteDB) LoadTemporaryIPBlocks(now time.Time) ([]model.IPBlock, error) {
	ctx, cancel := dbCtx(dbTxTimeout)
	defer cancel()
	var blocks []model.IPBlock
	err := s.Write(ctx, func(tx WriteTx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ip_blocks WHERE expires_at <= ?`, now.Unix()); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT ip, reason, blocked_at, expires_at, offense_count FROM ip_blocks WHERE expires_at > ?`, now.Unix())
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var block model.IPBlock
			var blockedAt, expiresAt int64
			if err := rows.Scan(&block.IP, &block.Reason, &blockedAt, &expiresAt, &block.OffenseCount); err != nil {
				return err
			}
			block.BlockedAt = time.Unix(blockedAt, 0)
			expires := time.Unix(expiresAt, 0)
			block.ExpiresAt = &expires
			block.Type = model.BlockTypeTemporary
			block.AutoBlocked = true
			blocks = append(blocks, block)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return rows.Close()
	})
	return blocks, err
}

// UpsertTemporaryIPBlock stores or refreshes one automatic IP block.
func (s *SQLiteDB) UpsertTemporaryIPBlock(block model.IPBlock) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	if block.Type != model.BlockTypeTemporary || !block.AutoBlocked || block.ExpiresAt == nil {
		return fmt.Errorf("temporary IP block requires temporary type, automatic origin, and an expiry")
	}
	return s.Write(ctx, func(tx WriteTx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO ip_blocks (ip, reason, blocked_at, expires_at, offense_count) VALUES (?, ?, ?, ?, ?) ON CONFLICT(ip) DO UPDATE SET reason=excluded.reason, blocked_at=excluded.blocked_at, expires_at=excluded.expires_at, offense_count=excluded.offense_count`,
			block.IP, block.Reason, block.BlockedAt.Unix(), block.ExpiresAt.Unix(), block.OffenseCount)
		return err
	})
}

// DeleteTemporaryIPBlock removes one automatic IP block.
func (s *SQLiteDB) DeleteTemporaryIPBlock(ip string) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `DELETE FROM ip_blocks WHERE ip = ?`, ip)
	return err
}

// DeletePaste removes a paste by ID with no token check (admin / internal use).
func (s *SQLiteDB) DeletePaste(id string) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	result, err := s.db.ExecContext(ctx, `DELETE FROM pastes WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("paste not found")
	}
	return nil
}

// DeletePasteByToken removes a paste only when the delete token hash matches.
// The comparison is performed in constant time to prevent timing-based token oracle attacks.
func (s *SQLiteDB) DeletePasteByToken(id, deleteTokenHash string) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	var storedHash string
	err := s.readDB.QueryRowContext(ctx, `SELECT delete_token_hash FROM pastes WHERE id = ?`, id).Scan(&storedHash)
	if err == sql.ErrNoRows {
		return fmt.Errorf("paste not found or invalid token")
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(deleteTokenHash)) != 1 {
		return fmt.Errorf("paste not found or invalid token")
	}
	ctx2, cancel2 := dbCtx(dbWriteTimeout)
	defer cancel2()
	_, err = s.db.ExecContext(ctx2, `DELETE FROM pastes WHERE id = ?`, id)
	return err
}

// DeleteExpiredPastes removes all pastes whose expiry has passed.
func (s *SQLiteDB) DeleteExpiredPastes() (int64, error) {
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	return deleteInBatches(ctx, s.db,
		`DELETE FROM pastes WHERE rowid IN (SELECT rowid FROM pastes WHERE expires_at IS NOT NULL AND expires_at <= ? LIMIT 500)`,
		time.Now())
}

// DeleteBurnedPastes removes pastes whose view count has reached their burn_after limit.
func (s *SQLiteDB) DeleteBurnedPastes() (int64, error) {
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	return deleteInBatches(ctx, s.db,
		`DELETE FROM pastes WHERE rowid IN (SELECT rowid FROM pastes WHERE burn_after > 0 AND views >= burn_after LIMIT 500)`)
}

// deleteInBatches runs bounded cleanup transactions and yields between full
// batches, as required by AI.md PART 10's SQLite concurrency contract.
func deleteInBatches(ctx context.Context, db *instrumentedSQLDB, statement string, args ...any) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		result, err := db.ExecContext(ctx, statement, args...)
		if err != nil {
			return total, err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += deleted
		if deleted < 500 {
			return total, nil
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return total, ctx.Err()
		case <-timer.C:
		}
	}
}

// ── Scheduler operations (PART 18) ──────────────────────────────────────────

// UpsertSchedulerTask inserts or replaces a task's persistent state.
func (s *SQLiteDB) UpsertSchedulerTask(t *TaskState) error {
	lastRun := schedulerTimeValue(t.LastRun)
	nextRun := schedulerTimeValue(t.NextRun)
	enabled := 0
	if t.Enabled {
		enabled = 1
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO scheduler_tasks
			(id, name, schedule, last_run, last_status, last_error,
			 next_run, run_count, fail_count, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name        = excluded.name,
			schedule    = excluded.schedule,
			last_run    = COALESCE(scheduler_tasks.last_run, excluded.last_run),
			last_status = COALESCE(NULLIF(scheduler_tasks.last_status,''), excluded.last_status),
			last_error  = COALESCE(NULLIF(scheduler_tasks.last_error,''),  excluded.last_error),
			next_run    = COALESCE(scheduler_tasks.next_run, excluded.next_run),
			run_count   = scheduler_tasks.run_count,
			fail_count  = scheduler_tasks.fail_count,
			enabled     = excluded.enabled`,
		t.TaskID, t.TaskName, t.Schedule, lastRun, t.LastStatus, t.LastError,
		nextRun, t.RunCount, t.FailCount, enabled,
	)
	return err
}

// GetSchedulerTask retrieves the persistent state for a single task.
func (s *SQLiteDB) GetSchedulerTask(taskID string) (*TaskState, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	row := s.readDB.QueryRowContext(ctx, `
		SELECT id, name, schedule, last_run, last_status, last_error,
		       next_run, run_count, fail_count, enabled, locked_by, locked_at
		FROM   scheduler_tasks WHERE id = ?`, taskID)
	return scanTaskState(row)
}

// ListSchedulerTasks returns all registered tasks ordered by task_id.
func (s *SQLiteDB) ListSchedulerTasks() ([]*TaskState, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, name, schedule, last_run, last_status, last_error,
		       next_run, run_count, fail_count, enabled, locked_by, locked_at
		FROM   scheduler_tasks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var tasks []*TaskState
	for rows.Next() {
		t, err := scanTaskState(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// SetTaskEnabled enables or disables a scheduled task in the persistent store.
func (s *SQLiteDB) SetTaskEnabled(taskID string, enabled bool) error {
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`UPDATE scheduler_tasks SET enabled = ? WHERE id = ?`,
		enabledInt, taskID,
	)
	return err
}

// TryAcquireSchedulerTaskLock atomically claims an unlocked or expired task lease.
func (s *SQLiteDB) TryAcquireSchedulerTaskLock(taskID, lockOwner string, now time.Time, lease time.Duration) (bool, error) {
	if strings.TrimSpace(lockOwner) == "" {
		return false, fmt.Errorf("scheduler lock owner is required")
	}
	if lease < 10*time.Minute {
		lease = 10 * time.Minute
	}
	nowUnix := now.Unix()
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	result, err := s.db.ExecContext(ctx, `
		UPDATE scheduler_tasks
		SET locked_by = ?, locked_at = ?, last_status = 'running'
		WHERE id = ? AND (locked_by IS NULL OR locked_at IS NULL OR locked_at < ? - ?)`,
		lockOwner, nowUnix, taskID, nowUnix, int64(lease.Seconds()))
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

// UpdateTaskRun records the outcome of a completed task execution.
func (s *SQLiteDB) UpdateTaskRun(
	taskID, lockOwner string, lastRun time.Time, status, lastError string,
	runCount, failCount int64, nextRun time.Time,
) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	result, err := s.db.ExecContext(ctx, `
		UPDATE scheduler_tasks
		SET last_run = ?, last_status = ?, last_error = ?,
		    run_count = ?, fail_count = ?, next_run = ?, locked_by = NULL, locked_at = NULL
		WHERE id = ? AND ((? = '' AND locked_by IS NULL) OR locked_by = ?)`,
		schedulerTimeValue(lastRun), status, lastError, runCount, failCount, schedulerTimeValue(nextRun), taskID, lockOwner, lockOwner,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows != 1 {
		return fmt.Errorf("scheduler task %s lock ownership changed before run state was recorded", taskID)
	}
	return err
}

// RecordTaskHistory appends a history entry for a task execution.
func (s *SQLiteDB) RecordTaskHistory(h *TaskHistory) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO scheduler_history
			(task_id, started_at, finished_at, status, error, duration_ms)
		VALUES (?, ?, ?, ?, ?, ?)`,
		h.TaskID, schedulerTimeValue(h.StartedAt), schedulerTimeValue(h.FinishedAt), h.Status, nullableText(h.ErrorMsg), h.DurationMS,
	)
	return err
}

// ListTaskHistory returns the most recent history entries for a task, newest first.
// If limit <= 0 it defaults to 20.
func (s *SQLiteDB) ListTaskHistory(taskID string, limit int) ([]*TaskHistory, error) {
	if limit <= 0 {
		limit = 20
	}
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT task_id, started_at, finished_at, status, error, duration_ms
		FROM   scheduler_history
		WHERE  task_id = ?
		ORDER  BY started_at DESC
		LIMIT  ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*TaskHistory
	for rows.Next() {
		h := &TaskHistory{}
		var startedAt, finishedAt any
		var status, errorMsg sql.NullString
		var durationMS sql.NullInt64
		if err := rows.Scan(&h.TaskID, &startedAt, &finishedAt, &status, &errorMsg, &durationMS); err != nil {
			return nil, err
		}
		h.StartedAt, err = schedulerTimeFromValue(startedAt)
		if err != nil {
			return nil, fmt.Errorf("decode scheduler history started_at: %w", err)
		}
		h.FinishedAt, err = schedulerTimeFromValue(finishedAt)
		if err != nil {
			return nil, fmt.Errorf("decode scheduler history finished_at: %w", err)
		}
		h.Status = status.String
		h.ErrorMsg = errorMsg.String
		h.DurationMS = durationMS.Int64
		out = append(out, h)
	}
	return out, rows.Err()
}

// ── App secrets (PART 11) ────────────────────────────────────────────────────

// EnsureAppSecret returns the raw bytes for key.
// On first call for a given key, 32 random bytes are generated, stored
// base64-encoded in app_secrets, and returned. On subsequent calls the stored
// value is decoded and returned unchanged.
func (s *SQLiteDB) EnsureAppSecret(key string) ([]byte, error) {
	// Attempt to fetch existing value.
	var encoded string
	rCtx, rCancel := dbCtx(dbReadTimeout)
	defer rCancel()
	err := s.readDB.QueryRowContext(rCtx,
		`SELECT value FROM app_secrets WHERE key = ?`, key,
	).Scan(&encoded)
	if err == nil {
		raw, decErr := base64.StdEncoding.DecodeString(encoded)
		if decErr != nil {
			return nil, fmt.Errorf("app_secrets: decode %q: %w", key, decErr)
		}
		return raw, nil
	}
	if err != sql.ErrNoRows {
		return nil, fmt.Errorf("app_secrets: query %q: %w", key, err)
	}

	// Not found — generate 32 random bytes.
	var buf [32]byte
	if _, err := crand.Read(buf[:]); err != nil {
		return nil, fmt.Errorf("app_secrets: generate %q: %w", key, err)
	}
	encoded = base64.StdEncoding.EncodeToString(buf[:])
	now := time.Now()
	wCtx, wCancel := dbCtx(dbWriteTimeout)
	defer wCancel()
	_, err = s.db.ExecContext(wCtx,
		`INSERT INTO app_secrets (key, value, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		key, encoded, now, now,
	)
	if err != nil {
		// Race: another goroutine may have inserted simultaneously.
		var existing string
		rCtx2, rCancel2 := dbCtx(dbReadTimeout)
		defer rCancel2()
		if qErr := s.readDB.QueryRowContext(rCtx2,
			`SELECT value FROM app_secrets WHERE key = ?`, key,
		).Scan(&existing); qErr == nil {
			raw, decErr := base64.StdEncoding.DecodeString(existing)
			if decErr != nil {
				return nil, fmt.Errorf("app_secrets: decode %q after race: %w", key, decErr)
			}
			return raw, nil
		}
		return nil, fmt.Errorf("app_secrets: insert %q: %w", key, err)
	}
	return buf[:], nil
}

// CountPastes returns the total number of rows in the paste table.
func (s *SQLiteDB) CountPastes() (int64, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var count int64
	err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pastes`).Scan(&count)
	return count, err
}

// ── API Token operations (PART 11) ──────────────────────────────────────────

// CreateAPIToken inserts a new resource-owner token record.
// tokenHash must be the SHA-256 hex digest of the raw token.
// tokenPrefix must be the first 12 characters of the raw token.
func (s *SQLiteDB) CreateAPIToken(tokenHash, tokenPrefix, resourceType, resourceID string, expiresAt *time.Time) error {
	now := time.Now().Unix()
	var expiresUnix *int64
	if expiresAt != nil {
		v := expiresAt.Unix()
		expiresUnix = &v
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO api_tokens
			(public_id, token_hash, token_prefix, resource_type, resource_id, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), tokenHash, tokenPrefix, resourceType, resourceID, now, expiresUnix,
	)
	return err
}

// CreateOwnerWithPrimaryToken atomically creates an anonymous owner and its primary credential.
func (s *SQLiteDB) CreateOwnerWithPrimaryToken(ownerID, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error {
	ctx, cancel := dbCtx(dbTxTimeout)
	defer cancel()
	return s.Write(ctx, func(tx WriteTx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO owners(id) VALUES (?)`, ownerID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO api_tokens(public_id, owner_id, kind, scope, token_hash, token_prefix, token_suffix, token_enc, resource_type, resource_id) VALUES (?, ?, 'primary', 'global', ?, ?, ?, ?, 'owner', ?)`, uuid.NewString(), ownerID, tokenHash, tokenPrefix, tokenSuffix, tokenEnc, ownerID)
		return err
	})
}

// GetOwnerDefaultVisibility returns the owner-scoped visibility default.
func (s *SQLiteDB) GetOwnerDefaultVisibility(ownerID string) (int, error) {
	if ownerID == "" {
		return model.VisibilityPublic, fmt.Errorf("owner ID is required")
	}
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var visibility int
	err := s.readDB.QueryRowContext(ctx, `SELECT default_visibility FROM owners WHERE id = ?`, ownerID).Scan(&visibility)
	if err == sql.ErrNoRows {
		return model.VisibilityPublic, nil
	}
	if err != nil {
		return model.VisibilityPublic, err
	}
	if visibility != model.VisibilityPublic && visibility != model.VisibilityUnlisted {
		return model.VisibilityPublic, fmt.Errorf("owner %q has invalid default visibility %d", ownerID, visibility)
	}
	return visibility, nil
}

// SetOwnerDefaultVisibility changes the default used by subsequent owner paste creation.
func (s *SQLiteDB) SetOwnerDefaultVisibility(ownerID string, visibility int) error {
	if ownerID == "" {
		return fmt.Errorf("owner ID is required")
	}
	if visibility != model.VisibilityPublic && visibility != model.VisibilityUnlisted {
		return fmt.Errorf("invalid owner default visibility %d", visibility)
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	result, err := s.db.ExecContext(ctx, `UPDATE owners SET default_visibility = ? WHERE id = ?`, visibility, ownerID)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		return fmt.Errorf("owner not found")
	}
	return nil
}

// GetOwnerTokenByHash validates and returns an active token and touches its owner.
func (s *SQLiteDB) GetOwnerTokenByHash(tokenHash [32]byte) (*APITokenRecord, error) {
	hashHex := hex.EncodeToString(tokenHash[:])
	now := time.Now().Unix()
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	rec := &APITokenRecord{}
	var stored string
	var expires, lastUsed, revoked sql.NullInt64
	var created int64
	err := s.readDB.QueryRowContext(ctx, `SELECT id, public_id, owner_id, kind, scope, COALESCE(name,''), token_prefix, token_suffix, token_enc, resource_type, resource_id, token_hash, created_at, expires_at, last_used_at, revoked_at FROM api_tokens WHERE token_hash = ?`, hashHex).Scan(&rec.ID, &rec.PublicID, &rec.OwnerID, &rec.Kind, &rec.Scope, &rec.Name, &rec.TokenPrefix, &rec.TokenSuffix, &rec.TokenEnc, &rec.ResourceType, &rec.ResourceID, &stored, &created, &expires, &lastUsed, &revoked)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(stored), []byte(hashHex)) != 1 || revoked.Valid || (expires.Valid && expires.Int64 <= now) {
		return nil, fmt.Errorf("token not found")
	}
	rec.CreatedAt = time.Unix(created, 0)
	if expires.Valid {
		t := time.Unix(expires.Int64, 0)
		rec.ExpiresAt = &t
	}
	if lastUsed.Valid {
		t := time.Unix(lastUsed.Int64, 0)
		rec.LastUsedAt = &t
	}
	updateLastUsed := !lastUsed.Valid || lastUsed.Int64 <= now-60
	if s.driver == "sqlite" {
		s.queueTokenActivity(rec.ID, rec.OwnerID, time.Unix(now, 0), updateLastUsed)
	} else {
		if updateLastUsed {
			if _, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, now, rec.ID); err != nil {
				return nil, err
			}
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE owners SET last_seen_at = ? WHERE id = ?`, now, rec.OwnerID); err != nil {
			return nil, err
		}
	}
	if updateLastUsed {
		lastUsedAt := time.Unix(now, 0)
		rec.LastUsedAt = &lastUsedAt
	}
	return rec, nil
}

// GetOwnerTokenByID loads one owner's token, including its encrypted copy for
// a primary-authorized reveal action. ListOwnerTokens never returns ciphertext.
func (s *SQLiteDB) GetOwnerTokenByID(ownerID string, id int64) (*APITokenRecord, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rec := &APITokenRecord{}
	var created int64
	var expires, used, revoked sql.NullInt64
	err := s.readDB.QueryRowContext(ctx, `SELECT id, public_id, owner_id, kind, scope, COALESCE(name,''), token_prefix, token_suffix, token_enc, resource_type, resource_id, created_at, expires_at, last_used_at, revoked_at, COALESCE(revoked_reason,'') FROM api_tokens WHERE owner_id = ? AND id = ?`, ownerID, id).Scan(&rec.ID, &rec.PublicID, &rec.OwnerID, &rec.Kind, &rec.Scope, &rec.Name, &rec.TokenPrefix, &rec.TokenSuffix, &rec.TokenEnc, &rec.ResourceType, &rec.ResourceID, &created, &expires, &used, &revoked, &rec.RevokedReason)
	if err != nil {
		return nil, err
	}
	rec.CreatedAt = time.Unix(created, 0)
	if expires.Valid {
		v := time.Unix(expires.Int64, 0)
		rec.ExpiresAt = &v
	}
	if used.Valid {
		v := time.Unix(used.Int64, 0)
		rec.LastUsedAt = &v
	}
	if revoked.Valid {
		v := time.Unix(revoked.Int64, 0)
		rec.RevokedAt = &v
	}
	return rec, nil
}

// GetOwnerTokenByPublicID resolves an opaque public token ID within one owner.
func (s *SQLiteDB) GetOwnerTokenByPublicID(ownerID, publicID string) (*APITokenRecord, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rec := &APITokenRecord{}
	var created int64
	var expires, used, revoked sql.NullInt64
	err := s.readDB.QueryRowContext(ctx, `SELECT id, public_id, owner_id, kind, scope, COALESCE(name,''), token_prefix, token_suffix, token_enc, resource_type, resource_id, created_at, expires_at, last_used_at, revoked_at, COALESCE(revoked_reason,'') FROM api_tokens WHERE owner_id = ? AND public_id = ?`, ownerID, publicID).Scan(&rec.ID, &rec.PublicID, &rec.OwnerID, &rec.Kind, &rec.Scope, &rec.Name, &rec.TokenPrefix, &rec.TokenSuffix, &rec.TokenEnc, &rec.ResourceType, &rec.ResourceID, &created, &expires, &used, &revoked, &rec.RevokedReason)
	if err != nil {
		return nil, err
	}
	populateTokenTimes(rec, created, expires, used, revoked)
	return rec, nil
}

func populateTokenTimes(rec *APITokenRecord, created int64, expires, used, revoked sql.NullInt64) {
	rec.CreatedAt = time.Unix(created, 0)
	if expires.Valid {
		v := time.Unix(expires.Int64, 0)
		rec.ExpiresAt = &v
	}
	if used.Valid {
		v := time.Unix(used.Int64, 0)
		rec.LastUsedAt = &v
	}
	if revoked.Valid {
		v := time.Unix(revoked.Int64, 0)
		rec.RevokedAt = &v
	}
}

// CreateLinkedToken stores an encrypted linked credential for an owner.
func (s *SQLiteDB) CreateLinkedToken(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc string, expiresAt *time.Time, maxActive int) (int64, error) {
	return s.CreateLinkedTokenWithScope(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc, "read-write", expiresAt, maxActive)
}

// CreateLinkedTokenWithScope stores a linked credential with its immutable scope.
func (s *SQLiteDB) CreateLinkedTokenWithScope(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc, scope string, expiresAt *time.Time, maxActive int) (int64, error) {
	if scope != "read" && scope != "read-write" {
		return 0, fmt.Errorf("invalid linked token scope")
	}
	if maxActive <= 0 {
		return 0, fmt.Errorf("linked token limit reached")
	}
	var expiry any
	if expiresAt != nil {
		expiry = expiresAt.Unix()
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `INSERT INTO api_tokens(public_id, owner_id, kind, scope, name, token_hash, token_prefix, token_suffix, token_enc, resource_type, resource_id, expires_at) SELECT ?, ?, 'linked', ?, ?, ?, ?, ?, ?, 'owner', ?, ? WHERE (SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > strftime('%s','now'))) < ?`, uuid.NewString(), ownerID, scope, name, tokenHash, tokenPrefix, tokenSuffix, tokenEnc, ownerID, expiry, ownerID, maxActive)
	if err != nil {
		return 0, err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, fmt.Errorf("linked token limit reached")
	}
	return res.LastInsertId()
}

// ListOwnerTokens lists credential metadata without hashes or encrypted copies.
func (s *SQLiteDB) ListOwnerTokens(ownerID string) ([]*APITokenRecord, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, public_id, owner_id, kind, scope, COALESCE(name,''), token_prefix, token_suffix, resource_type, resource_id, created_at, expires_at, last_used_at, revoked_at, COALESCE(revoked_reason,'') FROM api_tokens WHERE owner_id = ? ORDER BY kind, created_at`, ownerID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*APITokenRecord
	for rows.Next() {
		rec := &APITokenRecord{}
		var created int64
		var expires, lastUsed, revoked sql.NullInt64
		if err := rows.Scan(&rec.ID, &rec.PublicID, &rec.OwnerID, &rec.Kind, &rec.Scope, &rec.Name, &rec.TokenPrefix, &rec.TokenSuffix, &rec.ResourceType, &rec.ResourceID, &created, &expires, &lastUsed, &revoked, &rec.RevokedReason); err != nil {
			return nil, err
		}
		rec.CreatedAt = time.Unix(created, 0)
		if expires.Valid {
			v := time.Unix(expires.Int64, 0)
			rec.ExpiresAt = &v
		}
		if lastUsed.Valid {
			v := time.Unix(lastUsed.Int64, 0)
			rec.LastUsedAt = &v
		}
		if revoked.Valid {
			v := time.Unix(revoked.Int64, 0)
			rec.RevokedAt = &v
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// RotateOwnerToken replaces a token's hash and encrypted copy in place.
func (s *SQLiteDB) RotateOwnerToken(ownerID string, id int64, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET token_hash = ?, token_prefix = ?, token_suffix = ?, token_enc = ?, rotated_at = strftime('%s','now') WHERE id = ? AND owner_id = ? AND revoked_at IS NULL`, tokenHash, tokenPrefix, tokenSuffix, tokenEnc, id, ownerID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("token not found")
	}
	return nil
}

// UpdateOwnerToken changes linked-token metadata without changing its credential.
func (s *SQLiteDB) UpdateOwnerToken(ownerID string, id int64, name string, expiresAt *time.Time, maxActive int) error {
	var expiry any
	if expiresAt != nil {
		expiry = expiresAt.Unix()
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET name = ?, expires_at = ? WHERE id = ? AND owner_id = ? AND kind = 'linked' AND revoked_at IS NULL AND ((? IS NOT NULL AND ? <= strftime('%s','now')) OR (SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND id <> ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > strftime('%s','now'))) < ?)`, name, expiry, id, ownerID, expiry, expiry, ownerID, id, maxActive)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("token not found or linked token limit reached")
	}
	return nil
}

// RevokeOwnerToken permanently revokes a linked token.
func (s *SQLiteDB) RevokeOwnerToken(ownerID string, id int64) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = strftime('%s','now'), revoked_reason = 'owner revoked' WHERE id = ? AND owner_id = ? AND kind = 'linked' AND revoked_at IS NULL`, id, ownerID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("token not found")
	}
	return nil
}

// DeleteOwner atomically removes an owner's tokens, resources, and owner row.
func (s *SQLiteDB) DeleteOwner(ownerID string) (tokenCount, resourceCount int64, err error) {
	if ownerID == "" || ownerID == "system" {
		return 0, 0, fmt.Errorf("invalid owner ID")
	}
	ctx, cancel := dbCtx(dbTxTimeout)
	defer cancel()
	err = s.Write(ctx, func(tx WriteTx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE owner_id = ?`, ownerID).Scan(&tokenCount); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pastes WHERE owner_id = ?`, ownerID).Scan(&resourceCount); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM pastes WHERE owner_id = ?`, ownerID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM api_tokens WHERE owner_id = ?`, ownerID); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM owners WHERE id = ?`, ownerID)
		if err != nil {
			return err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if deleted == 0 {
			return fmt.Errorf("owner not found")
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return tokenCount, resourceCount, nil
}

// MergeOwners moves one anonymous owner's resources and credentials into another
// owner atomically, preserving unique linked-token names.
func (s *SQLiteDB) MergeOwners(sourceOwnerID, targetOwnerID, sourcePrimaryName string, maxActive int) (resourceCount, tokenCount int64, err error) {
	if sourceOwnerID == "" || targetOwnerID == "" || sourceOwnerID == targetOwnerID || sourceOwnerID == "system" || targetOwnerID == "system" {
		return 0, 0, fmt.Errorf("invalid owner merge")
	}
	sourcePrimaryName = strings.TrimSpace(sourcePrimaryName)
	if sourcePrimaryName == "" {
		return 0, 0, fmt.Errorf("source primary token name is required")
	}
	if maxActive < 0 {
		return 0, 0, fmt.Errorf("invalid linked token limit")
	}
	ctx, cancel := dbCtx(dbTxTimeout)
	defer cancel()
	err = s.Write(ctx, func(tx WriteTx) error {
		for _, ownerID := range []string{sourceOwnerID, targetOwnerID} {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM owners WHERE id = ?`, ownerID).Scan(&count); err != nil {
				return err
			}
			if count != 1 {
				return fmt.Errorf("owner %q not found", ownerID)
			}
		}
		var activeCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE owner_id IN (?, ?) AND kind = 'linked' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > strftime('%s','now'))`, sourceOwnerID, targetOwnerID).Scan(&activeCount); err != nil {
			return err
		}
		var activePrimaryCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'primary' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > strftime('%s','now'))`, sourceOwnerID).Scan(&activePrimaryCount); err != nil {
			return err
		}
		if activeCount+activePrimaryCount > maxActive {
			return fmt.Errorf("linked token limit exceeded: merging would require %d active linked tokens; limit is %d", activeCount+activePrimaryCount, maxActive)
		}
		usedNames := make(map[string]struct{})
		nameRows, err := tx.QueryContext(ctx, `SELECT name FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND name IS NOT NULL`, targetOwnerID)
		if err != nil {
			return err
		}
		for nameRows.Next() {
			var name string
			if err := nameRows.Scan(&name); err != nil {
				_ = nameRows.Close()
				return err
			}
			usedNames[name] = struct{}{}
		}
		if err := nameRows.Close(); err != nil {
			return err
		}
		type ownerToken struct {
			id    int64
			kind  string
			scope string
			name  string
		}
		tokenRows, err := tx.QueryContext(ctx, `SELECT id, kind, scope, COALESCE(name, '') FROM api_tokens WHERE owner_id = ? ORDER BY kind, id`, sourceOwnerID)
		if err != nil {
			return err
		}
		var tokens []ownerToken
		for tokenRows.Next() {
			var token ownerToken
			if err := tokenRows.Scan(&token.id, &token.kind, &token.scope, &token.name); err != nil {
				_ = tokenRows.Close()
				return err
			}
			tokens = append(tokens, token)
		}
		if err := tokenRows.Close(); err != nil {
			return err
		}
		uniqueName := func(name string) string {
			candidate := name
			for suffix := 2; ; suffix++ {
				if _, exists := usedNames[candidate]; !exists {
					usedNames[candidate] = struct{}{}
					return candidate
				}
				candidate = fmt.Sprintf("%s (%d)", name, suffix)
			}
		}
		for _, token := range tokens {
			name := token.name
			kind := token.kind
			scope := token.scope
			if kind == "primary" {
				name = sourcePrimaryName
				kind = "linked"
				scope = "read-write"
			} else if kind != "linked" {
				return fmt.Errorf("owner %q has unsupported token kind %q", sourceOwnerID, kind)
			}
			name = uniqueName(name)
			if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET owner_id = ?, resource_id = ?, kind = ?, scope = ?, name = ? WHERE id = ? AND owner_id = ?`, targetOwnerID, targetOwnerID, kind, scope, name, token.id, sourceOwnerID); err != nil {
				return err
			}
		}
		tokenCount = int64(len(tokens))
		result, err := tx.ExecContext(ctx, `UPDATE pastes SET owner_id = ? WHERE owner_id = ?`, targetOwnerID, sourceOwnerID)
		if err != nil {
			return err
		}
		resourceCount, err = result.RowsAffected()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE owners SET last_seen_at = strftime('%s','now') WHERE id = ?`, targetOwnerID); err != nil {
			return err
		}
		result, err = tx.ExecContext(ctx, `DELETE FROM owners WHERE id = ?`, sourceOwnerID)
		if err != nil {
			return err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if deleted != 1 {
			return fmt.Errorf("owner %q not found", sourceOwnerID)
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return resourceCount, tokenCount, nil
}

// CountOwnerResources returns the number of resources currently owned by ownerID.
func (s *SQLiteDB) CountOwnerResources(ownerID string) (int64, error) {
	if ownerID == "" {
		return 0, fmt.Errorf("owner ID is required")
	}
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var count int64
	err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pastes WHERE owner_id = ?`, ownerID).Scan(&count)
	return count, err
}

// ConsumeTokenViewNonce atomically accepts a nonce once until its expiry.
func (s *SQLiteDB) ConsumeTokenViewNonce(nonce string, expiresAt time.Time) (bool, error) {
	if nonce == "" || !expiresAt.After(time.Now()) {
		return false, fmt.Errorf("invalid token view nonce")
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	result, err := s.db.ExecContext(ctx, `INSERT INTO token_view_nonces(nonce, expires_at) VALUES (?, ?) ON CONFLICT(nonce) DO NOTHING`, nonce, expiresAt.Unix())
	if err != nil {
		return false, err
	}
	inserted, err := result.RowsAffected()
	return inserted == 1, err
}

// DeleteExpiredTokenViewNonces removes consumed view nonces past their expiry.
func (s *SQLiteDB) DeleteExpiredTokenViewNonces() (int64, error) {
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	return deleteInBatches(ctx, s.db,
		`DELETE FROM token_view_nonces WHERE rowid IN (SELECT rowid FROM token_view_nonces WHERE expires_at <= ? LIMIT 500)`,
		time.Now().Unix())
}

// VerifyAPIToken checks that the token hash matches an active, non-expired row for the
// given resource, then updates last_used_at. Constant-time hash comparison prevents
// timing oracle attacks.
func (s *SQLiteDB) VerifyAPIToken(tokenHash [32]byte, resourceType, resourceID string) error {
	hashHex := hex.EncodeToString(tokenHash[:])
	now := time.Now().Unix()

	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var storedHash string
	var id int64
	var ownerID string
	var lastUsed sql.NullInt64
	var expiresAt sql.NullInt64
	var revokedAt sql.NullInt64
	err := s.readDB.QueryRowContext(ctx,
		`SELECT t.id, t.owner_id, t.token_hash, t.last_used_at, t.expires_at, t.revoked_at
		 FROM api_tokens t JOIN pastes p ON p.id = ?
		 WHERE t.token_hash = ? AND (t.owner_id = p.owner_id OR t.owner_id = 'system') AND t.owner_id <> ''`,
		resourceID, hashHex,
	).Scan(&id, &ownerID, &storedHash, &lastUsed, &expiresAt, &revokedAt)
	// Compatibility for direct legacy rows and older database-level callers;
	// startup migration converts persisted rows before requests are served.
	if err == sql.ErrNoRows {
		err = s.readDB.QueryRowContext(ctx, `SELECT id, owner_id, token_hash, last_used_at, expires_at, revoked_at FROM api_tokens WHERE token_hash = ? AND owner_id = '' AND resource_type = ? AND resource_id = ?`, hashHex, resourceType, resourceID).Scan(&id, &ownerID, &storedHash, &lastUsed, &expiresAt, &revokedAt)
	}
	if err == sql.ErrNoRows {
		return fmt.Errorf("paste not found or invalid token")
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hashHex)) != 1 {
		return fmt.Errorf("paste not found or invalid token")
	}
	if revokedAt.Valid {
		return fmt.Errorf("paste not found or invalid token")
	}
	if expiresAt.Valid && expiresAt.Int64 <= now {
		return fmt.Errorf("paste not found or invalid token")
	}

	updateLastUsed := !lastUsed.Valid || lastUsed.Int64 <= now-60
	if s.driver == "sqlite" {
		s.queueTokenActivity(id, ownerID, time.Unix(now, 0), updateLastUsed)
	} else {
		wCtx, wCancel := dbCtx(dbWriteTimeout)
		defer wCancel()
		if updateLastUsed {
			_, _ = s.db.ExecContext(wCtx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, now, id)
		}
		if ownerID != "" {
			_, _ = s.db.ExecContext(wCtx, `UPDATE owners SET last_seen_at = ? WHERE id = ?`, now, ownerID)
		}
	}
	return nil
}

// ValidateAPIToken checks that the token hash is active and not expired for
// any row with the given resource_type. Used to verify a reusable owner token
// before linking it to a new paste via CreateAPIToken.
func (s *SQLiteDB) ValidateAPIToken(tokenHash [32]byte, resourceType string) error {
	if _, err := s.GetOwnerTokenByHash(tokenHash); err == nil {
		return nil
	}
	hashHex := hex.EncodeToString(tokenHash[:])
	now := time.Now().Unix()
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var stored string
	var expires, revoked sql.NullInt64
	err := s.readDB.QueryRowContext(ctx, `SELECT token_hash, expires_at, revoked_at FROM api_tokens WHERE token_hash = ? AND owner_id = '' AND resource_type = ? LIMIT 1`, hashHex, resourceType).Scan(&stored, &expires, &revoked)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(stored), []byte(hashHex)) != 1 || revoked.Valid || (expires.Valid && expires.Int64 <= now) {
		return fmt.Errorf("token is not active")
	}
	return nil
}

// FindResourceIDByToken reverse-looks-up the resource a token grants access
// to, without already knowing the resource id — used by the public header's
// profile/preferences zone (AI.md "Header Layout") to link the owner_token
// cookie straight to the paste it owns. Returns ("", nil) when the token is
// unknown, expired, or revoked, since an invalid cookie is not a server
// error, just "no owned resource" — the caller falls back to the plain
// (non-dropdown) preferences link.
func (s *SQLiteDB) FindResourceIDByToken(tokenHash [32]byte, resourceType string) (string, error) {
	hashHex := hex.EncodeToString(tokenHash[:])
	now := time.Now().Unix()

	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var resourceID string
	var expiresAt sql.NullInt64
	var revokedAt sql.NullInt64
	err := s.readDB.QueryRowContext(ctx,
		`SELECT p.id, t.expires_at, t.revoked_at FROM api_tokens t JOIN pastes p ON p.owner_id = t.owner_id
		 WHERE t.token_hash = ? AND t.owner_id <> '' ORDER BY p.created_at DESC LIMIT 1`, hashHex,
	).Scan(&resourceID, &expiresAt, &revokedAt)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if revokedAt.Valid || (expiresAt.Valid && expiresAt.Int64 <= now) {
		return "", nil
	}
	return resourceID, nil
}

// RevokeAPIToken marks the token whose prefix matches as revoked.
func (s *SQLiteDB) RevokeAPIToken(prefix, reason string) error {
	now := time.Now().Unix()
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	var ownerID, kind string
	err := s.readDB.QueryRowContext(ctx, `SELECT owner_id, kind FROM api_tokens WHERE token_prefix = ? AND revoked_at IS NULL LIMIT 1`, prefix).Scan(&ownerID, &kind)
	if err == sql.ErrNoRows {
		return fmt.Errorf("token not found or already revoked")
	}
	if err != nil {
		return err
	}
	query := `UPDATE api_tokens SET revoked_at = ?, revoked_reason = ? WHERE token_prefix = ? AND revoked_at IS NULL`
	args := []any{now, reason, prefix}
	if kind == "primary" && ownerID != "" {
		query = `UPDATE api_tokens SET revoked_at = ?, revoked_reason = ? WHERE owner_id = ? AND revoked_at IS NULL`
		args = []any{now, reason, ownerID}
	}
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("token not found or already revoked")
	}
	return nil
}

// ListAllAPITokens returns active, expired, and revoked credential metadata
// for the operator maintenance command. Hashes and encrypted copies are omitted.
func (s *SQLiteDB) ListAllAPITokens() ([]*APITokenRecord, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, owner_id, kind, COALESCE(name,''), token_prefix, resource_type, resource_id, created_at, expires_at, last_used_at, revoked_at, COALESCE(revoked_reason,'') FROM api_tokens ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*APITokenRecord
	for rows.Next() {
		rec := &APITokenRecord{}
		var created int64
		var expires, used, revoked sql.NullInt64
		if err := rows.Scan(&rec.ID, &rec.OwnerID, &rec.Kind, &rec.Name, &rec.TokenPrefix, &rec.ResourceType, &rec.ResourceID, &created, &expires, &used, &revoked, &rec.RevokedReason); err != nil {
			return nil, err
		}
		rec.CreatedAt = time.Unix(created, 0)
		if expires.Valid {
			v := time.Unix(expires.Int64, 0)
			rec.ExpiresAt = &v
		}
		if used.Valid {
			v := time.Unix(used.Int64, 0)
			rec.LastUsedAt = &v
		}
		if revoked.Valid {
			v := time.Unix(revoked.Int64, 0)
			rec.RevokedAt = &v
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// PurgeIdleOwners removes token rows and owners with no pastes and no valid
// token use for the configured idle period. A zero or negative value disables it.
func (s *SQLiteDB) PurgeIdleOwners(days int) (int64, error) {
	if days <= 0 {
		return 0, nil
	}
	now := time.Now().Unix()
	cutoff := now - int64(days)*24*60*60
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	var n int64
	err := s.Write(ctx, func(tx WriteTx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM api_tokens WHERE owner_id IN (SELECT o.id FROM owners o WHERE o.id <> 'system' AND o.last_seen_at <= ? AND NOT EXISTS (SELECT 1 FROM pastes p WHERE p.owner_id = o.id))`, cutoff); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM owners WHERE id <> 'system' AND last_seen_at <= ? AND NOT EXISTS (SELECT 1 FROM pastes p WHERE p.owner_id = owners.id)`, cutoff)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// ListAPITokens returns all non-revoked token records, ordered newest first.
// The token_hash is intentionally omitted from the returned struct.
func (s *SQLiteDB) ListAPITokens() ([]*APITokenRecord, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT id, token_prefix, resource_type, resource_id,
		        created_at, expires_at, last_used_at
		 FROM api_tokens
		 WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > strftime('%s', 'now'))
		 ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []*APITokenRecord
	for rows.Next() {
		rec := &APITokenRecord{}
		var createdAt int64
		var expiresAt, lastUsedAt sql.NullInt64
		if err := rows.Scan(
			&rec.ID, &rec.TokenPrefix, &rec.ResourceType, &rec.ResourceID,
			&createdAt, &expiresAt, &lastUsedAt,
		); err != nil {
			return nil, err
		}
		rec.CreatedAt = time.Unix(createdAt, 0)
		if expiresAt.Valid {
			t := time.Unix(expiresAt.Int64, 0)
			rec.ExpiresAt = &t
		}
		if lastUsedAt.Valid {
			t := time.Unix(lastUsedAt.Int64, 0)
			rec.LastUsedAt = &t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// GetAPITokenByPrefix returns the non-revoked token record matching prefix.
func (s *SQLiteDB) GetAPITokenByPrefix(prefix string) (*APITokenRecord, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rec := &APITokenRecord{}
	var createdAt int64
	var expiresAt, lastUsedAt sql.NullInt64
	err := s.readDB.QueryRowContext(ctx,
		`SELECT id, token_prefix, resource_type, resource_id,
		        created_at, expires_at, last_used_at
		 FROM api_tokens
		 WHERE token_prefix = ? AND revoked_at IS NULL`,
		prefix,
	).Scan(&rec.ID, &rec.TokenPrefix, &rec.ResourceType, &rec.ResourceID,
		&createdAt, &expiresAt, &lastUsedAt)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("token not found or revoked")
	}
	if err != nil {
		return nil, err
	}
	rec.CreatedAt = time.Unix(createdAt, 0)
	if expiresAt.Valid {
		t := time.Unix(expiresAt.Int64, 0)
		rec.ExpiresAt = &t
	}
	if lastUsedAt.Valid {
		t := time.Unix(lastUsedAt.Int64, 0)
		rec.LastUsedAt = &t
	}
	return rec, nil
}

// HasAPITokenPrefix reports whether an active token has the given leading
// prefix, without returning token metadata to the rate-limit path.
func (s *SQLiteDB) HasAPITokenPrefix(prefix string) (bool, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var found int
	err := s.readDB.QueryRowContext(ctx,
		`SELECT 1 FROM api_tokens WHERE substr(token_prefix, 1, ?) = ? AND revoked_at IS NULL LIMIT 1`,
		len(prefix), prefix,
	).Scan(&found)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// DeleteExpiredAPITokens removes rows that are expired or revoked.
func (s *SQLiteDB) DeleteExpiredAPITokens() (int64, error) {
	now := time.Now().Unix()
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	return deleteInBatches(ctx, s.db,
		`DELETE FROM api_tokens WHERE rowid IN (SELECT rowid FROM api_tokens WHERE owner_id = '' AND (revoked_at IS NOT NULL OR (expires_at IS NOT NULL AND expires_at <= ?)) LIMIT 500)`,
		now)
}

// scanTaskState scans a row into a TaskState.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanTaskState(row rowScanner) (*TaskState, error) {
	t := &TaskState{}
	var lastRun, nextRun, lockedAt any
	var lastStatus, lastError, lockedBy sql.NullString
	var enabled int
	err := row.Scan(
		&t.TaskID, &t.TaskName, &t.Schedule,
		&lastRun, &lastStatus, &lastError,
		&nextRun, &t.RunCount, &t.FailCount, &enabled, &lockedBy, &lockedAt,
	)
	if err != nil {
		return nil, err
	}
	if t.LastRun, err = schedulerTimeFromValue(lastRun); err != nil {
		return nil, fmt.Errorf("decode scheduler task last_run: %w", err)
	}
	if t.NextRun, err = schedulerTimeFromValue(nextRun); err != nil {
		return nil, fmt.Errorf("decode scheduler task next_run: %w", err)
	}
	t.LastStatus = lastStatus.String
	t.LastError = lastError.String
	t.Enabled = enabled != 0
	t.LockedBy = lockedBy.String
	if t.LockedAt, err = schedulerTimeFromValue(lockedAt); err != nil {
		return nil, fmt.Errorf("decode scheduler task locked_at: %w", err)
	}
	return t, nil
}

func schedulerTimeValue(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value.Unix()
}

func schedulerTimeFromValue(value any) (time.Time, error) {
	switch typed := value.(type) {
	case nil:
		return time.Time{}, nil
	case int64:
		return time.Unix(typed, 0).UTC(), nil
	case int:
		return time.Unix(int64(typed), 0).UTC(), nil
	case float64:
		return time.Unix(int64(typed), 0).UTC(), nil
	case time.Time:
		return typed.UTC(), nil
	case []byte:
		return schedulerTimeFromValue(string(typed))
	case string:
		if seconds, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil {
			return time.Unix(seconds, 0).UTC(), nil
		}
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05"} {
			if parsed, err := time.Parse(layout, typed); err == nil {
				return parsed.UTC(), nil
			}
		}
		return time.Time{}, fmt.Errorf("unsupported timestamp %q", typed)
	default:
		return time.Time{}, fmt.Errorf("unsupported timestamp type %T", value)
	}
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}
