package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	// Embed the IANA timezone database so time.LoadLocation works in CGO_ENABLED=0 static binaries.
	_ "time/tzdata"

	"golang.org/x/term"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/cache"
	"github.com/apimgr/cairnbin/src/common/email"
	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/daemon"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/dbconfig"
	"github.com/apimgr/cairnbin/src/logging"
	"github.com/apimgr/cairnbin/src/maintenance"
	"github.com/apimgr/cairnbin/src/metric"
	"github.com/apimgr/cairnbin/src/mode"
	"github.com/apimgr/cairnbin/src/paths"
	"github.com/apimgr/cairnbin/src/pid"
	"github.com/apimgr/cairnbin/src/scheduler"
	"github.com/apimgr/cairnbin/src/server"
	"github.com/apimgr/cairnbin/src/server/banner"
	"github.com/apimgr/cairnbin/src/shell"
	platformsignal "github.com/apimgr/cairnbin/src/signal"
	"github.com/apimgr/cairnbin/src/ssl"
	"github.com/apimgr/cairnbin/src/svcmgr"
	"github.com/apimgr/cairnbin/src/task"
	"github.com/apimgr/cairnbin/src/tor"
	"github.com/apimgr/cairnbin/src/updater"
	"gopkg.in/yaml.v3"
)

const appName = "cairnbin"

// run is the testable entry point. rawArgs is os.Args[1:]; stdout and stderr are
// the output writers (os.Stdout / os.Stderr in production, captured buffers in
// tests). It returns a POSIX exit code: 0 = success, 1 = runtime error, 2 = usage error.
var (
	Version      = "devel"
	CommitID     = "N/A"
	BuildDate    = "N/A"
	BuildEpoch   = "0"
	OfficialSite string
)

func buildEpoch() int64 {
	epoch, err := strconv.ParseInt(BuildEpoch, 10, 64)
	if err != nil {
		return 0
	}
	return epoch
}

func cliTimezone() string {
	if zone := strings.TrimSpace(os.Getenv("TZ")); zone != "" {
		if _, err := time.LoadLocation(zone); err == nil {
			return zone
		}
	}
	if zone := time.Local.String(); zone != "" && zone != "Local" {
		if _, err := time.LoadLocation(zone); err == nil {
			return zone
		}
	}
	return "America/New_York"
}

func formatCLIBuildDate(raw, lang string) string {
	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw
	}
	return i18n.FormatTimeInZone(value, lang, cliTimezone())
}

// ExitError preserves the command exit status across the app.Run boundary.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("application exited with status %d", e.Code) }
func (e *ExitError) ExitCode() int { return e.Code }

