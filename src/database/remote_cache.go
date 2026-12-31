package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apimgr/cairnbin/src/model"
)

// LocalCacheConfig describes the required SQLite mirror for a remote libSQL
// database (AI.md PART 8).
type LocalCacheConfig struct {
	Enabled       bool
	Path          string
	SyncInterval  time.Duration
	OfflineMode   bool
	MaxAge        time.Duration
	EncryptionKey []byte
}

// CachedDB keeps a local SQLite mirror for every supported remote database.
type CachedDB struct {
	*SQLiteDB
	remote        *SQLiteDB
	cache         *SQLiteDB
	config        LocalCacheConfig
	syncing       atomic.Bool
	replaying     atomic.Bool
	dirty         atomic.Bool
	syncMu        sync.Mutex
	closeOnce     sync.Once
	cancel        context.CancelFunc
	loopDone      chan struct{}
	logMu         sync.Mutex
	lastLogText   string
	invalidatedMu sync.RWMutex
	invalidated   map[string]struct{}
	conflictMu    sync.Mutex
	rateMu        sync.Mutex
	rateLimits    map[string]rateLimitActivity
}

var _ TemporaryIPBlockStore = (*CachedDB)(nil)

// NewDatabaseWithCache opens the configured database and optionally adds its
// local SQLite read cache. Cache settings are ignored for the SQLite driver.
func NewDatabaseWithCache(dbType, path, token string, pool PoolConfig, cacheConfig LocalCacheConfig) (DB, error) {
	return NewDatabaseWithCacheAndTLS(dbType, path, token, pool, cacheConfig, RemoteTLSFiles{})
}

// NewDatabaseWithCacheAndTLS opens the configured database and local cache using database TLS files.
func NewDatabaseWithCacheAndTLS(dbType, path, token string, pool PoolConfig, cacheConfig LocalCacheConfig, tlsFiles RemoteTLSFiles) (DB, error) {
	return NewDatabaseWithCacheAndTLSAndReset(dbType, path, token, pool, cacheConfig, tlsFiles, nil)
}

func NewDatabaseWithCacheAndTLSAndReset(dbType, path, token string, pool PoolConfig, cacheConfig LocalCacheConfig, tlsFiles RemoteTLSFiles, clearCache func(context.Context) error) (DB, error) {
	openDatabase := func() (DB, error) {
		if clearCache == nil {
			return newDatabaseWithCache(dbType, path, token, pool, cacheConfig, tlsFiles)
		}
		return newDatabaseWithCacheAndReset(dbType, path, token, pool, cacheConfig, tlsFiles, clearCache)
	}
	db, err := openDatabase()
	if db == nil && err != nil {
		db = newUnavailableDB(err, openDatabase)
	}
	return db, err
}

func newDatabaseWithCache(dbType, path, token string, pool PoolConfig, cacheConfig LocalCacheConfig, tlsFiles RemoteTLSFiles) (DB, error) {
	return newDatabaseWithCacheAndReset(dbType, path, token, pool, cacheConfig, tlsFiles, nil)
}

func newDatabaseWithCacheAndReset(dbType, path, token string, pool PoolConfig, cacheConfig LocalCacheConfig, tlsFiles RemoteTLSFiles, clearCache func(context.Context) error) (DB, error) {
	primary, err := newDatabaseWithTokenAndResetCache(dbType, path, token, pool, tlsFiles, clearCache)
	var startupErr error
	if err != nil {
		if !isRemoteDatabaseType(dbType) {
			if primary == nil {
				return nil, err
			}
			startupErr = err
		} else {
			if primary == nil {
				return nil, err
			}
			startupErr = err
		}
	}
	if !isRemoteDatabaseType(dbType) {
		return primary, startupErr
	}
	remote, ok := primary.(*SQLiteDB)
	if !ok {
		return nil, errors.Join(startupErr, fmt.Errorf("database mirror requires the libSQL driver"))
	}
	cached, err := newCachedDB(remote, cacheConfig, true)
	if err != nil {
		_ = remote.Close()
		return nil, errors.Join(startupErr, fmt.Errorf("initialize local database mirror: %w", err))
	}
	if startupErr != nil && cached.hasCompletedSync() {
		if err := cached.SetDegraded(true); err != nil {
			_ = cached.Close()
			return nil, errors.Join(startupErr, fmt.Errorf("start from local database mirror: %w", err))
		}
	}
	return cached, startupErr
}

func isRemoteDatabaseType(dbType string) bool {
	return isRemoteDriver(dbType)
}

