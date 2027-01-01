// authorize.go implements the sensitive-operation authorization gate for the
// --maintenance setup, restore, and mode subcommands (AI.md "Sensitive
// Operations"): these commands can damage or take over the server, so the
// caller must prove authority (first-run, root, or service user + operator
// password) before the operation runs.
package maintenance

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	// Registers the pure-Go "sqlite" driver for the read-only emptiness check.
	_ "modernc.org/sqlite"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
)

// AuthOptions carries the inputs needed to authorize a sensitive maintenance
// operation. All paths come from the caller so the package stays path-agnostic.
type AuthOptions struct {
	// ConfigDir holds server.yml; the operator token (server.token) is read from it.
	ConfigDir string
	DataDir   string
	// DBPath is the SQLite database used for the first-run emptiness check.
	// Overridden by database.path from server.yml when that is set.
	DBPath string
	// LogDir receives audit.log entries for completed sensitive operations.
	LogDir string
	// ServiceUser is the dedicated system account name (the project name).
	ServiceUser string
	// WasRoot preserves root authorization after path preparation drops privileges.
	WasRoot bool
}

// authorizer resolves the state needed by the authorization flows. The
// function fields are seams so unit tests can inject deterministic values.
type authorizer struct {
	opts   AuthOptions
	cfg    *config.Config
	stdin  io.Reader
	stderr io.Writer

	isRootFn      func() bool
	currentUserFn func() (string, error)
	dbEmptyFn     func(string) (bool, error)
}

// newAuthorizer loads server.yml (best-effort — config.Load returns usable
// defaults on error, matching the "backup test" pattern in main.go) and wires
// the default OS-backed detection functions.
func newAuthorizer(opts AuthOptions) *authorizer {
	cfg, _ := config.LoadFile(filepath.Join(opts.ConfigDir, "server.yml"))
	return &authorizer{
		opts:          opts,
		cfg:           cfg,
		stdin:         os.Stdin,
		stderr:        os.Stderr,
		isRootFn:      func() bool { return opts.WasRoot || isRoot() },
		currentUserFn: currentUsername,
		dbEmptyFn:     databaseEmpty,
	}
}

// AuthorizeSetup permits incomplete first-run initialization or root-only
// read-only recovery guidance. Root confirmation is needed only to create a
// missing server.yml.
func AuthorizeSetup(opts AuthOptions) error {
	return newAuthorizer(opts).authorizeSetup()
}

// AuthorizeRestore enforces the restore gate (AI.md sensitive-operation flow):
// allowed on first-run (empty database), as root (with confirmation), or as
// the service user with the operator token; everyone else is rejected.
func AuthorizeRestore(opts AuthOptions) error {
	return newAuthorizer(opts).authorizeRestore()
}

// AuthorizeMode enforces the mode-change gate (AI.md sensitive-operation
// flow): allowed as root (with a security warning) or as the service user
// with the operator token; everyone else is rejected.
func AuthorizeMode(opts AuthOptions) error {
	return newAuthorizer(opts).authorizeMode()
}

// AuthorizeDataOp enforces the gate for --maintenance data export/delete
// (AI.md Compliance): allowed as root or as the service user with the
// operator token; everyone else is rejected. No first-run bypass — these
// commands operate on existing resources, not initial setup.
func AuthorizeDataOp(opts AuthOptions) error {
	return newAuthorizer(opts).authorizeDataOp()
}

// AuthorizeScheduler permits scheduler maintenance only to root or the service
// user after operator-token confirmation.
func AuthorizeScheduler(opts AuthOptions) error {
	a := newAuthorizer(opts)
	if a.isRootFn() {
		return nil
	}
	if a.isServiceUser() {
		return a.requireOperatorToken("Scheduler maintenance requires operator authorization.")
	}
	return errors.New("scheduler maintenance requires administrator authorization: run as root or the service user with the operator token")
}