// Run executes the server and command-line actions with a caller-controlled
// lifetime. Build metadata and arguments arrive in the runtime config value.
func Run(ctx context.Context, cfg config.ServerConfig) error {
	Version, CommitID, BuildEpoch, OfficialSite = cfg.Version, cfg.CommitID, cfg.BuildEpoch, cfg.OfficialSite
	if Version == "" {
		Version = "devel"
	}
	if CommitID == "" {
		CommitID = "N/A"
	}
	Version = effectiveBuildVersion(Version, CommitID)
	if BuildEpoch == "" {
		BuildEpoch = "0"
	}
	if epoch, err := strconv.ParseInt(BuildEpoch, 10, 64); err == nil && epoch > 0 {
		BuildDate = time.Unix(epoch, 0).UTC().Format(time.RFC3339)
	} else {
		BuildDate = "N/A"
	}
	var runErr error
	code := runWithConfigWithError(ctx, cfg, os.Stdout, os.Stderr, &runErr)
	if runErr != nil {
		return runErr
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

func effectiveBuildVersion(version, commitID string) string {
	if version != "devel" || len(commitID) < 7 {
		return version
	}
	for _, char := range commitID {
		if !strings.ContainsRune("0123456789abcdefABCDEF", char) {
			return version
		}
	}
	return strings.ToLower(commitID[:7])
}

// run is retained as the unit-testable command-line boundary.
func run(rawArgs []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(rawArgs)
	if err != nil {
		binaryName := filepath.Base(os.Args[0])
		writeCommandFailure(stderr, "", binaryName, err)
		_, _ = fmt.Fprintln(stderr, cliMessage("", "run_help_hint", "project_name", binaryName))
		return 2
	}
	return runWithConfig(context.Background(), *cfg, stdout, stderr)
}

func runWithConfig(parent context.Context, cfg config.ServerConfig, stdout, stderr io.Writer) int {
	return runWithConfigWithError(parent, cfg, stdout, stderr, nil)
}

func enforcePrivateStartupPaths(configDir, dataDir string, createDirectories bool) error {
	privatePaths := []struct {
		path string
		dir  bool
	}{
		{filepath.Join(configDir, "server.yml"), false},
		{filepath.Join(configDir, "secrets.yml"), false},
		{filepath.Join(configDir, "server.d"), true},
		{filepath.Join(configDir, "ssl"), true},
		{filepath.Join(configDir, "tor"), true},
		{filepath.Join(configDir, "i2p"), true},
		{filepath.Join(dataDir, "assets"), true},
		{filepath.Join(dataDir, "security"), true},
		{filepath.Join(dataDir, "tor"), true},
	}
	for _, privatePath := range privatePaths {
		if err := paths.EnforcePrivatePath(privatePath.path, createDirectories && privatePath.dir); err != nil {
			return err
		}
	}
	return nil
}

func runWithConfigWithError(parent context.Context, runtimeCfg config.ServerConfig, stdout, stderr io.Writer, runErr *error) int {
	binaryName := filepath.Base(os.Args[0])
	startedElevated := svcmgr.IsElevated()
	options := runtimeCfg.Command
	portFlag, addressFlag, modeFlag := options.Port, options.Address, options.Mode
	configFlag, dataFlag, logFlag := options.Config, options.Data, options.Log
	cacheFlag, backupFlag, pidFlag := options.Cache, options.Backup, options.PID
	baseurlFlag, colorFlag, langFlag := options.BaseURL, options.Color, options.Lang
	showVersion, showStatus, showHelp := options.ShowVersion, options.ShowStatus, options.ShowHelp
	daemonFlag, debugFlag := options.Daemon, options.Debug
	shellCmd, shellArg, serviceCmd := options.Shell, options.ShellArg, options.Service
	maintenanceCmd, maintenanceArg := options.Maintenance, options.MaintenanceArg
	maintenancePGP, updateCmd := options.MaintenanceArgs, options.Update
	includeSSL, includeData := options.IncludeSSL, options.IncludeData
	positional := options.Positional
	originalDataDirEnv := os.Getenv("DATA_DIR")
	originalLogDirEnv := os.Getenv("LOG_DIR")
	originalCacheDirEnv := os.Getenv("CACHE_DIR")
	originalBackupDirEnv := os.Getenv("BACKUP_DIR")

	// Apply --color flag before any output.
	applyColor(colorFlag, options.ColorSet)
	// Directory flags beat the CONFIG_DIR/DATA_DIR/LOG_DIR/CACHE_DIR/BACKUP_DIR/
	// PID_FILE env fallbacks (PART 8: flag > env > default). Exporting them here
	// makes early private-path checks use the same locations as startup.
	for envName, flagValue := range map[string]string{
		"CONFIG_DIR": configFlag,
		"DATA_DIR":   dataFlag,
		"LOG_DIR":    logFlag,
		"CACHE_DIR":  cacheFlag,
		"BACKUP_DIR": backupFlag,
		"PID_FILE":   pidFlag,
	} {
		if flagValue == "" {
			continue
		}
		prev, had := os.LookupEnv(envName)
		_ = os.Setenv(envName, flagValue)
		name := envName
		defer func() {
			if had {
				_ = os.Setenv(name, prev)
			} else {
				_ = os.Unsetenv(name)
			}
		}()
	}
	earlyConfigDir := configFlag
	if earlyConfigDir == "" {
		earlyConfigDir = paths.GetConfigDir(appName)
	}
	if err := enforcePrivateStartupPaths(earlyConfigDir, paths.GetDataDir(appName), false); err != nil {
		log.Printf("ERROR: %v", err)
		return 73
	}
	configuredLang, _ := config.ReadLanguage(filepath.Join(earlyConfigDir, "server.yml"))
	earlyLang := i18n.GetLanguage(langFlag, configuredLang)
	svcmgr.SetOutputLanguage(earlyLang)
	maintenance.SetOutputLanguage(earlyLang)

	if showHelp {
		printHelp(stdout, binaryName, earlyLang)
		return 0
	}

	if showVersion {
		// Same format as the CLI (PART 32): name version (commit) built date.
		_, _ = fmt.Fprintf(stdout, "%s %s (%s) built %s\n", binaryName, Version, CommitID, formatCLIBuildDate(BuildDate, earlyLang))
		_, _ = fmt.Fprintf(stdout, "\n%s\n", cliMessage(earlyLang, "build_info"))
		_, _ = fmt.Fprintf(stdout, "  %s %s\n", cliMessage(earlyLang, "go_label"), runtime.Version())
		_, _ = fmt.Fprintf(stdout, "  %s %s/%s\n", cliMessage(earlyLang, "os_arch_label"), runtime.GOOS, runtime.GOARCH)
		return 0
	}

	// ── Shell integration ─────────────────────────────────────────────────────

	if shellCmd != "" {
		switch shellCmd {
		case "--help", "help":
			shell.PrintHelp(binaryName, earlyLang)
		case "completions":
			if err := shell.PrintCompletions(binaryName, shellArg); err != nil {
				var noCompletion *shell.NoProgrammableCompletionError
				if errors.As(err, &noCompletion) {
					_, _ = fmt.Fprintln(stderr, i18n.TranslateFormat(earlyLang, "cli.error_no_completion_shell", i18n.Args("shell", noCompletion.Shell)))
					return 2
				}
				writeCommandFailure(stderr, earlyLang, binaryName, err)
				return 1
			}
		case "init":
			if err := shell.PrintInit(binaryName, shellArg); err != nil {
				writeCommandFailure(stderr, earlyLang, binaryName, err)
				return 1
			}
		default:
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "unknown_subcommand", "binary", binaryName, "command", "--shell", "value", shellCmd))
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "help_for_command", "binary", binaryName, "command", "--shell"))
			return 2
		}
		return 0
	}

	// ── Service management ────────────────────────────────────────────────────

	if serviceCmd != "" {
		switch serviceCmd {
		case "--help", "help":
			svcmgr.PrintHelp(binaryName, earlyLang)
		case "start":
			if err := svcmgr.Start(); err != nil {
				writeServiceFailure(stderr, earlyLang, binaryName, "start", err)
				return 1
			}
			_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "service_started"))
		case "stop":
			if err := svcmgr.Stop(); err != nil {
				writeServiceFailure(stderr, earlyLang, binaryName, "stop", err)
				return 1
			}
			_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "service_stopped"))
		case "restart":
			if err := svcmgr.Restart(); err != nil {
				writeServiceFailure(stderr, earlyLang, binaryName, "restart", err)
				return 1
			}
			_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "service_restarted"))
		case "reload":
			if err := svcmgr.Reload(); err != nil {
				writeServiceFailure(stderr, earlyLang, binaryName, "reload", err)
				return 1
			}
			_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "service_reloaded"))
		case "--install":
			if err := svcmgr.Install(); err != nil {
				writeServiceFailure(stderr, earlyLang, binaryName, "install", err)
				return 1
			}
		case "--disable":
			if err := svcmgr.Disable(); err != nil {
				writeServiceFailure(stderr, earlyLang, binaryName, "disable", err)
				return 1
			}
			_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "service_disabled"))
		case "--uninstall":
			if err := svcmgr.Uninstall(); err != nil {
				writeServiceFailure(stderr, earlyLang, binaryName, "uninstall", err)
				return 1
			}
		default:
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "unknown_subcommand", "binary", binaryName, "command", "--service", "value", serviceCmd))
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "help_for_command", "binary", binaryName, "command", "--service"))
			return 2
		}
		return 0
	}

	// ── Maintenance operations ────────────────────────────────────────────────

	maintenanceWasRoot := false
	if maintenanceCmd != "" {
		var emailOpts maintenance.EmailOptions
		if maintenanceCmd == "email" {
			if maintenanceArg != "test" {
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "email_usage", "binary", binaryName))
				return 2
			}
			emailOpts = maintenance.EmailOptions{
				ConfigDir: paths.GetConfigDir(appName),
				DataDir:   paths.GetDataDir(appName),
				DBPath:    paths.GetDBPath(appName),
				LogDir:    paths.GetLogsDir(appName),
				Stdout:    stdout,
				Lang:      earlyLang,
			}
			for i := 0; i < len(maintenancePGP); i++ {
				switch maintenancePGP[i] {
				case "--to":
					if i+1 >= len(maintenancePGP) || strings.HasPrefix(maintenancePGP[i+1], "--") {
						_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "email_usage", "binary", binaryName))
						return 2
					}
					i++
					emailOpts.To = maintenancePGP[i]
				case "--dry-run":
					emailOpts.DryRun = true
				default:
					_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "email_usage", "binary", binaryName))
					return 2
				}
			}
		}
		// Paths must be resolved before maintenance commands.
		mcConfigDir := paths.GetConfigDir(appName)
		mcDataDir := paths.GetDataDir(appName)
		mcLogDir := paths.GetLogsDir(appName)
		mcCacheDir := paths.GetCacheDir(appName)
		// Backups always live in the canonical backup dir (PART 21), matching
		// the scheduled backup tasks.
		mcBackupDir := paths.GetBackupDir(appName)
		maintenanceReadOnly := maintenanceCmd == "config" && maintenanceArg == "show"
		maintenanceReadOnly = maintenanceReadOnly || (maintenanceCmd == "tor" && (maintenanceArg == "status" || maintenanceArg == "validate"))
		if maintenanceCmd != "help" && maintenanceCmd != "--help" && !maintenanceReadOnly && svcmgr.IsElevated() {
			maintenanceWasRoot = true
			maintenancePaths := []string{mcConfigDir, mcDataDir, mcLogDir, mcCacheDir}
			if paths.PIDFilesSupported() {
				maintenancePaths = append(maintenancePaths, filepath.Dir(paths.GetPIDFile(appName)))
			}
			maintenanceDatabaseDirs := startupDatabaseDirs(mcDataDir)
			maintenancePaths = append(maintenancePaths, maintenanceDatabaseDirs...)
			maintenanceDirs := append(append([]string(nil), maintenancePaths...), mcBackupDir)
			if err := svcmgr.EnsureServiceAccount(""); err != nil {
				log.Printf("ERROR: could not ensure service account: %v", err)
				return 69
			}
			for _, dir := range maintenanceDirs {
				if err := paths.EnsureDir(dir); err != nil {
					log.Printf("ERROR: could not prepare maintenance path %s: %v", dir, err)
					return 73
				}
			}
			if _, err := server.PreparePrivilegeDropWithDirectoryOwnership("", "", maintenancePaths, []string{mcBackupDir}); err != nil {
				log.Printf("ERROR: maintenance privilege preparation: %v", err)
				return 73
			}
		}
		// Sensitive maintenance operations (setup/restore/mode) require
		// authorization proof (AI.md PART 5 sensitive operations).
		mcAuthOpts := maintenance.AuthOptions{
			ConfigDir:   mcConfigDir,
			DataDir:     mcDataDir,
			DBPath:      paths.GetDBPath(appName),
			LogDir:      paths.GetLogsDir(appName),
			ServiceUser: appName,
			WasRoot:     maintenanceWasRoot,
		}

		switch maintenanceCmd {
		case "--help", "help":
			if err := maintenance.PrintHelpTo(stdout, binaryName, earlyLang); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "maintenance help", err)
				return 1
			}
		case "config":
			if maintenanceArg != "show" || len(maintenancePGP) != 0 {
				_, _ = fmt.Fprintf(stderr, "Usage: %s --maintenance config show\n", binaryName)
				return 2
			}
			if err := printMergedConfig(stdout, filepath.Join(mcConfigDir, "server.yml")); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "config show", err)
				return 1
			}
			return 0
		case "backup":
			// "backup test" verifies and dry-run restores an archive without
			// touching the live config or data directories.
			if maintenanceArg == "test" {
				if len(maintenancePGP) > 1 {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "backup test", errors.New("expected at most one backup filename"))
					return 2
				}
				archiveName := ""
				if len(maintenancePGP) == 1 {
					archiveName = maintenancePGP[0]
				}
				archivePaths, archiveErr := backupTestArchivePaths(mcBackupDir, appName, archiveName)
				if archiveErr != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "backup test", archiveErr)
					return 1
				}
				var testPass string
				encrypted := false
				for _, archivePath := range archivePaths {
					encrypted = encrypted || strings.HasSuffix(archivePath, ".enc")
				}
				if encrypted {
					if envPassword, ok := os.LookupEnv("CAIRNBIN_BACKUP_PASSWORD"); ok {
						testPass = envPassword
					} else {
						if !term.IsTerminal(int(os.Stdin.Fd())) {
							writeMaintenanceFailure(stderr, earlyLang, binaryName, "backup test", errors.New("encrypted backup password requires CAIRNBIN_BACKUP_PASSWORD or an interactive terminal"))
							return 1
						}
						_, _ = fmt.Fprint(stderr, cliMessage(earlyLang, "backup_password"))
						pw, pwErr := term.ReadPassword(int(os.Stdin.Fd()))
						_, _ = fmt.Fprintln(stderr)
						if pwErr != nil {
							writeMaintenanceFailure(stderr, earlyLang, binaryName, "reading password", pwErr)
							return 1
						}
						testPass = string(pw)
					}
				}
				testLimits := maintenance.DefaultRestoreLimits()
				if testCfg, testCfgErr := config.LoadFile(filepath.Join(mcConfigDir, "server.yml")); testCfgErr == nil {
					testLimits = maintenance.RestoreLimitsFromConfig(testCfg.Server.Restore)
				}
				failed := false
				for _, archivePath := range archivePaths {
					if err := maintenance.TestBackupArchive(archivePath, testPass, Version, testLimits); err != nil {
						failed = true
						writeMaintenanceFailure(stderr, earlyLang, binaryName, "backup test "+filepath.Base(archivePath), err)
						_, _ = fmt.Fprintf(stderr, "%s: %v\n", filepath.Base(archivePath), err)
					}
				}
				if failed {
					return 1
				}
				return 0
			}
			btCfgFile := filepath.Join(mcConfigDir, "server.yml")
			btCfg, btCfgErr := config.LoadFile(btCfgFile)
			if btCfgErr != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "backup", btCfgErr)
				return 1
			}
			backupDB, dbErr := openConfiguredDatabase(btCfg, mcDataDir)
			if dbErr != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "backup", dbErr)
				return 1
			}
			defer func() { _ = backupDB.Close() }()
			opts := maintenance.BackupOptions{
				ConfigDir:          mcConfigDir,
				DataDir:            mcDataDir,
				BackupDir:          mcBackupDir,
				AppVersion:         Version,
				Password:           backupEncryptionPassword(btCfg, btCfgErr),
				ConnectionTLSFiles: backupConnectionTLSFiles(btCfg, mcConfigDir),
				ExternalTLSCert:    backupExternalTLSPath(btCfg, mcConfigDir, true),
				ExternalTLSKey:     backupExternalTLSPath(btCfg, mcConfigDir, false),
				DatabaseDriver:     btCfg.Server.Database.Type,
				DatabasePath:       btCfg.Server.Database.Path,
				Database:           backupDB,
				// optional custom filename
				Filename:    maintenanceArg,
				IncludeSSL:  includeSSL,
				IncludeData: includeData,
				// M11: compliance mode blocks unencrypted backups (AI.md 28945-28989).
				ComplianceEnabled: btCfgErr == nil && btCfg.Server.Compliance.Enabled,
			}
			if err := maintenance.Backup(opts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "backup", err)
				return 1
			}
		case "restore":
			restoreArchive := maintenanceArg
			if restoreArchive == "" {
				restoreArchive = maintenance.NewestFullBackup(mcBackupDir, appName)
			}
			if restoreArchive == "" {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "restore", errors.New("no dated full backup found in the backup directory"))
				return 1
			}
			if err := maintenance.AuthorizeRestore(mcAuthOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "restore", err)
				return 1
			}
			// Passwords are never accepted via CLI flag (shell history / process
			// list leakage) — always prompt interactively for encrypted backups
			// (AI.md 29017).
			var restorePass string
			if strings.HasSuffix(restoreArchive, ".enc") {
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "restore", errors.New("encrypted backup password requires an interactive terminal"))
					return 1
				}
				_, _ = fmt.Fprint(stderr, cliMessage(earlyLang, "backup_password"))
				pw, pwErr := term.ReadPassword(int(os.Stdin.Fd()))
				_, _ = fmt.Fprintln(stderr)
				if pwErr != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "reading password", pwErr)
					return 1
				}
				restorePass = string(pw)
			}
			restoreLimits := maintenance.DefaultRestoreLimits()
			if rtCfg, rtErr := config.LoadFile(filepath.Join(mcConfigDir, "server.yml")); rtErr == nil {
				restoreLimits = maintenance.RestoreLimitsFromConfig(rtCfg.Server.Restore)
			}
			if err := maintenance.RestoreWithLimits(restoreArchive, mcConfigDir, mcDataDir, restorePass, Version, restoreLimits); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "restore", err)
				return 1
			}
			maintenance.AuditMaintenanceEvent(mcAuthOpts, "backup.restored", map[string]any{
				"filename": filepath.Base(restoreArchive),
			})
			return 0
		case "update":
			// Alias for --update yes: handled by the update block below.
			updateCmd = "yes"
		case "mode":
			if maintenanceArg == "" {
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_argument_required", "binary", binaryName, "command", "mode", "argument", "mode"))
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_mode", "binary", binaryName))
				return 2
			}
			if err := maintenance.AuthorizeMode(mcAuthOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "mode", err)
				return 1
			}
			if err := maintenance.SetMode(mcConfigDir, maintenanceArg); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "mode", err)
				return 1
			}
			maintenance.AuditMaintenanceEvent(mcAuthOpts, "config.updated", map[string]any{
				"changed_keys": []string{"mode"},
				"mode":         maintenanceArg,
			})
			return 0
		case "setup":
			if err := maintenance.AuthorizeSetup(mcAuthOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "setup", err)
				return 1
			}
			if err := maintenance.Setup(mcConfigDir); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "setup", err)
				return 1
			}
			return 0
		case "pgp":
			// Project security keypair management (AI.md 14180-14188).
			if maintenanceArg == "" {
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "required_action", "binary", binaryName, "command", "--maintenance pgp"))
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_pgp", "binary", binaryName))
				return 2
			}
			pgpOpts := maintenance.PGPOptions{
				ConfigDir: mcConfigDir,
				DataDir:   mcDataDir,
				DBPath:    paths.GetDBPath(appName),
				LogDir:    paths.GetLogsDir(appName),
			}
			if err := maintenance.RunPGP(maintenanceArg, maintenancePGP, pgpOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "pgp", err)
				return 1
			}
			return 0
		case "security":
			if maintenanceArg != "list" && maintenanceArg != "show" && maintenanceArg != "export" && maintenanceArg != "update" {
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_security", "binary", binaryName))
				return 2
			}
			if err := maintenance.AuthorizeSecurity(mcAuthOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "security", err)
				return 1
			}
			secCfg, err := config.LoadFile(filepath.Join(mcConfigDir, "server.yml"))
			if err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "security", err)
				return 1
			}
			secDB, err := maintenance.OpenConfiguredDatabase(secCfg, mcDataDir)
			if err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "security", err)
				return 1
			}
			defer func() { _ = secDB.Close() }()
			switch maintenanceArg {
			case "list":
				status := ""
				if len(maintenancePGP) == 2 && maintenancePGP[0] == "--status" {
					status = maintenancePGP[1]
				} else if len(maintenancePGP) != 0 {
					_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_security", "binary", binaryName))
					return 2
				}
				if err := maintenance.ListSecurityReports(secDB, status, stdout); err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "security list", err)
					return 1
				}
			case "show":
				if len(maintenancePGP) != 1 {
					_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_security", "binary", binaryName))
					return 2
				}
				if err := maintenance.ShowSecurityReport(secDB, maintenancePGP[0], stdout); err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "security show", err)
					return 1
				}
			case "update":
				trackingID, update, err := maintenance.ParseSecurityReportUpdateArgs(maintenancePGP)
				if err != nil {
					_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_security", "binary", binaryName))
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "security update", err)
					return 2
				}
				if err := maintenance.UpdateSecurityReport(secDB, secCfg, trackingID, update, stdout, mcAuthOpts); err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "security update", err)
					return 1
				}
			case "export":
				if len(maintenancePGP) < 1 {
					_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_security", "binary", binaryName))
					return 2
				}
				trackingID := maintenancePGP[0]
				outputPath := ""
				if len(maintenancePGP) > 1 {
					if len(maintenancePGP) != 3 || maintenancePGP[1] != "--output" || maintenancePGP[2] == "" {
						_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_security", "binary", binaryName))
						return 2
					}
					outputPath = maintenancePGP[2]
				}
				if err := maintenance.ExportSecurityReport(secDB, trackingID, outputPath, stdout, mcAuthOpts); err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "security export", err)
					return 1
				}
			}
			return 0
		case "token":
			if err := maintenance.AuthorizeSecurity(mcAuthOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "token", err)
				return 1
			}
			if maintenanceArg == "" || maintenanceArg == "show" {
				tkCfg, err := config.LoadFile(filepath.Join(mcConfigDir, "server.yml"))
				if err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "token", err)
					return 1
				}
				token := strings.TrimSpace(tkCfg.Server.Token)
				if token == "" {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "token", errors.New("server.token is not configured"))
					return 1
				}
				masked := "adm_…"
				if len(token) >= 4 {
					masked += token[len(token)-4:]
				}
				_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "maintenance_token_masked", "masked", masked))
				return 0
			}
			tkCfgFile := filepath.Join(mcConfigDir, "server.yml")
			tkCfg, err := config.LoadFile(tkCfgFile)
			if err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "token database", err)
				return 1
			}
			tkDB, err := openConfiguredDatabase(tkCfg, mcDataDir)
			if err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "token database", err)
				return 1
			}
			defer func() { _ = tkDB.Close() }()

			var tokenPrefix string
			if len(maintenancePGP) > 0 {
				tokenPrefix = maintenancePGP[0]
			}
			switch maintenanceArg {
			case "list":
				ownerDB, ok := tkDB.(database.OwnerDB)
				if !ok {
					_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "token_storage_unavailable", "binary", binaryName))
					return 1
				}
				tokens, err := ownerDB.ListAllAPITokens()
				if err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "token list", err)
					return 1
				}
				if len(tokens) == 0 {
					_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "no_active_tokens"))
				} else {
					_, _ = fmt.Fprintf(stdout, "%-14s %-8s %-14s %-18s %-24s %-24s %-10s\n", cliMessage(earlyLang, "prefix_header"), cliMessage(earlyLang, "kind_header"), cliMessage(earlyLang, "owner_header"), cliMessage(earlyLang, "name_header"), cliMessage(earlyLang, "created_header"), cliMessage(earlyLang, "last_used_header"), cliMessage(earlyLang, "status_header"))
					_, _ = fmt.Fprintf(stdout, "%-14s %-8s %-14s %-18s %-24s %-24s %-10s\n", "--------------", "--------", "--------------", "------------------", "------------------------", "------------------------", "----------")
					for _, t := range tokens {
						status := cliMessage(earlyLang, "token_status_active")
						if t.RevokedAt != nil {
							status = cliMessage(earlyLang, "token_status_revoked")
						} else if t.ExpiresAt != nil && !t.ExpiresAt.After(time.Now()) {
							status = cliMessage(earlyLang, "token_status_expired")
						}
						lastUsed := cliMessage(earlyLang, "token_never_used")
						if t.LastUsedAt != nil {
							lastUsed = i18n.FormatTimeInZone(*t.LastUsedAt, earlyLang, cliTimezone())
						}
						_, _ = fmt.Fprintf(stdout, "%-14s %-8s %-14s %-18s %-24s %-24s %-10s\n", t.TokenPrefix, t.Kind, t.OwnerID, t.Name, i18n.FormatTimeInZone(t.CreatedAt, earlyLang, cliTimezone()), lastUsed, status)
					}
				}
			case "revoke":
				if tokenPrefix == "" {
					_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_token_revoke", "binary", binaryName))
					return 2
				}
				record, err := tkDB.GetAPITokenByPrefix(tokenPrefix)
				if err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "token revoke", err)
					return 1
				}
				confirmValue := tokenPrefix
				var ownerDB database.OwnerDB
				if record.Kind == "primary" {
					var ok bool
					ownerDB, ok = tkDB.(database.OwnerDB)
					if !ok {
						writeMaintenanceFailure(stderr, earlyLang, binaryName, "token revoke", errors.New("owner storage is unavailable"))
						return 1
					}
					resourceCount, err := ownerDB.CountOwnerResources(record.OwnerID)
					if err != nil {
						writeMaintenanceFailure(stderr, earlyLang, binaryName, "token revoke", err)
						return 1
					}
					tokens, err := ownerDB.ListAllAPITokens()
					if err != nil {
						writeMaintenanceFailure(stderr, earlyLang, binaryName, "token revoke", err)
						return 1
					}
					var ownerTokenCount int
					for _, token := range tokens {
						if token.OwnerID == record.OwnerID {
							ownerTokenCount++
						}
					}
					_, _ = fmt.Fprintf(stdout, "Deleting owner %s, %d token(s), and %d resource(s).\n", record.OwnerID, ownerTokenCount, resourceCount)
					confirmValue = record.OwnerID
				}
				if err := maintenance.ConfirmTokenRevocation(confirmValue, options.Yes, os.Stdin, stderr); err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "token revoke", err)
					return 1
				}
				if record.Kind == "primary" {
					tokenCount, resourceCount, err := ownerDB.DeleteOwner(record.OwnerID)
					if err != nil {
						writeMaintenanceFailure(stderr, earlyLang, binaryName, "token revoke", err)
						return 1
					}
					maintenance.AuditMaintenanceEvent(mcAuthOpts, "token.revoked", map[string]any{
						"owner_id": record.OwnerID, "tokens": tokenCount, "resources": resourceCount,
					})
					_, _ = fmt.Fprintf(stdout, "Deleted owner %s, %d token(s), and %d resource(s).\n", record.OwnerID, tokenCount, resourceCount)
					return 0
				}
				if err := tkDB.RevokeAPIToken(tokenPrefix, "revoked via CLI"); err != nil {
					writeMaintenanceFailure(stderr, earlyLang, binaryName, "token revoke", err)
					return 1
				}
				maintenance.AuditMaintenanceEvent(mcAuthOpts, "token.revoked", map[string]any{"prefix": tokenPrefix})
				_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "token_revoked", "prefix", tokenPrefix))
			default:
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "unknown_subcommand", "binary", binaryName, "command", "token", "value", maintenanceArg))
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_token", "binary", binaryName))
				return 2
			}
			return 0
		case "data":
			if maintenanceArg == "" {
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "required_action", "binary", binaryName, "command", "--maintenance data"))
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_data", "binary", binaryName))
				return 2
			}
			var dataPrefix string
			if len(maintenancePGP) > 0 {
				dataPrefix = maintenancePGP[0]
			}
			dataOpts := maintenance.DataOptions{
				ConfigDir: mcConfigDir,
				DataDir:   mcDataDir,
				DBPath:    paths.GetDBPath(appName),
				LogDir:    paths.GetLogsDir(appName),
			}
			if err := maintenance.AuthorizeDataOp(mcAuthOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "data", err)
				return 1
			}
			if err := maintenance.RunData(maintenanceArg, dataPrefix, dataOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "data", err)
				return 1
			}
			return 0
		case "secret":
			if maintenanceArg == "" {
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "required_action", "binary", binaryName, "command", "--maintenance secret"))
				_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "maintenance_usage_secret", "binary", binaryName))
				return 2
			}
			var secretName string
			if len(maintenancePGP) > 0 {
				secretName = maintenancePGP[0]
			}
			if err := maintenance.AuthorizeSecretOp(mcAuthOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "secret", err)
				return 1
			}
			if err := maintenance.RunSecret(maintenanceArg, secretName, maintenance.SecretOptions{
				ConfigDir: mcConfigDir,
				DataDir:   mcDataDir,
				DBPath:    paths.GetDBPath(appName),
				LogDir:    paths.GetLogsDir(appName),
			}); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "secret", err)
				return 1
			}
			return 0
		case "compliance":
			if maintenanceArg == "" {
				maintenanceArg = "report"
			}
			complianceOpts := maintenance.ComplianceOptions{
				ConfigDir: mcConfigDir,
				DataDir:   mcDataDir,
				LogDir:    paths.GetLogsDir(appName),
			}
			if err := maintenance.RunCompliance(maintenanceArg, complianceOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "compliance", err)
				return 1
			}
			return 0
		case "email":
			if err := maintenance.AuthorizeEmailOp(mcAuthOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "email", err)
				return 1
			}
			if err := maintenance.RunEmail(maintenanceArg, emailOpts); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "email", err)
				var validationErr *maintenance.TemplateValidationError
				if errors.As(err, &validationErr) {
					return 65
				}
				return 1
			}
			return 0
		case "scheduler":
			// Scheduler maintenance is handled after startup configuration loads.
		case "tor":
			token, err := maintenance.OperatorToken(mcAuthOpts)
			if err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "tor", err)
				return 1
			}
			torArgs := append([]string(nil), maintenancePGP...)
			if maintenanceArg != "" {
				torArgs = append([]string{maintenanceArg}, torArgs...)
			}
			return runTorCommandAuthorized(binaryName, torArgs, token, stdout, stderr, earlyLang)
		default:
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "unknown_subcommand", "binary", binaryName, "command", "--maintenance", "value", maintenanceCmd))
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "help_for_command", "binary", binaryName, "command", "--maintenance"))
			return 2
		}
		// Scheduler loads its own configuration below; update falls through to
		// the --update block. Other maintenance subcommands return here.
		if maintenanceCmd != "update" && maintenanceCmd != "scheduler" {
			return 0
		}
	}

	// ── Update ────────────────────────────────────────────────────────────────

	if updateCmd != "" {
		// Load config to resolve configured update branch.
		updateCfgFile := filepath.Join(paths.GetConfigDir(appName), "server.yml")
		updateCfg, _ := config.LoadFile(updateCfgFile)
		updateLang := i18n.GetLanguage(langFlag, updateCfg.Server.Lang)
		configuredBranch := updateCfg.Server.Update.Branch
		if configuredBranch == "" {
			configuredBranch = "stable"
		}

		switch {
		case updateCmd == "--help" || updateCmd == "help":
			// "Current" block (PART 23): version, configured branch, and the
			// latest release only when it differs from the running version.
			latest := ""
			helpCtx, helpCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if rel, relErr := updater.CheckForUpdate(helpCtx, Version, configuredBranch, buildEpoch()); relErr == nil && rel != nil {
				latest = rel.TagName
			}
			helpCancel()
			_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_help", "binary", binaryName))
			_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_current", "version", Version, "branch", configuredBranch))
			if latest != "" {
				_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_latest", "latest", latest))
			}
			return 0

		case updateCmd == "check":
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			rel, err := updater.CheckForUpdate(ctx, Version, configuredBranch, buildEpoch())
			if err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "update_check_failed", "binary", binaryName, "error", err.Error()))
				return 1
			}
			if rel == nil {
				_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_up_to_date", "binary", binaryName, "version", Version, "branch", configuredBranch))
			} else {
				_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_available", "old", Version, "new", rel.TagName))
				_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_run_install", "binary", binaryName))
			}
			return 0

		case updateCmd == "yes":
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			rel, err := updater.CheckForUpdate(ctx, Version, configuredBranch, buildEpoch())
			if err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "update_check_failed", "binary", binaryName, "error", err.Error()))
				return 1
			}
			if rel == nil {
				_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_up_to_date", "binary", binaryName, "version", Version, "branch", configuredBranch))
				return 0
			}
			windowsService := runtime.GOOS == "windows" && svcmgr.WindowsServiceInstalled() && svcmgr.GetStatus().Running
			if windowsService && !svcmgr.IsElevated() {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "update_install_failed", "binary", binaryName, "error", "updating a running Windows service requires an elevated process"))
				return 1
			}
			_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_downloading", "binary", binaryName, "version", rel.TagName))
			executable, err := os.Executable()
			if err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "update_install_failed", "binary", binaryName, "error", "could not resolve executable"))
				return 1
			}
			if err := updater.ValidateManualUpdate(executable); err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "update_install_failed", "binary", binaryName, "error", err.Error()))
				return 1
			}
			if err := updater.ClearReadyMarker(paths.GetDataDir(appName), strings.TrimPrefix(rel.TagName, "v")); err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "update_install_failed", "binary", binaryName, "error", "could not prepare update readiness state"))
				return 1
			}
			if err := updater.DoUpdateVersionWithClient(ctx, rel, Version, nil); err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "update_install_failed", "binary", binaryName, "error", err.Error()))
				return 1
			}
			if windowsService {
				if err := updater.WriteWindowsUpdateAttempt(paths.GetDataDir(appName), strings.TrimPrefix(rel.TagName, "v"), svcmgr.WindowsServiceName()); err != nil {
					_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "update_install_failed", "binary", binaryName, "error", "could not prepare service update handoff"))
					return 1
				}
			}
			// PART 22: restart through the service manager when a system
			// service is running; otherwise re-exec the new binary in place.
			if restarted, svcErr := svcmgr.RestartAfterUpdate(); restarted {
				if runtime.GOOS == "windows" && svcmgr.WindowsServiceInstalled() {
					if superviseErr := superviseWindowsServiceUpdate(executable, paths.GetDataDir(appName), strings.TrimPrefix(rel.TagName, "v"), svcErr); superviseErr != nil {
						_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "service_restart_failed", "binary", binaryName, "error", superviseErr.Error()))
						return 1
					}
					return 0
				}
				if svcErr != nil {
					_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "service_restart_failed", "binary", binaryName, "error", svcErr.Error()))
					return 1
				}
				return 0
			}
			if windowsService {
				// The service may have stopped after the initial status check.
				// Start it explicitly so the candidate still passes through the
				// readiness supervisor instead of racing a direct re-exec.
				startErr := svcmgr.StartWindowsServiceForUpdate()
				if superviseErr := superviseWindowsServiceUpdate(executable, paths.GetDataDir(appName), strings.TrimPrefix(rel.TagName, "v"), startErr); superviseErr != nil {
					_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "service_restart_failed", "binary", binaryName, "error", superviseErr.Error()))
					return 1
				}
				return 0
			}
			if err := updater.RestartSelf(); err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "restart_failed", "binary", binaryName, "error", err.Error()))
				return 1
			}
			return 0

		case strings.HasPrefix(updateCmd, "branch"):
			parts := strings.Fields(updateCmd)
			if len(parts) < 2 {
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "branch_usage", "binary", binaryName))
				return 2
			}
			branch, branchOK := updater.NormalizeBranch(parts[1])
			if parts[1] == "" {
				branchOK = false
			}
			switch {
			case branchOK:
				// Persist the branch choice to the config file (server.update.branch).
				if writeErr := config.SetUpdateBranch(updateCfgFile, branch); writeErr != nil {
					_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "branch_persist_failed", "binary", binaryName, "error", writeErr.Error()))
					return 1
				}
				_, _ = fmt.Fprintln(stdout, cliMessage(updateLang, "update_branch_set", "branch", branch))
			default:
				_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "branch_unknown", "binary", binaryName, "branch", parts[1]))
				return 2
			}
			return 0

		default:
			_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "unknown_update_command", "binary", binaryName, "command", updateCmd))
			_, _ = fmt.Fprintln(stderr, cliMessage(updateLang, "help_for_command", "binary", binaryName, "command", "--update"))
			return 2
		}
	}
	if len(positional) > 0 {
		_, _ = fmt.Fprintf(stderr, "Usage: %s [options]\n", binaryName)
		return 2
	}

	// Resolve active language for CLI/startup-banner output (PART 30).
	// The config file has not been loaded at this point, so only the flag and
	// the environment participate here; activeLang is re-resolved after the
	// config load below so server.yml's lang: key takes effect.
	activeLang := i18n.GetLanguage(langFlag, "")

	// ── Daemon ────────────────────────────────────────────────────────────────

	if daemon.ShouldDaemonize(daemonFlag, false) {
		if err := daemon.Daemonize(activeLang); err != nil {
			log.Printf("warning: daemonization failed; continuing in foreground: %v", err)
		}
		// If Daemonize returned without exiting, we are the daemon child.
		// Continue with normal server startup below.
	}

	// ── Application mode ─────────────────────────────────────────────────────

	// Priority order for mode: (1) --mode CLI flag, (2) MODE env var, (3) default "production" (PART 6).
	// Priority order for debug: (1) explicitly supplied --debug value, (2) DEBUG env var,
	// (3) --mode debug/MODE=debug alias (default-on), (4) default false.
	mode.ApplyModeAndDebug(modeFlag, debugFlag, options.DebugSet)
	config.SetDebugLoggingEnabled(mode.IsDebugEnabled())

	if debugFlag {
		log.SetFlags(log.LstdFlags | log.Lshortfile)
		log.Printf("debug mode enabled")
	} else if mode.IsDebugEnabled() {
		log.SetFlags(log.LstdFlags | log.Lshortfile)
		log.Printf("debug mode enabled via DEBUG env var")
	}

	// ── Directory resolution ─────────────────────────────────────────────────

	configDir := paths.GetConfigDir(appName)
	if configFlag != "" {
		configDir = configFlag
	}
	dataDir := paths.GetDataDir(appName)
	logsDir := paths.GetLogsDir(appName)
	cacheDir := paths.GetCacheDir(appName)
	backupDir := paths.GetBackupDir(appName)
	pidFile := paths.GetPIDFile(appName)

	if dataFlag != "" {
		dataDir = dataFlag
		// Spec (PART 4): cache and backup are subdirectories of dataDir.
		// Cascade the override so --data moves all data-relative dirs together,
		// unless the operator has explicitly overridden each one separately.
		if cacheFlag == "" {
			cacheDir = filepath.Join(dataDir, "cache")
		}
		if backupFlag == "" {
			backupDir = filepath.Join(dataDir, "backup")
		}
	}
	if logFlag != "" {
		logsDir = logFlag
	}
	if cacheFlag != "" {
		cacheDir = cacheFlag
	}
	if backupFlag != "" {
		backupDir = backupFlag
	}
	if pidFlag != "" && paths.PIDFilesSupported() {
		pidFile = pidFlag
	}
	// --status is read-only. Docker runs it as root, so loading the full config
	// here could rewrite drop-ins and leave them root-owned after privilege drop.
	if showStatus {
		cfgPath := filepath.Join(configDir, "server.yml")
		port := earlyPortOverride(portFlag)
		if port == "" {
			port = config.PeekServerPort(cfgPath)
		}
		if port == "" {
			port = "80"
		}
		address := addressFlag
		if address == "" {
			address = strings.TrimSpace(os.Getenv("LISTEN"))
		}
		if address == "" {
			address = config.PeekServerAddress(cfgPath)
		}
		probeURL, port, targetErr := statusProbeTarget(port, address, config.PeekServerSSLEnabled(cfgPath))
		if targetErr != nil {
			_, _ = fmt.Fprintf(stdout, "%s: status unavailable\n", binaryName)
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "status_unhealthy", "project_name", binaryName, "error", targetErr.Error()))
			return 1
		}
		transport := &http.Transport{Proxy: nil}
		if strings.HasPrefix(probeURL, "https://") {
			transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		}
		client := &http.Client{Timeout: 5 * time.Second, Transport: transport}
		defer client.CloseIdleConnections()
		request, err := http.NewRequest(http.MethodGet, probeURL, nil)
		if err != nil {
			_, _ = fmt.Fprintf(stdout, "%s: status unavailable\n", binaryName)
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "status_unhealthy", "project_name", binaryName, "error", err.Error()))
			return 1
		}
		request.Header.Set("Accept", "application/json")
		resp, err := client.Do(request)
		if err != nil {
			_, _ = fmt.Fprintf(stdout, "%s: status unavailable\n", binaryName)
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "status_unhealthy", "project_name", binaryName, "error", err.Error()))
			return 1
		}
		var health struct {
			Status string `json:"status"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&health)
		closeErr := resp.Body.Close()
		if decodeErr != nil || closeErr != nil || health.Status == "" {
			detail := "health response was invalid"
			if decodeErr != nil {
				detail = decodeErr.Error()
			} else if closeErr != nil {
				detail = closeErr.Error()
			}
			_, _ = fmt.Fprintf(stdout, "%s: status unavailable\n", binaryName)
			_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "status_unhealthy", "project_name", binaryName, "error", detail))
			return 1
		}
		if health.Status == "healthy" && resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
			_, _ = fmt.Fprintln(stdout, cliMessage(earlyLang, "status_healthy", "project_name", binaryName, "port", port))
			return 0
		}
		detail := health.Status
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			detail = fmt.Sprintf("%s (HTTP %d)", detail, resp.StatusCode)
		}
		_, _ = fmt.Fprintf(stdout, "%s: %s (port %s)\n", binaryName, health.Status, port)
		_, _ = fmt.Fprintln(stderr, cliMessage(earlyLang, "status_unhealthy", "project_name", binaryName, "error", detail))
		return 1
	}

	if err := paths.EnsureDir(configDir); err != nil {
		log.Printf("ERROR: could not prepare instance lock directory: %v", err)
		return 73
	}
	instanceLock, err := acquireSharedInstanceLock(configDir)
	if err != nil {
		log.Printf("ERROR: %v", err)
		return 75
	}
	defer func() { _ = instanceLock.Unlock() }()
	if paths.PIDFilesSupported() {
		running, existingPID, err := pid.CheckPIDFile(pidFile)
		if err != nil {
			log.Printf("ERROR: could not check server PID file: %v", err)
			return 75
		}
		if running {
			log.Printf("ERROR: already running (pid %d)", existingPID)
			return 75
		}
	}

	var pendingAttempt, pendingFinalized *updater.PendingUpdate
	var startupUpdateFailure error
	executable, err := os.Executable()
	if err != nil {
		log.Printf("update: cannot resolve installed binary")
		return 78
	}
	canManagePending := startedElevated || updater.CanManagePendingUpdate(executable)
	if runtime.GOOS == "windows" && !canManagePending {
		pending, consumed, consumeErr := updater.ConsumeWindowsUpdateAttempt(executable, dataDir, Version)
		if consumeErr != nil {
			log.Printf("update: Windows service attempt marker is invalid")
			return 78
		}
		if consumed {
			pendingAttempt = pending
		} else if pending != nil {
			if _, readyErr := os.Stat(updater.ReadyMarkerPath(dataDir, pending.AttemptedVersion)); readyErr != nil {
				log.Printf("update: Windows update recovery requires an elevated startup")
				return 78
			}
		}
	}
	if canManagePending {
		recovery, err := updater.RecoverPendingUpdateWithCallback(executable, dataDir, Version, runtime.GOOS == "windows", func(pending *updater.PendingUpdate) {
			maintenance.AuditMaintenanceEvent(maintenance.AuthOptions{ConfigDir: configDir, DataDir: dataDir, LogDir: logsDir}, "update.rollback_started", map[string]any{
				"previous_version": pending.PreviousVersion, "attempted_version": pending.AttemptedVersion,
				"failure_stage": "readiness", "reason": "candidate did not report readiness",
			})
		})
		if err != nil {
			log.Printf("update: pending transaction recovery failed: %v; manual recovery is required", err)
			if pending, pendingErr := updater.ReadPendingUpdate(executable); pendingErr == nil {
				if rollbackCfg, cfgErr := config.LoadFile(filepath.Join(configDir, "server.yml")); cfgErr == nil {
					rollbackMailer := email.New(&rollbackCfg.Server.Notifications.Email, rollbackCfg.Web.SiteTitle, startupBaseURL(rollbackCfg), rollbackCfg.ResolveFQDN(), rollbackCfg.Server.Lang)
					if rollbackCfg.Server.Notifications.Email.Events.UpdateFailed && rollbackMailer.Enabled() && strings.TrimSpace(rollbackCfg.AdminEmail()) != "" {
						if sendErr := rollbackMailer.Send(rollbackCfg.AdminEmail(), "update_failed", map[string]string{
							"version": pending.AttemptedVersion, "previous_version": pending.PreviousVersion,
							"failure_stage": "rollback", "reason": "previous binary could not be restored; manual recovery is required",
						}); sendErr != nil {
							log.Printf("update: failed to send recovery failure notification: %v", sendErr)
						}
					}
				}
			}
			return 78
		}
		if recovery.RolledBack != nil {
			pending := recovery.RolledBack
			maintenance.AuditMaintenanceEvent(maintenance.AuthOptions{ConfigDir: configDir, DataDir: dataDir, LogDir: logsDir}, "update.rolled_back", map[string]any{
				"previous_version": pending.PreviousVersion, "attempted_version": pending.AttemptedVersion,
				"failure_stage": "readiness", "reason": "candidate did not report readiness",
			})
			if rollbackCfg, cfgErr := config.LoadFile(filepath.Join(configDir, "server.yml")); cfgErr == nil {
				rollbackMailer := email.New(&rollbackCfg.Server.Notifications.Email, rollbackCfg.Web.SiteTitle, startupBaseURL(rollbackCfg), rollbackCfg.ResolveFQDN(), rollbackCfg.Server.Lang)
				if rollbackCfg.Server.Notifications.Email.Events.UpdateFailed && rollbackMailer.Enabled() && strings.TrimSpace(rollbackCfg.AdminEmail()) != "" {
					if err := rollbackMailer.Send(rollbackCfg.AdminEmail(), "update_failed", map[string]string{
						"version": pending.AttemptedVersion, "previous_version": pending.PreviousVersion,
						"failure_stage": "readiness", "reason": "candidate did not report readiness",
					}); err != nil {
						log.Printf("update: failed to send rollback notification: %v", err)
					}
				}
			}
			if err := updater.RestartSelf(); err != nil {
				log.Printf("update: previous binary restored but restart failed")
				return 1
			}
			return 0
		}
		pendingAttempt = recovery.Attempted
		pendingFinalized = recovery.Finalized
	}
	if startedElevated && pendingAttempt == nil {
		updateBranch := "stable"
		if updateCfg, cfgErr := config.LoadFile(filepath.Join(configDir, "server.yml")); cfgErr == nil && updateCfg.Server.Update.Branch != "" {
			updateBranch = updateCfg.Server.Update.Branch
		}
		applied, applyErr := updater.ApplyStagedUpdate(parent, executable, dataDir, Version, updateBranch, buildEpoch(), nil)
		if applyErr != nil {
			startupUpdateFailure = applyErr
			log.Printf("update: staged update was rejected; previous binary remains active: %v", applyErr)
		} else if applied {
			if err := updater.RestartSelf(); err != nil {
				log.Printf("update: candidate installed but restart failed")
				return 1
			}
			return 0
		}
	}

	if err := svcmgr.EnsureServiceAccount(""); err != nil {
		log.Printf("ERROR: could not ensure service account: %v", err)
		return 69
	}

	hasPriorAppState, stateErr := directoryHasStoredState(dataDir)
	if stateErr != nil {
		log.Printf("ERROR: could not inspect application data for reset: %v", stateErr)
		return 78
	}
	databaseDirs := startupDatabaseDirs(dataDir)
	startupDirs := []string{configDir, dataDir, logsDir, cacheDir, backupDir}
	startupDirs = append(startupDirs, databaseDirs...)
	for _, dir := range startupDirs {
		if err := paths.EnsureDir(dir); err != nil {
			log.Printf("warning: could not create directory %s: %v", dir, err)
		}
	}

	// Ensure parent of PID file exists.
	if paths.PIDFilesSupported() {
		if err := paths.EnsureDir(filepath.Dir(pidFile)); err != nil {
			log.Printf("warning: could not create pid file directory: %v", err)
		}
	}
	if err := enforcePrivateStartupPaths(configDir, dataDir, true); err != nil {
		log.Printf("ERROR: %v", err)
		return 73
	}
	reset := false
	recordedSpecVersion := ""
	configSpecVersion := ""
	databaseExistsAtStart := false
	staleDatabaseAtStart := false
	if database.AppReset {
		var configVersionErr error
		_, configSpecVersion, configVersionErr = config.ReadStoredSpecVersion(configDir)
		if configVersionErr != nil {
			log.Printf("ERROR: could not read server specification version: %v", configVersionErr)
			return 78
		}
	}
	if database.AppReset && !database.IsRemoteDriver(runtimeCfg.Database.Type) {
		databasePath, pathErr := database.ResolveSQLitePath(runtimeCfg.Database.Path, sqliteDatabaseDir(dataDir))
		if pathErr != nil {
			log.Printf("ERROR: could not resolve database path for reset check: %v", pathErr)
			return 78
		}
		databaseExists, databaseVersion, versionErr := database.ReadSQLiteSpecVersion(databasePath)
		if versionErr != nil {
			log.Printf("ERROR: could not read database specification version: %v", versionErr)
			return 78
		}
		databaseExistsAtStart = databaseExists
		if databaseExists {
			hasPriorAppState = true
		}
		if databaseExists && !config.SpecVersionAtOrAfterCutoff(databaseVersion) {
			staleDatabaseAtStart = true
			if recordedSpecVersion == "" {
				recordedSpecVersion = databaseVersion
			}
		}
	}
	if shouldResetConfigStore(database.AppReset, configSpecVersion, hasPriorAppState) {
		reset = true
		if recordedSpecVersion == "" {
			recordedSpecVersion = configSpecVersion
		}
	}
	if reset || staleDatabaseAtStart || (database.AppReset && database.IsRemoteDriver(runtimeCfg.Database.Type)) {
		if err := acquireExclusiveInstanceLock(instanceLock); err != nil {
			log.Printf("ERROR: %v", err)
			return 75
		}
	}

	// ── Load config ───────────────────────────────────────────────────────────

	cfgFile := filepath.Join(configDir, "server.yml")

	if err := paths.EnforcePrivatePath(cfgFile, false); err != nil {
		log.Printf("ERROR: %v", err)
		return 73
	}

	// PART 8 early config peeks read only listener values needed before startup.
	earlyConfigPort := config.PeekServerPort(cfgFile)
	earlyConfigAddress := config.PeekServerAddress(cfgFile)
	// This early daemonize peek preserves daemon re-exec before root setup ends;
	// the startup rules currently list only port and address for early reads.
	if maintenanceCmd != "scheduler" && !daemonFlag && daemon.ShouldDaemonize(false, config.PeekServerDaemonize(cfgFile)) {
		if err := daemon.Daemonize(activeLang); err != nil {
			log.Printf("warning: daemonization failed; continuing in foreground: %v", err)
		}
	}
	earlyPort := earlyPortOverride(portFlag)
	if earlyPort == "" {
		earlyPort = earlyConfigPort
	}
	if earlyPort == "" && paths.IsContainer() {
		earlyPort = "80"
	}
	listenAddress := earlyConfigAddress
	if listenAddress == "" {
		listenAddress = "[::]"
	}
	if listen := os.Getenv("LISTEN"); listen != "" {
		listenAddress = listen
	}
	if addressFlag != "" {
		listenAddress = addressFlag
	}
	listenAddrs := earlyListenAddresses(listenAddress, earlyPort)
	var preparedListeners []net.Listener
	if maintenanceCmd != "scheduler" {
		chownPaths := []string{configDir, dataDir, logsDir, cacheDir}
		if paths.PIDFilesSupported() {
			chownPaths = append(chownPaths, filepath.Dir(pidFile))
		}
		chownPaths = append(chownPaths, databaseDirs...)
		listeners, prepareErr := server.PreparePrivilegeDropWithDirectoryOwnership("", "", chownPaths, []string{backupDir}, listenAddrs...)
		if prepareErr != nil {
			log.Printf("startup privilege preparation: %v", prepareErr)
			return 73
		}
		preparedListeners = listeners
	} else {
		chownPaths := []string{configDir, dataDir, logsDir, cacheDir}
		if paths.PIDFilesSupported() {
			chownPaths = append(chownPaths, filepath.Dir(pidFile))
		}
		chownPaths = append(chownPaths, databaseDirs...)
		if _, prepareErr := server.PreparePrivilegeDropWithDirectoryOwnership("", "", chownPaths, []string{backupDir}); prepareErr != nil {
			log.Printf("startup privilege preparation: %v", prepareErr)
			return 73
		}
	}
	defer func() {
		for _, listener := range preparedListeners {
			if listener != nil {
				_ = listener.Close()
			}
		}
	}()

	cfg, err := config.LoadFile(cfgFile)
	if err != nil {
		log.Printf("warning: config load: %v", err)
	}
	if cfg.ResolveFQDN() == "" {
		log.Printf("WARN: public hostname is unresolved; absolute URLs will be unavailable until DOMAIN, a system hostname, HOSTNAME, or a public IP resolves")
	}
	if strings.TrimSpace(cfg.AdminEmail()) == "" {
		log.Printf("WARN: contact.admin.email is empty; email notifications are disabled until it is set")
	}
	if err := config.EnsureMetricsTokens(cfgFile, cfg); err != nil {
		log.Printf("metrics: could not generate or persist service tokens: %v", err)
		return 70
	}
	if cfg.Server.Port == "" {
		cfg.Server.Port = earlyConfigPort
	}
	if cfg.Server.Address == "" && earlyConfigAddress != "" {
		cfg.Server.Address = earlyConfigAddress
	}

	// PART 17: custom email templates override embedded defaults from
	// {config_dir}/template/email/ when present; empty dir falls back silently.
	cfg.Server.Notifications.Email.TemplateDir = filepath.Join(configDir, "template", "email")

	// CLI flag overrides on config.
	if portFlag != "" {
		cfg.Server.Port = portFlag
	}
	if listen := os.Getenv("LISTEN"); listen != "" {
		cfg.Server.Address = listen
	}
	if addressFlag != "" {
		cfg.Server.Address = addressFlag
	}
	if baseurlFlag != "" {
		cfg.Server.BaseURL = baseurlFlag
	}
	// Reconcile the application mode into the config so the health/version response
	// (PART 13) and CSP report-only logic report the mode the server actually runs in.
	// Priority (PART 6): --mode flag → MODE env → config-file mode → default production.
	// mode.Get() already resolved flag+env; a config-file mode applies only when neither was set.
	switch {
	case modeFlag != "":
		cfg.Server.Mode = mode.Get().String()
	case os.Getenv("MODE") != "":
		cfg.Server.Mode = mode.Get().String()
	case cfg.Server.Mode != "":
		if err := mode.Set(cfg.Server.Mode); err != nil {
			log.Printf("warning: invalid config mode %q, using %s: %v", cfg.Server.Mode, mode.Get(), err)
			cfg.Server.Mode = mode.Get().String()
		}
		// Set preserves an explicit --debug or non-empty DEBUG value while
		// applying the config mode's debug-on default when neither was set.
	default:
		cfg.Server.Mode = mode.Get().String()
	}

	// server.debug profiling rates take effect while the debug flag is on (PART 6).
	mode.SetProfileRates(cfg.Server.Debug.BlockProfileRate, cfg.Server.Debug.MutexProfileFraction)

	// Re-resolve the output language now that server.yml is loaded, so the
	// config-file lang: key takes its documented priority-2 position between the
	// --lang flag and the system locale (PART 30).
	activeLang = i18n.GetLanguage(langFlag, cfg.Server.Lang)

	// ── Port resolution (random 64xxx on first run; 80 in container) ──────────

	if err := config.ResolvePort(cfgFile, cfg, paths.IsContainer()); err != nil {
		log.Printf("warning: %v", err)
		if cfg.Server.Port == "" {
			// last-resort fallback
			cfg.Server.Port = "64080"
		}
	}
	if normalizeHTTPSOnlyPort(cfg) && cfg.Server.TLS.LetsEncrypt.Enabled && ssl.ParseChallenge(cfg.Server.TLS.LetsEncrypt.Challenge) == "http-01" {
		log.Printf("WARN: HTTPS-only mode has no HTTP listener; replacing Let's Encrypt http-01 with tls-alpn-01")
		cfg.Server.TLS.LetsEncrypt.Challenge = "tls-alpn-01"
	}

	// ── SMTP auto-detect (first run, host not yet configured) ─────────────────

	if cfg.Server.Notifications.Email.SMTP.Host == "" {
		if host, port, ok := email.AutoDetect(cfg.ResolveFQDN()); ok {
			if applyDetectedSMTP(cfg, host, port) {
				log.Printf("SMTP auto-detected %s:%d", host, port)
			}
		}
	}
	if smtpCfg := &cfg.Server.Notifications.Email; smtpCfg.SMTP.Host != "" {
		if email.SMTPPrivateCertVerificationSkipped(smtpCfg.SMTP.Host, smtpCfg.SMTP.TLS) {
			log.Printf("SMTP host %s is a private address: TLS certificate verification skipped", smtpCfg.SMTP.Host)
		}
		mailer := email.New(smtpCfg, cfg.Web.SiteTitle, startupBaseURL(cfg), cfg.ResolveFQDN(), cfg.Server.Lang)
		if smtpErr := mailer.TestSMTP(); smtpErr != nil {
			smtpCfg.Enabled = false
			log.Printf("warning: email.configured=false: SMTP connection test failed; email notifications disabled: %v", smtpErr)
		} else {
			smtpCfg.Enabled = true
			log.Printf("email.configured=true")
		}
	} else {
		cfg.Server.Notifications.Email.Enabled = false
		log.Printf("warning: email.configured=false: SMTP is not configured; email notifications disabled")
	}

	// ── Config hot-reload watcher ─────────────────────────────────────────────

	cfgMgr := config.NewConfigManager(cfgFile, cfg)

	// ── DataDir in config (used by blocklist middleware and tasks) ───────────

	if cfg.Server.DataDir == "" {
		cfg.Server.DataDir = dataDir
	}

	// ── Database ──────────────────────────────────────────────────────────────

	// Remote database URLs and native connection strings are not filesystem paths.
	remoteDB := database.IsRemoteDriver(cfg.Server.Database.Type)
	databasePath := cfg.DatabaseConnectionString()
	if remoteDB {
	} else {
		resolvedPath, resolveErr := database.ResolveSQLitePath(databasePath, sqliteDatabaseDir(dataDir))
		if resolveErr != nil {
			log.Printf("ERROR: %v", resolveErr)
			return 78
		}
		cfg.Server.Database.Path = resolvedPath
		databasePath = resolvedPath
		if err := paths.EnsureDir(filepath.Dir(cfg.Server.Database.Path)); err != nil {
			log.Printf("warning: db dir: %v", err)
		}
	}
	cacheConfig := database.LocalCacheConfig{
		Path:         configuredDatabaseCachePath(cfg, dataDir),
		SyncInterval: parseDurationOr(cfg.Server.Database.Cache.SyncInterval, 30*time.Second),
		MaxAge:       parseDurationOr(cfg.Server.Database.Cache.MaxAge, time.Hour),
	}
	if remoteDB {
		cacheConfig.EncryptionKey, err = cfg.EncryptionKey()
		if err != nil {
			log.Printf("ERROR: database mirror encryption key: %v", err)
			return 78
		}
		if cacheConfig.Path == "" {
			cacheConfig.Path = filepath.Join(dataDir, "db", "cache.db")
		}
		if err := secureDatabaseMirrorDirectory(filepath.Dir(cacheConfig.Path)); err != nil {
			log.Printf("warning: database cache dir: %v", err)
		}
		cfg.Server.Database.Cache.Path = cacheConfig.Path
	}

	db, err := database.NewDatabaseWithCacheAndTLSAndReset(cfg.Server.Database.Type, databasePath, cfg.Server.Database.Token, database.PoolConfig{
		MaxOpen:     cfg.Server.Database.Pool.MaxOpen,
		MaxIdle:     cfg.Server.Database.Pool.MaxIdle,
		MaxLifetime: cfg.Server.Database.Pool.MaxLifetime,
		MaxIdleTime: cfg.Server.Database.Pool.MaxIdleTime,
	}, cacheConfig, cfg.DatabaseTLSFiles(), func(ctx context.Context) error {
		cacheCfg := cache.Config{
			Type: cfg.Server.Cache.Type, URL: cfg.Server.Cache.URL,
			Host: cfg.Server.Cache.Host, Port: cfg.Server.Cache.Port,
			Username: cfg.Server.Cache.Username, Password: cfg.Server.Cache.Password,
			DB: cfg.Server.Cache.DB, TLS: cfg.Server.Cache.TLS,
			TLSSkipVerify: cfg.Server.Cache.TLSSkipVerify,
			TLSVerify:     cfg.Server.Cache.TLSCA != "" || (cfg.SourceFile("server.cache.tls_skip_verify") != "" && !cfg.Server.Cache.TLSSkipVerify),
			TLSCA:         resolveCacheResetPath(configDir, cfg.Server.Cache.TLSCA),
			TLSCert:       resolveCacheResetPath(configDir, cfg.Server.Cache.TLSCert),
			TLSKey:        resolveCacheResetPath(configDir, cfg.Server.Cache.TLSKey),
			PoolSize:      cfg.Server.Cache.PoolSize, MinIdle: cfg.Server.Cache.MinIdle,
			Prefix: cfg.Server.Cache.Prefix,
		}
		cacheCfg.Timeout = parseDurationOr(cfg.Server.Cache.Timeout, 0)
		cacheCfg.TTL = parseDurationOr(cfg.Server.Cache.TTL, 0)
		store, cacheErr := cache.New(cacheCfg)
		if cacheErr != nil {
			var unavailable *cache.UnavailableError
			if errors.As(cacheErr, &unavailable) {
				return database.CacheUnavailable(cacheErr)
			}
			return cacheErr
		}
		defer func() { _ = store.Close() }()
		return store.Clear(ctx)
	})
	databaseSpecVersion, databaseWasReset := database.DatabaseResetVersion()
	resetRequiresRestart := false
	databaseRecordVersion := databaseSpecVersion
	databaseRecordFound := false
	databaseRecordCurrent := false
	if state, ok := db.(database.ServerStateDB); ok {
		version, found, stateErr := state.GetServerState("spec_version")
		if stateErr != nil {
			log.Printf("database: specification version could not be read: %v", stateErr)
		} else {
			databaseRecordFound = found
			if found {
				databaseRecordVersion = version
				databaseRecordCurrent = config.SpecVersionAtOrAfterCutoff(version)
			}
		}
	}
	if (databaseWasReset || databaseRecordFound) && shouldResetConfigStore(database.AppReset, configSpecVersion, true) {
		reset = true
		if recordedSpecVersion == "" {
			if databaseRecordFound {
				recordedSpecVersion = databaseRecordVersion
			} else {
				recordedSpecVersion = databaseSpecVersion
			}
		}
	}
	if err != nil && !databaseWasReset {
		reset = false
	}
	if databaseWasReset || reset {
		resetVersion := recordedSpecVersion
		resetDirectories := []config.ResetDirectory{}
		var skippedResetPaths []string
		dataOwned := dataFlag == "" && originalDataDirEnv == "" && runtimeCfg.DataDir == ""
		if dataOwned {
			resetDirectories = append(resetDirectories, config.ResetDirectory{Path: dataDir, Keep: []string{"tor", "i2p"}})
		} else {
			skippedResetPaths = append(skippedResetPaths, dataDir)
		}
		cacheOwned := cacheFlag == "" && originalCacheDirEnv == "" && dataFlag == "" && originalDataDirEnv == ""
		if cacheOwned {
			resetDirectories = append(resetDirectories, config.ResetDirectory{Path: cacheDir})
		} else {
			skippedResetPaths = append(skippedResetPaths, cacheDir)
		}
		logOwned := logFlag == "" && originalLogDirEnv == ""
		if logOwned {
			resetDirectories = append(resetDirectories, config.ResetDirectory{Path: logsDir, Keep: []string{"audit.log", "audit.log.anchor", "audit"}})
		} else {
			skippedResetPaths = append(skippedResetPaths, logsDir)
		}
		backupOwned := backupFlag == "" && originalBackupDirEnv == "" && dataFlag == "" && originalDataDirEnv == ""
		if backupOwned {
			resetDirectories = append(resetDirectories, config.ResetDirectory{Path: backupDir})
		} else {
			skippedResetPaths = append(skippedResetPaths, backupDir)
		}
		pathWithinData := func(path string) bool {
			if path == "" {
				return true
			}
			rel, relErr := filepath.Rel(dataDir, path)
			return relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		}
		if !remoteDB && !pathWithinData(databasePath) {
			skippedResetPaths = append(skippedResetPaths, databasePath)
		}
		if remoteDB && !pathWithinData(cacheConfig.Path) {
			skippedResetPaths = append(skippedResetPaths, cacheConfig.Path)
		}
		if databaseRecordCurrent && !remoteDB && dataOwned && pathWithinData(databasePath) {
			resetDirectories = preserveSQLiteDatabaseInReset(resetDirectories, dataDir, databasePath)
		}
		if reset {
			configReset, resetErr := config.ResetManagedApplication(configDir, resetVersion, resetDirectories)
			if resetErr != nil {
				log.Printf("ERROR: could not reset outdated configuration: %v", resetErr)
				return 73
			}
			reset = configReset
			if reset {
				if markerErr := config.SetConfigValue(cfgFile, "server.spec_version", config.CurrentSpecVersion()); markerErr != nil {
					log.Printf("ERROR: reset completed but the current specification version could not be recorded: %v", markerErr)
					return 73
				}
			}
			resetRequiresRestart = true
		}
		if reset && len(skippedResetPaths) > 0 {
			log.Printf("WARN: app reset left configured paths outside its owned directories unchanged: %s", strings.Join(skippedResetPaths, ", "))
		}
	}
	if reset || databaseWasReset {
		recorded := recordedSpecVersion
		if !reset {
			recorded = databaseSpecVersion
		}
		resetScope := "database"
		if reset && databaseWasReset {
			resetScope = "configuration and database"
		} else if reset {
			resetScope = "configuration"
		}
		log.Printf("WARN: %s reset (recorded specification version %q, required reset cutoff %s); configure the application again", resetScope, recorded, config.ResetCutoff)
	}
	if resetRequiresRestart {
		if state, ok := db.(database.ServerStateDB); ok {
			if stateErr := state.PutServerStateIfAbsent("spec_version", config.CurrentSpecVersion()); stateErr != nil {
				log.Printf("ERROR: remote database reset completed but its specification version could not be recorded: %v", stateErr)
			}
		}
		if err := db.Close(); err != nil {
			log.Printf("ERROR: reset completed but database shutdown failed: %v", err)
			return 78
		}
		log.Printf("INFO: application reset complete; restarting with the reset configuration")
		if err := updater.RestartSelf(); err != nil {
			log.Printf("ERROR: reset completed but restart failed: %v", err)
			return 78
		}
		return 0
	}
	if err != nil {
		log.Printf("database: startup is degraded: %v", err)
	}
	if db == nil {
		log.Printf("database: no degraded adapter is available")
		return 70
	}
	defer func() { _ = db.Close() }()
	if state, ok := db.(database.ServerStateDB); ok {
		if cfg.FirstRun || databaseWasReset || (!remoteDB && !databaseExistsAtStart) || (configSpecVersion == "" && !hasPriorAppState) {
			if stateErr := state.PutServerStateIfAbsent("spec_version", config.CurrentSpecVersion()); stateErr != nil {
				log.Printf("database: specification version could not be recorded: %v", stateErr)
			}
		}
		if configSpecVersion == "" && !hasPriorAppState {
			if configErr := config.SetConfigValue(cfgFile, "server.spec_version", config.CurrentSpecVersion()); configErr != nil {
				log.Printf("database: configuration specification version could not be recorded: %v", configErr)
			}
		}
		if databaseRecordCurrent && configSpecVersion != databaseRecordVersion {
			if syncErr := config.SetConfigValue(cfgFile, "server.spec_version", databaseRecordVersion); syncErr != nil {
				log.Printf("database: configuration specification version could not be synchronized: %v", syncErr)
			}
		}
	}

	log.Printf("%s %s — database: %s (%s)", appName, Version, db.Type(), safeDatabaseURL(databasePath))
	if err := task.CleanupUpdateStaging(dataDir); err != nil {
		log.Printf("warning: update staging cleanup: %v", err)
	}
	if err := maintenance.RecoverPGPRotation(configDir, db); err != nil {
		log.Printf("security: recover interrupted PGP key rotation: %v", err)
		return 70
	}

	// Construct the server before registering background tasks that use its
	// Tor-aware outbound client and GeoIP controls.
	srv := server.New(db, cfg, cfgMgr, Version, CommitID, BuildDate, configDir, dataDir)
	defer func() {
		if err := srv.PersistRequestStats(); err != nil {
			log.Printf("server: request statistics could not be persisted during shutdown: %v", err)
		}
	}()
	if pendingAttempt != nil {
		ready := updater.StartReadinessWatchdog(60*time.Second, os.Exit)
		srv.SetUpdateReadyFn(func() {
			if err := updater.MarkReady(dataDir, pendingAttempt.AttemptedVersion); err != nil {
				log.Printf("update: could not write readiness marker")
				return
			}
			ready()
		})
	}
	srv.SetPreparedListeners(preparedListeners)

	// ── Background scheduler ──────────────────────────────────────────────────

	sched := scheduler.New(db)
	if maintenanceCmd == "scheduler" {
		sched.SetLockOwner(fmt.Sprintf("cli:%d", os.Getpid()))
	}

	// Scheduler timezone (PART 18): use the configured IANA zone with a stable fallback.
	schedTZ := strings.TrimSpace(cfg.Server.Scheduler.Timezone)
	const defaultSchedulerTimezone = "America/New_York"
	if schedTZ == "" {
		schedTZ = defaultSchedulerTimezone
	}
	loc, err := time.LoadLocation(schedTZ)
	if err != nil {
		log.Printf("warning: invalid scheduler.timezone %q, using default %q", schedTZ, defaultSchedulerTimezone)
		loc, err = time.LoadLocation(defaultSchedulerTimezone)
	}
	if err != nil {
		log.Printf("warning: default scheduler timezone %q cannot load; using UTC", defaultSchedulerTimezone)
		loc = time.UTC
	}
	sched.SetLocation(loc)

	// Catch-up window (PART 18): re-run tasks missed while down within this span.
	if w := strings.TrimSpace(cfg.Server.Scheduler.CatchUpWindow); w != "" {
		if d, err := time.ParseDuration(w); err != nil {
			log.Printf("scheduler: invalid catch_up_window %q, using default: %v", w, err)
		} else if d > 0 {
			sched.SetCatchUpWindow(d)
		}
	}

	// Project-specific: expire and burn-after pastes every 10 minutes.
	logSchedErr(sched.Register("expire-pastes", "Expire Pastes", "@every 10m", true, func(ctx context.Context) error {
		n, err := db.DeleteExpiredPastes()
		if err != nil {
			return err
		}
		b, _ := db.DeleteBurnedPastes()
		if n+b > 0 {
			log.Printf("scheduler: removed %d expired + %d burned pastes", n, b)
		}
		return nil
	}))

	// Build the mailer once for task email dispatch (PART 17: backup/ssl events).
	// The mailer is fail-open — if SMTP is unconfigured, Enabled() returns false
	// and all email sends are silently skipped.
	taskMailer := email.New(&cfg.Server.Notifications.Email, cfg.Web.SiteTitle, startupBaseURL(cfg), cfg.ResolveFQDN(), cfg.Server.Lang)
	taskOperatorEmail := strings.TrimSpace(cfg.AdminEmail())

	// JSON Lines audit log (AI.md server.logs.audit): configuration, security,
	// backup, and server-lifecycle events, one JSON object per line. Built here
	// so backup tasks can record backup.skipped_disk_full events.
	ac := cfg.Server.Logging.Audit
	if os.Geteuid() != 0 && ac.Group != "" {
		log.Printf("logging: ignoring logging.audit_log.group %q outside system mode", ac.Group)
		ac.Group = ""
	}
	auditW := audit.New(audit.Config{
		Enabled:          ac.Enabled,
		Dir:              logsDir,
		Filename:         ac.Filename,
		Format:           ac.Format,
		ProjectName:      "cairnbin",
		VendorName:       "apimgr",
		ProductVersion:   Version,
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
	if mirror, ok := db.(audit.Mirror); ok {
		auditW.SetMirror(mirror)
	}
	if pendingFinalized != nil {
		task.AuditUpdateInstalled(auditW, pendingFinalized.PreviousVersion, pendingFinalized.AttemptedVersion)
		task.NotifyUpdateInstalled(taskMailer, taskOperatorEmail, cfg.Server.Notifications.Email.Events.UpdateInstalled,
			pendingFinalized.PreviousVersion, pendingFinalized.AttemptedVersion, cfg.Server.Update.Branch)
	}
	if startupUpdateFailure != nil {
		details := map[string]any{"version": "unknown", "failure_stage": "verification", "reason": "staged update could not be verified or installed"}
		auditW.Log(audit.Entry{Event: "update.failed", Severity: audit.SeverityError, Result: audit.ResultFailure, Details: details})
		if cfg.Server.Notifications.Email.Events.UpdateFailed && taskMailer.Enabled() && taskOperatorEmail != "" {
			if err := taskMailer.Send(taskOperatorEmail, "update_failed", map[string]string{
				"version": "unknown", "previous_version": Version,
				"failure_stage": "verification", "reason": "staged update could not be verified or installed",
			}); err != nil {
				log.Printf("update: failed to send update failure notification: %v", err)
			}
		}
	}
	for _, key := range []string{
		"server.token",
		"server.security.encryption_key",
		"server.metrics.prometheus.token",
		"server.metrics.grafana.token",
		"server.metrics.loki.token.pull",
	} {
		if cfg.SourceFile(key) == "generated" {
			auditW.Log(audit.Entry{
				Event:    "config.secret_generated",
				Severity: audit.SeverityInfo,
				Result:   audit.ResultSuccess,
				Details:  map[string]any{"key": key},
			})
		}
	}

	// Logging manager (AI.md server.logs): owns access/server/error/app/auth/
	// debug log files plus scheduled rotation for audit.log and security.log.
	logCfg := cfg.Server.Logging
	// Compliance standards set a minimum audit retention that overrides a
	// shorter configured keep policy (PART 11 Compliance Requirements Matrix).
	auditKeep := logging.EnforceMinimumAge(ac.Retention, cfg.Server.Compliance.AuditRetentionYears()*365)
	if auditKeep != ac.Retention {
		log.Printf("compliance: audit log retention %q raised to %q to meet the enabled standards' minimum retention", ac.Retention, auditKeep)
	}
	logMgr := logging.New(logging.Options{
		Dir:       logsDir,
		Level:     logCfg.Level,
		Compress:  logCfg.Compress,
		Tag:       appName,
		DebugGate: mode.IsDebugEnabled,
		Remote: logging.RemoteOptions{
			IncludeDebug: logCfg.IncludeDebug,
			Secrets:      configuredLogSecrets(cfg),
			OnDrop:       metric.RecordRemoteLogDropped,
			Loki: logging.RemoteLokiOptions{
				Enabled:       cfg.Server.Metrics.Loki.Enabled,
				PushURL:       cfg.Server.Metrics.Loki.URL,
				TenantID:      cfg.Server.Metrics.Loki.Tenant,
				AuthType:      lokiAuthType(cfg.Server.Metrics.Loki),
				BearerToken:   cfg.Server.Metrics.Loki.Token.Push,
				Username:      cfg.Server.Metrics.Loki.Username,
				Password:      cfg.Server.Metrics.Loki.Password,
				Service:       "cairnbin",
				Environment:   cfg.Server.Metrics.Loki.Environment,
				BatchSize:     cfg.Server.Metrics.Loki.BatchSize,
				FlushInterval: cfg.Server.Metrics.Loki.FlushInterval,
				QueueCapacity: cfg.Server.Metrics.Loki.QueueCapacity,
				IncludeDebug:  cfg.Server.Metrics.Loki.Debug,
			},
			Syslog: logging.RemoteSyslogOptions{
				Enabled:        logCfg.Syslog.Enabled,
				Address:        logCfg.Syslog.Address,
				Transport:      logCfg.Syslog.Transport,
				AppName:        logCfg.Syslog.AppName,
				Facility:       logCfg.Syslog.Facility,
				ConfigDir:      configDir,
				VerifyPeer:     logCfg.Syslog.TLS.VerifyPeer == nil || *logCfg.Syslog.TLS.VerifyPeer,
				CAFile:         logCfg.Syslog.TLS.CAFile,
				ClientCertFile: logCfg.Syslog.TLS.ClientCertFile,
				ClientKeyFile:  logCfg.Syslog.TLS.ClientKeyFile,
				IncludeDebug:   logCfg.Syslog.ForwardDebug,
			},
		},
		Access: logging.FileOptions{
			Enabled:  true,
			Filename: logCfg.Access.Filename,
			Format:   logCfg.Access.Format,
			Custom:   logCfg.Access.Custom,
			Rotate:   logCfg.Access.Rotate,
			Keep:     logCfg.Access.Keep,
		},
		Server: logFileOpts(logCfg.Server),
		Error:  logFileOpts(logCfg.Error),
		App:    logFileOpts(logCfg.App),
		Auth: logging.FileOptions{
			Enabled:  true,
			Filename: logCfg.Auth.Filename,
			Format:   logCfg.Auth.Format,
			Rotate:   logCfg.Auth.Rotate,
			Keep:     logCfg.Auth.Keep,
		},
		Debug: logging.FileOptions{
			Enabled:  logCfg.Debug.Enabled,
			Filename: logCfg.Debug.Filename,
			Format:   logCfg.Debug.Format,
			Custom:   logCfg.Debug.Custom,
			Rotate:   logCfg.Debug.Rotate,
			Keep:     logCfg.Debug.Keep,
		},
		Audit: logging.FileOptions{
			Enabled:  ac.Enabled,
			Filename: ac.Filename,
			Rotate:   ac.Rotate,
			Keep:     auditKeep,
			Group:    ac.Group,
		},
		Security: logFileOpts(logCfg.Security),
	})
	logMgr.SetAuditRotationHook(auditW.PrepareRotation)
	auditW.SetRemoteHook(func(level, line string) { logMgr.RemoteEvent("audit", level, line) })
	defer logMgr.Close()
	previousLogWriter, previousLogFlags := log.Writer(), log.Flags()
	log.SetOutput(logMgr.StandardLogWriter())
	log.SetFlags(0)
	defer func() {
		log.SetOutput(previousLogWriter)
		log.SetFlags(previousLogFlags)
	}()

	// Required PART 18 tasks — full implementations in src/task/task.go.
	logSchedErr(sched.Register("ssl_renewal", "SSL Renewal", "0 3 * * *", true,
		task.SSLRenewalWithEmail(task.SSLRenewalConfig{
			ConfigDir:         configDir,
			FQDN:              cfg.ResolveFQDN(),
			Renew:             srv.RenewManagedCertificate,
			OperatorEmail:     taskOperatorEmail,
			Mailer:            taskMailer,
			SendExpiring:      cfg.Server.Notifications.Email.Events.SSLExpiring,
			SendRenewed:       cfg.Server.Notifications.Email.Events.SSLRenewed,
			SendRenewalFailed: cfg.Server.Notifications.Email.Events.SSLRenewalFailed,
		})))
	blocklistUpdate := task.BlocklistUpdateWithClient(dataDir, srv.OutboundHTTPClient(), blocklistSources(cfg)...)
	updateBlocklists := func(ctx context.Context) error {
		err := blocklistUpdate(ctx)
		srv.ReloadBlocklists()
		return err
	}
	blocklistSchedule := "0 4 * * *"
	if !cfg.Server.Security.Blocklists.AutomaticUpdatesEnabled() {
		blocklistSchedule = "@manual"
	}
	logSchedErr(sched.Register("blocklist_update", "Blocklist Update", blocklistSchedule, true, updateBlocklists))
	logSchedErr(sched.Register("dataset_health", "Dataset Health Checks", "@every 60s", true, func(context.Context) error {
		srv.RefreshDatasetChecks()
		return nil
	}))
	logSchedErr(sched.Register("health_probe", "Core Health Probes", "@every 30s", true, func(context.Context) error {
		srv.RefreshCoreHealthChecks()
		return nil
	}))
	logSchedErr(sched.Register("request_stats_flush", "Request Statistics Flush", "@every 60s", true, func(context.Context) error {
		return srv.PersistRequestStats()
	}))
	cveTask := task.NVDUpdate(dataDir, nvdTaskConfig(cfg), srv.OutboundHTTPClient())
	trivyCfg := cfg.Data.Trivy
	// PART 18: trivy has no scheduled task of its own — cve_update owns both the
	// NVD CVE feed and the Trivy vulnerability database.
	logSchedErr(sched.Register("cve_update", "CVE Update", "0 5 * * *", true, func(ctx context.Context) error {
		cveErr := cveTask(ctx)
		trivyErr := task.TrivyUpdateWithClient(ctx, dataDir, trivyCfg.Source, trivyCfg.Enabled, srv.OutboundHTTPClient())
		srv.RefreshDatasetChecks()
		return errors.Join(cveErr, trivyErr)
	}))
	logSchedErr(sched.Register("token_cleanup", "Token Cleanup", "@every 15m", true, func(ctx context.Context) error {
		removedChallenges := srv.CleanupExpiredSimpleCaptchaChallenges()
		if removedChallenges > 0 {
			log.Printf("scheduler: removed %d expired simple-captcha challenges", removedChallenges)
		}
		n, err := db.DeleteExpiredAPITokens()
		if err != nil {
			return err
		}
		if n > 0 {
			log.Printf("scheduler: removed %d expired/revoked API tokens", n)
		}
		ownerDB, hasOwnerDB := db.(database.OwnerDB)
		if hasOwnerDB {
			if _, err := ownerDB.DeleteExpiredTokenViewNonces(); err != nil {
				return err
			}
		}
		if cfg.Server.Tokens.IdlePurgeDays > 0 {
			if hasOwnerDB {
				purged, err := ownerDB.PurgeIdleOwners(cfg.Server.Tokens.IdlePurgeDays)
				if err != nil {
					return err
				}
				if purged > 0 {
					log.Printf("scheduler: purged %d idle owners", purged)
				}
			}
		}
		return nil
	}))
	logSchedErr(sched.Register("keyserver_retry", "PGP Keyserver Retry", "@every 15m", true, func(ctx context.Context) error {
		return srv.RetryKeyserverPublications(ctx)
	}))
	logSchedErr(sched.RegisterInLocation("log_rotation", "Log Rotation", "0 0 * * *", true, time.UTC,
		task.LogRotation(logMgr)))
	if reportDB, ok := db.(interface {
		DeleteExpiredSecurityReports(time.Time) (int64, error)
	}); ok {
		logSchedErr(sched.Register("security_cleanup", "Security Report Cleanup", "30 3 * * *", true, func(ctx context.Context) error {
			cutoff := time.Now().AddDate(0, 0, -cfg.Server.Security.Reports.RetentionDays)
			deleted, err := reportDB.DeleteExpiredSecurityReports(cutoff)
			if err != nil {
				return fmt.Errorf("security_cleanup: delete expired reports: %w", err)
			}
			if deleted > 0 {
				log.Printf("security_cleanup: removed %d expired closed report(s)", deleted)
			}
			if cleaner, ok := db.(interface {
				DeleteExpiredPreviousAppSecrets(time.Time) (int64, error)
			}); ok {
				retired, err := cleaner.DeleteExpiredPreviousAppSecrets(time.Now().UTC())
				if err != nil {
					return fmt.Errorf("security_cleanup: retire expired secret versions: %w", err)
				}
				if retired > 0 {
					log.Printf("security_cleanup: retired %d expired secret version(s)", retired)
				}
			}
			policy, err := logging.ParseKeep(auditKeep)
			if err != nil {
				return fmt.Errorf("security_cleanup: parse audit retention: %w", err)
			}
			if policy.Mode != "forever" {
				horizon := 90 * 24 * time.Hour
				if policy.Mode == "age" {
					horizon = policy.Age
				}
				mirror, ok := db.(interface {
					DeleteAuditMirrorBefore(time.Time) (int64, error)
				})
				if !ok {
					return fmt.Errorf("security_cleanup: database does not support audit mirror retention")
				}
				deleted, err := mirror.DeleteAuditMirrorBefore(time.Now().UTC().Add(-horizon))
				if err != nil {
					return fmt.Errorf("security_cleanup: prune audit mirror: %w", err)
				}
				if deleted > 0 {
					log.Printf("security_cleanup: pruned %d audit mirror row(s)", deleted)
				}
			}
			srv.CleanupRotatedPGPKey()
			return nil
		}))
	}
	logSchedErr(sched.Register("cookie_key_rotation", "Cookie Signing Key Rotation", "20 3 * * *", true, func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		rotator, ok := db.(interface {
			RotateCookieSigningKeyIfDue(time.Time, time.Duration, time.Duration) (bool, error)
		})
		if !ok {
			return fmt.Errorf("cookie key rotation is unsupported by the configured database")
		}
		now := time.Now().UTC()
		rotated, err := rotator.RotateCookieSigningKeyIfDue(now, 90*24*time.Hour, 7*24*time.Hour)
		if err != nil {
			return fmt.Errorf("cookie key rotation: %w", err)
		}
		if rotated && auditW != nil {
			auditW.Log(audit.Entry{
				Event:    "security.cookie_signing_key_rotated",
				Severity: audit.SeverityInfo,
				Actor:    audit.Actor{Type: "system", Source: "scheduler"},
				Reason:   "scheduled 90-day rotation",
				Details:  map[string]any{"recovered": false},
				Result:   audit.ResultSuccess,
			})
		}
		return nil
	}))
	diskLow := cfg.Server.Notifications.DiskLow
	diskInterval := 5 * time.Minute
	if configured, err := time.ParseDuration(strings.TrimSpace(diskLow.CheckInterval)); err == nil && configured > 0 {
		diskInterval = configured
	}
	diskRepeat := 24 * time.Hour
	if configured, err := time.ParseDuration(strings.TrimSpace(diskLow.Repeat)); err == nil && configured > 0 {
		diskRepeat = configured
	}
	diskSchedule := "@every " + diskInterval.String()
	logSchedErr(sched.Register("disk_check", "Disk Space Low Check", diskSchedule, diskLow.Enabled,
		task.DiskCheck(task.DiskLowConfig{
			Paths:            []string{dataDir, logsDir, backupDir},
			ThresholdPercent: diskLow.ThresholdPercent,
			Repeat:           diskRepeat,
			OperatorEmail:    taskOperatorEmail,
			Mailer:           taskMailer,
			Log:              logMgr.Server,
		})))
	databaseError := cfg.Server.Notifications.DatabaseError
	databaseInterval := time.Minute
	if configured, err := time.ParseDuration(strings.TrimSpace(databaseError.CheckInterval)); err == nil && configured > 0 {
		databaseInterval = configured
	}
	databaseRepeat := 24 * time.Hour
	if configured, err := time.ParseDuration(strings.TrimSpace(databaseError.Repeat)); err == nil && configured > 0 {
		databaseRepeat = configured
	}
	databaseProbe := func(ctx context.Context) error {
		if probe, ok := db.(database.ConnectionProbe); ok {
			return probe.CheckConnection(ctx)
		}
		return db.Ping()
	}
	var mirrorLifecycle databaseMirrorLifecycle
	if mirror, ok := db.(databaseMirrorLifecycle); ok {
		mirrorLifecycle = mirror
		startDatabaseMirrorMonitor(parent, mirror, databaseRepeat, databaseError.Enabled,
			taskOperatorEmail, taskMailer, logMgr.Server, os.Stderr, auditW)
	}
	var mirrorStatus func() (degraded, syncing, usable bool)
	var mirrorReplaying func() bool
	if mirrorLifecycle != nil {
		mirrorStatus = mirrorLifecycle.MirrorStatus
		mirrorReplaying = mirrorLifecycle.MirrorReplaying
	}
	logSchedErr(sched.Register("database_check", "Database Connection Check", "@every "+databaseInterval.String(), databaseError.Enabled,
		task.DatabaseCheck(task.DatabaseCheckConfig{
			Enabled:         databaseError.Enabled,
			Failures:        databaseError.Failures,
			Repeat:          databaseRepeat,
			OperatorEmail:   taskOperatorEmail,
			Mailer:          taskMailer,
			Probe:           databaseProbe,
			Log:             logMgr.Server,
			MirrorStatus:    mirrorStatus,
			MirrorReplaying: mirrorReplaying,
		})))
	backupCfg := task.BackupConfig{
		ProjectName:        appName,
		ConfigDir:          configDir,
		DataDir:            dataDir,
		BackupDir:          backupDir,
		AppVersion:         Version,
		Password:           cfg.Server.Backup.EncryptionPassword,
		ConnectionTLSFiles: backupConnectionTLSFiles(cfg, configDir),
		ExternalTLSCert:    backupExternalTLSPath(cfg, configDir, true),
		ExternalTLSKey:     backupExternalTLSPath(cfg, configDir, false),
		DatabaseDriver:     cfg.Server.Database.Type,
		DatabasePath:       cfg.Server.Database.Path,
		Database:           db,
		OperatorEmail:      taskOperatorEmail,
		Mailer:             taskMailer,
		SendOnComplete:     cfg.Server.Notifications.Email.Events.BackupComplete,
		SendOnFailed:       cfg.Server.Notifications.Email.Events.BackupFailed,
		Retention: task.BackupRetention{
			MaxBackups:   cfg.Server.Backup.Retention.MaxBackups,
			KeepWeekly:   cfg.Server.Backup.Retention.KeepWeekly,
			KeepMonthly:  cfg.Server.Backup.Retention.KeepMonthly,
			KeepYearly:   cfg.Server.Backup.Retention.KeepYearly,
			MaxTotalSize: cfg.Server.Backup.Retention.MaxTotalSize,
		},
		DiskThreshold: cfg.Server.Maintenance.Cleanup.DiskThreshold,
		Audit:         auditW,
		Compliance:    cfg.Server.Compliance.Enabled,
	}
	// PART 21: warn at startup while backups are unencrypted; the warning stops
	// once backup.encryption.password is set.
	if cfg.Server.Backup.EncryptionPassword == "" {
		log.Printf("WARN: backup encryption not configured; backups are NOT encrypted (set backup.encryption.password in secrets.yml)")
	}
	logSchedErr(sched.Register("backup_daily", "Backup Daily", "0 2 * * *", true,
		task.BackupDaily(backupCfg)))
	logSchedErr(sched.Register("backup_hourly", "Backup Hourly", "@hourly", false,
		task.BackupHourly(backupCfg)))
	// Public IP refresh (startup step 16, AI.md:10593): runs at startup and
	// every 12h; the schedule is hardcoded per spec, not operator-configurable.
	config.RefreshPublicIP()
	logSchedErr(sched.Register("public_ip_refresh", "Public IP Refresh", "@every 12h", true, func(ctx context.Context) error {
		config.RefreshPublicIP()
		return nil
	}))
	logSchedErr(sched.Register("healthcheck_self", "Health Check", "@every 5m", true, func(ctx context.Context) error {
		addr := net.JoinHostPort(strings.Trim(cfg.Server.Address, "[]"), cfg.Server.Port)
		return healthcheckSelf(ctx, addr, cfg)
	}))

	// ── Runtime detection (PART 7/8) ──────────────────────────────────────────
	// Detect hostname and CPU count at startup — never hardcode these values.

	hostname, hostErr := os.Hostname()
	if hostErr != nil {
		hostname = "unknown"
		log.Printf("warning: could not detect hostname: %v", hostErr)
	}
	numCPU := runtime.NumCPU()
	log.Printf("host: %s | cpus: %d | mode: %s", hostname, numCPU, mode.Get())

	// ── HTTP server ───────────────────────────────────────────────────────────

	srv.SetEmailConfigChangeFn(func(nextEmail config.EmailConfig, nextLanguage string) {
		resolvedLanguage := i18n.GetLanguage("", nextLanguage)
		updated := nextEmail
		updated.Enabled = false
		if strings.TrimSpace(updated.SMTP.Host) != "" {
			probe := email.New(&updated, cfg.Web.SiteTitle, startupBaseURL(cfg), cfg.ResolveFQDN(), resolvedLanguage)
			if smtpErr := probe.TestSMTP(); smtpErr != nil {
				log.Printf("warning: email.configured=false: SMTP connection test failed after config reload; email notifications disabled: %v", smtpErr)
			} else {
				updated.Enabled = true
				log.Printf("email.configured=true")
			}
		} else {
			log.Printf("warning: email.configured=false: SMTP is not configured; email notifications disabled")
		}
		taskMailer.SetConfig(&updated)
		taskMailer.SetLanguage(resolvedLanguage)
	})
	srv.SetLogDir(logsDir)
	srv.SetAuditWriter(auditW)
	cfgMgr.SetReloadRejectedHook(srv.AuditConfigReloadRejected)
	srv.SetLogManager(logMgr)

	// Temporary IP blocks auto-release when their duration expires (PART 11):
	// checked every minute by the scheduler.
	logSchedErr(sched.Register("ip_block_cleanup", "IP Block Cleanup", "@every 1m", true, func(ctx context.Context) error {
		srv.SweepIPBlocks()
		return nil
	}))

	// Weekly GeoIP database refresh (Sunday 03:00).
	logSchedErr(sched.Register("geoip_update", "GeoIP Update", "0 3 * * 0", true, func(ctx context.Context) error {
		if err := srv.UpdateGeoIP(); err != nil {
			return err
		}
		log.Printf("scheduler: geoip databases updated")
		return nil
	}))
	logSchedErr(sched.SetTimeout("geoip_update", 90*time.Minute))

	// A disabled overlay has no scheduled task; registration is conditional on
	// the provider being active, matching PART 18 mode-bound task behavior.
	if srv.TorEnabled() {
		logSchedErr(sched.Register("tor_health", "Tor Health", "@every 10m", true,
			task.TorHealth(srv.TorRunning, srv.TorRestart)))
	}

	// I2P health check (PART 18): only registered when the eepsite is opt-in
	// enabled — there is no I2P provider to watch otherwise.
	if cfg.Server.I2P.Enabled {
		logSchedErr(sched.Register("i2p_health", "I2P Health", "@every 10m", true,
			task.I2PHealth(srv.I2PRunning, srv.I2PRestart)))
	}

	// Daily update check (PART 18/22): runs at 06:00, notify-only by default;
	// auto-installs when server.update.auto_install is true (default false).
	var updateExit atomic.Bool
	stagedUpdate := make(chan struct{}, 1)
	requestUpdateRestart := func() {
		updateExit.Store(true)
		select {
		case stagedUpdate <- struct{}{}:
		default:
		}
	}
	logSchedErr(sched.Register("update_check", "Update Check", "0 6 * * *", true,
		task.UpdateCheck(Version, cfg.Server.Update.Branch, buildEpoch(), taskOperatorEmail, cfg.Server.Update.AutoInstall, cfg.Server.Update.DeferDuration(),
			cfg.Server.Notifications.Email.Events.UpdateAvailable, cfg.Server.Notifications.Email.Events.UpdateStaged,
			cfg.Server.Notifications.Email.Events.UpdateFailed,
			taskMailer, auditW, dataDir, startedElevated, requestUpdateRestart, srv.OutboundHTTPClient())))

	// Retry policy (PART 18). Network-dependent tasks retry on failure by
	// default with a 1h base delay; operators override per task in server.yml.
	sched.SetRetry("blocklist_update", true, time.Hour, 0)
	sched.SetRetry("cve_update", true, time.Hour, 0)
	skippableTasks := map[string]bool{
		"geoip_update": true, "blocklist_update": true, "cve_update": true,
		"update_check": true, "backup_daily": true, "backup_hourly": true, "disk_check": true, "database_check": true,
	}
	for id, tc := range cfg.Server.Scheduler.Tasks {
		if tc.Schedule != "" {
			if !schedulerTaskScheduleOverridable(id) {
				log.Printf("scheduler: ignoring configured schedule for %s; the schedule is fixed", id)
			} else if id == "blocklist_update" && !cfg.Server.Security.Blocklists.AutomaticUpdatesEnabled() {
				log.Printf("scheduler: ignoring configured schedule for blocklist_update because security.blocklists.auto_update is false")
			} else if err := sched.SetSchedule(id, tc.Schedule); err != nil {
				log.Printf("scheduler: invalid configured schedule for %s: %v", id, err)
			}
		}
		if tc.Enabled != nil {
			if !skippableTasks[id] {
				if !*tc.Enabled {
					log.Printf("scheduler: task %s is critical and cannot be disabled", id)
				}
			} else if *tc.Enabled {
				sched.EnableTask(id)
			} else {
				sched.DisableTask(id)
			}
		}
		retryEnabled := id == "blocklist_update" || id == "cve_update"
		if tc.RetryOnFail != nil {
			retryEnabled = *tc.RetryOnFail
		}
		delay := time.Duration(0)
		if tc.RetryDelay != "" {
			if parsed, err := time.ParseDuration(tc.RetryDelay); err == nil {
				delay = parsed
			}
		}
		sched.SetRetry(id, retryEnabled, delay, 0)
		if tc.Timeout != "" {
			timeout, parseErr := time.ParseDuration(tc.Timeout)
			if parseErr != nil {
				log.Printf("scheduler: invalid configured timeout for %s: %v", id, parseErr)
			} else if err := sched.SetTimeout(id, timeout); err != nil {
				log.Printf("scheduler: invalid configured timeout for %s: %v", id, err)
			}
		}
	}

	// Failure notification + audit logging (PART 18 task execution flow): every
	// run is audited; failures also send a scheduler_error email to the operator.
	sched.SetLogger(logMgr.Server)
	sched.SetNotifier(schedulerNotifier(cfg, auditW))

	if maintenanceCmd == "scheduler" {
		schedulerAuth := maintenance.AuthOptions{
			ConfigDir:   configDir,
			DataDir:     dataDir,
			DBPath:      paths.GetDBPath(appName),
			LogDir:      paths.GetLogsDir(appName),
			ServiceUser: appName,
			WasRoot:     maintenanceWasRoot,
		}
		if err := maintenance.AuthorizeScheduler(schedulerAuth); err != nil {
			writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler", err)
			return 1
		}
		if err := sched.LoadPersistedState(); err != nil {
			writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler state", err)
			return 1
		}
		var taskID string
		if len(maintenancePGP) > 0 {
			taskID = maintenancePGP[0]
		}
		switch maintenanceArg {
		case "list":
			if err := maintenance.PrintSchedulerTasks(stdout, sched.GetTasks()); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler list", err)
				return 1
			}
		case "show":
			if taskID == "" {
				_, _ = fmt.Fprintln(stderr, "Usage: "+binaryName+" --maintenance scheduler show <id>")
				return 2
			}
			state, ok := sched.GetTask(taskID)
			if !ok {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler show", fmt.Errorf("task %q not found", taskID))
				return 1
			}
			if err := maintenance.PrintSchedulerTask(stdout, state); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler show", err)
				return 1
			}
		case "history":
			if taskID == "" {
				_, _ = fmt.Fprintln(stderr, "Usage: "+binaryName+" --maintenance scheduler history <id>")
				return 2
			}
			history, err := db.ListTaskHistory(taskID, 20)
			if err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler history", err)
				return 1
			}
			if err := maintenance.PrintSchedulerHistory(stdout, history); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler history", err)
				return 1
			}
		case "run":
			if taskID == "" {
				_, _ = fmt.Fprintln(stderr, "Usage: "+binaryName+" --maintenance scheduler run <id>")
				return 2
			}
			if err := sched.RunNow(taskID); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler run", err)
				return 1
			}
			maintenance.AuditMaintenanceEvent(schedulerAuth, "scheduler.task_manual_run", map[string]any{"task_id": taskID})
			_, _ = fmt.Fprintf(stdout, "Task %s completed.\n", taskID)
		case "enable", "disable":
			if taskID == "" {
				_, _ = fmt.Fprintf(stderr, "Usage: %s --maintenance scheduler %s <id>\n", binaryName, maintenanceArg)
				return 2
			}
			if _, ok := sched.GetTask(taskID); !ok {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler "+maintenanceArg, fmt.Errorf("task %q not found", taskID))
				return 1
			}
			if !skippableTasks[taskID] {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler "+maintenanceArg, fmt.Errorf("task %q is required and cannot be disabled or enabled manually", taskID))
				return 1
			}
			enabled := maintenanceArg == "enable"
			if err := maintenance.SetSchedulerTaskEnabled(configDir, taskID, enabled); err != nil {
				writeMaintenanceFailure(stderr, earlyLang, binaryName, "scheduler "+maintenanceArg, err)
				return 1
			}
			if enabled {
				sched.EnableTask(taskID)
			} else {
				sched.DisableTask(taskID)
			}
			maintenance.AuditMaintenanceEvent(schedulerAuth, "scheduler.task_"+map[bool]string{true: "enabled", false: "disabled"}[enabled], map[string]any{"task_id": taskID, "source": "cli"})
			_, _ = fmt.Fprintf(stdout, "Task %s %sd.\n", taskID, maintenanceArg)
		default:
			_, _ = fmt.Fprintf(stderr, "Usage: %s --maintenance scheduler {list|show|run|enable|disable|history} [id]\n", binaryName)
			return 2
		}
		return 0
	}

	// Register scheduler health callback with the server for /server/healthz.
	srv.SetSchedulerHealthFn(sched.Healthy)
	srv.SetSchedulerStatus(sched)
	srv.SetSchedulerStopFn(sched.Stop)
	srv.SetAfterPrivilegeDropFn(func() {
		// Startup step 16 runs user-owned maintenance work after privilege drop
		// and before Tor/I2P or the HTTP listener starts.
		if err := task.RetentionSweep(backupCfg); err != nil {
			log.Printf("backup: startup retention sweep: %v", err)
		}
		sched.Start()
		if srv.BlocklistsNeedBootstrap() {
			go func() {
				if state, ok := sched.GetTask("blocklist_update"); ok && state.Enabled {
					if err := sched.RunNow("blocklist_update"); err != nil && !errors.Is(err, scheduler.ErrTaskAlreadyRunning) {
						log.Printf("blocklist: startup bootstrap failed: %v", err)
					}
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
				defer cancel()
				if err := updateBlocklists(ctx); err != nil {
					log.Printf("blocklist: startup bootstrap failed: %v", err)
				}
			}()
		}
		if task.NVDNeedsBootstrap(dataDir) {
			go func() {
				if err := sched.RunNow("cve_update"); err != nil && !errors.Is(err, scheduler.ErrTaskAlreadyRunning) {
					log.Printf("cve_update: startup bootstrap failed: %v", err)
				}
			}()
		}
		srv.RefreshCoreHealthChecks()
	})

	// ── PID file ──────────────────────────────────────────────────────────────
	// WritePIDFile also calls CheckPIDFile; it exits non-zero if another
	// instance of our binary is already running. Skipped entirely inside a
	// container: the container runtime supervises the process, so a PID file is
	// never created or checked there (PART 8).

	if paths.PIDFilesSupported() {
		if err := pid.WritePIDFile(pidFile); err != nil {
			log.Printf("warning: pid file unavailable; continuing without it: %v", err)
		} else {
			defer pid.RemovePIDFile(pidFile) //nolint:errcheck
		}
	}

	addr := net.JoinHostPort(strings.Trim(cfg.Server.Address, "[]"), cfg.Server.Port)

	// runServer is the shared startup closure used both for interactive mode
	// and for the Windows Service Control Manager path.
	runServer := func(serviceStop <-chan struct{}) uint32 {
		ctx, cancel := context.WithCancel(parent)
		defer cancel()

		// Graceful-shutdown signals (platform-specific set, PART 8).
		sig := make(chan os.Signal, 1)
		platformsignal.NotifyShutdown(sig)

		// Non-shutdown platform signals (Unix only): SIGHUP ignored (config
		// auto-reloads), SIGUSR1 reopens logs, SIGUSR2 dumps a status summary.
		platformsignal.InstallPlatformSignals(
			func() {
				log.Printf("SIGUSR1: reopening log files")
				if err := logMgr.Reopen(); err != nil {
					log.Printf("reopen logs: %v", err)
				}
			},
			func() {
				log.Printf("SIGUSR2: status pid=%d version=%s mode=%s listen=%s goroutines=%d",
					os.Getpid(), Version, string(mode.Get()), addr, runtime.NumGoroutine())
			},
		)

		stopCfgMgr := make(chan struct{})
		cfgMgr.Start(stopCfgMgr, srv.OnConfigChange, func(next *config.Config) {
			for id, taskConfig := range next.Server.Scheduler.Tasks {
				if taskConfig.Schedule != "" {
					if !schedulerTaskScheduleOverridable(id) {
						log.Printf("scheduler: ignoring reloaded schedule for %s; the schedule is fixed", id)
					} else if err := sched.SetSchedule(id, taskConfig.Schedule); err != nil {
						log.Printf("scheduler: invalid reloaded schedule for %s: %v", id, err)
					}
				}
				if taskConfig.Enabled != nil && skippableTasks[id] {
					if *taskConfig.Enabled {
						sched.EnableTask(id)
					} else {
						sched.DisableTask(id)
					}
				}
				retryEnabled := id == "blocklist_update" || id == "cve_update"
				if taskConfig.RetryOnFail != nil {
					retryEnabled = *taskConfig.RetryOnFail
				}
				delay := time.Duration(0)
				if taskConfig.RetryDelay != "" {
					delay, _ = time.ParseDuration(taskConfig.RetryDelay)
				}
				sched.SetRetry(id, retryEnabled, delay, 0)
				if taskConfig.Timeout != "" {
					timeout, parseErr := time.ParseDuration(taskConfig.Timeout)
					if parseErr != nil {
						log.Printf("scheduler: invalid reloaded timeout for %s: %v", id, parseErr)
					} else if err := sched.SetTimeout(id, timeout); err != nil {
						log.Printf("scheduler: invalid reloaded timeout for %s: %v", id, err)
					}
				}
			}
		})

		go func() {
			reason := "signal"
			select {
			case <-sig:
				if svcmgr.ConsumeUpdateRestartMarker() {
					reason = "update restart"
				}
			case <-serviceStop:
				reason = "service stop"
			case <-parent.Done():
				reason = "context cancellation"
				if svcmgr.ConsumeUpdateRestartMarker() {
					reason = "update restart"
				}
			case <-stagedUpdate:
				reason = "update restart"
			}
			log.Printf("shutting down…")
			logMgr.Server("info", "server shutting down")
			srv.SetShutdownReason(reason)
			if paths.PIDFilesSupported() {
				pid.RemovePIDFile(pidFile) //nolint:errcheck
			}
			close(stopCfgMgr)
			cancel()
		}()

		// Resolve public URLs now; the server invokes the banner callback
		// only after privilege drop, overlay startup, and listener startup.
		publicURL := startupBaseURL(cfg)
		srv.SetStartupBannerFn(func() {
			// Overlay URLs are only included after their managed services finish
			// startup, so the banner reflects the address actually serving traffic.
			torURL := ""
			if onion := srv.TorOnionAddress(); onion != "" {
				torURL = "http://" + onion
			}
			var overlayURLs []string
			if address := srv.I2PAddress(); address != "" {
				overlayURLs = append(overlayURLs, "http://"+address)
			}
			urls := []string{}
			if strings.TrimSpace(publicURL) != "" {
				urls = append(urls, publicURL)
			}
			var listening []string
			if publicIP := config.PublicIP(); publicIP != "" {
				for _, port := range strings.Split(cfg.Server.Port, ",") {
					port = strings.TrimSpace(port)
					if port != "" {
						listening = append(listening, net.JoinHostPort(publicIP, port))
					}
				}
			}
			adminToken := startupAdminToken(cfg)
			emitStartupOutput(os.Stdout, banner.ServerBannerInfo{
				AppName:         appName,
				Version:         Version,
				AppMode:         mode.GetAppModeString(),
				StartupDatetime: startupBannerTime(time.Now(), serverTimezone()),
				URLs:            urls,
				OnionURL:        torURL,
				I2PURL:          strings.Join(overlayURLs, ", "),
				AdminToken:      adminToken,
				Lang:            activeLang,
				RunningAs:       effectiveIdentity(),
				Listening:       listening,
			}, cfg.FirstRun, addr, cfgFile)
		})
		if err := srv.Run(ctx, addr); err != nil {
			log.Printf("server: %v", err)
			logMgr.Error("server run failed", "error", err.Error())
			if runErr != nil {
				*runErr = fmt.Errorf("server run failed: %w", err)
			}
		}
		if updateExit.Load() && runErr != nil {
			*runErr = &ExitError{Code: 75}
		}
		if runErr != nil && *runErr != nil {
			var exitErr *ExitError
			if errors.As(*runErr, &exitErr) && exitErr.Code > 0 {
				return uint32(exitErr.Code)
			}
			return 1
		}
		return 0
	}

	// On Windows, if we were started by the SCM, hand control to the service
	// handler. On all other platforms (and interactive Windows), run directly.
	if svcmgr.IsWindowsService() {
		if err := svcmgr.RunAsWindowsServiceWithStopAndExit(appName, runServer); err != nil {
			log.Printf("windows service handler failed")
			if runErr != nil {
				*runErr = fmt.Errorf("windows service handler failed: %w", err)
			}
			return 1
		}
		if runErr != nil && *runErr != nil {
			return 1
		}
		return 0
	}

	runServer(nil)
	if runErr != nil && *runErr != nil {
		return 1
	}
	return 0
}

func secureDatabaseMirrorDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

// superviseWindowsServiceUpdate waits for candidate readiness and finalizes
// the transaction. A failed SCM start or readiness timeout restores the prior
// image while the service is stopped, then starts that restored service.
func superviseWindowsServiceUpdate(binary, dataDir, candidateVersion string, startErr error) error {
	if startErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		readyErr := updater.WaitForReadyMarker(ctx, dataDir, candidateVersion)
		cancel()
		if readyErr == nil {
			pending, err := updater.ReadPendingUpdate(binary)
			if err != nil {
				return err
			}
			if err := updater.FinalizePendingUpdate(binary, dataDir, candidateVersion); err != nil {
				return err
			}
			if pending != nil {
				maintenance.AuditMaintenanceEvent(maintenance.AuthOptions{
					ConfigDir: paths.GetConfigDir(appName), DataDir: dataDir, LogDir: paths.GetLogsDir(appName),
				}, "update.installed", map[string]any{
					"previous_version": pending.PreviousVersion,
					"new_version":      pending.AttemptedVersion,
				})
			}
			return nil
		}
		startErr = fmt.Errorf("candidate did not report readiness: %w", readyErr)
	}
	if err := svcmgr.StopWindowsServiceForUpdate(); err != nil {
		return fmt.Errorf("%v; could not stop candidate service for rollback: %w", startErr, err)
	}
	if err := updater.ClearWindowsUpdateAttemptMarkers(dataDir, candidateVersion); err != nil {
		return fmt.Errorf("%v; could not retire Windows service attempt markers: %w", startErr, err)
	}
	recovery, err := updater.RecoverPendingUpdateWithCallback(binary, dataDir, Version, true, func(pending *updater.PendingUpdate) {
		maintenance.AuditMaintenanceEvent(maintenance.AuthOptions{
			ConfigDir: paths.GetConfigDir(appName), DataDir: dataDir, LogDir: paths.GetLogsDir(appName),
		}, "update.rollback_started", map[string]any{
			"previous_version":  pending.PreviousVersion,
			"attempted_version": pending.AttemptedVersion,
			"failure_stage":     "readiness",
			"reason":            "Windows service did not report readiness",
		})
	})
	if err != nil {
		return fmt.Errorf("%v; rollback failed: %w", startErr, err)
	}
	if recovery.RolledBack == nil {
		return fmt.Errorf("%v; rollback did not restore the previous version", startErr)
	}
	rolledBack := recovery.RolledBack
	maintenance.AuditMaintenanceEvent(maintenance.AuthOptions{
		ConfigDir: paths.GetConfigDir(appName), DataDir: dataDir, LogDir: paths.GetLogsDir(appName),
	}, "update.rolled_back", map[string]any{
		"previous_version":  rolledBack.PreviousVersion,
		"attempted_version": rolledBack.AttemptedVersion,
		"failure_stage":     "readiness",
		"reason":            "Windows service did not report readiness",
	})
	if rollbackCfg, cfgErr := config.LoadFile(filepath.Join(paths.GetConfigDir(appName), "server.yml")); cfgErr == nil {
		rollbackMailer := email.New(&rollbackCfg.Server.Notifications.Email, rollbackCfg.Web.SiteTitle, startupBaseURL(rollbackCfg), rollbackCfg.ResolveFQDN(), rollbackCfg.Server.Lang)
		if rollbackCfg.Server.Notifications.Email.Events.UpdateFailed && rollbackMailer.Enabled() && strings.TrimSpace(rollbackCfg.AdminEmail()) != "" {
			if notifyErr := rollbackMailer.Send(rollbackCfg.AdminEmail(), "update_failed", map[string]string{
				"version":          rolledBack.AttemptedVersion,
				"previous_version": rolledBack.PreviousVersion,
				"failure_stage":    "readiness",
				"reason":           "Windows service did not report readiness",
			}); notifyErr != nil {
				log.Printf("update: failed to send rollback notification: %v", notifyErr)
			}
		}
	}
	if err := svcmgr.StartWindowsServiceForUpdate(); err != nil {
		return fmt.Errorf("%v; previous version was restored but service restart failed: %w", startErr, err)
	}
	return fmt.Errorf("%v; previous version was restored and restarted", startErr)
}

// torControlEnvelope decodes the standard {"ok":bool,"data"/"error"+"message"}
// response envelope returned by every /server/tor/* internal endpoint
// (AI.md PART 31.1).
type torControlEnvelope struct {
	OK      bool            `json:"ok"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Message string          `json:"message"`
}

