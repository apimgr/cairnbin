package database

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/apimgr/cairnbin/src/dbconfig"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
)

var mysqlTLSConfigID atomic.Uint64

// RemoteTLSFiles is the shared database TLS file configuration.
type RemoteTLSFiles = dbconfig.RemoteTLSFiles

func newRemoteSQLDB(driver, dsn string, pool PoolConfig, tlsFiles RemoteTLSFiles) (*SQLiteDB, error) {
	return newRemoteSQLDBAndResetCache(driver, dsn, pool, tlsFiles, nil)
}

func newRemoteSQLDBAndResetCache(driver, dsn string, pool PoolConfig, tlsFiles RemoteTLSFiles, clearCache func(context.Context) error) (*SQLiteDB, error) {
	driver = normalizeDriver(driver)
	if driver != "pgx" && driver != "mysql" && driver != "sqlserver" {
		return nil, fmt.Errorf("unsupported remote database driver %q", driver)
	}
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("database connection string is required")
	}
	dsn, err := EncodeRawURLUserInfo(dsn)
	if err != nil {
		return nil, err
	}
	if err := validateTLSFiles(dsn, driver, tlsFiles); err != nil {
		return nil, err
	}
	if err := validateRemoteTLS(dsn, driver); err != nil {
		return nil, err
	}
	var handle *sql.DB
	switch driver {
	case "pgx":
		dsn, err = normalizePostgresTLSDSN(dsn, tlsFiles)
		var cfg *pgx.ConnConfig
		if err == nil {
			cfg, err = pgx.ParseConfig(dsn)
		}
		if err == nil {
			if err = applyPostgresTLSFiles(cfg, dsn, tlsFiles); err != nil {
				break
			}
			handle = stdlib.OpenDB(*cfg)
		}
	case "mysql":
		var cfg *mysql.Config
		cfg, err = mysqlConfig(dsn, tlsFiles)
		if err == nil {
			connector, connectorErr := mysql.NewConnector(cfg)
			if connectorErr != nil {
				err = connectorErr
			} else {
				handle = sql.OpenDB(connector)
			}
		}
	case "sqlserver":
		if strings.HasPrefix(strings.ToLower(dsn), "mssql://") {
			dsn = "sqlserver://" + dsn[len("mssql://"):]
		}
		dsn, err = normalizeMSSQLTLSDSN(dsn)
		if err != nil {
			break
		}
		var cfg msdsn.Config
		cfg, err = msdsn.Parse(dsn)
		if err == nil {
			err = configureMSSQLTLS(&cfg, dsn, tlsFiles)
		}
		if err == nil {
			handle = sql.OpenDB(mssql.NewConnectorConfig(cfg))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("parse %s database connection string", driver)
	}
	if pool.MaxOpen <= 0 {
		pool = DefaultPool()
	}
	handle.SetMaxOpenConns(pool.MaxOpen)
	handle.SetMaxIdleConns(pool.MaxIdle)
	handle.SetConnMaxLifetime(pool.MaxLifetime)
	handle.SetConnMaxIdleTime(pool.MaxIdleTime)
	wrapped := &instrumentedSQLDB{DB: handle, driver: driver}
	store := &SQLiteDB{db: wrapped, readDB: wrapped, driver: driver}
	wrapped.anomaly = &store.databaseAnomaly
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = handle.PingContext(ctx)
	cancel()
	if err != nil {
		store.setSchemaError(fmt.Errorf("database connection check failed"))
		return store, fmt.Errorf("database connection check failed")
	}
	if err := ensureSchemaDriverAndResetCache(handle, driver, clearCache); err != nil {
		store.setSchemaError(err)
		return store, err
	}
	store.schemaReady.Store(true)
	store.startActivityFlusher()
	return store, nil
}