func (a *authorizer) authorizeSetup() error {
	configPath := filepath.Join(a.opts.ConfigDir, "server.yml")
	_, statErr := os.Stat(configPath)
	configMissing := errors.Is(statErr, os.ErrNotExist)
	if statErr != nil && !configMissing {
		return fmt.Errorf("inspect server.yml: %w", statErr)
	}
	if configMissing {
		if empty, err := a.dbEmptyFn(a.dbPath()); err == nil && empty {
			return nil
		}
	}
	if a.isRootFn() {
		if !configMissing || a.confirm("Create the missing server.yml from defaults? [y/N]: ") {
			return nil
		}
		return errors.New("server.yml creation cancelled")
	}
	return fmt.Errorf("setup is complete or recovery requires root. Edit server.yml directly and restart the server.\n"+
		"For root-only operator-recovery or missing-configuration guidance, run: sudo %s --maintenance setup", projectName)
}

func (a *authorizer) authorizeRestore() error {
	// First-run/fresh install: nothing to protect.
	if empty, err := a.dbEmptyFn(a.dbPath()); err == nil && empty {
		return nil
	}
	if a.isRootFn() {
		if a.confirm("This will OVERWRITE all data. Continue? [y/N]: ") {
			return nil
		}
		return errors.New("restore cancelled")
	}
	if a.isServiceUser() {
		return a.requireOperatorToken("This will OVERWRITE all data. Enter operator token to confirm.")
	}
	return errors.New("restore requires administrator authorization: run as root or provide the operator token")
}

func (a *authorizer) authorizeMode() error {
	if a.isRootFn() {
		_, _ = fmt.Fprintln(a.stderr, "warning: changing the server mode alters security-relevant behavior (debug endpoints, error detail)")
		return nil
	}
	if a.isServiceUser() {
		return a.requireOperatorToken("Changing the server mode requires operator authorization.")
	}
	return errors.New("mode change requires administrator authorization: run as root or provide the operator token")
}

// AuthorizeSecretOp enforces the secret-rotation gate: root, or the service
// user with the operator token (AI.md PART 11 → Secret Rotation).
func AuthorizeSecretOp(opts AuthOptions) error {
	a := newAuthorizer(opts)
	if a.isRootFn() {
		return nil
	}
	if a.isServiceUser() {
		return a.requireOperatorToken("Rotating a server secret requires operator authorization.")
	}
	return errors.New("secret rotation requires administrator authorization: run as root or provide the operator token")
}

// AuthorizeSecurity permits security-report maintenance only to root or a
// caller who proves possession of the configured operator token.
func AuthorizeSecurity(opts AuthOptions) error {
	a := newAuthorizer(opts)
	if a.isRootFn() {
		return nil
	}
	return a.requireOperatorToken("Security-report maintenance requires operator authorization.")
}

// AuthorizeEmailOp requires root or the configured operator token before a
// test message can be sent or templates inspected through the maintenance CLI.
func AuthorizeEmailOp(opts AuthOptions) error {
	a := newAuthorizer(opts)
	if a.isRootFn() {
		return nil
	}
	return a.requireOperatorToken("Testing server email requires operator authorization.")
}

// OperatorToken returns the configured token to root, or prompts and verifies
// it for an unprivileged operator before returning it to an internal client.
func OperatorToken(opts AuthOptions) (string, error) {
	cfg, err := config.LoadFileReadOnly(filepath.Join(opts.ConfigDir, "server.yml"))
	if err != nil {
		return "", fmt.Errorf("load operator credentials: %w", err)
	}
	a := &authorizer{
		opts:          opts,
		cfg:           cfg,
		stdin:         os.Stdin,
		stderr:        os.Stderr,
		isRootFn:      func() bool { return opts.WasRoot || isRoot() },
		currentUserFn: currentUsername,
		dbEmptyFn:     databaseEmpty,
	}
	if a.cfg.SecretsUnreadable {
		return "", errors.New("secrets.yml is unreadable; operator authorization is unavailable")
	}
	token := strings.TrimSpace(a.cfg.Server.Token)
	if token == "" {
		return "", errors.New("operator token not configured — run as root instead")
	}
	if a.isRootFn() {
		return token, nil
	}
	return a.readAndVerifyOperatorToken("Tor maintenance requires operator authorization.", token)
}