func newCachedDB(remote *SQLiteDB, cfg LocalCacheConfig, startBackgroundSync bool) (*CachedDB, error) {
	if remote == nil {
		return nil, fmt.Errorf("database cache requires a primary database")
	}
	if strings.TrimSpace(cfg.Path) == "" {
		return nil, fmt.Errorf("db.cache.path is required when the local cache is enabled")
	}
	if cfg.SyncInterval <= 0 {
		cfg.SyncInterval = 30 * time.Second
	}
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = time.Hour
	}
	cache, err := newSQLiteDB(cfg.Path, DefaultPool())
	if err != nil {
		return nil, fmt.Errorf("open local database cache: %w", err)
	}
	if err := os.Chmod(cfg.Path, 0o600); err != nil {
		_ = cache.Close()
		return nil, fmt.Errorf("secure local database cache: %w", err)
	}
	if err := cache.Write(context.Background(), func(tx WriteTx) error {
		_, err := tx.ExecContext(context.Background(), `CREATE TABLE IF NOT EXISTS database_cache_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `CREATE TABLE IF NOT EXISTS mirror_journal (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			table_name TEXT NOT NULL,
			row_key TEXT NOT NULL,
			op TEXT NOT NULL CHECK(op IN ('insert','update','delete')),
			row_data TEXT,
			base_updated_at TEXT,
			base_row TEXT,
			written_at TEXT NOT NULL
		)`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `CREATE TABLE IF NOT EXISTS cache_meta (table_name TEXT PRIMARY KEY, synced_at TEXT NOT NULL, watermark TEXT NOT NULL DEFAULT '')`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `CREATE TABLE IF NOT EXISTS mirror_conflicts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			table_name TEXT NOT NULL,
			row_key TEXT NOT NULL,
			local_updated_at TEXT NOT NULL,
			remote_updated_at TEXT NOT NULL
		)`)
		return err
	}); err != nil {
		_ = cache.Close()
		return nil, fmt.Errorf("initialize local database cache state: %w", err)
	}
	if err := installMirrorJournalTriggers(context.Background(), cache.db.DB); err != nil {
		_ = cache.Close()
		return nil, fmt.Errorf("install local mirror journal: %w", err)
	}
	cached := &CachedDB{SQLiteDB: remote, remote: remote, cache: cache, config: cfg, loopDone: make(chan struct{}), invalidated: make(map[string]struct{}), rateLimits: make(map[string]rateLimitActivity)}
	cached.dirty.Store(!cached.hasCompletedSync())
	if startBackgroundSync {
		ctx, cancel := context.WithCancel(context.Background())
		cached.cancel = cancel
		go cached.syncLoop(ctx)
	} else {
		close(cached.loopDone)
	}
	return cached, nil
}

func (c *CachedDB) Type() string { return c.remote.Type() }

func (c *CachedDB) Ping() error { return c.CheckConnection(context.Background()) }

func (c *CachedDB) CheckConnection(ctx context.Context) error {
	err := c.remote.CheckConnection(ctx)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
	}
	return err
}

// CheckHealth delegates the bounded connection probe to the remote database.
func (c *CachedDB) CheckHealth(ctx context.Context) error {
	return c.remote.CheckHealth(ctx)
}

func (c *CachedDB) MirrorStatus() (degraded, syncing, usable bool) {
	return c.IsDegraded(), c.syncing.Load(), !c.dirty.Load() && c.hasCompletedSync()
}

func (c *CachedDB) MirrorReplaying() bool { return c.replaying.Load() }

func (c *CachedDB) MirrorDegradedSince() time.Time {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var value string
	if c.cache.db.QueryRowContext(ctx, `SELECT value FROM database_cache_state WHERE key='mirror_degraded_since'`).Scan(&value) != nil {
		return time.Time{}
	}
	parsed, _ := time.Parse(time.RFC3339Nano, value)
	return parsed
}

func (c *CachedDB) MirrorOutageCounts() (uint64, uint64) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var replayed, conflicts uint64
	_ = c.cache.db.QueryRowContext(ctx, `SELECT CAST((SELECT value FROM database_cache_state WHERE key='mirror_outage_replayed') AS INTEGER), CAST((SELECT value FROM database_cache_state WHERE key='mirror_outage_conflicts') AS INTEGER)`).Scan(&replayed, &conflicts)
	return replayed, conflicts
}

func (c *CachedDB) MirrorReplayCount() uint64 {
	return c.mirrorCounter("mirror_replay_total")
}

func (c *CachedDB) ConflictCount() uint64 {
	return c.mirrorCounter("mirror_conflict_total")
}

func (c *CachedDB) mirrorCounter(key string) uint64 {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var value uint64
	_ = c.cache.db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM database_cache_state WHERE key=?`, key).Scan(&value)
	return value
}

func (c *CachedDB) incrementMirrorCounter(key string) {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	_, _ = c.cache.db.ExecContext(ctx, `INSERT INTO database_cache_state(key,value) VALUES(?, '1') ON CONFLICT(key) DO UPDATE SET value=CAST(value AS INTEGER)+1`, key)
}