// torServerBaseURL detects whether a server is already running, mirroring the
// --status probe (config-resolved port + HTTP GET to the healthz endpoint,
// AI.md PART 8/31.1 — "no new discovery mechanism is introduced"). The CLI
// always runs on the same host as the server, so control requests target
// loopback explicitly; the internal /server/tor/* endpoints are themselves
// loopback-gated.
func torServerBaseURL(tcConfigDir string) (string, bool) {
	statusCfg, _ := config.LoadFile(filepath.Join(tcConfigDir, "server.yml"))
	portSpec := statusCfg.Server.Port
	if portSpec == "" {
		portSpec = "80"
	}
	httpPort, httpsPort := config.SplitPorts(portSpec)
	port, scheme := httpPort, "http"
	if httpsPort != "" && httpPort == "" {
		port, scheme = httpsPort, "https"
	} else if httpsPort == "" && (statusCfg.Server.TLS.Enabled || port == "443") {
		scheme = "https"
	}
	if port == "" {
		return "", false
	}
	apiVersion := strings.TrimSpace(statusCfg.Server.APIVersion)
	if apiVersion == "" {
		apiVersion = "v1"
	}
	baseURL := scheme + "://127.0.0.1:" + port
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		Proxy: nil,
		// HTTPS-only loopback probes cannot validate an operator-managed certificate.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	resp, err := client.Get(baseURL + "/api/" + apiVersion + "/server/healthz")
	if err != nil {
		return "", false
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 500 {
		return "", false
	}
	return baseURL, true
}

func healthcheckSelf(ctx context.Context, addr string, cfg *config.Config) error {
	host, portSpec, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("healthcheck_self: invalid bound address: %w", err)
	}
	httpPort, httpsPort := config.SplitPorts(portSpec)
	port := httpPort
	scheme := "http"
	if httpsPort != "" {
		port, scheme = httpsPort, "https"
	} else if cfg.Server.TLS.Enabled {
		scheme = "https"
	}
	if port == "" {
		return fmt.Errorf("healthcheck_self: bound listener has no port")
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::", "[::]":
		host = "::1"
	}
	apiVersion := strings.TrimSpace(cfg.Server.APIVersion)
	if apiVersion == "" {
		apiVersion = "v1"
	}
	u := url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(host, port),
		Path:   "/api/" + apiVersion + "/server/healthz",
	}
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("healthcheck_self: create request: %w", err)
	}
	// Certificate verification is disabled because the probe calls its own listener.
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy:           nil,
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("healthcheck_self: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusServiceUnavailable {
		return fmt.Errorf("healthcheck_self: unexpected HTTP status %d", resp.StatusCode)
	}
	return nil
}

