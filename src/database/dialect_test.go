package database

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/microsoft/go-mssqldb/msdsn"
)

func TestPostgresRequireWithCAVerifiesChainWithoutHostnameCheck(t *testing.T) {
	now := time.Now()
	createKey := func() *ecdsa.PrivateKey {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	createCertificate := func(template, parent *x509.Certificate, publicKey any, signer *ecdsa.PrivateKey) *x509.Certificate {
		t.Helper()
		der, err := x509.CreateCertificate(rand.Reader, template, parent, publicKey, signer)
		if err != nil {
			t.Fatal(err)
		}
		certificate, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return certificate
	}
	caKey := createKey()
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test root"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	ca := createCertificate(caTemplate, caTemplate, &caKey.PublicKey, caKey)
	caPath := filepath.Join(t.TempDir(), "postgres-ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	trustedKey := createKey()
	trusted := createCertificate(&x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "different.example.test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, ca, &trustedKey.PublicKey, caKey)
	untrustedKey := createKey()
	untrustedTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "untrusted.example.test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	untrusted := createCertificate(untrustedTemplate, untrustedTemplate, &untrustedKey.PublicKey, untrustedKey)

	dsn := "host=db.example.test sslmode=require"
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyPostgresTLSFiles(cfg, dsn, RemoteTLSFiles{CA: caPath}); err != nil {
		t.Fatal(err)
	}
	if cfg.TLSConfig.VerifyConnection == nil {
		t.Fatal("sslmode=require with a separate CA must verify the certificate chain")
	}
	if err := cfg.TLSConfig.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{trusted}}); err != nil {
		t.Fatalf("trusted chain with a different hostname should pass sslmode=require: %v", err)
	}
	if err := cfg.TLSConfig.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{untrusted}}); err == nil {
		t.Fatal("untrusted certificate chain passed sslmode=require with a configured CA")
	}
}