func (c *CachedDB) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		if c.cancel != nil {
			c.cancel()
			<-c.loopDone
		}
		cacheErr := c.cache.Close()
		remoteErr := c.remote.Close()
		closeErr = errors.Join(cacheErr, remoteErr)
	})
	return closeErr
}

func (c *CachedDB) syncLoop(ctx context.Context) {
	defer close(c.loopDone)
	c.syncAndReport()
	ticker := time.NewTicker(c.config.SyncInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.syncAndReport()
		}
	}
}

func (c *CachedDB) syncAndReport() {
	if err := c.syncOnce(); err != nil {
		message := err.Error()
		c.logMu.Lock()
		if message != c.lastLogText {
			log.Printf("WARN: database cache synchronization failed: %v", err)
			c.lastLogText = message
		}
		c.logMu.Unlock()
		return
	}
	c.logMu.Lock()
	c.lastLogText = ""
	c.logMu.Unlock()
}

// syncOnce replaces the local snapshot from one remote read transaction. Each
// table batch commits in its own local transaction with its freshness metadata.
func (c *CachedDB) syncOnce() (syncErr error) {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()
	defer func() {
		if syncErr != nil && isRemoteConnectionError(syncErr) {
			_ = c.SetDegraded(true)
		}
	}()
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	fullSync := !c.hasCompletedSync() || c.IsDegraded()
	if !c.remote.schemaReady.Load() {
		if err := ensureSchemaDriver(c.remote.db.DB, c.remote.driver); err != nil {
			return fmt.Errorf("initialize remote database schema: %w", err)
		}
		c.remote.schemaReady.Store(true)
	}
	c.replaying.Store(true)
	if err := c.replayJournal(); err != nil {
		c.replaying.Store(false)
		return fmt.Errorf("replay local mirror journal: %w", err)
	}
	c.replaying.Store(false)
	c.syncing.Store(true)
	defer c.syncing.Store(false)
	remoteTx, err := c.remote.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin remote snapshot: %w", err)
	}
	defer func() { _ = remoteTx.Rollback() }()
	tableNames, err := listDatabaseTables(ctx, mirrorQueryAdapter{tx: remoteTx, driver: c.remote.driver}, c.remote.driver)
	if err != nil {
		return fmt.Errorf("list remote snapshot tables: %w", err)
	}
	type snapshotTable struct {
		name       string
		remote     string
		columns    []string
		keyColumns []string
		remoteKeys map[string][]any
		full       bool
		rows       [][]any
	}
	snapshot := make([]snapshotTable, 0, len(tableNames))
	for _, table := range tableNames {
		if strings.HasPrefix(table, "sqlite_") || strings.HasSuffix(table, "rate_limits") {
			continue
		}
		localName := strings.TrimPrefix(table, "srv_")
		quoted := quoteIdentifierForDriver(table, c.remote.driver)
		columns, keyColumns, err := tableColumnsAndPrimaryKey(ctx, mirrorQueryAdapter{tx: remoteTx, driver: c.remote.driver}, table)
		if err != nil {
			return fmt.Errorf("inspect remote snapshot table %q: %w", table, err)
		}
		watermark := ""
		_ = c.cache.db.QueryRowContext(ctx, `SELECT watermark FROM cache_meta WHERE table_name=?`, localName).Scan(&watermark)
		incremental := !fullSync && watermark != "" && hasColumn(columns, "updated_at") && len(keyColumns) > 0
		query := `SELECT ` + quotedColumnListForDriver(columns, c.remote.driver) + ` FROM ` + quoted
		var args []any
		if incremental {
			query += ` WHERE updated_at >= ?`
			args = append(args, watermark)
		}
		rows, err := remoteTx.QueryContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("read remote snapshot table %q: %w", table, err)
		}
		columns, err = rows.Columns()
		if err != nil {
			_ = rows.Close()
			return fmt.Errorf("read remote snapshot columns for %q: %w", table, err)
		}
		tableSnapshot := snapshotTable{name: localName, remote: table, columns: columns, keyColumns: keyColumns, remoteKeys: make(map[string][]any), full: !incremental}
		for rows.Next() {
			values := make([]any, len(columns))
			destinations := make([]any, len(columns))
			for i := range values {
				destinations[i] = &values[i]
			}
			if err := rows.Scan(destinations...); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan remote snapshot row from %q: %w", table, err)
			}
			if strings.TrimPrefix(table, "srv_") == "app_secrets" {
				for index, column := range columns {
					if column == "value" {
						sealed, sealErr := c.encryptMirrorSecret(values[index])
						if sealErr != nil {
							_ = rows.Close()
							return fmt.Errorf("encrypt mirrored app secret: %w", sealErr)
						}
						values[index] = sealed
					}
				}
			}
			tableSnapshot.rows = append(tableSnapshot.rows, values)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("finish remote snapshot table %q: %w", table, err)
		}
		if incremental {
			keyQuery := `SELECT ` + quotedColumnListForDriver(keyColumns, c.remote.driver) + ` FROM ` + quoted
			keyRows, err := remoteTx.QueryContext(ctx, keyQuery)
			if err != nil {
				return fmt.Errorf("read remote keys for %q: %w", table, err)
			}
			for keyRows.Next() {
				key := make([]any, len(keyColumns))
				destinations := make([]any, len(keyColumns))
				for i := range key {
					destinations[i] = &key[i]
				}
				if err := keyRows.Scan(destinations...); err != nil {
					_ = keyRows.Close()
					return fmt.Errorf("scan remote key for %q: %w", table, err)
				}
				tableSnapshot.remoteKeys[mirrorKeyHash(key)] = key
			}
			if err := keyRows.Close(); err != nil {
				return fmt.Errorf("finish remote keys for %q: %w", table, err)
			}
		}
		snapshot = append(snapshot, tableSnapshot)
	}
	if err := remoteTx.Commit(); err != nil {
		return fmt.Errorf("finish remote snapshot: %w", err)
	}
	if _, err := c.cache.db.ExecContext(ctx, `INSERT INTO database_cache_state(key,value) VALUES('mirror_syncing','1') ON CONFLICT(key) DO UPDATE SET value='1'`); err != nil {
		return fmt.Errorf("mark local mirror syncing: %w", err)
	}
	defer func() {
		finishCtx, finishCancel := dbCtx(dbWriteTimeout)
		_, _ = c.cache.db.ExecContext(finishCtx, `INSERT INTO database_cache_state(key,value) VALUES('mirror_syncing','0') ON CONFLICT(key) DO UPDATE SET value='0'`)
		finishCancel()
	}()
	present := make(map[string]struct{}, len(snapshot))
	for _, table := range snapshot {
		present[table.name] = struct{}{}
	}
	localRows, err := c.cache.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name NOT IN ('mirror_journal','mirror_conflicts','cache_meta','database_cache_state','rate_limits')`)
	if err != nil {
		return fmt.Errorf("list local mirror tables: %w", err)
	}
	var staleTables []string
	for localRows.Next() {
		var name string
		if err := localRows.Scan(&name); err != nil {
			_ = localRows.Close()
			return fmt.Errorf("read local mirror table name: %w", err)
		}
		if _, ok := present[name]; !ok {
			staleTables = append(staleTables, name)
		}
	}
	if err := localRows.Close(); err != nil {
		return fmt.Errorf("finish local mirror table list: %w", err)
	}
	for _, tableName := range staleTables {
		if err := c.cache.Write(ctx, func(tx WriteTx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+quoteIdentifier(tableName)); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM cache_meta WHERE table_name=?`, tableName)
			return err
		}); err != nil {
			return fmt.Errorf("clear stale local mirror table %q: %w", tableName, err)
		}
	}
	for _, table := range snapshot {
		if err := c.cache.Write(ctx, func(tx WriteTx) error {
			quoted := quoteIdentifier(table.name)
			if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys=ON`); err != nil {
				return err
			}
			if table.full {
				if _, err := tx.ExecContext(ctx, `DELETE FROM `+quoted); err != nil {
					return fmt.Errorf("clear table: %w", err)
				}
			} else if err := deleteMissingMirrorRows(ctx, tx, table); err != nil {
				return err
			}
			columnList := make([]string, len(table.columns))
			for i, column := range table.columns {
				columnList[i] = quoteIdentifier(column)
			}
			verb := "INSERT OR REPLACE"
			if !table.full {
				verb = "INSERT OR REPLACE"
			}
			insert := verb + ` INTO ` + quoted + ` (` + strings.Join(columnList, ",") + `) VALUES (` + strings.TrimRight(strings.Repeat("?,", len(table.columns)), ",") + ")"
			for _, values := range table.rows {
				if _, err := tx.ExecContext(ctx, insert, values...); err != nil {
					return fmt.Errorf("apply row: %w", err)
				}
			}
			var watermark string
			if hasColumn(table.columns, "updated_at") {
				if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(updated_at),'') FROM `+quoted).Scan(&watermark); err != nil {
					return fmt.Errorf("read watermark: %w", err)
				}
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO cache_meta(table_name,synced_at,watermark) VALUES(?,?,?) ON CONFLICT(table_name) DO UPDATE SET synced_at=excluded.synced_at,watermark=excluded.watermark`, table.name, time.Now().UTC().Format(time.RFC3339Nano), watermark)
			return err
		}); err != nil {
			return fmt.Errorf("sync local mirror table %q: %w", table.name, err)
		}
	}
	if err := c.cache.Write(ctx, func(tx WriteTx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO database_cache_state(key,value) VALUES('last_sync',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, fmt.Sprint(time.Now().UnixNano())); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO database_cache_state(key,value) VALUES('mirror_degraded','0') ON CONFLICT(key) DO UPDATE SET value='0'`)
		return err
	}); err != nil {
		return fmt.Errorf("record local mirror full sync: %w", err)
	}
	c.dirty.Store(false)
	if err := c.SetDegraded(false); err != nil {
		return fmt.Errorf("mark local mirror synchronized: %w", err)
	}
	c.invalidatedMu.Lock()
	c.invalidated = make(map[string]struct{})
	c.invalidatedMu.Unlock()
	return nil
}