// ConfirmTokenRevocation requires the operator to type the linked-token prefix
// or primary owner's ID unless --yes was explicitly supplied.
func ConfirmTokenRevocation(expected string, yes bool, stdin io.Reader, output io.Writer) error {
	if yes {
		return nil
	}
	if strings.TrimSpace(expected) == "" {
		return errors.New("token revocation confirmation value is empty")
	}
	if stdin == nil {
		stdin = os.Stdin
	}
	if output == nil {
		output = os.Stderr
	}
	if _, err := fmt.Fprintf(output, "Type %s to confirm token revocation: ", expected); err != nil {
		return fmt.Errorf("write token revocation prompt: %w", err)
	}
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return errors.New("token revocation confirmation is required")
	}
	if strings.TrimSpace(line) != expected {
		return errors.New("token revocation confirmation did not match")
	}
	return nil
}

func (a *authorizer) authorizeDataOp() error {
	if a.isRootFn() {
		return nil
	}
	if a.isServiceUser() {
		return a.requireOperatorToken("This will access/modify data-subject records. Enter operator token to confirm.")
	}
	return errors.New("data operations require administrator authorization: run as root or provide the operator token")
}

// dbPath resolves the database path: database.path from server.yml wins,
// falling back to the caller-supplied default (mirrors RunPGP).
func (a *authorizer) dbPath() string {
	if p := strings.TrimSpace(a.cfg.Server.Database.Path); p != "" {
		return p
	}
	return a.opts.DBPath
}

// isServiceUser reports whether the current OS user is the dedicated service
// account. Windows usernames carry a DOMAIN\ prefix, which is stripped.
func (a *authorizer) isServiceUser() bool {
	name, err := a.currentUserFn()
	if err != nil {
		return false
	}
	if i := strings.LastIndexByte(name, '\\'); i >= 0 {
		name = name[i+1:]
	}
	return name == a.opts.ServiceUser
}

// requireOperatorToken prompts for the operator token and validates it
// against server.token by comparing SHA-256 digests with a constant-time
// compare (PART 11), matching the server's requireOperatorToken middleware.
func (a *authorizer) requireOperatorToken(prompt string) error {
	token := strings.TrimSpace(a.cfg.Server.Token)
	if token == "" {
		return errors.New("operator token not configured — run as root instead")
	}
	_, err := a.readAndVerifyOperatorToken(prompt, token)
	return err
}

func (a *authorizer) readAndVerifyOperatorToken(prompt, token string) (string, error) {
	_, _ = fmt.Fprintf(a.stderr, "%s\nOperator token: ", prompt)
	entered, err := a.readSecret()
	if err != nil {
		return "", fmt.Errorf("read operator token: %w", err)
	}
	entered = strings.TrimSpace(entered)
	want := sha256.Sum256([]byte(token))
	got := sha256.Sum256([]byte(entered))
	if subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
		return "", errors.New("operator token mismatch — authorization rejected")
	}
	return entered, nil
}

// readSecret reads the operator token: without echo on a real terminal,
// as a plain line otherwise (pipes, tests).
func (a *authorizer) readSecret() (string, error) {
	if f, ok := a.stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		pw, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(a.stderr)
		if err != nil {
			return "", err
		}
		return string(pw), nil
	}
	line, err := bufio.NewReader(a.stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// confirm prints prompt and reads one line; any config truthy value ("y",
// "yes", "1", ...) confirms.
func (a *authorizer) confirm(prompt string) bool {
	_, _ = fmt.Fprint(a.stderr, prompt)
	line, err := bufio.NewReader(a.stdin).ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return false
	}
	return config.IsTruthy(strings.TrimSpace(line))
}