func validateTLSFiles(dsn, driver string, files RemoteTLSFiles) error {
	if (files.Cert == "") != (files.Key == "") {
		return errors.New("db.ssl_cert and db.ssl_key must be configured together")
	}
	if files.CA == "" && files.Cert == "" {
		return nil
	}
	driver = normalizeDriver(driver)
	disabled := false
	switch driver {
	case "pgx":
		disabled = postgresSSLMode(dsn) == "disable"
	case "mysql":
		disabled = regexp.MustCompile(`(?i)(?:^|[?&;])(?:tls|ssl)=?(?:false|disable|disabled)(?:[&;]|$)`).MatchString(dsn)
	case "sqlserver":
		disabled = regexp.MustCompile(`(?i)(?:^|[?;&])encrypt\s*=\s*(?:false|no|0|disable|disabled)(?:[&;]|$)`).MatchString(dsn)
	}
	if disabled {
		return errors.New("db.sslmode=disable cannot be combined with db.ssl_ca, db.ssl_cert, or db.ssl_key")
	}
	return nil
}

// EncodeRawURLUserInfo delegates to the shared database connection parser.
func EncodeRawURLUserInfo(raw string) (string, error) {
	return dbconfig.EncodeRawURLUserInfo(raw)
}

// HasURLPassword reports whether the connection URL has a password component.
func HasURLPassword(raw string) bool {
	return dbconfig.HasURLPassword(raw)
}

func configureMSSQLTLS(cfg *msdsn.Config, dsn string, files RemoteTLSFiles) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return errors.New("invalid SQL Server URL")
	}
	query := u.Query()
	caFile, certFile, keyFile := query.Get("ssl_ca"), query.Get("ssl_cert"), query.Get("ssl_key")
	if caFile == "" {
		caFile = query.Get("sslrootcert")
	}
	if certFile == "" {
		certFile = query.Get("sslcert")
	}
	if keyFile == "" {
		keyFile = query.Get("sslkey")
	}
	if caFile == "" {
		caFile = files.CA
	}
	if certFile == "" && keyFile == "" {
		certFile, keyFile = files.Cert, files.Key
	}
	if caFile == "" && certFile == "" && keyFile == "" {
		return nil
	}
	serverName := u.Hostname()
	if serverName == "" {
		serverName = cfg.Host
	}
	trustServerCertificate := caFile == ""
	if query.Get("TrustServerCertificate") != "" {
		trustServerCertificate = strings.EqualFold(query.Get("TrustServerCertificate"), "true")
	} else if match := regexp.MustCompile(`(?i)(?:^|;)trustservercertificate\s*=\s*(true|false)(?:;|$)`).FindStringSubmatch(dsn); len(match) == 2 {
		trustServerCertificate = strings.EqualFold(match[1], "true")
	}
	tlsConfig := &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12, DynamicRecordSizingDisabled: true, InsecureSkipVerify: trustServerCertificate}
	if caFile != "" {
		contents, err := os.ReadFile(filepath.Clean(caFile))
		if err != nil {
			return errors.New("cannot read db.ssl_ca certificate file")
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(contents) {
			return errors.New("db.ssl_ca does not contain a valid certificate")
		}
		tlsConfig.RootCAs = roots
	}
	if certFile != "" || keyFile != "" {
		if certFile == "" || keyFile == "" {
			return errors.New("db.ssl_cert and db.ssl_key must be configured together")
		}
		certificate, err := tls.LoadX509KeyPair(filepath.Clean(certFile), filepath.Clean(keyFile))
		if err != nil {
			return errors.New("cannot load db.ssl_cert and db.ssl_key")
		}
		tlsConfig.Certificates = []tls.Certificate{certificate}
	}
	cfg.TLSConfig = tlsConfig
	cfg.Encryption = msdsn.EncryptionRequired
	return nil
}