// SyncCache refreshes the local snapshot from the authoritative remote database.
// Callers that archive the snapshot use this to ensure it represents a complete
// remote read transaction before it becomes a restore seed.
func (c *CachedDB) SyncCache() error {
	return c.syncOnce()
}

// SnapshotTo refreshes the remote read replica and then snapshots it while
// synchronization and paste-cache updates are excluded. A cache with a known
// invalidated or dirty row is retried rather than archived as a restore seed.
func (c *CachedDB) SnapshotTo(path string) error {
	for attempt := 0; attempt < 3; attempt++ {
		if err := c.SyncCache(); err != nil {
			return fmt.Errorf("refresh local cache before snapshot: %w", err)
		}
		c.syncMu.Lock()
		if c.dirty.Load() || c.hasInvalidated() {
			c.syncMu.Unlock()
			continue
		}
		err := c.cache.SnapshotTo(path)
		c.syncMu.Unlock()
		return err
	}
	return fmt.Errorf("database cache remained inconsistent while creating a snapshot")
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func quoteIdentifierForDriver(value, driver string) string {
	switch normalizeDriver(driver) {
	case "mysql":
		return "`" + strings.ReplaceAll(value, "`", "``") + "`"
	case "sqlserver":
		escaped := strings.ReplaceAll(value, "]", "]]")
		return "[" + escaped + "]"
	default:
		return quoteIdentifier(value)
	}
}

func quotedColumnListForDriver(columns []string, driver string) string {
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = quoteIdentifierForDriver(column, driver)
	}
	return strings.Join(quoted, ",")
}