// torControlRequest issues an HTTP request to one of the running server's
// internal /server/tor/* control endpoints (AI.md PART 31.1) and decodes the
// response envelope. body is sent as-is (no Content-Type assumed) — callers
// that need JSON must marshal it themselves.
func torControlRequest(method, baseURL, urlPath string, body []byte, contentType string, tokens ...string) (*torControlEnvelope, error) {
	var reqBody io.Reader
	if body != nil {
		reqBody = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, baseURL+urlPath, reqBody)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if len(tokens) > 0 && tokens[0] != "" {
		req.Header.Set("Authorization", "Bearer "+tokens[0])
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var env torControlEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if !env.OK {
		msg := env.Message
		if msg == "" {
			msg = "request failed"
		}
		return &env, fmt.Errorf("%s", msg)
	}
	return &env, nil
}

// torControlTorInfo mirrors server.TorInfo for decoding /server/tor/status
// and /server/tor/restart responses.
type torControlTorInfo struct {
	Enabled  bool                 `json:"enabled"`
	Running  bool                 `json:"running"`
	Status   string               `json:"status"`
	Hostname string               `json:"hostname"`
	Vanity   torControlVanityInfo `json:"vanity"`
}

// torControlVanityInfo mirrors tor.VanityStatus for decoding the vanity
// progress block of /server/tor/status and /server/tor/vanity/* responses
// (AI.md PART 31.1, "Progress").
type torControlVanityInfo struct {
	State          string   `json:"state"`
	Prefix         string   `json:"prefix"`
	Workers        int      `json:"workers"`
	Attempts       uint64   `json:"attempts"`
	Rate           float64  `json:"rate"`
	ElapsedSeconds float64  `json:"elapsed_seconds"`
	Candidates     []string `json:"candidates"`
}

// printTorInfo renders a torControlTorInfo the same way the on-disk fallback
// status output reads, followed by the vanity-search block whenever a search
// is running or a candidate is waiting.
func printTorInfo(stdout io.Writer, info torControlTorInfo, languages ...string) {
	lang := "en"
	if len(languages) > 0 {
		lang = i18n.GetLanguage(languages[0], "")
	}
	if !info.Enabled {
		_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_disabled"))
		printVanityInfo(stdout, info.Vanity, lang)
		return
	}
	if !info.Running {
		_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_not_running"))
		printVanityInfo(stdout, info.Vanity, lang)
		return
	}
	_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_connected"))
	if info.Hostname != "" {
		_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(lang, "tor_address", "address", info.Hostname))
	}
	printVanityInfo(stdout, info.Vanity, lang)
}