func applyPostgresTLSFiles(cfg *pgx.ConnConfig, dsn string, files RemoteTLSFiles) error {
	if (files.Cert == "") != (files.Key == "") {
		return errors.New("db.ssl_cert and db.ssl_key must be configured together")
	}
	dsnCA, dsnCert, dsnKey := libPQValue(dsn, "sslrootcert", "ssl_ca"), libPQValue(dsn, "sslcert", "ssl_cert"), libPQValue(dsn, "sslkey", "ssl_key")
	if strings.Contains(dsn, "://") {
		if parsed, err := url.Parse(dsn); err == nil {
			query := parsed.Query()
			if query.Get("sslrootcert") != "" {
				dsnCA = query.Get("sslrootcert")
			} else if query.Get("ssl_ca") != "" {
				dsnCA = query.Get("ssl_ca")
			}
			if query.Get("sslcert") != "" {
				dsnCert = query.Get("sslcert")
			} else if query.Get("ssl_cert") != "" {
				dsnCert = query.Get("ssl_cert")
			}
			if query.Get("sslkey") != "" {
				dsnKey = query.Get("sslkey")
			} else if query.Get("ssl_key") != "" {
				dsnKey = query.Get("ssl_key")
			}
		}
	}
	if dsnCA != "" {
		files.CA = ""
	}
	if dsnCert != "" || dsnKey != "" {
		files.Cert, files.Key = "", ""
	}
	if files.CA == "" && files.Cert == "" && files.Key == "" {
		return nil
	}
	mode := postgresSSLMode(dsn)
	if mode == "" {
		if files.CA != "" {
			mode = "verify-full"
		} else {
			mode = "require"
		}
	}
	tlsConfig := cfg.TLSConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	}
	if mode == "require" || mode == "prefer" || mode == "allow" {
		tlsConfig.InsecureSkipVerify = true
	}
	if files.CA != "" {
		contents, err := os.ReadFile(filepath.Clean(files.CA))
		if err != nil {
			return errors.New("cannot read db.ssl_ca certificate file")
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(contents) {
			return errors.New("db.ssl_ca does not contain a valid certificate")
		}
		tlsConfig.RootCAs = roots
		if mode == "require" {
			previousVerifyConnection := tlsConfig.VerifyConnection
			tlsConfig.VerifyConnection = func(state tls.ConnectionState) error {
				if previousVerifyConnection != nil {
					if err := previousVerifyConnection(state); err != nil {
						return err
					}
				}
				if len(state.PeerCertificates) == 0 {
					return errors.New("PostgreSQL server did not present a certificate")
				}
				intermediates := x509.NewCertPool()
				for _, certificate := range state.PeerCertificates[1:] {
					intermediates.AddCert(certificate)
				}
				_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{
					Roots: roots, Intermediates: intermediates,
					KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
				})
				return err
			}
		}
	}
	if mode == "require" && files.CA == "" {
		tlsConfig.InsecureSkipVerify = true
	}
	if files.Cert != "" {
		certificate, err := tls.LoadX509KeyPair(filepath.Clean(files.Cert), filepath.Clean(files.Key))
		if err != nil {
			return errors.New("cannot load db.ssl_cert and db.ssl_key")
		}
		tlsConfig.Certificates = []tls.Certificate{certificate}
	}
	cfg.TLSConfig = tlsConfig
	return nil
}

func postgresSSLMode(dsn string) string {
	if strings.Contains(dsn, "://") {
		if parsed, err := url.Parse(dsn); err == nil {
			return strings.ToLower(parsed.Query().Get("sslmode"))
		}
	}
	return strings.ToLower(libPQValue(dsn, "sslmode"))
}

func hasPostgresTLSOption(dsn string, keys ...string) bool {
	if strings.Contains(dsn, "://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			return false
		}
		query := parsed.Query()
		for _, key := range keys {
			if query.Get(key) != "" {
				return true
			}
		}
		return false
	}
	return libPQValue(dsn, keys...) != ""
}