func (c *CachedDB) cacheTableFresh(table string) bool {
	if c.dirty.Load() {
		return false
	}
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var value string
	if err := c.cache.db.QueryRowContext(ctx, `SELECT synced_at FROM cache_meta WHERE table_name=?`, table).Scan(&value); err != nil {
		return false
	}
	syncedAt, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return false
	}
	age := time.Since(syncedAt)
	return age >= 0 && age <= c.config.MaxAge
}

func (c *CachedDB) offlineReadAllowed() bool {
	return c.IsDegraded() && !c.dirty.Load() && c.hasCompletedSync()
}

// IsDegraded reports whether local mirror writes are currently authoritative.
func (c *CachedDB) IsDegraded() bool {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var value string
	return c.cache.db.QueryRowContext(ctx, `SELECT value FROM database_cache_state WHERE key='mirror_degraded'`).Scan(&value) == nil && value == "1"
}

// SetDegraded persists the local write authority transition across restarts.
func (c *CachedDB) SetDegraded(degraded bool) error {
	value := "0"
	if degraded {
		if !c.hasCompletedSync() {
			return fmt.Errorf("local database mirror has never completed a sync")
		}
		value = "1"
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	return c.cache.Write(ctx, func(tx WriteTx) error {
		if degraded {
			now := time.Now().UTC().Format(time.RFC3339Nano)
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO database_cache_state(key,value) VALUES('mirror_degraded_since',?)`, now); err != nil {
				return err
			}
			for _, counter := range []string{"mirror_outage_replayed", "mirror_outage_conflicts"} {
				total := "mirror_replay_total"
				if counter == "mirror_outage_conflicts" {
					total = "mirror_conflict_total"
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO database_cache_state(key,value) SELECT ?,COALESCE((SELECT value FROM database_cache_state WHERE key=?),'0')`, counter, total); err != nil {
					return err
				}
			}
		} else {
			if _, err := tx.ExecContext(ctx, `DELETE FROM database_cache_state WHERE key IN ('mirror_degraded_since','mirror_outage_replayed','mirror_outage_conflicts')`); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO database_cache_state(key,value) VALUES('mirror_degraded',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, value)
		return err
	})
}