// printVanityInfo renders the vanity-search progress block. Nothing is printed
// while the search is idle with no candidates on disk. Attempt counts are
// approximate (per-worker counters, sampled).
func printVanityInfo(stdout io.Writer, v torControlVanityInfo, languages ...string) {
	lang := "en"
	if len(languages) > 0 {
		lang = i18n.GetLanguage(languages[0], "")
	}
	if v.State == "" || (v.State == "idle" && len(v.Candidates) == 0) {
		return
	}
	state := v.State
	switch state {
	case "idle":
		state = cliMessage(lang, "tor_state_idle")
	case "running":
		state = cliMessage(lang, "tor_state_running")
	case "found":
		state = cliMessage(lang, "tor_state_found")
	}
	_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_vanity_title", "state", state))
	if v.Prefix != "" {
		_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(lang, "tor_prefix", "prefix", v.Prefix))
	}
	if v.Workers > 0 {
		_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(lang, "tor_workers", "count", v.Workers))
	}
	if v.State == "running" {
		_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(lang, "tor_attempts", "count", v.Attempts, "rate", v.Rate, "elapsed", v.ElapsedSeconds))
	}
	for _, c := range v.Candidates {
		_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(lang, "tor_candidate", "candidate", c))
	}
}

// confirmInput is the reader destructive-action confirmation prompts read
// from. It is a variable so tests can drive the prompt without a terminal.
var confirmInput io.Reader = os.Stdin