// currentUsername returns the current OS username.
func currentUsername() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", fmt.Errorf("current user: %w", err)
	}
	return u.Username, nil
}

// databaseEmpty reports whether the server database holds no pastes and no
// API tokens (first-run). A missing file or missing tables count as empty;
// the database is opened read-only so the check never mutates state.
func databaseEmpty(dbPath string) (bool, error) {
	if strings.TrimSpace(dbPath) == "" {
		return true, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, fmt.Errorf("stat database: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		return false, fmt.Errorf("open database read-only: %w", err)
	}
	defer func() { _ = db.Close() }()

	var pastes int64
	if err := db.QueryRow(`SELECT COUNT(id) FROM pastes`).Scan(&pastes); err != nil {
		// A missing table means a fresh, never-initialized database.
		if strings.Contains(err.Error(), "no such table") {
			return true, nil
		}
		return false, fmt.Errorf("count pastes: %w", err)
	}
	var tokens int64
	if err := db.QueryRow(`SELECT COUNT(id) FROM api_tokens`).Scan(&tokens); err != nil {
		if !strings.Contains(err.Error(), "no such table") {
			return false, fmt.Errorf("count api tokens: %w", err)
		}
	}
	return pastes == 0 && tokens == 0, nil
}

// AuditMaintenanceEvent records one audit.log entry for a completed sensitive
// maintenance operation (e.g. backup.restored, config.updated). It builds a
// writer from server.yml the same way RunPGP does; a disabled audit config
// silently drops the entry.
func AuditMaintenanceEvent(opts AuthOptions, event string, details map[string]any) {
	cfg, err := config.LoadFile(filepath.Join(opts.ConfigDir, "server.yml"))
	if err != nil || cfg == nil {
		return
	}
	ac := cfg.Server.Logging.Audit
	auditW := audit.New(audit.Config{
		Enabled:          ac.Enabled,
		Dir:              opts.LogDir,
		Filename:         ac.Filename,
		Format:           ac.Format,
		PCIDSS:           cfg.Server.Compliance.PCIDSS,
		IncludeUserAgent: ac.IncludeUserAgent,
		MaskEmails:       ac.MaskEmails,
		MaskUsernames:    ac.MaskUsernames,
		Events: audit.EventCategories{
			Configuration: ac.Events.Configuration,
			Security:      ac.Events.Security,
			Backup:        ac.Events.Backup,
			Server:        ac.Events.Server,
		},
	})
	if !auditW.Enabled() {
		return
	}
	dataDir := opts.DataDir
	if dataDir == "" && opts.DBPath != "" {
		dataDir = filepath.Dir(filepath.Dir(opts.DBPath))
	}
	db, dbErr := openAuditMirror(cfg, dataDir)
	if db != nil {
		defer func() { _ = db.Close() }()
		if mirror, ok := db.(audit.Mirror); ok {
			auditW.SetMirror(mirror)
		}
	}
	if dbErr != nil || db == nil {
		if dbErr == nil {
			dbErr = fmt.Errorf("database did not open")
		}
		auditW.SetMirror(audit.MirrorFunc(func(int64, string, string, string, string, string, string, string, bool) error {
			return dbErr
		}))
	}
	auditW.Log(audit.Entry{
		Event:    event,
		Severity: audit.SeverityInfo,
		Result:   audit.ResultSuccess,
		Details:  details,
	})
}

func openAuditMirror(cfg *config.Config, dataDir string) (database.DB, error) {
	if cfg == nil {
		return nil, fmt.Errorf("database configuration is unavailable")
	}
	driver := strings.ToLower(strings.TrimSpace(cfg.Server.Database.Type))
	if strings.TrimSpace(dataDir) == "" && strings.TrimSpace(cfg.Server.Database.Path) == "" && driver != "libsql" && driver != "turso" {
		return nil, fmt.Errorf("database data directory is unavailable")
	}
	return OpenConfiguredDatabase(cfg, dataDir)
}