func TestMySQLUnixSocketURLPreservesReservedCredentials(t *testing.T) {
	uri := (&url.URL{
		Scheme: "mysql+unix", Host: "localhost", User: url.UserPassword("ops:team", "p@ss:/?#"), Path: "/cairnbin",
		RawQuery: url.Values{"parseTime": {"true"}, "socket": {"/run/mysqld/mysqld.sock"}}.Encode(),
	}).String()
	cfg, err := mysqlConfig(uri, RemoteTLSFiles{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Net != "unix" || cfg.Addr != "/run/mysqld/mysqld.sock" || cfg.DBName != "cairnbin" {
		t.Fatalf("MySQL Unix-socket config = %#v", cfg)
	}
	if cfg.User != "ops:team" || cfg.Passwd != "p@ss:/?#" {
		t.Fatalf("MySQL Unix-socket credentials were changed: user=%q password=%q", cfg.User, cfg.Passwd)
	}
	if _, err := mysql.NewConnector(cfg); err != nil {
		t.Fatalf("create MySQL connector from parsed config: %v", err)
	}
}

func TestNormalizeDriver(t *testing.T) {
	tests := map[string]string{
		"sqlite3": "sqlite", "turso": "libsql", "postgres": "pgx",
		"pgsql": "pgx", "postgresql": "pgx", "mariadb": "mysql",
		"mssql": "sqlserver", "unknown": "",
	}
	for input, want := range tests {
		if got := normalizeDriver(input); got != want {
			t.Errorf("normalizeDriver(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestBindParameters(t *testing.T) {
	query := "SELECT * FROM pastes WHERE id = ? AND title = '?' AND owner_id = ?"
	tests := map[string]string{
		"pgx":       "SELECT * FROM pastes WHERE id = $1 AND title = '?' AND owner_id = $2",
		"sqlserver": "SELECT * FROM pastes WHERE id = @p1 AND title = '?' AND owner_id = @p2",
		"mysql":     query,
	}
	for driver, want := range tests {
		if got := bindParameters(query, driver); got != want {
			t.Errorf("bindParameters(%q) = %q, want %q", driver, got, want)
		}
	}
}

func TestBindParametersLeavesQuotedAndCommentedQuestionMarks(t *testing.T) {
	query := `SELECT "?", [??], ` + "`?`" + ` /* ? */ -- ?
WHERE id = ?`
	want := `SELECT "?", [??], ` + "`?`" + ` /* ? */ -- ?
WHERE id = $1`
	if got := bindParameters(query, "pgx"); got != want {
		t.Fatalf("bindParameters() = %q, want %q", got, want)
	}
}

func TestRemoteIdentifierAndSchemaAdaptation(t *testing.T) {
	query := "SELECT id FROM pastes WHERE title = '?' AND owner_id = ?"
	for _, driver := range []string{"libsql", "pgx", "mysql", "sqlserver"} {
		got := rewriteDatabaseIdentifiers(query, driver)
		if !strings.Contains(got, "FROM srv_pastes") || !strings.Contains(got, "title = '?'") {
			t.Errorf("rewriteDatabaseIdentifiers(%q) = %q", driver, got)
		}
	}
	if got := adaptSchemaStatement("CREATE TABLE IF NOT EXISTS events (id INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER)", "pgx"); !strings.Contains(got, "BIGSERIAL PRIMARY KEY") {
		t.Errorf("PostgreSQL table adaptation = %q", got)
	}
	if got := adaptSchemaStatement("CREATE TABLE IF NOT EXISTS events (id INTEGER PRIMARY KEY AUTOINCREMENT)", "sqlserver"); !strings.Contains(got, "OBJECT_ID(N'dbo.events'") || !strings.Contains(got, "IDENTITY(1,1)") {
		t.Errorf("MSSQL table adaptation = %q", got)
	}
	if got := adaptSchemaStatement("CREATE UNIQUE INDEX IF NOT EXISTS idx_events_id ON events(id)", "sqlserver"); !strings.Contains(got, "CREATE UNIQUE INDEX idx_events_id ON events(id)") {
		t.Errorf("MSSQL unique index adaptation = %q", got)
	}
}

func TestDialectUpsertAdaptation(t *testing.T) {
	query := `INSERT INTO server_state(key,value,updated_at) VALUES(?,?,CURRENT_TIMESTAMP) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=CURRENT_TIMESTAMP`
	mysql := adaptSQLDialect(query, "mysql")
	if !strings.Contains(mysql, "ON DUPLICATE KEY UPDATE") || !strings.Contains(mysql, "VALUES(value)") {
		t.Errorf("MySQL upsert = %q", mysql)
	}
	mssql := adaptSQLDialect(query, "sqlserver")
	if !strings.HasPrefix(mssql, "MERGE server_state AS target") || !strings.Contains(mssql, "WHEN MATCHED THEN UPDATE") || !strings.Contains(mssql, "WHEN NOT MATCHED THEN INSERT") {
		t.Errorf("MSSQL upsert = %q", mssql)
	}
}

func TestEncodeRawURLUserInfo(t *testing.T) {
	input := "postgresql://app:p@ss:/word?#[] %zz@db.example.test:5432/cairnbin?sslmode=require&application_name=a@b"
	got, err := EncodeRawURLUserInfo(input)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	username := parsed.User.Username()
	password, ok := parsed.User.Password()
	if !ok || username != "app" || password != "p@ss:/word?#[] %zz" {
		t.Fatalf("parsed credentials = %q / %q, present=%t", username, password, ok)
	}
	if parsed.Host != "db.example.test:5432" || parsed.Query().Get("application_name") != "a@b" {
		t.Fatalf("host/query were changed: %s?%s", parsed.Host, parsed.RawQuery)
	}
	if !HasURLPassword(input) {
		t.Fatal("raw password was not recognized")
	}
}

func TestMySQLActivePrimaryConstraintUsesExactActivePredicate(t *testing.T) {
	addColumn, uniqueIndex := mysqlActivePrimaryDDL("srv_api_tokens", "srv_idx_api_tokens_primary")
	for _, fragment := range []string{"GENERATED ALWAYS AS", "kind = 'primary'", "revoked_at IS NULL", "ELSE NULL", "STORED"} {
		if !strings.Contains(addColumn, fragment) {
			t.Errorf("generated column lacks %q: %s", fragment, addColumn)
		}
	}
	if strings.Contains(addColumn, "owner_id <> ''") {
		t.Errorf("generated column does not match the active-primary predicate: %s", addColumn)
	}
	if uniqueIndex != "CREATE UNIQUE INDEX srv_idx_api_tokens_primary ON srv_api_tokens(api_tokens_primary_owner_id)" {
		t.Fatalf("unique index = %q", uniqueIndex)
	}
}

func TestMSSQLTLSFilesUseDriverTLSConfiguration(t *testing.T) {
	cfg := msdsn.Config{Host: "db.example.test"}
	if err := configureMSSQLTLS(&cfg, "Server=db.example.test;Encrypt=False", RemoteTLSFiles{Cert: "client.pem"}); err == nil {
		t.Fatal("client certificate without a key was accepted")
	}
	withCA, err := normalizeMSSQLTLSDSN("sqlserver://db.example.test?ssl_ca=ca.pem")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(withCA)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(parsed.Query().Get("encrypt"), "true") || !strings.EqualFold(parsed.Query().Get("TrustServerCertificate"), "false") {
		t.Fatalf("CA TLS settings = %q", parsed.RawQuery)
	}
}

type mirrorExecCapture struct {
	driver string
	query  string
}

func (m *mirrorExecCapture) databaseDriver() string { return m.driver }
func (m *mirrorExecCapture) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	m.query = query
	return nil, nil
}

func TestMSSQLMirrorUpsertUsesBracketIdentifiersAndPrimaryKeyMatch(t *testing.T) {
	capture := &mirrorExecCapture{driver: "sqlserver"}
	row := map[string]any{"id": "r1", "value": "v1"}
	if err := upsertRow(context.Background(), capture, "srv_example", []string{"id", "value"}, []string{"id"}, row); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(capture.query, "MERGE [srv_example]") || !strings.Contains(capture.query, "ON target.[id] = source.[id]") || strings.Contains(capture.query, "ON  AND") {
		t.Fatalf("SQL Server mirror upsert = %q", capture.query)
	}
}

func TestRemoteMirrorIdentifierQuoting(t *testing.T) {
	if got := quoteIdentifierForDriver("srv_owner]table", "sqlserver"); got != "[srv_owner]]table]" {
		t.Fatalf("SQL Server identifier = %q", got)
	}
	if got := quoteIdentifierForDriver("srv_owner`table", "mysql"); got != "`srv_owner``table`" {
		t.Fatalf("MySQL identifier = %q", got)
	}
}

func TestRemoteTextTypesKeepLargeContentAndBoundIndexKeys(t *testing.T) {
	statement := "CREATE TABLE IF NOT EXISTS api_tokens (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, actor_ip TEXT, category TEXT, status TEXT, name TEXT, content TEXT NOT NULL DEFAULT 'text')"
	mysql := adaptSchemaStatement(statement, "mysql")
	if !strings.Contains(mysql, "id VARCHAR(191) PRIMARY KEY") || !strings.Contains(mysql, "owner_id VARCHAR(191) NOT NULL") || !strings.Contains(mysql, "actor_ip VARCHAR(191)") || !strings.Contains(mysql, "category VARCHAR(191)") || !strings.Contains(mysql, "status VARCHAR(191)") || !strings.Contains(mysql, "content TEXT NOT NULL DEFAULT (CONCAT('text'))") {
		t.Fatalf("MySQL text type adaptation = %s", mysql)
	}
	mssql := adaptSchemaStatement(statement, "sqlserver")
	if !strings.Contains(mssql, "id NVARCHAR(450) PRIMARY KEY") || !strings.Contains(mssql, "owner_id NVARCHAR(450) NOT NULL") || !strings.Contains(mssql, "actor_ip NVARCHAR(450)") || !strings.Contains(mssql, "category NVARCHAR(450)") || !strings.Contains(mssql, "status NVARCHAR(450)") || !strings.Contains(mssql, "content NVARCHAR(MAX) NOT NULL DEFAULT 'text'") {
		t.Fatalf("SQL Server text type adaptation = %s", mssql)
	}
}

func TestMSSQLLimitAndBatchDeleteAdaptation(t *testing.T) {
	args := []any{"owner", 25, 50}
	query, adaptedArgs := rewriteDatabaseQuery("SELECT id FROM pastes WHERE owner_id=? ORDER BY created_at DESC LIMIT ? OFFSET ?", "sqlserver", args)
	if !strings.HasSuffix(query, "ORDER BY created_at DESC OFFSET @p2 ROWS FETCH NEXT @p3 ROWS ONLY") {
		t.Fatalf("SQL Server pagination query = %q", query)
	}
	if len(adaptedArgs) != 3 || adaptedArgs[1] != 50 || adaptedArgs[2] != 25 {
		t.Fatalf("pagination arguments = %#v", adaptedArgs)
	}
	deleteQuery := adaptSQLDialect("DELETE FROM pastes WHERE rowid IN (SELECT rowid FROM pastes WHERE expires_at <= ? LIMIT 500)", "sqlserver")
	if deleteQuery != "DELETE TOP (500) FROM pastes WHERE expires_at <= ?" {
		t.Fatalf("SQL Server batch delete = %q", deleteQuery)
	}
	if got := adaptSQLDialect("DELETE FROM pastes WHERE rowid IN (SELECT rowid FROM pastes WHERE expires_at <= ? LIMIT 500)", "mysql"); got != "DELETE FROM pastes WHERE expires_at <= ? LIMIT 500" {
		t.Fatalf("MySQL batch delete = %q", got)
	}
	if got := adaptSQLDialect("DELETE FROM pastes WHERE rowid IN (SELECT rowid FROM pastes WHERE expires_at <= ? LIMIT 500)", "pgx"); !strings.Contains(got, "ctid IN (SELECT ctid FROM pastes WHERE expires_at <= ? LIMIT 500)") {
		t.Fatalf("PostgreSQL batch delete = %q", got)
	}
}

func TestPostgresBooleanArgumentsMatchIntegerSchemaColumns(t *testing.T) {
	input := []any{true, false, "unchanged"}
	_, adapted := rewriteDatabaseQuery("UPDATE pastes SET is_link = ? WHERE id = ?", "postgres", input)
	if len(adapted) != 3 || adapted[0] != int64(1) || adapted[1] != int64(0) || adapted[2] != "unchanged" {
		t.Fatalf("PostgreSQL arguments = %#v", adapted)
	}
	if input[0] != true || input[1] != false {
		t.Fatalf("PostgreSQL argument adaptation mutated its input: %#v", input)
	}
	_, otherDriver := rewriteDatabaseQuery("UPDATE pastes SET is_link = ?", "mysql", []any{true})
	if value, ok := otherDriver[0].(bool); !ok || !value {
		t.Fatalf("MySQL boolean argument = %#v, want true bool", otherDriver[0])
	}
}

func TestMSSQLSchemaAdaptationIsIdempotentForDateTime(t *testing.T) {
	statement := "CREATE TABLE events (created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)"
	first := adaptSQLDialect(statement, "sqlserver")
	second := adaptSQLDialect(first, "sqlserver")
	if first != second || !strings.Contains(first, "created_at DATETIME2") {
		t.Fatalf("SQL Server datetime adaptation changed on repeat: first=%q second=%q", first, second)
	}
}

func TestMSSQLPGPMetadataUsesBitBoolean(t *testing.T) {
	ddl := adaptSchemaStatement(`CREATE TABLE IF NOT EXISTS security_pgp_key_metadata (id INTEGER PRIMARY KEY, revoked BOOLEAN NOT NULL DEFAULT FALSE)`, "sqlserver")
	if !strings.Contains(ddl, "dbo.srv_security_pgp_key_metadata") || !strings.Contains(ddl, "revoked BIT NOT NULL DEFAULT 0") {
		t.Fatalf("PGP metadata DDL = %q", ddl)
	}
	update := adaptSQLDialect(`UPDATE security_pgp_key_metadata SET revoked = FALSE WHERE id = 1`, "sqlserver")
	if !strings.Contains(update, "revoked = 0") {
		t.Fatalf("PGP metadata update = %q", update)
	}
	query := adaptSQLDialect(`SELECT 'FALSE BOOLEAN' AS value, TRUE AS enabled`, "sqlserver")
	if !strings.Contains(query, `'FALSE BOOLEAN'`) || !strings.Contains(query, "1 AS enabled") {
		t.Fatalf("quoted boolean text was changed: %q", query)
	}
}

func TestPostgresLegacyPGPMetadataConvertsIntegerOrBooleanRevocation(t *testing.T) {
	got := legacySecurityKeypairRevokedExpression("pgx")
	want := `CASE WHEN lower(CAST(revoked AS TEXT)) IN ('1', 'true', 't') THEN TRUE ELSE FALSE END`
	if got != want {
		t.Fatalf("legacy PostgreSQL revocation expression = %q, want %q", got, want)
	}
}

func TestMySQLLikeEscapeLiteralIsValid(t *testing.T) {
	got := adaptSQLDialect(`SELECT id FROM pastes WHERE content LIKE ? ESCAPE '\'`, "mysql")
	if !strings.Contains(got, `ESCAPE '\\'`) {
		t.Fatalf("MySQL LIKE escape clause = %q", got)
	}
}

func TestMSSQLSubstringAdaptationPreservesSQLiteForms(t *testing.T) {
	got := adaptSQLDialect(`SELECT substr(key, -15), substr(key, 1, length(key) - 6) FROM app_secrets`, "sqlserver")
	if !strings.Contains(got, `RIGHT(key, 15)`) || !strings.Contains(got, `SUBSTRING(key, 1, LEN(key) - 6)`) {
		t.Fatalf("SQL Server substring adaptation = %q", got)
	}
}

func TestRemoteDateFunctionAdaptationHandlesNestedExpressions(t *testing.T) {
	query := `SELECT date(token_last_used), date(COALESCE(disclosed_at, updated_at)) FROM security_reports`
	for _, driver := range []string{"pgx", "sqlserver"} {
		got := adaptSQLDialect(query, driver)
		if strings.Contains(strings.ToLower(got), "date(") || !strings.Contains(got, "CAST(COALESCE(disclosed_at, updated_at) AS DATE)") {
			t.Errorf("%s date adaptation = %q", driver, got)
		}
	}
}