// confirmDestructive prints prompt and returns true only when the operator
// answers "y"/"yes". Used by the destructive Tor identity operations
// (regenerate, vanity apply) — the current .onion address stops working
// permanently once either completes (AI.md PART 31.1).
func confirmDestructive(stdout io.Writer, prompt string) bool {
	_, _ = fmt.Fprintf(stdout, "%s [y/N]: ", prompt)
	reader := bufio.NewReader(confirmInput)
	line, _ := reader.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	default:
		return false
	}
}

// runTorCommand implements the "{project_name} --maintenance tor <subcommand>" surface
// (AI.md PART 31.1). Tor is configured via server.yml and CLI only — there is
// no public REST API for it. The server binary owns the embedded Tor
// process, so mutating subcommands reach it over the internal, loopback-only
// /server/tor/* control channel; "status"/"validate" fall back to reading
// on-disk state when no server is detected.
func runTorCommand(binaryName string, args []string, stdout, stderr io.Writer, languages ...string) int {
	return runTorCommandAuthorized(binaryName, args, "", stdout, stderr, languages...)
}

func runTorCommandAuthorized(binaryName string, args []string, operatorToken string, stdout, stderr io.Writer, languages ...string) int {
	requestedLang := "en"
	if len(languages) > 0 {
		requestedLang = i18n.GetLanguage(languages[0], "")
	}
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, cliMessage(requestedLang, "required_action", "binary", binaryName, "command", "--maintenance tor"))
		_, _ = fmt.Fprintln(stderr, cliMessage(requestedLang, "tor_usage", "binary", binaryName))
		return 2
	}

	tcConfigDir := paths.GetConfigDir(appName)
	tcDataDir := paths.GetDataDir(appName)
	tcCfg, _ := config.LoadFileReadOnly(filepath.Join(tcConfigDir, "server.yml"))
	torLang := i18n.GetLanguage(requestedLang, tcCfg.Server.Lang)
	torCfg := tor.Config{
		Binary:                    tcCfg.Server.Tor.Binary,
		UseNetwork:                tcCfg.Server.Tor.UseNetwork,
		MaxCircuits:               tcCfg.Server.Tor.MaxCircuits,
		CircuitTimeout:            tcCfg.Server.Tor.CircuitTimeout,
		BootstrapTimeout:          tcCfg.Server.Tor.BootstrapTimeout,
		SafeLogging:               tcCfg.Server.Tor.SafeLogging,
		MaxStreamsPerCircuit:      tcCfg.Server.Tor.MaxStreamsPerCircuit,
		CloseCircuitOnStreamLimit: tcCfg.Server.Tor.CloseCircuitOnStreamLimit,
		BandwidthRate:             tcCfg.Server.Tor.BandwidthRate,
		BandwidthBurst:            tcCfg.Server.Tor.BandwidthBurst,
		MaxMonthlyBandwidth:       tcCfg.Server.Tor.MaxMonthlyBandwidth,
		NumIntroPoints:            tcCfg.Server.Tor.NumIntroPoints,
		VirtualPort:               tcCfg.Server.Tor.VirtualPort,
		ConfigDir:                 tcConfigDir,
		DataDir:                   tcDataDir,
		LogDir:                    paths.GetLogsDir(appName),
	}

	baseURL, serverUp := torServerBaseURL(tcConfigDir)

	sub := args[0]
	switch sub {
	case "status":
		if serverUp {
			env, err := torControlRequest(http.MethodGet, baseURL, "/server/tor/status", nil, "", operatorToken)
			if err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "status", "error", err.Error()))
				return 1
			}
			var info torControlTorInfo
			if err := json.Unmarshal(env.Data, &info); err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "status", "error", err.Error()))
				return 1
			}
			printTorInfo(stdout, info, torLang)
			return 0
		}
		info := torControlTorInfo{Enabled: tcCfg.Server.Tor.Enabled, Status: "stopped"}
		if data, err := os.ReadFile(filepath.Join(tcDataDir, "tor", "site", "hostname")); err == nil {
			info.Hostname = strings.TrimSpace(string(data))
		}
		printTorInfo(stdout, info, torLang)
		return 0

	case "validate":
		if serverUp {
			env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/validate", nil, "", operatorToken)
			if err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "validate", "error", err.Error()))
				return 1
			}
			var data struct {
				Valid  bool `json:"valid"`
				Checks []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
					Detail string `json:"detail"`
				} `json:"checks"`
			}
			if err := json.Unmarshal(env.Data, &data); err != nil {
				_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "validate", "error", err.Error()))
				return 1
			}
			for _, c := range data.Checks {
				label := cliMessage(torLang, "tor_label_ok")
				switch c.Status {
				case "warn":
					label = cliMessage(torLang, "tor_label_warn")
				case "fail":
					label = cliMessage(torLang, "tor_label_fail")
				}
				_, _ = fmt.Fprintf(stdout, "  [%s]   %s: %s\n", label, c.Name, c.Detail)
			}
			if !data.Valid {
				_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "invalid_configuration", "binary", binaryName, "command", "--maintenance tor validate"))
				return 1
			}
			_, _ = fmt.Fprintln(stdout, cliMessage(torLang, "tor_config_valid"))
			return 0
		}
		return validateTorConfig(binaryName, torCfg, stdout, stderr, torLang)

	case "restart":
		if !serverUp {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_no_server"))
			return 1
		}
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/restart", nil, "", operatorToken)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "restart", "error", err.Error()))
			return 1
		}
		var info torControlTorInfo
		if err := json.Unmarshal(env.Data, &info); err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "restart", "error", err.Error()))
			return 1
		}
		_, _ = fmt.Fprintln(stdout, cliMessage(torLang, "tor_restart_done"))
		if info.Hostname != "" {
			_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(torLang, "tor_address", "address", info.Hostname))
		}
		return 0

	case "regenerate":
		if !serverUp {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_no_server"))
			return 1
		}
		if !confirmDestructive(stdout, cliMessage(torLang, "tor_replace_prompt")) {
			_, _ = fmt.Fprintln(stdout, cliMessage(torLang, "tor_aborted"))
			return 1
		}
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/regenerate", nil, "", operatorToken)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "regenerate", "error", err.Error()))
			return 1
		}
		var data struct {
			Hostname string `json:"hostname"`
		}
		if err := json.Unmarshal(env.Data, &data); err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "regenerate", "error", err.Error()))
			return 1
		}
		_, _ = fmt.Fprintln(stdout, cliMessage(torLang, "tor_regenerate_done"))
		if data.Hostname != "" {
			_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(torLang, "tor_address", "address", data.Hostname))
		}
		return 0

	case "vanity":
		if len(args) < 2 {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "required_action", "binary", binaryName, "command", "--maintenance tor vanity"))
			return 2
		}
		return runTorVanityAuthorized(binaryName, args[1], args[2:], baseURL, serverUp, operatorToken, stdout, stderr, torLang)

	case "import-keys":
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "required_action", "binary", binaryName, "command", "--maintenance tor import-keys"))
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_import_usage", "binary", binaryName))
			return 2
		}
		if !serverUp {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_no_server"))
			return 1
		}
		keyPath, err := filepath.Abs(strings.TrimSpace(args[1]))
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "import-keys", "error", err.Error()))
			return 1
		}
		if _, err := os.Stat(keyPath); err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "import-keys", "error", err.Error()))
			return 1
		}
		reqBody, err := json.Marshal(map[string]string{"path": keyPath})
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "import-keys", "error", err.Error()))
			return 1
		}
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/import-keys", reqBody, "application/json", operatorToken)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "import-keys", "error", err.Error()))
			return 1
		}
		var data struct {
			Hostname string `json:"hostname"`
		}
		if err := json.Unmarshal(env.Data, &data); err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_operation_error", "binary", binaryName, "action", "import-keys", "error", err.Error()))
			return 1
		}
		_, _ = fmt.Fprintln(stdout, cliMessage(torLang, "tor_keys_imported"))
		if data.Hostname != "" {
			_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(torLang, "tor_address", "address", data.Hostname))
		}
		return 0

	default:
		_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "unknown_subcommand", "binary", binaryName, "command", "tor", "value", sub))
		_, _ = fmt.Fprintln(stderr, cliMessage(torLang, "tor_usage", "binary", binaryName))
		return 2
	}
}