func (c *CachedDB) hasCompletedSync() bool {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var count int
	return c.cache.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cache_meta`).Scan(&count) == nil && count > 0
}

// OfflineFallbackAvailable reports whether the cached mirror is fresh enough
// to serve requests after the remote connection probe fails.
func (c *CachedDB) OfflineFallbackAvailable() bool {
	return c.offlineReadAllowed()
}

func (c *CachedDB) isInvalidated(id string) bool {
	c.invalidatedMu.RLock()
	defer c.invalidatedMu.RUnlock()
	_, ok := c.invalidated[id]
	return ok
}

func (c *CachedDB) hasInvalidated() bool {
	c.invalidatedMu.RLock()
	defer c.invalidatedMu.RUnlock()
	return len(c.invalidated) != 0
}

func (c *CachedDB) GetPasteByID(id string) (*model.Paste, error) {
	if c.offlineReadAllowed() {
		return c.cache.GetPasteByID(id)
	}
	if c.cacheTableFresh("pastes") && !c.isInvalidated(id) {
		if paste, err := c.cache.GetPasteByID(id); err == nil {
			return paste, nil
		}
	}
	paste, err := c.remote.GetPasteByID(id)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
	}
	if err != nil && c.offlineReadAllowed() {
		return c.cache.GetPasteByID(id)
	}
	return paste, err
}

func (c *CachedDB) GetPublicPastes(page, limit int) ([]model.PasteListItem, int, error) {
	if c.offlineReadAllowed() {
		return c.cache.GetPublicPastes(page, limit)
	}
	if c.cacheTableFresh("pastes") && !c.hasInvalidated() {
		if items, total, err := c.cache.GetPublicPastes(page, limit); err == nil {
			return items, total, nil
		}
	}
	items, total, err := c.remote.GetPublicPastes(page, limit)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
	}
	if err != nil && c.offlineReadAllowed() {
		return c.cache.GetPublicPastes(page, limit)
	}
	return items, total, err
}

func (c *CachedDB) SearchPublicPastes(page, limit int, search, sortBy, order string, pasteType ...string) ([]model.PasteListItem, int, error) {
	if c.offlineReadAllowed() {
		return c.cache.SearchPublicPastes(page, limit, search, sortBy, order, pasteType...)
	}
	if c.cacheTableFresh("pastes") && !c.hasInvalidated() {
		if items, total, err := c.cache.SearchPublicPastes(page, limit, search, sortBy, order, pasteType...); err == nil {
			return items, total, nil
		}
	}
	items, total, err := c.remote.SearchPublicPastes(page, limit, search, sortBy, order, pasteType...)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
	}
	if err != nil && c.offlineReadAllowed() {
		return c.cache.SearchPublicPastes(page, limit, search, sortBy, order, pasteType...)
	}
	return items, total, err
}

func (c *CachedDB) SearchRecentPastes(ownerID string, page, limit int, search, sortBy, order string, pasteType ...string) ([]model.PasteListItem, int, error) {
	if ownerID == "" {
		return c.SearchPublicPastes(page, limit, search, sortBy, order, pasteType...)
	}
	if c.offlineReadAllowed() {
		return c.cache.SearchRecentPastes(ownerID, page, limit, search, sortBy, order, pasteType...)
	}
	if c.cacheTableFresh("pastes") && !c.hasInvalidated() {
		if items, total, err := c.cache.SearchRecentPastes(ownerID, page, limit, search, sortBy, order, pasteType...); err == nil {
			return items, total, nil
		}
	}
	items, total, err := c.remote.SearchRecentPastes(ownerID, page, limit, search, sortBy, order, pasteType...)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
	}
	if err != nil && c.offlineReadAllowed() {
		return c.cache.SearchRecentPastes(ownerID, page, limit, search, sortBy, order, pasteType...)
	}
	return items, total, err
}

func (c *CachedDB) CountPastes() (int64, error) {
	if c.offlineReadAllowed() {
		return c.cache.CountPastes()
	}
	if c.cacheTableFresh("pastes") && !c.hasInvalidated() {
		if count, err := c.cache.CountPastes(); err == nil {
			return count, nil
		}
	}
	count, err := c.remote.CountPastes()
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
	}
	if err != nil && c.offlineReadAllowed() {
		return c.cache.CountPastes()
	}
	return count, err
}

func (c *CachedDB) CreatePaste(paste *model.Paste) error {
	if c.IsDegraded() {
		return c.cache.CreatePaste(paste)
	}
	if err := c.remote.CreatePaste(paste); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.CreatePaste(paste)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) LoadTemporaryIPBlocks(now time.Time) ([]model.IPBlock, error) {
	if c.IsDegraded() {
		return c.cache.LoadTemporaryIPBlocks(now)
	}
	blocks, err := c.remote.LoadTemporaryIPBlocks(now)
	if err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.LoadTemporaryIPBlocks(now)
		}
		return nil, err
	}
	return blocks, nil
}

func (c *CachedDB) UpsertTemporaryIPBlock(block model.IPBlock) error {
	if c.IsDegraded() {
		return c.cache.UpsertTemporaryIPBlock(block)
	}
	if err := c.remote.UpsertTemporaryIPBlock(block); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.UpsertTemporaryIPBlock(block)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) DeleteTemporaryIPBlock(ip string) error {
	if c.IsDegraded() {
		return c.cache.DeleteTemporaryIPBlock(ip)
	}
	if err := c.remote.DeleteTemporaryIPBlock(ip); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.DeleteTemporaryIPBlock(ip)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) CreatePasteWithPrimaryToken(paste *model.Paste, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error {
	if c.IsDegraded() {
		return c.cache.CreatePasteWithPrimaryToken(paste, tokenHash, tokenPrefix, tokenSuffix, tokenEnc)
	}
	if err := c.remote.CreatePasteWithPrimaryToken(paste, tokenHash, tokenPrefix, tokenSuffix, tokenEnc); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.CreatePasteWithPrimaryToken(paste, tokenHash, tokenPrefix, tokenSuffix, tokenEnc)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) IncrementViewsAndCheckBurn(id string) (int, bool, error) {
	if c.IsDegraded() {
		return c.cache.IncrementViewsAndCheckBurn(id)
	}
	views, burned, err := c.remote.IncrementViewsAndCheckBurn(id)
	if err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.IncrementViewsAndCheckBurn(id)
		}
		return views, burned, err
	}
	c.reconcileAfterRemoteWrite()
	return views, burned, nil
}

func (c *CachedDB) DeletePaste(id string) error {
	if c.IsDegraded() {
		return c.cache.DeletePaste(id)
	}
	if err := c.remote.DeletePaste(id); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.DeletePaste(id)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) DeletePasteByToken(id, deleteTokenHash string) error {
	if c.IsDegraded() {
		return c.cache.DeletePasteByToken(id, deleteTokenHash)
	}
	if err := c.remote.DeletePasteByToken(id, deleteTokenHash); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.DeletePasteByToken(id, deleteTokenHash)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) DeleteExpiredPastes() (int64, error) {
	if c.IsDegraded() {
		return c.cache.DeleteExpiredPastes()
	}
	deleted, err := c.remote.DeleteExpiredPastes()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.DeleteExpiredPastes()
	}
	if err == nil && deleted > 0 {
		c.refreshAfterBulkWrite()
	}
	return deleted, err
}

func (c *CachedDB) DeleteBurnedPastes() (int64, error) {
	if c.IsDegraded() {
		return c.cache.DeleteBurnedPastes()
	}
	deleted, err := c.remote.DeleteBurnedPastes()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.DeleteBurnedPastes()
	}
	if err == nil && deleted > 0 {
		c.refreshAfterBulkWrite()
	}
	return deleted, err
}

func (c *CachedDB) MergeOwners(sourceOwnerID, targetOwnerID, sourcePrimaryName string, maxActive int) (int64, int64, error) {
	if c.IsDegraded() {
		ownerDB, ok := any(c.cache).(OwnerDB)
		if !ok {
			return 0, 0, fmt.Errorf("local mirror does not support owner tokens")
		}
		return ownerDB.MergeOwners(sourceOwnerID, targetOwnerID, sourcePrimaryName, maxActive)
	}
	ownerDB, ok := any(c.remote).(OwnerDB)
	if !ok {
		return 0, 0, fmt.Errorf("remote database does not support owner tokens")
	}
	resources, tokens, err := ownerDB.MergeOwners(sourceOwnerID, targetOwnerID, sourcePrimaryName, maxActive)
	if err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return any(c.cache).(OwnerDB).MergeOwners(sourceOwnerID, targetOwnerID, sourcePrimaryName, maxActive)
		}
		return 0, 0, err
	}
	if err := c.syncOnce(); err != nil {
		c.dirty.Store(true)
		log.Printf("WARN: database cache could not reconcile merged owner records")
	}
	return resources, tokens, nil
}

func (c *CachedDB) refreshAfterBulkWrite() {
	if err := c.syncOnce(); err != nil {
		c.dirty.Store(true)
		log.Printf("WARN: database cache could not reconcile a successful bulk write; bypassing the cache")
	}
}

// SeedRemoteFromSQLite copies a restored SQLite database into an empty remote
// libSQL database. A non-empty remote database is left untouched. The return
// value reports whether rows were copied. When remote is a CachedDB, a
// successful seed is immediately reconciled into its local read replica.
func SeedRemoteFromSQLite(remote DB, seedPath string) (bool, error) {
	if strings.TrimSpace(seedPath) == "" {
		return false, fmt.Errorf("restored SQLite database path is required")
	}
	var primary *SQLiteDB
	var cached *CachedDB
	switch db := remote.(type) {
	case *CachedDB:
		cached = db
		primary = db.remote
	case *SQLiteDB:
		primary = db
	default:
		return false, fmt.Errorf("restore seeding requires a libSQL database")
	}
	if !isRemoteDriver(primary.Type()) {
		return false, fmt.Errorf("restore seeding requires a remote database")
	}
	if !primary.schemaReady.Load() {
		if err := ensureSchemaDriver(primary.db.DB, primary.driver); err != nil {
			return false, fmt.Errorf("initialize remote database schema: %w", err)
		}
		primary.schemaReady.Store(true)
	}
	source, err := sql.Open("sqlite", seedPath)
	if err != nil {
		return false, fmt.Errorf("open restored SQLite database: %w", err)
	}
	defer func() { _ = source.Close() }()
	source.SetMaxOpenConns(1)
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	sourceTx, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, fmt.Errorf("begin restored SQLite snapshot: %w", err)
	}
	defer func() { _ = sourceTx.Rollback() }()
	targetTx, err := primary.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin remote restore seed: %w", err)
	}
	defer func() { _ = targetTx.Rollback() }()
	tableNames, err := listDatabaseTables(ctx, mirrorQueryAdapter{tx: targetTx, driver: primary.driver}, primary.driver)
	if err != nil {
		return false, fmt.Errorf("list remote restore tables: %w", err)
	}
	for _, table := range tableNames {
		var count int64
		if err := targetTx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quoteIdentifierForDriver(table, primary.driver)).Scan(&count); err != nil {
			return false, fmt.Errorf("check remote table %q: %w", table, err)
		}
		if strings.TrimPrefix(table, "srv_") == "owners" && count == 1 {
			var nonSystemOwners int64
			if err := targetTx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quoteIdentifierForDriver(table, primary.driver)+` WHERE id <> 'system'`).Scan(&nonSystemOwners); err != nil {
				return false, fmt.Errorf("check remote owner state: %w", err)
			}
			if nonSystemOwners == 0 {
				continue
			}
		}
		if strings.TrimPrefix(table, "srv_") == "server_state" && count == 1 {
			var otherState int64
			if err := targetTx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quoteIdentifierForDriver(table, primary.driver)+` WHERE key <> 'template_version'`).Scan(&otherState); err != nil {
				return false, fmt.Errorf("check remote server state: %w", err)
			}
			if otherState == 0 {
				continue
			}
		}
		if count != 0 {
			return false, nil
		}
	}
	for _, table := range tableNames {
		sourceTable := strings.TrimPrefix(table, "srv_")
		sourceQuoted := quoteIdentifier(sourceTable)
		sourceColumns, _, err := tableColumnsAndPrimaryKey(ctx, sqlTxQueryAdapter{tx: sourceTx, driver: "sqlite"}, sourceTable)
		if err != nil {
			return false, fmt.Errorf("inspect restored table %q: %w", sourceTable, err)
		}
		rows, err := sourceTx.QueryContext(ctx, `SELECT `+quotedColumnList(sourceColumns)+` FROM `+sourceQuoted)
		if err != nil {
			return false, fmt.Errorf("read restored table %q: %w", table, err)
		}
		columns, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			return false, fmt.Errorf("read restored columns for %q: %w", table, err)
		}
		if len(columns) == 0 {
			_ = rows.Close()
			continue
		}
		_, primaryKey, err := tableColumnsAndPrimaryKey(ctx, mirrorQueryAdapter{tx: targetTx, driver: primary.driver}, table)
		if err != nil {
			_ = rows.Close()
			return false, fmt.Errorf("inspect remote seed table %q: %w", table, err)
		}
		for rows.Next() {
			values := make([]any, len(columns))
			destinations := make([]any, len(columns))
			for i := range values {
				destinations[i] = &values[i]
			}
			if err := rows.Scan(destinations...); err != nil {
				_ = rows.Close()
				return false, fmt.Errorf("scan restored row from %q: %w", table, err)
			}
			row := make(map[string]any, len(columns))
			for index, column := range columns {
				row[column] = values[index]
			}
			if err := upsertRow(ctx, targetTx, table, columns, primaryKey, row); err != nil {
				_ = rows.Close()
				return false, fmt.Errorf("seed remote table %q: %w", table, err)
			}
		}
		if err := rows.Close(); err != nil {
			return false, fmt.Errorf("finish restored table %q: %w", table, err)
		}
	}
	if err := sourceTx.Commit(); err != nil {
		return false, fmt.Errorf("finish restored SQLite snapshot: %w", err)
	}
	if err := targetTx.Commit(); err != nil {
		return false, fmt.Errorf("commit remote restore seed: %w", err)
	}
	if cached != nil {
		if err := cached.syncOnce(); err != nil {
			cached.dirty.Store(true)
			return true, fmt.Errorf("seeded remote database but could not refresh local cache: %w", err)
		}
	}
	return true, nil
}

// ResolvePathFromConfig resolves a relative configured filesystem path against
// its owning data directory and leaves absolute or empty paths unchanged.
func ResolvePathFromConfig(path, dataDir string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dataDir, path)
}

// CachePathFromConfig resolves a relative cache database path against dataDir.
func CachePathFromConfig(path, dataDir string) string {
	return ResolvePathFromConfig(path, dataDir)
}