func normalizeMSSQLTLSDSN(dsn string) (string, error) {
	if strings.Contains(dsn, "://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return "", errors.New("invalid SQL Server URL")
		}
		query := u.Query()
		if query.Get("encrypt") == "" {
			if query.Get("ssl_ca") != "" || query.Get("sslrootcert") != "" || query.Get("ssl_cert") != "" || query.Get("sslcert") != "" {
				query.Set("encrypt", "true")
				query.Set("TrustServerCertificate", strconv.FormatBool(query.Get("ssl_ca") == "" && query.Get("sslrootcert") == ""))
			} else {
				query.Set("encrypt", "disable")
			}
		} else if strings.EqualFold(query.Get("encrypt"), "true") && query.Get("TrustServerCertificate") == "" {
			query.Set("TrustServerCertificate", "true")
		}
		u.RawQuery = query.Encode()
		return u.String(), nil
	}
	if !regexp.MustCompile(`(?i)(^|;)encrypt\s*=`).MatchString(dsn) {
		dsn += ";Encrypt=False"
	} else if regexp.MustCompile(`(?i)(^|;)encrypt\s*=\s*true(?:;|$)`).MatchString(dsn) && !regexp.MustCompile(`(?i)(^|;)trustservercertificate\s*=`).MatchString(dsn) {
		dsn += ";TrustServerCertificate=True"
	}
	return dsn, nil
}

func normalizePostgresTLSDSN(dsn string, files ...RemoteTLSFiles) (string, error) {
	var configured RemoteTLSFiles
	if len(files) > 0 {
		configured = files[0]
	}
	if strings.Contains(dsn, "://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return "", errors.New("invalid PostgreSQL URL")
		}
		query := u.Query()
		mode := strings.ToLower(query.Get("sslmode"))
		if mode == "allow" {
			query.Set("sslmode", "prefer")
			mode = "prefer"
		}
		if mode == "" {
			switch {
			case query.Get("sslrootcert") != "" || query.Get("ssl_ca") != "" || configured.CA != "" && !hasPostgresTLSOption(dsn, "sslrootcert", "ssl_ca"):
				query.Set("sslmode", "verify-full")
			case query.Get("sslcert") != "" || query.Get("ssl_cert") != "" || configured.Cert != "" && !hasPostgresTLSOption(dsn, "sslcert", "ssl_cert"):
				query.Set("sslmode", "require")
			default:
				query.Set("sslmode", "disable")
			}
		}
		u.RawQuery = query.Encode()
		return u.String(), nil
	}
	if !regexp.MustCompile(`(?i)(^|\s)sslmode\s*=`).MatchString(dsn) {
		switch {
		case regexp.MustCompile(`(?i)(^|\s)(sslrootcert|ssl_ca)\s*=`).MatchString(dsn), configured.CA != "" && !hasPostgresTLSOption(dsn, "sslrootcert", "ssl_ca"):
			dsn += " sslmode=verify-full"
		case regexp.MustCompile(`(?i)(^|\s)(sslcert|ssl_cert)\s*=`).MatchString(dsn), configured.Cert != "" && !hasPostgresTLSOption(dsn, "sslcert", "ssl_cert"):
			dsn += " sslmode=require"
		default:
			dsn += " sslmode=disable"
		}
	}
	return dsn, nil
}

func validateRemoteTLS(dsn, driver string) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return errors.New("invalid database connection string")
	}
	if u.Scheme == "" {
		switch normalizeDriver(driver) {
		case "pgx":
			cert, key := libPQValue(dsn, "sslcert", "ssl_cert"), libPQValue(dsn, "sslkey", "ssl_key")
			if (cert == "") != (key == "") {
				return errors.New("db.ssl_cert and db.ssl_key must be configured together")
			}
			if strings.EqualFold(libPQValue(dsn, "sslmode"), "disable") && (libPQValue(dsn, "sslrootcert", "ssl_ca") != "" || cert != "") {
				return errors.New("db.sslmode=disable cannot be combined with db.ssl_ca, db.ssl_cert, or db.ssl_key")
			}
		case "sqlserver":
			cert, key := adoValue(dsn, "ssl_cert"), adoValue(dsn, "ssl_key")
			if (cert == "") != (key == "") {
				return errors.New("db.ssl_cert and db.ssl_key must be configured together")
			}
			if strings.EqualFold(adoValue(dsn, "Encrypt"), "false") && (adoValue(dsn, "ssl_ca") != "" || cert != "") {
				return errors.New("db.sslmode=disable cannot be combined with db.ssl_ca, db.ssl_cert, or db.ssl_key")
			}
		}
		return nil
	}
	query := u.Query()
	cert, key := query.Get("ssl_cert"), query.Get("ssl_key")
	if normalizeDriver(driver) == "pgx" {
		if cert == "" {
			cert = query.Get("sslcert")
		}
		if key == "" {
			key = query.Get("sslkey")
		}
	}
	if (cert == "") != (key == "") {
		return errors.New("db.ssl_cert and db.ssl_key must be configured together")
	}
	mode := strings.ToLower(query.Get("sslmode"))
	if normalizeDriver(driver) == "mysql" {
		mode = strings.ToLower(query.Get("tls"))
		if mode == "" {
			mode = strings.ToLower(query.Get("ssl"))
		}
	}
	if normalizeDriver(driver) == "sqlserver" {
		mode = strings.ToLower(query.Get("encrypt"))
	}
	if (mode == "disable" || mode == "false") && (query.Get("ssl_ca") != "" || query.Get("sslrootcert") != "" || cert != "") {
		return errors.New("db.sslmode=disable cannot be combined with db.ssl_ca, db.ssl_cert, or db.ssl_key")
	}
	return nil
}