// validateTorConfig checks the Tor configuration and directory state without
// starting a Tor process: binary presence, directory writability, and the
// virtual port range. Does not touch the network or any running instance.
func validateTorConfig(binaryName string, cfg tor.Config, stdout, stderr io.Writer, languages ...string) int {
	lang := "en"
	if len(languages) > 0 {
		lang = i18n.GetLanguage(languages[0], "")
	}
	ok := true
	bin := tor.FindBinary(cfg.Binary)
	if bin == "" {
		_, _ = fmt.Fprintf(stdout, "  [%s] %s\n", cliMessage(lang, "tor_label_warn"), cliMessage(lang, "tor_binary_missing"))
	} else {
		_, _ = fmt.Fprintf(stdout, "  [%s]   %s\n", cliMessage(lang, "tor_label_ok"), cliMessage(lang, "tor_binary_path", "path", bin))
	}
	if cfg.VirtualPort <= 0 || cfg.VirtualPort > 65535 {
		_, _ = fmt.Fprintf(stdout, "  [%s] %s\n", cliMessage(lang, "tor_label_fail"), cliMessage(lang, "tor_virtual_port_invalid", "port", cfg.VirtualPort))
		ok = false
	} else {
		_, _ = fmt.Fprintf(stdout, "  [%s]   %s\n", cliMessage(lang, "tor_label_ok"), cliMessage(lang, "tor_virtual_port", "port", cfg.VirtualPort))
	}
	for _, dir := range []string{filepath.Join(cfg.ConfigDir, "tor"), filepath.Join(cfg.DataDir, "tor")} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			_, _ = fmt.Fprintf(stdout, "  [%s] %s: %v\n", cliMessage(lang, "tor_label_fail"), dir, err)
			ok = false
			continue
		}
		_, _ = fmt.Fprintf(stdout, "  [%s]   %s\n", cliMessage(lang, "tor_label_ok"), cliMessage(lang, "tor_directory_writable", "path", dir))
	}
	if !ok {
		_, _ = fmt.Fprintln(stderr, cliMessage(lang, "invalid_configuration", "binary", binaryName, "command", "--maintenance tor validate"))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_config_valid"))
	return 0
}

// runTorVanity dispatches "tor vanity {start|stop|apply}" to the running
// server's internal /server/tor/vanity/* control endpoints (AI.md PART 31.1).
// The search itself runs in-process inside the server — it brute-forces v3
// onion keypairs the same way mkp224o does, with no external tool dependency —
// so every subcommand requires a live server; there is no on-disk fallback.
// "start" takes a prefix (1-6 chars of the base32 onion charset) and an
// optional --workers count; "stop" cancels a running search but keeps the
// candidates already written to disk; "apply" swaps a found candidate into the
// live hidden-service identity after a destructive-action confirmation.
func runTorVanity(binaryName, action string, rest []string, baseURL string, serverUp bool, stdout, stderr io.Writer, languages ...string) int {
	return runTorVanityAuthorized(binaryName, action, rest, baseURL, serverUp, "", stdout, stderr, languages...)
}

func runTorVanityAuthorized(binaryName, action string, rest []string, baseURL string, serverUp bool, operatorToken string, stdout, stderr io.Writer, languages ...string) int {
	lang := "en"
	if len(languages) > 0 {
		lang = i18n.GetLanguage(languages[0], "")
	}
	if !serverUp {
		_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_no_server"))
		return 1
	}
	switch action {
	case "start":
		prefix, workers, err := parseVanityStartArgs(rest)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity start", "error", err.Error()))
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_vanity_usage", "binary", binaryName))
			return 2
		}
		if prefix == "" {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "maintenance_argument_required", "binary", binaryName, "command", "--maintenance tor vanity start", "argument", "prefix"))
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_vanity_usage", "binary", binaryName))
			return 2
		}
		body := map[string]interface{}{"prefix": prefix}
		if workers > 0 {
			body["workers"] = workers
		}
		reqBody, err := json.Marshal(body)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity start", "error", err.Error()))
			return 1
		}
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/vanity/start", reqBody, "application/json", operatorToken)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity start", "error", err.Error()))
			return 1
		}
		var data torControlVanityInfo
		if err := json.Unmarshal(env.Data, &data); err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity start", "error", err.Error()))
			return 1
		}
		_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_search_started", "prefix", data.Prefix, "count", data.Workers))
		_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_watch", "binary", binaryName))
		_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_apply_hint", "binary", binaryName))
		return 0

	case "stop":
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/vanity/stop", nil, "", operatorToken)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity stop", "error", err.Error()))
			return 1
		}
		var data struct {
			Stopped bool                 `json:"stopped"`
			Vanity  torControlVanityInfo `json:"vanity"`
		}
		if err := json.Unmarshal(env.Data, &data); err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity stop", "error", err.Error()))
			return 1
		}
		if !data.Stopped {
			_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_no_search"))
		} else {
			_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_search_stopped"))
		}
		printVanityInfo(stdout, data.Vanity, lang)
		return 0

	case "apply":
		address := ""
		if len(rest) > 0 {
			address = strings.TrimSpace(rest[0])
		}
		if !confirmDestructive(stdout, cliMessage(lang, "tor_replace_prompt")) {
			_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_aborted"))
			return 1
		}
		reqBody, err := json.Marshal(map[string]string{"address": address})
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity apply", "error", err.Error()))
			return 1
		}
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/vanity/apply", reqBody, "application/json", operatorToken)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity apply", "error", err.Error()))
			return 1
		}
		var data struct {
			Hostname string `json:"hostname"`
		}
		if err := json.Unmarshal(env.Data, &data); err != nil {
			_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_operation_error", "binary", binaryName, "action", "vanity apply", "error", err.Error()))
			return 1
		}
		_, _ = fmt.Fprintln(stdout, cliMessage(lang, "tor_applied"))
		if data.Hostname != "" {
			_, _ = fmt.Fprintf(stdout, "  %s\n", cliMessage(lang, "tor_address", "address", data.Hostname))
		}
		return 0

	default:
		_, _ = fmt.Fprintln(stderr, cliMessage(lang, "unknown_subcommand", "binary", binaryName, "command", "tor vanity", "value", action))
		_, _ = fmt.Fprintln(stderr, cliMessage(lang, "tor_vanity_usage", "binary", binaryName))
		return 2
	}
}

// parseVanityStartArgs pulls the positional prefix and the optional
// --workers N flag out of "tor vanity start" arguments. Both "--workers N"
// and "--workers=N" are accepted, per the project-wide flag syntax rule.
func parseVanityStartArgs(rest []string) (string, int, error) {
	prefix := ""
	workers := 0
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		switch {
		case strings.HasPrefix(arg, "--workers="):
			n, err := strconv.Atoi(strings.TrimPrefix(arg, "--workers="))
			if err != nil {
				return "", 0, fmt.Errorf("invalid --workers value %q", strings.TrimPrefix(arg, "--workers="))
			}
			workers = n
		case arg == "--workers":
			if i+1 >= len(rest) {
				return "", 0, fmt.Errorf("--workers requires a value")
			}
			i++
			n, err := strconv.Atoi(rest[i])
			if err != nil {
				return "", 0, fmt.Errorf("invalid --workers value %q", rest[i])
			}
			workers = n
		case strings.HasPrefix(arg, "-"):
			return "", 0, fmt.Errorf("unknown flag %q", arg)
		default:
			if prefix != "" {
				return "", 0, fmt.Errorf("unexpected argument %q", arg)
			}
			prefix = strings.TrimSpace(arg)
		}
	}
	return prefix, workers, nil
}

// normalizeArgs expands short flags (-h → --help, -v → --version) to their
// long form. --flag=value forms need no pre-processing — stdlib flag.Parse
// accepts both "--flag value" and "--flag=value" natively. Single-dash
// multi-character flags are NOT converted — spec mandates short flags are
// ONLY -h and -v (PART 8).
func normalizeArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		switch a {
		case "-h":
			out = append(out, "--help")
		case "-v":
			out = append(out, "--version")
		default:
			out = append(out, a)
		}
	}
	return out
}

// applyColor applies the --color flag, updating NO_COLOR as needed.
// Help and completion use the canonical values auto, on, and off; truthy and falsey aliases remain accepted.
// always/never are accepted as backward-compatible aliases.
func applyColor(v string, cliExplicit ...bool) {
	explicitCLI := len(cliExplicit) > 0 && cliExplicit[0]
	if !explicitCLI {
		if envColor := strings.TrimSpace(os.Getenv("CAIRNBIN_OUTPUT_COLOR")); envColor != "" {
			v = envColor
		}
	}
	colorValue := strings.ToLower(strings.TrimSpace(v))
	colorOn := colorValue == "on" || colorValue == "yes" || colorValue == "true" || colorValue == "1" || colorValue == "always"
	colorOff := colorValue == "off" || colorValue == "no" || colorValue == "false" || colorValue == "0" || colorValue == "never"
	if colorOff {
		_ = os.Setenv("CAIRNBIN_OUTPUT_COLOR_DISABLED", "1")
	} else {
		_ = os.Unsetenv("CAIRNBIN_OUTPUT_COLOR_DISABLED")
	}
	_ = os.Unsetenv("CAIRNBIN_OUTPUT_COLOR_FORCE")
	if os.Getenv("NO_COLOR") != "" {
		return
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb") && explicitCLI && colorOn {
		_ = os.Setenv("CAIRNBIN_OUTPUT_COLOR_FORCE", "1")
	}
}

// printHelp writes usage information to w.
func printHelp(w io.Writer, name, lang string) {
	translate := func(key string) string { return i18n.Translate(lang, "cli."+key) }
	translateFormat := func(key string, args ...interface{}) string {
		return i18n.TranslateFormat(lang, "cli."+key, i18n.Args(args...))
	}
	_, _ = fmt.Fprintf(w, `%s %s - %s

%s
  %s [flags]

%s
  -h, --help                        %s
  -v, --version                     %s
      --status                      %s

%s
      --shell completions [SHELL]   %s
      --shell init [SHELL]          %s
      --shell help                  %s

%s
      --mode {production|development|debug}  %s (default: production)
      --config DIR                  %s
      --data DIR                    %s
      --cache DIR                   %s
      --log DIR                     %s
      --backup DIR                  %s
      --pid FILE                    %s
      --address ADDR                %s
      --port PORT                   %s
      --baseurl PATH                %s
      --daemon                      %s
      --debug                       %s
      --color {auto|on|off}         %s
      --lang CODE                   %s

%s
      --service CMD                 %s (--service --help for details)
      --maintenance CMD             %s (--maintenance --help for details)
      --update [CMD]                %s (--update --help for details)

%s
`, name, Version, translate("server_title"), translate("usage"), name, translate("information"), translate("show_help_extended"), translate("show_version"), translate("show_status"), translate("shell_integration"), translate("print_completions"), translate("print_init"), translate("shell_help"), translate("server_configuration"), translate("mode_default"), translate("config_dir"), translate("data_dir"), translate("cache_dir"), translate("log_dir"), translate("backup_dir"), translate("pid_file"), translate("addr_default"), translate("port_default"), translate("url_default"), translate("daemon"), translate("debug"), translate("color_default"), translate("lang_default"), translate("service_management"), translate("service_cmd"), translate("maintenance_cmd"), translate("update_cmd"), translateFormat("subcommand_details", "command", name+" <command>"))
}

func cliMessage(lang, key string, args ...interface{}) string {
	if len(args) == 0 {
		return i18n.Translate(lang, "cli."+key)
	}
	return i18n.TranslateFormat(lang, "cli."+key, i18n.Args(args...))
}

func writeServiceFailure(stderr io.Writer, lang, binaryName, action string, err error) {
	log.Printf("service %s failed: %v", action, err)
	_, _ = fmt.Fprintln(stderr, cliMessage(lang, "service_operation_failed", "binary", binaryName))
}

func writeMaintenanceFailure(stderr io.Writer, lang, binaryName, action string, err error) {
	log.Printf("maintenance operation %s failed: %v", action, err)
	_, _ = fmt.Fprintln(stderr, cliMessage(lang, "maintenance_failure", "binary", binaryName, "action", action))
}

func backupEncryptionPassword(cfg *config.Config, err error) string {
	if err != nil || cfg == nil {
		return ""
	}
	return cfg.Server.Backup.EncryptionPassword
}

func printMergedConfig(w io.Writer, configPath string) error {
	cfg, err := config.LoadFileReadOnly(configPath)
	if err != nil {
		return fmt.Errorf("load merged configuration: %w", err)
	}
	encoded, err := config.MarshalCanonical(cfg)
	if err != nil {
		return fmt.Errorf("encode merged configuration: %w", err)
	}
	var root map[string]interface{}
	if err := yaml.Unmarshal(encoded, &root); err != nil {
		return fmt.Errorf("decode merged configuration: %w", err)
	}
	var keys []string
	flattenConfigKeys(root, "", &keys)
	sort.Strings(keys)
	for _, key := range keys {
		value := lookupConfigValue(root, strings.Split(key, "."))
		source := cfg.SourceFile(key)
		if source == "" {
			source = "default"
		}
		if _, err := fmt.Fprintf(w, "%s: %s (source: %s)\n", key, formatConfigValue(key, value), source); err != nil {
			return fmt.Errorf("write merged configuration: %w", err)
		}
	}
	if databaseDir, set := os.LookupEnv("DATABASE_DIR"); set && strings.TrimSpace(databaseDir) != "" {
		databaseDir = strings.TrimSpace(databaseDir)
		if _, err := fmt.Fprintf(w, "environment.DATABASE_DIR: %s (source: environment)\n", formatConfigValue("DATABASE_DIR", databaseDir)); err != nil {
			return fmt.Errorf("write environment configuration: %w", err)
		}
	}
	return nil
}

