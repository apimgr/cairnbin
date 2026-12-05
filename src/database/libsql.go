package database

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/tursodatabase/libsql-client-go/libsql"
	// libSQL/Turso remote driver, registered as "libsql" (AI.md PART 3).
	// Pure Go and remote-only, so it never pulls in cgo.
)

// validateLibSQL rejects a libsql configuration with no server URL. libSQL is
// remote-only, so there is no local path to fall back to.
func validateLibSQL(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return fmt.Errorf("libsql driver requires url: use libsql://host or https://host with the token field")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("libsql URL is invalid")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "libsql", "https", "http":
	default:
		return fmt.Errorf("server.database.url: libsql URL scheme must be libsql://, https://, or restricted http://")
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("server.database.url: libsql URL requires a host")
	}
	for key := range parsed.Query() {
		switch strings.ToLower(key) {
		case "token", "authtoken", "auth_token", "jwt", "tls":
			return fmt.Errorf("libsql URL contains a forbidden query parameter %q; configure credentials separately", key)
		}
	}
	if err := validateLibSQLHTTPURL(rawURL); err != nil {
		return err
	}
	return nil
}

func validateLibSQLHTTPURL(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("server.database.url: invalid connection URL")
	}
	if !strings.EqualFold(parsed.Scheme, "http") {
		return nil
	}
	host := parsed.Hostname()
	if host == "" {
		return fmt.Errorf("server.database.url: http:// requires a loopback or private-network host")
	}
	allowed := func(ip net.IP) bool { return ip != nil && (ip.IsLoopback() || ip.IsPrivate()) }
	if ip := net.ParseIP(host); ip != nil {
		if allowed(ip) {
			return nil
		}
		return fmt.Errorf("server.database.url: http:// is allowed only for loopback or private-network hosts")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return fmt.Errorf("server.database.url: http:// host must resolve only to loopback or private-network addresses")
	}
	for _, address := range addresses {
		if !allowed(address.IP) {
			return fmt.Errorf("server.database.url: http:// host must resolve only to loopback or private-network addresses")
		}
	}
	return nil
}

func openLibSQL(urlValue, token string) (*sql.DB, error) {
	var opts []libsql.Option
	if token != "" {
		opts = append(opts, libsql.WithAuthToken(token))
	}
	connector, err := libsql.NewConnector(urlValue, opts...)
	if err != nil {
		return nil, fmt.Errorf("open libsql connector: invalid connection configuration")
	}
	return sql.OpenDB(connector), nil
}

// newLibSQLDB opens a remote libSQL/Turso database and ensures the schema. The
// schema and every query in this package are portable SQLite dialect, so the
// same SQLiteDB wrapper serves both drivers.
func newLibSQLDB(url, token string, pool PoolConfig) (*SQLiteDB, error) {
	if err := validateLibSQL(url); err != nil {
		return nil, err
	}

	db, err := openLibSQL(url, token)
	if err != nil {
		return nil, fmt.Errorf("open libsql: %w", err)
	}

	// Connection pool settings (PART 10), from server.database.pool. Remote
	// deployments are the case the larger sizing rows exist for.
	if pool.MaxOpen <= 0 {
		pool = DefaultPool()
	}
	db.SetMaxOpenConns(pool.MaxOpen)
	db.SetMaxIdleConns(pool.MaxIdle)
	db.SetConnMaxLifetime(pool.MaxLifetime)
	db.SetConnMaxIdleTime(pool.MaxIdleTime)

	handle := &instrumentedSQLDB{DB: db, driver: "libsql"}
	store := &SQLiteDB{db: handle, readDB: handle, driver: "libsql"}
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = db.PingContext(checkCtx)
	checkCancel()
	if err != nil {
		return store, fmt.Errorf("database connection check: %w", err)
	}
	if err := ensureSchemaDriver(db, "libsql"); err != nil {
		store.setSchemaError(err)
		return store, err
	}
	store.schemaReady.Store(true)
	return store, nil
}

func newLibSQLDBUninitialized(url, token string, pool PoolConfig) (*SQLiteDB, error) {
	if err := validateLibSQL(url); err != nil {
		return nil, err
	}
	db, err := openLibSQL(url, token)
	if err != nil {
		return nil, fmt.Errorf("open libsql: %w", err)
	}
	if pool.MaxOpen <= 0 {
		pool = DefaultPool()
	}
	db.SetMaxOpenConns(pool.MaxOpen)
	db.SetMaxIdleConns(pool.MaxIdle)
	db.SetConnMaxLifetime(pool.MaxLifetime)
	db.SetConnMaxIdleTime(pool.MaxIdleTime)
	handle := &instrumentedSQLDB{DB: db, driver: "libsql"}
	return &SQLiteDB{db: handle, readDB: handle, driver: "libsql"}, nil
}