func libPQValue(dsn string, keys ...string) string {
	for _, key := range keys {
		pattern := regexp.MustCompile(`(?i)(?:^|\s)` + regexp.QuoteMeta(key) + `\s*=\s*(?:'([^']*)'|([^\s]+))`)
		if match := pattern.FindStringSubmatch(dsn); len(match) == 3 {
			if match[1] != "" {
				return match[1]
			}
			return match[2]
		}
	}
	return ""
}

func adoValue(dsn, key string) string {
	pattern := regexp.MustCompile(`(?i)(?:^|;)\s*` + regexp.QuoteMeta(key) + `\s*=\s*(?:\{([^}]*)\}|([^;]*))`)
	if match := pattern.FindStringSubmatch(dsn); len(match) == 3 {
		if match[1] != "" {
			return match[1]
		}
		return strings.TrimSpace(match[2])
	}
	return ""
}

func mysqlConfig(dsn string, files RemoteTLSFiles) (*mysql.Config, error) {
	if !strings.Contains(dsn, "://") {
		cfg, err := mysql.ParseDSN(dsn)
		if err != nil {
			return nil, err
		}
		if err := configureMySQLTLS(cfg, "", files.CA, files.Cert, files.Key); err != nil {
			return nil, err
		}
		return cfg, nil
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "mysql" && u.Scheme != "mariadb" && u.Scheme != "mysql+unix" {
		return nil, errors.New("invalid MySQL URL")
	}
	cfg := mysql.NewConfig()
	cfg.Net = "tcp"
	cfg.Addr = u.Host
	if u.Scheme == "mysql+unix" {
		cfg.Net = "unix"
		cfg.Addr = u.Query().Get("socket")
		if cfg.Addr == "" || !filepath.IsAbs(cfg.Addr) {
			return nil, errors.New("invalid MySQL Unix socket path")
		}
	}
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	if u.User != nil {
		cfg.User = u.User.Username()
		cfg.Passwd, _ = u.User.Password()
	}
	cfg.ParseTime = true
	var tlsMode, caFile, certFile, keyFile string
	for key, values := range u.Query() {
		if len(values) != 1 {
			return nil, fmt.Errorf("invalid MySQL URL parameter %q", key)
		}
		value := values[0]
		switch strings.ToLower(key) {
		case "tls":
			switch strings.ToLower(value) {
			case "true", "required", "require":
				tlsMode = "skip-verify"
			case "false", "disabled", "disable":
				tlsMode = "false"
			default:
				tlsMode = value
			}
		case "ssl":
			switch strings.ToLower(value) {
			case "false", "disabled", "disable":
				tlsMode = "false"
			case "optional", "preferred", "prefer":
				tlsMode = "preferred"
			case "true", "required", "require":
				tlsMode = "skip-verify"
			default:
				return nil, fmt.Errorf("invalid MySQL TLS option %q", key)
			}
		case "sslmode":
			switch strings.ToLower(value) {
			case "disable":
				tlsMode = "false"
			case "prefer":
				tlsMode = "preferred"
			case "require":
				tlsMode = "skip-verify"
			case "verify-full", "verify-ca":
				tlsMode = "verify-full"
			default:
				return nil, fmt.Errorf("invalid MySQL TLS mode")
			}
		case "parsetime":
			cfg.ParseTime = strings.EqualFold(value, "true")
		case "ssl_ca":
			caFile = value
		case "ssl_cert":
			certFile = value
		case "ssl_key":
			keyFile = value
		case "socket":
			if u.Scheme != "mysql+unix" {
				return nil, errors.New("invalid MySQL URL parameter \"socket\"")
			}
		default:
			cfg.Params[key] = value
		}
	}
	if caFile == "" {
		caFile = files.CA
	}
	if certFile == "" && keyFile == "" {
		certFile, keyFile = files.Cert, files.Key
	}
	if tlsMode == "" {
		if caFile != "" {
			tlsMode = "verify-full"
		} else if certFile != "" {
			tlsMode = "require"
		}
	}
	if err := configureMySQLTLS(cfg, tlsMode, caFile, certFile, keyFile); err != nil {
		return nil, err
	}
	return cfg, nil
}

func configureMySQLTLS(cfg *mysql.Config, mode, caFile, certFile, keyFile string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "", "false", "preferred", "skip-verify", "require", "true", "verify-full":
	default:
		return errors.New("invalid MySQL TLS mode")
	}
	filesPresent := caFile != "" || certFile != "" || keyFile != ""
	if (certFile == "") != (keyFile == "") {
		return errors.New("db.ssl_cert and db.ssl_key must be configured together")
	}
	if mode == "false" && filesPresent {
		return errors.New("db.sslmode=disable cannot be combined with db.ssl_ca, db.ssl_cert, or db.ssl_key")
	}
	if mode == "" && !filesPresent || mode == "false" {
		return nil
	}
	if mode == "preferred" {
		cfg.TLSConfig = "preferred"
		return nil
	}
	tlsConfig := &tls.Config{ServerName: cfg.Addr, InsecureSkipVerify: mode == "skip-verify" || mode == "require"}
	if host, _, err := net.SplitHostPort(cfg.Addr); err == nil {
		tlsConfig.ServerName = host
	}
	if caFile != "" {
		contents, err := os.ReadFile(filepath.Clean(caFile))
		if err != nil {
			return errors.New("cannot read db.ssl_ca certificate file")
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(contents) {
			return errors.New("db.ssl_ca does not contain a valid certificate")
		}
		tlsConfig.RootCAs = roots
	}
	if certFile != "" {
		certificate, err := tls.LoadX509KeyPair(filepath.Clean(certFile), filepath.Clean(keyFile))
		if err != nil {
			return errors.New("cannot load db.ssl_cert and db.ssl_key")
		}
		tlsConfig.Certificates = []tls.Certificate{certificate}
	}
	name := fmt.Sprintf("cairnbin-db-%d", mysqlTLSConfigID.Add(1))
	if err := mysql.RegisterTLSConfig(name, tlsConfig); err != nil {
		return errors.New("cannot configure MySQL TLS")
	}
	cfg.TLSConfig = name
	return nil
}

func isCriticalRemoteDatabaseError(err error, driver string) bool {
	switch normalizeDriver(driver) {
	case "pgx":
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			return strings.HasPrefix(pgErr.Code, "XX") || strings.HasPrefix(pgErr.Code, "58")
		}
	case "mysql":
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) {
			switch mysqlErr.Number {
			case 1030, 1194, 1195:
				return true
			}
		}
	case "sqlserver":
		var sqlErr mssql.Error
		if errors.As(err, &sqlErr) {
			switch sqlErr.Number {
			case 823, 824, 825:
				return true
			}
		}
	}
	return false
}

func isAlreadyExists(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42701"
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1060
	}
	var sqlErr mssql.Error
	if errors.As(err, &sqlErr) {
		return sqlErr.Number == 2705
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		return coded.Code() == 1 && strings.Contains(strings.ToLower(err.Error()), "duplicate column name")
	}
	return false
}