func flattenConfigKeys(value map[string]interface{}, prefix string, keys *[]string) {
	var names []string
	for name := range value {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		key := name
		if prefix != "" {
			key = prefix + "." + name
		}
		if child, ok := value[name].(map[string]interface{}); ok {
			flattenConfigKeys(child, key, keys)
			continue
		}
		*keys = append(*keys, key)
	}
}

func lookupConfigValue(value map[string]interface{}, path []string) interface{} {
	for _, segment := range path[:len(path)-1] {
		child, ok := value[segment].(map[string]interface{})
		if !ok {
			return nil
		}
		value = child
	}
	return value[path[len(path)-1]]
}

func formatConfigValue(key string, value interface{}) string {
	name := strings.ToLower(strings.ReplaceAll(key, "_", ""))
	for _, marker := range []string{"password", "passwd", "pass", "secret", "token", "apikey", "privatekey", "credential", "webhook", "dsn"} {
		if strings.Contains(name, marker) && value != nil && value != "" {
			return "\"********\""
		}
	}
	if text, ok := value.(string); ok && strings.Contains(text, "://") {
		if parsed, err := url.Parse(text); err == nil {
			if parsed.User != nil {
				parsed.User = url.UserPassword(parsed.User.Username(), "********")
			}
			query := parsed.Query()
			for key := range query {
				lower := strings.ToLower(key)
				if strings.Contains(lower, "token") || strings.Contains(lower, "key") || strings.Contains(lower, "password") || strings.Contains(lower, "secret") {
					query.Set(key, "********")
				}
			}
			parsed.RawQuery = query.Encode()
			text = strings.ReplaceAll(strings.ReplaceAll(parsed.String(), "%2A", "*"), "%2a", "*")
		}
		return fmt.Sprintf("%q", text)
	}
	return fmt.Sprintf("%v", value)
}

func configuredDatabaseCachePath(cfg *config.Config, dataDir string) string {
	if cfg == nil || !isRemoteDatabaseDriver(cfg.Server.Database.Type) {
		return ""
	}
	path := database.CachePathFromConfig(cfg.Server.Database.Cache.Path, dataDir)
	if path == "" {
		return filepath.Join(dataDir, "db", "cache.db")
	}
	return path
}

func openConfiguredDatabase(cfg *config.Config, dataDir string) (database.DB, error) {
	if cfg == nil {
		return nil, errors.New("database configuration is unavailable")
	}
	driver := strings.ToLower(strings.TrimSpace(cfg.Server.Database.Type))
	remoteDB := isRemoteDatabaseDriver(driver)
	path := cfg.DatabaseConnectionString()
	if !remoteDB {
		var err error
		path, err = database.ResolveSQLitePath(path, sqliteDatabaseDir(dataDir))
		if err != nil {
			return nil, err
		}
		if err := paths.EnsureDir(filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}
	cache := database.LocalCacheConfig{
		Path:         configuredDatabaseCachePath(cfg, dataDir),
		SyncInterval: parseDurationOr(cfg.Server.Database.Cache.SyncInterval, 30*time.Second),
		MaxAge:       parseDurationOr(cfg.Server.Database.Cache.MaxAge, time.Hour),
	}
	if remoteDB {
		key, err := cfg.EncryptionKey()
		if err != nil {
			return nil, fmt.Errorf("database mirror encryption key: %w", err)
		}
		cache.EncryptionKey = key
		if cache.Path == "" {
			cache.Path = filepath.Join(dataDir, "db", "cache.db")
		}
		if err := paths.EnsureDir(filepath.Dir(cache.Path)); err != nil {
			return nil, fmt.Errorf("create database cache directory: %w", err)
		}
	}
	return database.NewDatabaseWithCache(cfg.Server.Database.Type, path, cfg.Server.Database.Token, database.PoolConfig{
		MaxOpen: cfg.Server.Database.Pool.MaxOpen, MaxIdle: cfg.Server.Database.Pool.MaxIdle,
		MaxLifetime: cfg.Server.Database.Pool.MaxLifetime, MaxIdleTime: cfg.Server.Database.Pool.MaxIdleTime,
	}, cache)
}

func isRemoteDatabaseDriver(driver string) bool {
	return database.IsRemoteDriver(driver)
}

func configuredSQLiteDatabasePath(path, dataDir string) string {
	resolved, err := database.ResolveSQLitePath(path, sqliteDatabaseDir(dataDir))
	if err != nil {
		return ""
	}
	return resolved
}

func sqliteDatabaseDir(dataDir string) string {
	if configured := strings.TrimSpace(os.Getenv("DATABASE_DIR")); configured != "" {
		return configured
	}
	return filepath.Join(dataDir, "db")
}

func startupDatabaseDirs(dataDir string) []string {
	dirs := []string{filepath.Join(dataDir, "db")}
	configuredDir := sqliteDatabaseDir(dataDir)
	if filepath.Clean(configuredDir) != filepath.Clean(dirs[0]) {
		dirs = append(dirs, configuredDir)
	}
	return dirs
}

func directoryHasStoredState(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.IsDir() {
		return true, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			return true, nil
		}
		found, err := directoryHasStoredState(filepath.Join(path, entry.Name()))
		if err != nil || found {
			return found, err
		}
	}
	return false, nil
}

func shouldResetConfigStore(resetEnabled bool, recordedVersion string, hasPriorState bool) bool {
	return resetEnabled && !config.SpecVersionAtOrAfterCutoff(recordedVersion) && (recordedVersion != "" || hasPriorState)
}

func preserveSQLiteDatabaseInReset(directories []config.ResetDirectory, dataDir, databasePath string) []config.ResetDirectory {
	if len(directories) == 0 || filepath.Clean(directories[0].Path) != filepath.Clean(dataDir) {
		return directories
	}
	databaseDir := filepath.Dir(databasePath)
	relativeDir, err := filepath.Rel(dataDir, databaseDir)
	if err != nil || relativeDir == ".." || strings.HasPrefix(relativeDir, ".."+string(filepath.Separator)) {
		return directories
	}
	parent := dataDir
	if relativeDir != "." {
		for _, segment := range strings.Split(relativeDir, string(filepath.Separator)) {
			parent = filepath.Join(parent, segment)
			info, statErr := os.Lstat(parent)
			if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return directories
			}
		}
	}
	base := filepath.Base(databasePath)
	databaseInfo, statErr := os.Lstat(databasePath)
	if statErr != nil || !databaseInfo.Mode().IsRegular() {
		return directories
	}
	files := make([]string, 0, 4)
	files = append(files, base)
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		name := base + suffix
		info, statErr := os.Lstat(filepath.Join(databaseDir, name))
		if statErr == nil && info.Mode().IsRegular() {
			files = append(files, name)
		}
	}
	if len(files) == 0 {
		return directories
	}
	if relativeDir == "." {
		directories[0].Keep = append(directories[0].Keep, files...)
		return directories
	}
	segments := strings.Split(relativeDir, string(filepath.Separator))
	directories[0].Keep = append(directories[0].Keep, segments[0])
	parent = dataDir
	for index, segment := range segments {
		parent = filepath.Join(parent, segment)
		if index+1 < len(segments) {
			directories = append(directories, config.ResetDirectory{Path: parent, Keep: []string{segments[index+1]}})
			continue
		}
		directories = append(directories, config.ResetDirectory{Path: parent, Keep: files})
	}
	return directories
}

func parseDurationOr(value string, fallback time.Duration) time.Duration {
	parsed, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func resolveCacheResetPath(configDir, value string) string {
	if value == "" || filepath.IsAbs(value) {
		return value
	}
	return filepath.Join(configDir, "ssl", value)
}

func safeDatabaseURL(raw string) string {
	encodedURL, encodeErr := dbconfig.EncodeRawURLUserInfo(raw)
	if encodeErr == nil {
		raw = encodedURL
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		pgPassword := regexp.MustCompile(`(?i)(\bpassword\s*=\s*)(?:'[^']*'|[^\s;]+)`)
		adoPassword := regexp.MustCompile(`(?i)(\b(?:password|pwd)\s*=\s*)(?:\{[^}]*\}|[^;]*)`)
		return adoPassword.ReplaceAllString(pgPassword.ReplaceAllString(raw, `${1}********`), `${1}********`)
	}
	redactUserPassword := false
	if parsed.User != nil {
		username := parsed.User.Username()
		_, redactUserPassword = parsed.User.Password()
		if redactUserPassword {
			parsed.User = url.User(username)
		}
	}
	query := parsed.Query()
	for key := range query {
		switch strings.ToLower(key) {
		case "password", "pwd", "token", "authtoken":
			query.Set(key, "********")
		}
	}
	parsed.RawQuery = query.Encode()
	result := parsed.String()
	if redactUserPassword {
		separator := strings.Index(result, "://")
		if separator >= 0 {
			at := strings.IndexByte(result[separator+3:], '@')
			if at >= 0 {
				at += separator + 3
				result = result[:at] + ":********" + result[at:]
			}
		}
	}
	return result
}

func lokiAuthType(cfg config.MetricsLokiConfig) string {
	if cfg.Token.Push != "" {
		return "bearer"
	}
	if cfg.Username != "" && cfg.Password != "" {
		return "basic"
	}
	return "none"
}

func configuredLogSecrets(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	secrets := []string{
		cfg.Server.Token,
		cfg.Server.Security.EncryptionKey,
		cfg.Server.Notifications.Email.SMTP.Password,
		cfg.Server.Cache.Password,
		cfg.Server.Database.Token,
		cfg.Server.Database.Path,
		cfg.Server.Cache.URL,
		cfg.Server.Pages.Contact.CaptchaSecretKey,
		cfg.Server.Backup.EncryptionPassword,
		cfg.Server.Metrics.Prometheus.Token,
		cfg.Server.Metrics.Grafana.Token,
		cfg.Server.Metrics.Loki.Token.Pull,
		cfg.Server.Metrics.Loki.Token.Push,
		cfg.Server.Metrics.Loki.Username,
		cfg.Server.Metrics.Loki.Password,
	}
	for _, value := range cfg.Server.TLS.LetsEncrypt.DNSCredentials {
		secrets = append(secrets, value)
	}
	for _, role := range []config.ContactRole{
		cfg.Server.Contact.Admin,
		cfg.Server.Contact.Security,
		cfg.Server.Contact.Abuse,
		cfg.Server.Contact.General,
		cfg.Server.Contact.DPO,
	} {
		for _, value := range role.Webhooks {
			secrets = append(secrets, value)
		}
	}
	return secrets
}

func backupConnectionTLSFiles(cfg *config.Config, configDir string) []string {
	if cfg == nil {
		return nil
	}
	return []string{
		backupTLSPath(configDir, cfg.Server.Database.TLSCA),
		backupTLSPath(configDir, cfg.Server.Database.TLSCert),
		backupTLSPath(configDir, cfg.Server.Database.TLSKey),
		backupTLSPath(configDir, cfg.Server.Cache.TLSCA),
		backupTLSPath(configDir, cfg.Server.Cache.TLSCert),
		backupTLSPath(configDir, cfg.Server.Cache.TLSKey),
		backupTLSPath(configDir, cfg.Server.Logging.Syslog.TLS.CAFile),
		backupTLSPath(configDir, cfg.Server.Logging.Syslog.TLS.ClientCertFile),
		backupTLSPath(configDir, cfg.Server.Logging.Syslog.TLS.ClientKeyFile),
	}
}

func backupExternalTLSPath(cfg *config.Config, configDir string, certificate bool) string {
	if cfg == nil {
		return ""
	}
	value := cfg.Server.TLS.Key
	if certificate {
		value = cfg.Server.TLS.Cert
	}
	return backupTLSPath(configDir, value)
}

func backupTLSPath(configDir, value string) string {
	if value == "" || filepath.IsAbs(value) {
		return value
	}
	return filepath.Join(configDir, "ssl", value)
}

func writeCommandFailure(stderr io.Writer, lang, binaryName string, err error) {
	log.Printf("command failed: %v", err)
	_, _ = fmt.Fprintln(stderr, cliMessage(lang, "command_failed", "binary", binaryName))
}

func backupTestArchivePaths(backupDir, projectName, named string) ([]string, error) {
	if named != "" {
		if !filepath.IsAbs(named) {
			if _, err := os.Stat(named); errors.Is(err, os.ErrNotExist) {
				named = filepath.Join(backupDir, named)
			}
		}
		return []string{named}, nil
	}
	archives := make([]string, 0, 3)
	if full := maintenance.NewestFullBackup(backupDir, projectName); full != "" {
		archives = append(archives, full)
	}
	for _, stem := range []string{projectName + "-daily.tar.gz", projectName + "-hourly.tar.gz"} {
		for _, path := range []string{filepath.Join(backupDir, stem), filepath.Join(backupDir, stem+".enc")} {
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
				archives = append(archives, path)
			}
		}
	}
	if len(archives) == 0 {
		return nil, errors.New("no backup archives found in the backup directory")
	}
	return archives, nil
}

// logFileOpts maps a config log-file block onto logging.FileOptions. The
// Enabled flag defaults true — log files are always-on unless the type has an
// explicit toggle (auth, debug, audit), which is handled at the call site.
func logFileOpts(c config.LogFileConfig) logging.FileOptions {
	return logging.FileOptions{
		Enabled:  true,
		Filename: c.Filename,
		Format:   c.Format,
		Custom:   c.Custom,
		Rotate:   c.Rotate,
		Keep:     c.Keep,
	}
}

// logSchedErr logs a scheduler registration error and continues. Registration
// errors are programming errors (bad cron expression) and should never occur
// at runtime — log them so they are visible without crashing the server.
func logSchedErr(err error) {
	if err != nil {
		log.Printf("warning: scheduler registration: %v", err)
	}
}

func schedulerTaskScheduleOverridable(id string) bool {
	return id != "public_ip_refresh" && id != "health_probe"
}

type schedulerFailureEmailGate struct {
	mu       sync.Mutex
	lastSent map[string]time.Time
}

func (g *schedulerFailureEmailGate) begin(taskName string, willRetry bool, now time.Time) bool {
	if willRetry {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lastSent == nil {
		g.lastSent = make(map[string]time.Time)
	}
	if lastSent := g.lastSent[taskName]; !lastSent.IsZero() && now.Sub(lastSent) < 24*time.Hour {
		return false
	}
	g.lastSent[taskName] = now
	return true
}

func (g *schedulerFailureEmailGate) reset(taskName string) {
	g.mu.Lock()
	delete(g.lastSent, taskName)
	g.mu.Unlock()
}

func (g *schedulerFailureEmailGate) release(taskName string, reservedAt time.Time) {
	g.mu.Lock()
	if g.lastSent[taskName].Equal(reservedAt) {
		delete(g.lastSent, taskName)
	}
	g.mu.Unlock()
}

// schedulerNotifier returns a scheduler notifier that audits every task run and
// emails the operator a scheduler_error notification on final failure only,
// with one email per task name every 24 hours (PART 17).
func schedulerNotifier(cfg *config.Config, auditW *audit.Writer) scheduler.NotifyFunc {
	var failureEmails schedulerFailureEmailGate

	return func(o scheduler.Outcome) {
		if auditW != nil {
			event := "scheduler.task_completed"
			severity := audit.SeverityInfo
			result := audit.ResultSuccess
			if o.Status != "success" {
				event = "scheduler.task_failed"
				severity = audit.SeverityError
				result = audit.ResultFailure
			}
			auditW.Log(audit.Entry{
				Event:    event,
				Severity: severity,
				Result:   result,
				Target:   &audit.Target{Type: "scheduler_task", ID: o.TaskID},
				Details: map[string]any{
					"task_name":   o.TaskName,
					"duration_ms": o.FinishedAt.Sub(o.StartedAt).Milliseconds(),
					"attempt":     o.Attempt,
					"will_retry":  o.WillRetry,
				},
				Reason: o.Err,
			})
		}

		if o.Status == "success" {
			failureEmails.reset(o.TaskName)
			return
		}

		// PART 17: scheduler_error is suppressed when a more specific failure
		// event already fires an email for this same execution — backup_daily
		// and backup_hourly send backup_failed (task.backupSendFailed),
		// ssl_renewal sends ssl_renewal_failed (task.SSLRenewalWithEmail).
		switch o.TaskID {
		case "backup_daily", "backup_hourly", "ssl_renewal", "database_check":
			return
		}

		if !cfg.Server.Notifications.Email.Events.SchedulerError {
			return
		}
		to := strings.TrimSpace(cfg.AdminEmail())
		if to == "" {
			return
		}
		m := email.New(&cfg.Server.Notifications.Email, cfg.Web.SiteTitle, startupBaseURL(cfg), cfg.ResolveFQDN(), cfg.Server.Lang)
		if !m.Enabled() {
			return
		}
		now := time.Now()
		if !failureEmails.begin(o.TaskName, o.WillRetry, now) {
			return
		}
		if err := m.Send(to, "scheduler_error", map[string]string{
			"task_name": o.TaskName,
			"error":     o.Err,
			"next_run":  i18n.FormatTimeInZone(o.NextRun, cfg.Server.Lang, cliTimezone()),
		}); err != nil {
			failureEmails.release(o.TaskName, now)
			log.Printf("scheduler: failed to send scheduler_error email: %v", err)
		}
	}
}

func emitStartupOutput(w io.Writer, cfg banner.ServerBannerInfo, firstRun bool, address, configPath string) {
	log.Printf("Listening on %s", address)
	log.Printf("Mode: %s", cfg.AppMode)
	if cfg.OnionURL != "" {
		log.Printf("Tor: %s", strings.TrimPrefix(cfg.OnionURL, "http://"))
	}
	if cfg.I2PURL != "" {
		log.Printf("I2P: %s", cfg.I2PURL)
	}
	if firstRun {
		log.Printf("first run: generated config at %s", configPath)
	}
	banner.WriteServerStartupBanner(w, cfg)
}

func startupAdminToken(cfg *config.Config) string {
	if cfg == nil || !cfg.ServerTokenGenerated {
		return ""
	}
	return cfg.Server.Token
}

func serverTimezone() string {
	zone := strings.TrimSpace(os.Getenv("TZ"))
	if zone == "" {
		return "America/New_York"
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return "America/New_York"
	}
	return zone
}

func startupBannerTime(value time.Time, zone string) string {
	location, err := time.LoadLocation(strings.TrimSpace(zone))
	if err != nil {
		location = time.UTC
	}
	return value.In(location).Format("January 02, 2006 at 15:04:05 MST")
}

func earlyPortOverride(flagValue string) string {
	if value := strings.TrimSpace(flagValue); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("PORT"))
}

func earlyListenAddresses(address, portSpec string) []string {
	if strings.TrimSpace(portSpec) == "" {
		return nil
	}
	httpPort, httpsPort := config.SplitPorts(portSpec)
	ports := []string{httpPort}
	if httpsPort != "" {
		ports = []string{httpsPort}
		if httpPort != "" {
			ports = append([]string{httpPort}, ports...)
		}
	} else if httpPort == "" {
		return nil
	}
	for _, value := range ports {
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return nil
		}
	}
	address = strings.Trim(address, "[]")
	addrs := make([]string, 0, len(ports))
	for _, port := range ports {
		addrs = append(addrs, net.JoinHostPort(address, port))
	}
	return addrs
}

func normalizeHTTPSOnlyPort(cfg *config.Config) bool {
	httpPort, httpsPort := config.SplitPorts(cfg.Server.Port)
	if httpPort != "" || httpsPort == "" {
		return false
	}
	cfg.Server.Port = httpsPort
	cfg.Server.TLS.Enabled = true
	return true
}

// startupBaseURL builds the canonical base URL from config when no HTTP
// request is yet available (startup, background tasks, email links).
func startupBaseURL(cfg *config.Config) string {
	return cfg.StartupBaseURL()
}

// blocklistSources returns the immutable FireHOL source and enabled operator
// sources for the scheduled blocklist refresh (PART 19).
func blocklistSources(cfg *config.Config) []task.Source {
	bl := cfg.Server.Security.Blocklists
	if !bl.Enabled {
		return nil
	}
	sources := []task.Source{{
		Name: "firehol_level1.txt",
		URL:  "https://raw.githubusercontent.com/firehol/blocklist-ipsets/master/firehol_level1.netset",
		Type: "ip",
	}}
	seen := map[string]struct{}{"firehol_level1": {}}
	for _, s := range bl.ExtraSources {
		if !s.ValidID() || s.URL == "" || !s.IsEnabled() || (s.Type != "ip" && s.Type != "domain") {
			continue
		}
		if _, duplicate := seen[s.ID]; duplicate {
			continue
		}
		seen[s.ID] = struct{}{}
		sources = append(sources, task.Source{Name: s.ID + ".txt", URL: s.URL, Type: s.Type})
	}
	return sources
}

// nvdTaskConfig maps the canonical data.cve configuration to the NVD updater.
func nvdTaskConfig(cfg *config.Config) task.NVDConfig {
	c := cfg.Data.CVE
	return task.NVDConfig{Source: c.Source}
}
