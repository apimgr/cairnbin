// Package maintenance implements the --maintenance CLI subcommands:
// backup, restore, mode, setup, and update (alias for --update yes).
package maintenance

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"golang.org/x/crypto/argon2"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/common/secretbox"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/paths"
	"github.com/apimgr/cairnbin/src/pgp"
)

// ErrComplianceBackupBlocked is returned by Backup when compliance mode
// (server.compliance.enabled) is on and no encryption password was supplied
// (AI.md 28945-28989: "Backups will NOT run unless encryption password is
// set"). Callers can match it with errors.Is to distinguish a compliance
// refusal from any other backup failure.
var (
	ErrComplianceBackupBlocked = errors.New("compliance mode requires an encryption password; backup refused")
	ErrBaseMissing             = errors.New("ERR_BASE_MISSING")
	ErrBaseCorrupt             = errors.New("ERR_BASE_CORRUPT")
)

const (
	orgName     = "apimgr"
	projectName = "cairnbin"
)

var outputLanguage = "en"

// SetOutputLanguage selects the locale for maintenance command output.
func SetOutputLanguage(lang string) {
	outputLanguage = i18n.GetLanguage(lang, "")
}

func maintenanceText(key string, args ...interface{}) string {
	if len(args) == 0 {
		return i18n.Translate(outputLanguage, "cli."+key)
	}
	return i18n.TranslateFormat(outputLanguage, "cli."+key, i18n.Args(args...))
}

// Manifest is embedded in every backup archive as manifest.json.
type Manifest struct {
	Version          string         `json:"version"`
	CreatedAt        string         `json:"created_at"`
	Type             string         `json:"type"`
	SnapshotAt       string         `json:"snapshot_at"`
	SourceDriver     string         `json:"source_driver"`
	SHA256           string         `json:"sha256"`
	Files            []ManifestFile `json:"files,omitempty"`
	BaseBackup       string         `json:"base_backup,omitempty"`
	BaseSHA256       string         `json:"base_sha256,omitempty"`
	Deleted          []string       `json:"deleted,omitempty"`
	AppVersion       string         `json:"app_version"`
	CreatedBy        string         `json:"created_by"`
	Contents         []string       `json:"contents"`
	Encrypted        bool           `json:"encrypted"`
	EncryptionMethod string         `json:"encryption_method,omitempty"`
	Checksum         string         `json:"checksum"`
}

// ManifestFile describes one source file captured in a full or incremental
// archive.
type ManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"`
	SHA256 string `json:"sha256"`
}

// EncryptedBackupHeader is the cleartext, authenticated metadata prefix on an
// encrypted archive. It contains no password or derived key material.
type EncryptedBackupHeader struct {
	Salt       []byte
	MemoryKiB  uint32
	Iterations uint32
	Threads    uint32
	Nonce      []byte
	KeyID      string
	BaseBackup string
	AAD        []byte
	Offset     int
}

// BackupOptions controls what gets included in the backup.
type BackupOptions struct {
	ConfigDir  string
	DataDir    string
	BackupDir  string
	AppVersion string
	// empty = no encryption
	Password string
	// empty = auto-generate
	Filename string
	// BaseBackup records the base archive name in the authenticated header for
	// an incremental backup.
	BaseBackup string
	// BaseManifest and BaseSHA256 identify the full archive used by an
	// incremental backup.
	BaseManifest *Manifest
	BaseSHA256   string
	SnapshotAt   time.Time
	// IncludeSSL adds {config_dir}/ssl/ to the archive (--include-ssl).
	IncludeSSL bool
	// ConnectionTLSFiles are the configured cache TLS files under config_dir/ssl.
	ConnectionTLSFiles []string
	// ExternalTLSCert and ExternalTLSKey are manual server certificate paths
	// outside config_dir/ssl; these are always included and rewritten on restore.
	ExternalTLSCert string
	ExternalTLSKey  string
	DatabaseDriver  string
	DatabasePath    string
	// IncludeData adds {data_dir}/ (except db/ and the backup dir) to the
	// archive (--include-data).
	IncludeData bool
	// ComplianceEnabled mirrors server.compliance.enabled (AI.md 28945-28989).
	// When true, Backup refuses to run unless Password is set.
	ComplianceEnabled bool
	// Audit records the backup.compliance_blocked event when a backup is
	// refused under compliance mode; nil = no audit logging.
	Audit    *audit.Writer
	Database database.DB
}

// Backup creates a tar.gz (optionally AES-256-GCM encrypted) backup of the
// config and database files and writes it to BackupDir.
func Backup(opts BackupOptions) error {
	// Compliance-mode enforcement (AI.md 28945-28989): encryption is optional
	// unless compliance mode is enabled, in which case an unencrypted backup
	// must be blocked outright — never silently created.
	if opts.ComplianceEnabled && opts.Password == "" {
		if opts.Audit != nil {
			opts.Audit.Log(audit.Entry{
				Event:    "backup.compliance_blocked",
				Severity: audit.SeverityWarn,
				Result:   audit.ResultFailure,
				Target:   &audit.Target{Type: "backup_dir", ID: opts.BackupDir},
				Reason:   ErrComplianceBackupBlocked.Error(),
			})
		}
		return fmt.Errorf("%w (set backup.encryption.password in secrets.yml)", ErrComplianceBackupBlocked)
	}

	if err := os.MkdirAll(opts.BackupDir, 0o700); err != nil {
		return fmt.Errorf("creating backup dir: %w", err)
	}
	if err := setBackupOwnership(opts.BackupDir); err != nil {
		return fmt.Errorf("setting backup directory ownership: %w", err)
	}

	ts := time.Now().UTC().Format("2006-01-02_150405")
	ext := ".tar.gz"
	if opts.Password != "" {
		ext = ".tar.gz.enc"
	}
	filename := opts.Filename
	if filename == "" {
		filename = fmt.Sprintf("%s_backup_%s%s", projectName, ts, ext)
	}
	if filename != filepath.Base(filename) || strings.Contains(filename, "..") {
		return fmt.Errorf("invalid backup filename %q: must not contain path components", filename)
	}
	destPath := filepath.Join(opts.BackupDir, filename)
	if _, err := os.Lstat(destPath); err == nil {
		return fmt.Errorf("backup destination already exists: %s", filename)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking backup destination: %w", err)
	}

	// Collect files to archive.
	type entry struct {
		src string
		// path inside the archive
		name string
		data []byte
	}
	var entries []entry
	var contents []string
	var snapshotDir string
	databaseDriver := strings.ToLower(strings.TrimSpace(opts.DatabaseDriver))
	if databaseDriver == "" || databaseDriver == "sqlite2" || databaseDriver == "sqlite3" {
		databaseDriver = "sqlite"
	}
	if databaseDriver == "turso" {
		databaseDriver = "libsql"
	}
	databasePath := opts.DatabasePath
	if databaseDriver == "sqlite" {
		if databasePath == "" {
			databasePath = filepath.Join(opts.DataDir, "db", "server.db")
		} else if !filepath.IsAbs(databasePath) {
			databasePath = filepath.Join(opts.DataDir, databasePath)
		}
	}
	defer func() {
		if snapshotDir != "" {
			if err := os.RemoveAll(snapshotDir); err != nil {
				log.Printf("WARN: remove temporary database snapshot directory: %v", err)
			}
		}
	}()
	snapshotDatabase := func() (string, error) {
		snapshotDB := opts.Database
		if snapshotDB == nil && databaseDriver == "sqlite" {
			var err error
			snapshotDB, err = database.NewDatabase("sqlite", databasePath)
			if err != nil {
				return "", fmt.Errorf("open SQLite database for snapshot: %w", err)
			}
			defer func() { _ = snapshotDB.Close() }()
		}
		snapshotter, ok := snapshotDB.(interface{ SnapshotTo(string) error })
		if !ok {
			return "", fmt.Errorf("active database connection does not support consistent snapshots")
		}
		if snapshotDir == "" {
			var err error
			snapshotDir, err = os.MkdirTemp(opts.BackupDir, ".cairnbin-snapshot-")
			if err != nil {
				return "", fmt.Errorf("create temporary database snapshot directory: %w", err)
			}
			if err := setBackupOwnership(snapshotDir); err != nil {
				return "", fmt.Errorf("set temporary database snapshot directory ownership: %w", err)
			}
		}
		path := filepath.Join(snapshotDir, "server.db")
		if err := snapshotter.SnapshotTo(path); err != nil {
			return "", err
		}
		if err := setBackupOwnership(path); err != nil {
			return "", fmt.Errorf("set temporary database snapshot ownership: %w", err)
		}
		return path, nil
	}

	addFile := func(src, name string) {
		if _, err := os.Stat(src); err == nil {
			for _, existing := range entries {
				if existing.name == filepath.ToSlash(name) {
					return
				}
			}
			entries = append(entries, entry{src: src, name: name})
			contents = append(contents, filepath.ToSlash(name))
		}
	}
	addDir := func(dir, prefix string) error {
		return filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				if os.IsNotExist(err) && path == dir {
					return nil
				}
				return err
			}
			if info.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			addFile(path, filepath.Join(prefix, rel))
			return nil
		})
	}

	addFile(filepath.Join(opts.ConfigDir, "server.yml"), "server.yml")
	secretsPath := filepath.Join(opts.ConfigDir, "secrets.yml")
	if data, err := os.ReadFile(secretsPath); err == nil {
		data, err = blankBackupOperatorToken(data)
		if err != nil {
			return fmt.Errorf("sanitize secrets backup: %w", err)
		}
		entries = append(entries, entry{src: secretsPath, name: "secrets.yml", data: data})
		contents = append(contents, "secrets.yml")
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read secrets for backup: %w", err)
	}
	if err := addDir(filepath.Join(opts.ConfigDir, "server.d"), "server.d"); err != nil {
		return fmt.Errorf("collect drop-in config backup files: %w", err)
	}
	if err := addDir(filepath.Join(opts.ConfigDir, "html"), "html"); err != nil {
		return fmt.Errorf("collect operator content backup files: %w", err)
	}
	if err := addDir(filepath.Join(opts.ConfigDir, "assets"), "assets"); err != nil {
		return fmt.Errorf("collect branding assets backup files: %w", err)
	}
	if databaseDriver == "sqlite" {
		if _, err := os.Stat(databasePath); err == nil {
			snapshotPath, err := snapshotDatabase()
			if err != nil {
				return fmt.Errorf("snapshot SQLite database for backup: %w", err)
			}
			addFile(snapshotPath, "server.db")
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("check SQLite database for backup: %w", err)
		}
	} else {
		log.Printf("INFO: backup excludes remote database driver %s", databaseDriver)
	}
	if opts.Database != nil {
		exporter, ok := opts.Database.(interface {
			ExportAppSecrets() ([]database.AppSecretRecord, error)
		})
		if !ok {
			return fmt.Errorf("database driver does not support app secret backup")
		}
		records, err := exporter.ExportAppSecrets()
		if err != nil {
			return fmt.Errorf("export app secrets: %w", err)
		}
		data, err := json.Marshal(records)
		if err != nil {
			return fmt.Errorf("encode app secret backup: %w", err)
		}
		entries = append(entries, entry{name: "app_secrets.json", data: data})
		contents = append(contents, "app_secrets.json")
	} else if databaseDriver != "sqlite" {
		return fmt.Errorf("remote database backup requires an active database connection to export app secrets")
	} else {
		entries = append(entries, entry{name: "app_secrets.json", data: []byte("[]")})
		contents = append(contents, "app_secrets.json")
	}
	for _, item := range []struct{ dir, prefix string }{
		{filepath.Join(opts.ConfigDir, "template"), "template"},
		{filepath.Join(opts.ConfigDir, "theme"), "theme"},
		{filepath.Join(opts.ConfigDir, "security"), "security"},
	} {
		if err := addDir(item.dir, item.prefix); err != nil {
			return fmt.Errorf("collect backup files from %s: %w", item.dir, err)
		}
	}
	// Security keypair state (PART, AI.md 14206-14209): public key, encrypted
	// private key, parked rotated key, and per-keyserver publish state. The
	// private key's KDF input is installation_secret, which lives in server.db
	// (already archived), so the backup is self-sufficient to restore.
	if opts.IncludeSSL {
		if err := addDir(filepath.Join(opts.ConfigDir, "ssl"), "ssl"); err != nil {
			return fmt.Errorf("collect SSL backup files: %w", err)
		}
	}
	if err := addConnectionTLSFiles(opts.ConfigDir, opts.ConnectionTLSFiles, addFile); err != nil {
		return fmt.Errorf("collect connection TLS backup files: %w", err)
	}
	externalTLS := map[string]string{}
	for archiveName, source := range map[string]string{
		"ssl-external/cert.pem": opts.ExternalTLSCert,
		"ssl-external/key.pem":  opts.ExternalTLSKey,
	} {
		if source == "" || pathWithin(filepath.Join(opts.ConfigDir, "ssl"), source) {
			continue
		}
		if _, err := os.Stat(source); err != nil {
			return fmt.Errorf("referenced external TLS file %s: %w", filepath.Base(source), err)
		}
		addFile(source, archiveName)
		externalTLS[archiveName] = source
	}
	if len(externalTLS) > 0 {
		for i := range entries {
			if entries[i].name == "server.yml" || strings.HasPrefix(entries[i].name, "server.d/") {
				data, err := os.ReadFile(entries[i].src)
				if err != nil {
					return fmt.Errorf("read server config for TLS backup: %w", err)
				}
				data, err = rewriteExternalTLSPaths(data, opts.ConfigDir, externalTLS)
				if err != nil {
					return fmt.Errorf("rewrite external TLS paths for backup: %w", err)
				}
				entries[i].data = data
			}
		}
	}
	if opts.IncludeData {
		if err := addDataDir(addFile, opts.DataDir, opts.BackupDir); err != nil {
			return fmt.Errorf("collect backup data: %w", err)
		}
	}

	if opts.BaseBackup != "" && (opts.BaseManifest == nil || opts.BaseSHA256 == "") {
		return fmt.Errorf("incremental backup requires base manifest and archive checksum")
	}
	baseFiles := make(map[string]ManifestFile)
	if opts.BaseManifest != nil {
		for _, file := range opts.BaseManifest.Files {
			baseFiles[filepath.ToSlash(file.Path)] = file
		}
	}
	currentFiles := make([]ManifestFile, 0, len(entries))
	changedFiles := make([]ManifestFile, 0, len(entries))
	changedEntries := make([]entry, 0, len(entries))
	currentPaths := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		data, readErr := entryData(e.data, e.src)
		if readErr != nil {
			return fmt.Errorf("reading %s for backup manifest: %w", e.name, readErr)
		}
		modTime := time.Unix(0, 0)
		if e.src != "" {
			info, statErr := os.Stat(e.src)
			if statErr != nil {
				return fmt.Errorf("stat %s for backup manifest: %w", e.name, statErr)
			}
			modTime = info.ModTime()
		}
		path := filepath.ToSlash(e.name)
		fileHash := sha256.Sum256(data)
		record := ManifestFile{Path: path, Size: int64(len(data)), MTime: modTime.Unix(), SHA256: hex.EncodeToString(fileHash[:])}
		currentFiles = append(currentFiles, record)
		currentPaths[path] = struct{}{}
		base, exists := baseFiles[path]
		if opts.BaseManifest == nil || !exists || base.Size != record.Size || base.MTime != record.MTime || base.SHA256 != record.SHA256 {
			changedEntries = append(changedEntries, e)
			changedFiles = append(changedFiles, record)
		}
	}
	deleted := make([]string, 0)
	for path := range baseFiles {
		if _, exists := currentPaths[path]; !exists {
			deleted = append(deleted, path)
		}
	}
	sort.Strings(deleted)
	if opts.BaseManifest != nil {
		entries = changedEntries
		currentFiles = changedFiles
		contents = contents[:0]
		for _, e := range entries {
			contents = append(contents, filepath.ToSlash(e.name))
		}
	}

	// Compute content checksum: SHA-256 of all data file bytes in archive order,
	// excluding the manifest. This avoids the circular-dependency that would arise
	// from hashing an archive that itself contains the checksum.
	contentHash := sha256.New()
	for _, e := range entries {
		b, readErr := entryData(e.data, e.src)
		if readErr != nil {
			return fmt.Errorf("reading %s for backup checksum: %w", e.name, readErr)
		}
		_, _ = contentHash.Write(b)
	}

	// Build and add the manifest (with checksums set before the archive pass).
	hostname, _ := os.Hostname()
	snapshotAt := opts.SnapshotAt.UTC()
	if snapshotAt.IsZero() {
		snapshotAt = time.Now().UTC()
	}
	backupType := "full"
	if opts.BaseManifest != nil {
		backupType = "incremental"
	}
	manifest := Manifest{
		Version:      "1.0.0",
		CreatedAt:    snapshotAt.Format(time.RFC3339),
		Type:         backupType,
		SnapshotAt:   snapshotAt.Format(time.RFC3339),
		SourceDriver: databaseDriver,
		SHA256:       "sha256:" + hex.EncodeToString(contentHash.Sum(nil)),
		Files:        currentFiles,
		BaseBackup:   opts.BaseBackup,
		BaseSHA256:   opts.BaseSHA256,
		Deleted:      deleted,
		AppVersion:   opts.AppVersion,
		CreatedBy:    orgName + "/" + projectName + "@" + hostname,
		Contents:     contents,
		Encrypted:    opts.Password != "",
		Checksum:     "sha256:" + hex.EncodeToString(contentHash.Sum(nil)),
	}
	if opts.Password != "" {
		manifest.EncryptionMethod = "AES-256-GCM"
	}

	// Build the archive into memory so we can optionally encrypt without
	// writing a plaintext file to disk.
	archiveBuf := &memBuf{}

	gz := gzip.NewWriter(archiveBuf)
	tw := tar.NewWriter(gz)

	for _, e := range entries {
		if e.data != nil {
			if err := addBytesToTar(tw, e.data, e.src, e.name); err != nil {
				return fmt.Errorf("archiving %s: %w", e.name, err)
			}
			continue
		}
		if err := addToTar(tw, e.src, e.name); err != nil {
			return fmt.Errorf("archiving %s: %w", e.name, err)
		}
	}

	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	hdr := &tar.Header{
		Name:    "manifest.json",
		Size:    int64(len(manifestJSON)),
		Mode:    0o600,
		ModTime: time.Now().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("write manifest header: %w", err)
	}
	if _, err := tw.Write(manifestJSON); err != nil {
		return fmt.Errorf("write manifest body: %w", err)
	}

	if err := tw.Close(); err != nil {
		return fmt.Errorf("close backup tar: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("close backup gzip: %w", err)
	}

	archiveBytes := archiveBuf.Bytes()

	var finalBytes []byte
	if opts.Password != "" {
		finalBytes, err = encryptWithBase(archiveBytes, opts.Password, opts.BaseBackup)
		if err != nil {
			return fmt.Errorf("encrypting backup: %w", err)
		}
	} else {
		finalBytes = archiveBytes
	}

	// Stage beside the destination so the old backup remains intact until the
	// replacement is fully written and verified.
	tmpPath := destPath + ".tmp"
	tmp, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("creating staged backup: %w", err)
	}
	stageOwned := true
	defer func() {
		if stageOwned {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(finalBytes); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing staged backup: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("syncing staged backup: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing staged backup: %w", err)
	}
	if err := setBackupOwnership(tmpPath); err != nil {
		return fmt.Errorf("setting staged backup ownership: %w", err)
	}
	if err := VerifyBackup(tmpPath, opts.Password); err != nil {
		return fmt.Errorf("verifying staged backup: %w", err)
	}
	// A hard link installs the verified archive atomically without replacing an
	// existing destination, including when another backup races this one.
	if err := os.Link(tmpPath, destPath); err != nil {
		return fmt.Errorf("installing verified backup: %w", err)
	}
	stageOwned = false
	if err := os.Remove(tmpPath); err != nil {
		return fmt.Errorf("removing staged backup after install: %w", err)
	}

	fmt.Printf("Backup written: %s\n", destPath)
	return nil
}

// Restore extracts a backup archive into the config and data directories.
// Per PART 21, the backup is fully verified before any data is written;
// restore only proceeds when every verification check passes.
func Restore(archivePath, configDir, dataDir, password string) error {
	return RestoreWithVersion(archivePath, configDir, dataDir, password, "")
}

// RestoreWithVersion warns when the backup was produced by a different app
// version, then restores it after all integrity checks pass.
func RestoreWithVersion(archivePath, configDir, dataDir, password, runningVersion string) error {
	return RestoreWithLimits(archivePath, configDir, dataDir, password, runningVersion, DefaultRestoreLimits())
}

// RestoreWithLimits is RestoreWithVersion with explicit `server.restore`
// limits: the archive size is checked before it is read, and extraction aborts
// the moment the file count, per-file size, expanded size, or expansion ratio
// limit is crossed.
func RestoreWithLimits(archivePath, configDir, dataDir, password, runningVersion string, limits RestoreLimits) error {
	return restoreWithReport(archivePath, configDir, dataDir, password, runningVersion, limits, true)
}

func restoreWithReport(archivePath, configDir, dataDir, password, runningVersion string, limits RestoreLimits, report bool) error {
	compressed, err := backupPairCompressedSize(archivePath, password, limits.MaxArchiveSize)
	if err != nil {
		return fmt.Errorf("backup rejected: %w", err)
	}
	if limits.MaxArchiveSize > 0 && compressed > limits.MaxArchiveSize {
		return fmt.Errorf("backup pair is %d bytes, above server.restore.max_archive_size (%d)", compressed, limits.MaxArchiveSize)
	}
	budget := &extractBudget{limits: limits, compressed: compressed}
	return restoreWithLimits(archivePath, configDir, dataDir, password, runningVersion, budget, report, "", nil)
}

type restoreKeyMaterialPolicy struct {
	preserve bool
	reason   string
	logged   bool
}

func restoreWithLimits(archivePath, configDir, dataDir, password, runningVersion string, budget *extractBudget, report bool, operatorToken string, keyPolicy *restoreKeyMaterialPolicy) error {
	if keyPolicy == nil {
		keyPolicy = &restoreKeyMaterialPolicy{}
	}
	// Verify the backup before touching any live config or data (PART 21:
	// "Only proceed with restore if ALL verification checks pass").
	if err := VerifyBackup(archivePath, password); err != nil {
		return fmt.Errorf("backup verification failed: %w", err)
	}
	generatedOperatorToken := false
	if operatorToken == "" {
		var err error
		operatorToken, err = existingOperatorToken(configDir)
		if err != nil {
			return fmt.Errorf("reading target operator token: %w", err)
		}
		if operatorToken == "" {
			operatorToken, err = config.GenerateServerToken()
			if err != nil {
				return fmt.Errorf("generating target operator token: %w", err)
			}
			generatedOperatorToken = true
		}
	}

	data, err := os.ReadFile(archivePath)
	if err != nil {
		return fmt.Errorf("reading backup: %w", err)
	}

	// Detect encryption by file extension.
	if strings.HasSuffix(archivePath, ".enc") {
		if password == "" {
			return fmt.Errorf("backup is encrypted — a password is required to restore it")
		}
		data, err = decrypt(data, password)
		if err != nil {
			return fmt.Errorf("decrypting backup: %w", err)
		}
	}

	manifestGzip, err := gzip.NewReader(strings.NewReader(string(data)))
	if err != nil {
		return fmt.Errorf("opening gzip: %w", err)
	}
	manifestTar := tar.NewReader(manifestGzip)
	var manifest Manifest
	for {
		hdr, readErr := manifestTar.Next()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = manifestGzip.Close()
			return fmt.Errorf("reading backup manifest: %w", readErr)
		}
		if hdr.Name == "manifest.json" {
			if err := json.NewDecoder(manifestTar).Decode(&manifest); err != nil {
				_ = manifestGzip.Close()
				return fmt.Errorf("reading backup manifest: %w", err)
			}
			break
		}
	}
	if err := manifestGzip.Close(); err != nil {
		return fmt.Errorf("closing backup manifest: %w", err)
	}
	keepKeyMaterial, keyMismatch, keyMaterialCompared, err := remoteRestoreKeyMaterial(data, configDir, dataDir, manifest)
	if err != nil {
		return fmt.Errorf("checking remote key material: %w", err)
	}
	if keyMaterialCompared && !keepKeyMaterial {
		keyPolicy.preserve = true
		keyPolicy.reason = keyMismatch
	}
	if keyPolicy.preserve {
		if !keyPolicy.logged {
			log.Printf("WARN: restore.key_material_kept mismatch=%s", keyPolicy.reason)
			keyPolicy.logged = true
		}
	}
	if manifest.Type == "incremental" {
		if manifest.BaseBackup == "" || filepath.Base(manifest.BaseBackup) != manifest.BaseBackup || strings.ContainsAny(manifest.BaseBackup, `/\\`) {
			return fmt.Errorf("invalid incremental base filename %q", manifest.BaseBackup)
		}
		basePath := filepath.Join(filepath.Dir(archivePath), manifest.BaseBackup)
		baseManifest, err := ReadBackupManifest(basePath, password)
		if err != nil {
			return fmt.Errorf("reading incremental base manifest: %w", err)
		}
		if baseManifest.Type != "full" {
			return fmt.Errorf("incremental base %q is not a full backup", manifest.BaseBackup)
		}
		if err := restoreWithLimits(basePath, configDir, dataDir, password, "", budget, false, operatorToken, keyPolicy); err != nil {
			return fmt.Errorf("restoring incremental base: %w", err)
		}
	}
	if runningVersion != "" && manifest.AppVersion != "" && !sameAppVersion(runningVersion, manifest.AppVersion) {
		fmt.Fprintf(os.Stderr, "Warning: backup app version %s differs from running version %s; restore may require schema updates\n", manifest.AppVersion, runningVersion)
	}

	gr, err := gzip.NewReader(strings.NewReader(string(data)))
	if err != nil {
		return fmt.Errorf("opening gzip: %w", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	var appSecrets []database.AppSecretRecord
	appSecretsIncluded := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("reading archive: %w", err)
		}
		if hdr.Name == "manifest.json" {
			continue
		}
		if err := budget.admit(hdr.Size); err != nil {
			return fmt.Errorf("backup rejected: %w", err)
		}
		if hdr.Name == "app_secrets.json" {
			encoded, err := io.ReadAll(io.LimitReader(tr, hdr.Size+1))
			if err != nil {
				return fmt.Errorf("reading app secret backup: %w", err)
			}
			if int64(len(encoded)) != hdr.Size {
				return fmt.Errorf("app secret backup size does not match archive header")
			}
			if err := json.Unmarshal(encoded, &appSecrets); err != nil {
				return fmt.Errorf("decoding app secret backup: %w", err)
			}
			appSecretsIncluded = true
			continue
		}
		if preserveRestoreKeyMaterialPath(keyPolicy, hdr.Name) {
			continue
		}
		if err := extractEntryBudget(tr, hdr, configDir, dataDir, budget); err != nil {
			return fmt.Errorf("extracting %s: %w", hdr.Name, err)
		}
	}
	if manifest.Type == "incremental" {
		for _, name := range manifest.Deleted {
			if preserveRestoreKeyMaterialPath(keyPolicy, name) {
				continue
			}
			dest, err := backupDestination(name, configDir, dataDir)
			if err != nil {
				return fmt.Errorf("invalid deleted path %q: %w", name, err)
			}
			if err := rejectSymlinkedPath(dest); err != nil {
				return fmt.Errorf("checking deleted path %q: %w", name, err)
			}
			if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("deleting removed backup path %q: %w", name, err)
			}
		}
	}
	if err := persistOperatorToken(configDir, operatorToken); err != nil {
		return fmt.Errorf("preserving target operator token: %w", err)
	}
	if shouldRestoreApplicationSecrets(keyPolicy, appSecretsIncluded, len(appSecrets)) {
		if err := restoreApplicationSecrets(configDir, dataDir, appSecrets, manifest); err != nil {
			return fmt.Errorf("restoring application secrets: %w", err)
		}
	}

	if report {
		if generatedOperatorToken {
			fmt.Printf("server.token generated: %s\n", operatorToken)
		}
		fmt.Printf("Restore complete from: %s\n", archivePath)
	}
	return nil
}

func preserveRestoreKeyMaterialPath(policy *restoreKeyMaterialPolicy, name string) bool {
	return policy != nil && policy.preserve && (name == "secrets.yml" || strings.HasPrefix(name, "security/"))
}

func shouldRestoreApplicationSecrets(policy *restoreKeyMaterialPolicy, included bool, count int) bool {
	return included && count > 0 && (policy == nil || !policy.preserve)
}

func remoteRestoreKeyMaterial(archive []byte, configDir, dataDir string, manifest Manifest) (bool, string, bool, error) {
	configPath := filepath.Join(configDir, "server.yml")
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return true, "", false, nil
	} else if err != nil {
		return false, "", false, err
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		return false, "", false, err
	}
	if !database.IsRemoteDriver(cfg.Server.Database.Type) {
		return true, "", false, nil
	}
	archivedSecrets, archivedPublic, hasArchivedSecrets, hasArchivedPublic, err := backupKeyMaterial(archive)
	if err != nil {
		return false, "", false, err
	}
	checkSecret, checkFingerprint, publicDeleted := remoteRestoreKeyMaterialChecks(manifest, hasArchivedSecrets, hasArchivedPublic)
	if !checkSecret && !checkFingerprint {
		return true, "", false, nil
	}
	if publicDeleted {
		archivedPublic = ""
	}
	archiveSecret := ""
	for _, secret := range archivedSecrets {
		if secret.Key == "installation_secret" {
			archiveSecret = secret.Value
			break
		}
	}
	liveDB, err := openRestoredDatabase(cfg, dataDir)
	if err != nil {
		return false, "", false, fmt.Errorf("open live remote database: %w", err)
	}
	defer func() { _ = liveDB.Close() }()
	exporter, ok := liveDB.(interface {
		ExportAppSecrets() ([]database.AppSecretRecord, error)
	})
	if !ok {
		return false, "", false, fmt.Errorf("live remote database cannot export application secrets")
	}
	liveSecrets, err := exporter.ExportAppSecrets()
	if err != nil {
		return false, "", false, err
	}
	meta, err := liveDB.GetSecurityKeypair()
	if err != nil {
		return false, "", false, err
	}
	archiveFingerprint := ""
	if archivedPublic != "" {
		archiveFingerprint, err = pgp.FingerprintFromPublic(archivedPublic)
		if err != nil {
			return false, "", false, fmt.Errorf("read archived PGP public key: %w", err)
		}
	}
	if checkFingerprint && meta == nil {
		livePublic, readErr := os.ReadFile(filepath.Join(configDir, "security", "pgp.pub.asc"))
		if readErr == nil {
			fingerprint, fingerprintErr := pgp.FingerprintFromPublic(string(livePublic))
			if fingerprintErr != nil {
				return false, "", false, fmt.Errorf("read live PGP public key: %w", fingerprintErr)
			}
			meta = &database.SecurityKeypair{Fingerprint: fingerprint}
		} else if !os.IsNotExist(readErr) {
			return false, "", false, fmt.Errorf("read live PGP public key: %w", readErr)
		}
	}
	if len(liveSecrets) == 0 && meta == nil {
		return true, "", false, nil
	}
	return compareRemoteKeyMaterial(archiveSecret, archiveFingerprint, liveSecrets, meta, checkSecret, checkFingerprint)
}

func remoteRestoreKeyMaterialChecks(manifest Manifest, hasSecrets, hasPublic bool) (bool, bool, bool) {
	if manifest.Type != "incremental" {
		return true, true, false
	}
	publicDeleted := false
	for _, path := range manifest.Deleted {
		if path == "security/pgp.pub.asc" {
			publicDeleted = true
			break
		}
	}
	return hasSecrets, hasPublic || publicDeleted, publicDeleted
}

func compareRemoteKeyMaterial(archiveSecret, archiveFingerprint string, liveSecrets []database.AppSecretRecord, meta *database.SecurityKeypair, checkSecret, checkFingerprint bool) (bool, string, bool, error) {
	liveSecret := ""
	for _, secret := range liveSecrets {
		if secret.Key == "installation_secret" {
			liveSecret = secret.Value
			break
		}
	}
	if checkSecret && archiveSecret != liveSecret {
		return false, "installation_secret", true, nil
	}
	liveFingerprint := ""
	if meta != nil {
		liveFingerprint = meta.Fingerprint
	}
	if checkFingerprint && liveFingerprint != archiveFingerprint {
		return false, "pgp_fingerprint", true, nil
	}
	return true, "", true, nil
}

func backupKeyMaterial(archive []byte) ([]database.AppSecretRecord, string, bool, bool, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, "", false, false, fmt.Errorf("open archive for key-material check: %w", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	var secrets []database.AppSecretRecord
	var public string
	var hasSecrets, hasPublic bool
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", false, false, fmt.Errorf("read archive key material: %w", err)
		}
		switch header.Name {
		case "app_secrets.json":
			hasSecrets = true
			if header.Size > 1<<20 {
				return nil, "", false, false, fmt.Errorf("app secret backup is too large")
			}
			encoded, err := io.ReadAll(io.LimitReader(tr, header.Size+1))
			if err != nil || int64(len(encoded)) != header.Size {
				return nil, "", false, false, fmt.Errorf("read app secret backup")
			}
			if err := json.Unmarshal(encoded, &secrets); err != nil {
				return nil, "", false, false, fmt.Errorf("decode app secret backup: %w", err)
			}
		case "security/pgp.pub.asc":
			hasPublic = true
			if header.Size > 1<<20 {
				return nil, "", false, false, fmt.Errorf("PGP public key backup is too large")
			}
			encoded, err := io.ReadAll(io.LimitReader(tr, header.Size+1))
			if err != nil || int64(len(encoded)) != header.Size {
				return nil, "", false, false, fmt.Errorf("read PGP public key backup")
			}
			public = string(encoded)
		}
	}
	return secrets, public, hasSecrets, hasPublic, nil
}

func restoreApplicationSecrets(configDir, dataDir string, records []database.AppSecretRecord, manifest Manifest) error {
	configPath := filepath.Join(configDir, "server.yml")
	if _, err := os.Stat(configPath); err != nil {
		return fmt.Errorf("restored server.yml is unavailable: %w", err)
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		return fmt.Errorf("load restored database configuration: %w", err)
	}
	db, err := openRestoredDatabase(cfg, dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	remoteDatabase := database.IsRemoteDriver(cfg.Server.Database.Type)
	if remoteDatabase {
		if exporter, ok := db.(interface {
			ExportAppSecrets() ([]database.AppSecretRecord, error)
		}); ok {
			existing, exportErr := exporter.ExportAppSecrets()
			if exportErr != nil {
				return fmt.Errorf("check remote application secrets: %w", exportErr)
			}
			if len(existing) > 0 {
				return nil
			}
		} else {
			return fmt.Errorf("database driver does not support application secret inspection")
		}
		sourceDriver := strings.ToLower(strings.TrimSpace(manifest.SourceDriver))
		if sourceDriver == "" && containsManifestContent(manifest.Contents, "server.db") {
			sourceDriver = "sqlite"
		}
		if sourceDriver == "sqlite" {
			seedPath := filepath.Join(dataDir, "db", "server.db")
			if info, statErr := os.Stat(seedPath); statErr == nil && info.Mode().IsRegular() {
				seeded, err := database.SeedRemoteFromSQLite(db, seedPath)
				if err != nil {
					return fmt.Errorf("seed empty remote database: %w", err)
				}
				if !seeded {
					return nil
				}
				return nil
			} else if statErr != nil && !os.IsNotExist(statErr) {
				return fmt.Errorf("check restored database snapshot: %w", statErr)
			}
		}
	}
	importer, ok := db.(interface {
		ImportAppSecrets([]database.AppSecretRecord) error
	})
	if !ok {
		return fmt.Errorf("database driver does not support app secret restore")
	}
	return importer.ImportAppSecrets(records)
}

func containsManifestContent(contents []string, name string) bool {
	for _, content := range contents {
		if content == name {
			return true
		}
	}
	return false
}

// OpenConfiguredDatabase opens the configured database with its credentials,
// pool, and optional local read cache.
func OpenConfiguredDatabase(cfg *config.Config, dataDir string) (database.DB, error) {
	return openRestoredDatabase(cfg, dataDir)
}

func openRestoredDatabase(cfg *config.Config, dataDir string) (database.DB, error) {
	if cfg == nil {
		return nil, fmt.Errorf("database configuration is unavailable")
	}
	driver := strings.ToLower(strings.TrimSpace(cfg.Server.Database.Type))
	path := cfg.DatabaseConnectionString()
	if !database.IsRemoteDriver(driver) {
		if path == "" {
			path = filepath.Join(dataDir, "db", "server.db")
		} else {
			path = database.ResolvePathFromConfig(path, dataDir)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}
	cache := database.LocalCacheConfig{
		Path:         database.CachePathFromConfig(cfg.Server.Database.Cache.Path, dataDir),
		SyncInterval: parseBackupDuration(cfg.Server.Database.Cache.SyncInterval, 30*time.Second),
		MaxAge:       parseBackupDuration(cfg.Server.Database.Cache.MaxAge, time.Hour),
	}
	if database.IsRemoteDriver(driver) {
		key, err := cfg.EncryptionKey()
		if err != nil {
			return nil, fmt.Errorf("database mirror encryption key: %w", err)
		}
		cache.EncryptionKey = key
		if cache.Path == "" {
			cache.Path = filepath.Join(dataDir, "db", "cache.db")
		}
		if err := os.MkdirAll(filepath.Dir(cache.Path), 0o700); err != nil {
			return nil, fmt.Errorf("create restored database cache directory: %w", err)
		}
	}
	return database.NewDatabaseWithCacheAndTLS(cfg.Server.Database.Type, path, cfg.Server.Database.Token, database.PoolConfig{
		MaxOpen: cfg.Server.Database.Pool.MaxOpen, MaxIdle: cfg.Server.Database.Pool.MaxIdle,
		MaxLifetime: cfg.Server.Database.Pool.MaxLifetime, MaxIdleTime: cfg.Server.Database.Pool.MaxIdleTime,
	}, cache, cfg.DatabaseTLSFiles())
}

func parseBackupDuration(value string, fallback time.Duration) time.Duration {
	parsed, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func backupPairCompressedSize(archivePath, password string, maxArchiveSize int64) (int64, error) {
	archiveInfo, err := os.Stat(archivePath)
	if err != nil {
		return 0, fmt.Errorf("stat backup: %w", err)
	}
	if !archiveInfo.Mode().IsRegular() {
		return 0, fmt.Errorf("backup is not a regular file")
	}
	if maxArchiveSize > 0 && archiveInfo.Size() > maxArchiveSize {
		return 0, fmt.Errorf("backup is %d bytes, above server.restore.max_archive_size (%d)", archiveInfo.Size(), maxArchiveSize)
	}
	manifest, err := ReadBackupManifest(archivePath, password)
	if err != nil {
		return 0, fmt.Errorf("reading backup manifest: %w", err)
	}
	total := archiveInfo.Size()
	if manifest.Type != "incremental" {
		return total, nil
	}
	if manifest.BaseBackup == "" || filepath.Base(manifest.BaseBackup) != manifest.BaseBackup || strings.ContainsAny(manifest.BaseBackup, `/\\`) {
		return 0, fmt.Errorf("invalid incremental base filename %q", manifest.BaseBackup)
	}
	basePath := filepath.Join(filepath.Dir(archivePath), manifest.BaseBackup)
	baseInfo, err := os.Stat(basePath)
	if err != nil {
		return 0, fmt.Errorf("stat incremental base %q: %w", manifest.BaseBackup, err)
	}
	if !baseInfo.Mode().IsRegular() {
		return 0, fmt.Errorf("incremental base %q is not a regular file", manifest.BaseBackup)
	}
	if maxArchiveSize > 0 && baseInfo.Size() > maxArchiveSize {
		return 0, fmt.Errorf("incremental base is %d bytes, above server.restore.max_archive_size (%d)", baseInfo.Size(), maxArchiveSize)
	}
	baseManifest, err := ReadBackupManifest(basePath, password)
	if err != nil {
		return 0, fmt.Errorf("reading incremental base manifest: %w", err)
	}
	if baseManifest.Type != "full" {
		return 0, fmt.Errorf("incremental base %q is not a full backup", manifest.BaseBackup)
	}
	return total + baseInfo.Size(), nil
}

// NewestFullBackup selects the scheduled daily full with the latest UTC date
// encoded in its filename. It accepts legacy date-only and current timestamped
// names. A same-date tie is resolved by modification time.
func NewestFullBackup(dir, projectName string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	prefix := projectName + "_backup_"
	var selected string
	var selectedDate time.Time
	var selectedMod time.Time
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		datePart := strings.TrimPrefix(entry.Name(), prefix)
		datePart = strings.TrimSuffix(strings.TrimSuffix(datePart, ".tar.gz.enc"), ".tar.gz")
		dateText := datePart
		if len(datePart) == len("2006-01-02_150405") {
			if _, err := time.Parse("2006-01-02_150405", datePart); err != nil {
				continue
			}
			dateText = datePart[:len("2006-01-02")]
		} else if len(datePart) != len("2006-01-02") {
			continue
		}
		date, err := time.Parse("2006-01-02", dateText)
		if err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if selected == "" || date.After(selectedDate) || (date.Equal(selectedDate) && info.ModTime().After(selectedMod)) {
			selected = filepath.Join(dir, entry.Name())
			selectedDate = date
			selectedMod = info.ModTime()
		}
	}
	return selected
}

func sameAppVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

// SetYAMLField updates a top-level YAML key in the given config file.
// If the file does not exist it is created with the key set to value.
// Intended for programmatic updates (e.g. persisting update_branch from the CLI).
func SetYAMLField(cfgPath, key, value string) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("reading config: %w", err)
		}
		// File does not exist — create it with just the requested key.
		content := fmt.Sprintf("%s: %s\n", key, value)
		if writeErr := atomicWriteFile(cfgPath, []byte(content), 0o600); writeErr != nil {
			return fmt.Errorf("writing config: %w", writeErr)
		}
		return nil
	}
	updated := strings.Join(replaceYAMLField(strings.Split(string(data), "\n"), key, value), "\n")
	if err := atomicWriteFile(cfgPath, []byte(updated), 0o600); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	return nil
}

// SetMode updates the server.mode value in server.yml.
func SetMode(configDir, mode string) error {
	cfgPath := filepath.Join(configDir, "server.yml")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return fmt.Errorf("reading config: %w", err)
	}
	updated := strings.Join(replaceYAMLField(strings.Split(string(data), "\n"), "mode", mode), "\n")
	if err := atomicWriteFile(cfgPath, []byte(updated), 0o600); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	fmt.Printf("Mode set to: %s\n", mode)
	return nil
}

// atomicWriteFile writes data to path atomically: it writes to a temp file in
// the same directory, fsyncs it, and renames it into place so a crash mid-write
// can never leave a truncated server.yml (which holds the encryption key and
// operator token).
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".server.yml.*.tmp")
	if err != nil {
		return fmt.Errorf("creating temp config: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("syncing temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("renaming temp config: %w", err)
	}
	return nil
}

// replaceYAMLField does a best-effort in-place replacement of a top-level
// YAML key's value.  Only handles simple scalar values.
func replaceYAMLField(lines []string, key, value string) []string {
	prefix := key + ":"
	out := make([]string, len(lines))
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, prefix) {
			indent := strings.Index(l, strings.TrimLeft(l, " \t"))
			if indent < 0 {
				indent = 0
			}
			out[i] = strings.Repeat(" ", indent) + key + ": " + value
		} else {
			out[i] = l
		}
	}
	return out
}

// Setup initializes a missing server.yml or prints read-only operator
// recovery guidance without modifying existing configuration or runtime data.
func Setup(configDir string) error {
	configPath := filepath.Join(configDir, "server.yml")
	if _, err := os.Stat(configPath); err == nil {
		fmt.Println("Setup is complete. Existing configuration and credentials were not changed.")
		fmt.Println("Review server.yml and server.d/ manually, then restart the server.")
		fmt.Println("The operator token and encryption key are preserved.")
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect server.yml: %w", err)
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return fmt.Errorf("create configuration directory: %w", err)
	}
	data, err := yaml.Marshal(config.DefaultConfig())
	if err != nil {
		return fmt.Errorf("encode default configuration: %w", err)
	}
	file, err := os.OpenFile(configPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			fmt.Println("Setup is complete. Existing configuration and credentials were not changed.")
			return nil
		}
		return fmt.Errorf("create server.yml: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write server.yml: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync server.yml: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close server.yml: %w", err)
	}
	fmt.Printf("Created default configuration: %s\n", configPath)
	fmt.Println("Review server.yml, then restart the server to complete setup.")
	return nil
}

// PrintHelp prints the --maintenance subcommand help.
func PrintHelp(binaryName string, languages ...string) error {
	return PrintHelpTo(os.Stdout, binaryName, languages...)
}

// PrintHelpTo writes maintenance help to the supplied output stream.
func PrintHelpTo(w io.Writer, binaryName string, languages ...string) error {
	lang := "en"
	if len(languages) > 0 {
		lang = i18n.GetLanguage(languages[0], "")
	}
	if _, err := fmt.Fprintln(w, i18n.TranslateFormat(lang, "cli.maintenance_help", i18n.Args(
		"project_name", binaryName,
		"backup_dir", paths.GetBackupDir(projectName),
	))); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\nscheduler {list|show|history|run|enable|disable} [id] - %s\n",
		i18n.Translate(lang, "cli.client.help_cmd_scheduler"))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, i18n.Translate(lang, "cli.maintenance_security_export_help"))
	return err
}

// VerifyBackup performs the post-creation checks required by PART 21:
//  1. File exists
//  2. Size > 0
//  3. Decrypt (if encrypted, password must work)
//  4. Manifest present and parseable
//  5. All archive entries extractable to temp dir
//  6. Any *.db entries have a valid SQLite magic header
//
// Returns nil when all checks pass. The caller must delete the file and abort
// retention on any error.
func VerifyBackup(path, password string) error {
	// Check 1 + 2: file exists and non-empty.
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("verify: file not found: %w", err)
	}
	if info.Size() == 0 {
		return fmt.Errorf("verify: file is empty: %s", path)
	}

	// Read the raw bytes.
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("verify: cannot read: %w", err)
	}

	// Check 3: decrypt if encrypted (.enc or .enc.tmp for in-flight temp files).
	checkPath := path
	for strings.HasSuffix(checkPath, ".tmp") {
		checkPath = strings.TrimSuffix(checkPath, ".tmp")
	}
	var encryptedHeader *EncryptedBackupHeader
	if strings.HasSuffix(checkPath, ".enc") {
		if password == "" {
			return fmt.Errorf("verify: encrypted backup requires password")
		}
		if bytes.HasPrefix(data, []byte(backupHeaderMagic)) {
			header, headerErr := ParseEncryptedBackupHeader(data)
			if headerErr != nil {
				return fmt.Errorf("verify: invalid encrypted header: %w", headerErr)
			}
			encryptedHeader = &header
		}
		data, err = decrypt(data, password)
		if err != nil {
			return fmt.Errorf("verify: decrypt failed: %w", err)
		}
	}

	// Open the gzip+tar archive.
	gr, err := gzip.NewReader(strings.NewReader(string(data)))
	if err != nil {
		return fmt.Errorf("verify: not a valid gzip archive: %w", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)

	// Check 4 + 5 + 6: walk entries in a single pass.
	// Accumulate SHA-256 of all non-manifest content bytes to verify against
	// the checksum field embedded in the manifest (same algorithm as Backup).
	contentHash := sha256.New()
	entryHashes := make(map[string]string)
	var manifestFound bool
	var manifestChecksum string
	var manifest Manifest
	tmpDir, err := orgTempDir()
	if err != nil {
		return fmt.Errorf("verify: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("verify: reading archive entry: %w", err)
		}

		if hdr.Name == "manifest.json" {
			manifestFound = true
			// Check 4: parse the manifest to retrieve the expected checksum.
			if jsonErr := json.NewDecoder(tr).Decode(&manifest); jsonErr != nil {
				return fmt.Errorf("verify: invalid manifest: %w", jsonErr)
			}
			manifestChecksum = manifest.Checksum
			continue
		}

		// Check 5: extract entry to temp dir while feeding bytes to the content hasher.
		dest := filepath.Join(tmpDir, filepath.Base(hdr.Name))
		f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return fmt.Errorf("verify: extract %s: %w", hdr.Name, err)
		}
		// 256 MiB cap per entry
		lr := io.LimitReader(tr, 256<<20)
		entryHash := sha256.New()
		tee := io.TeeReader(lr, io.MultiWriter(contentHash, entryHash))
		if _, err := io.Copy(f, tee); err != nil {
			_ = f.Close()
			return fmt.Errorf("verify: read entry %s: %w", hdr.Name, err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("verify: close extracted entry %s: %w", hdr.Name, err)
		}
		entryHashes[filepath.ToSlash(hdr.Name)] = hex.EncodeToString(entryHash.Sum(nil))

		// Check 6: SQLite magic header for .db files.
		if strings.HasSuffix(hdr.Name, ".db") {
			if err := verifySQLiteMagic(dest); err != nil {
				return fmt.Errorf("verify: db integrity %s: %w", hdr.Name, err)
			}
		}
	}

	if !manifestFound {
		return fmt.Errorf("verify: manifest.json missing from archive")
	}
	for _, file := range manifest.Files {
		path := filepath.ToSlash(file.Path)
		actual, ok := entryHashes[path]
		if !ok {
			return fmt.Errorf("verify: manifest file missing: %s", path)
		}
		if actual != file.SHA256 {
			return fmt.Errorf("verify: file checksum mismatch: %s", path)
		}
	}

	// Validate SHA-256 of content files against the manifest checksum field.
	// Both Backup() and VerifyBackup() hash non-manifest entry bytes only,
	// which avoids the circular-dependency of hashing an archive that contains
	// the checksum itself.
	if manifestChecksum != "" {
		computedHex := "sha256:" + hex.EncodeToString(contentHash.Sum(nil))
		if manifestChecksum != computedHex {
			return fmt.Errorf("verify: checksum mismatch: expected %s, got %s", manifestChecksum, computedHex)
		}
	}
	if manifest.Type == "incremental" {
		if manifest.BaseBackup == "" || manifest.BaseSHA256 == "" {
			return fmt.Errorf("verify: incremental backup is missing base metadata")
		}
		if encryptedHeader != nil && encryptedHeader.BaseBackup != manifest.BaseBackup {
			return fmt.Errorf("verify: encrypted header base filename does not match manifest")
		}
		basePath := filepath.Join(filepath.Dir(path), manifest.BaseBackup)
		if _, err := os.Lstat(basePath); err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("%w: %s", ErrBaseMissing, manifest.BaseBackup)
			}
			return fmt.Errorf("verify: check incremental base: %w", err)
		}
		baseSHA, err := FileSHA256(basePath)
		if err != nil || baseSHA != manifest.BaseSHA256 {
			return fmt.Errorf("%w: %s", ErrBaseCorrupt, manifest.BaseBackup)
		}
		if err := VerifyBackup(basePath, password); err != nil {
			return fmt.Errorf("%w: %v", ErrBaseCorrupt, err)
		}
	}

	return nil
}

// TestSecurityKeypair performs a dry-run restore of the coordinated-disclosure
// keypair (AI.md 14213): it reads the encrypted project private key from
// {configDir}/security/pgp.priv.asc.enc, unwraps it with the
// installation_secret-derived key, and confirms it decrypts to a valid armored
// key carrying a user identity. It never writes the decrypted key anywhere.
//
// Returns nil when the private key decrypts successfully. A missing key file is
// reported as an error so `backup test` fails loudly when publish is enabled but
// no keypair exists.
func TestSecurityKeypair(configDir string, installSecret []byte) error {
	privPath := filepath.Join(configDir, "security", "pgp.priv.asc.enc")
	sealed, err := os.ReadFile(privPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("test: no security keypair found at %s", privPath)
		}
		return fmt.Errorf("test: read private key: %w", err)
	}

	wrapKey, err := pgp.WrapKey(installSecret)
	if err != nil {
		return fmt.Errorf("test: %w", err)
	}
	armored, err := secretbox.Open(wrapKey, sealed)
	if err != nil {
		return fmt.Errorf("test: decrypt private key failed: %w", err)
	}

	identity, err := pgp.IdentityOf(string(armored))
	if err != nil {
		return fmt.Errorf("test: decrypted private key is invalid: %w", err)
	}
	fmt.Printf("Security keypair OK: private key decrypts successfully (identity: %s)\n", identity)
	return nil
}

// TestBackupArchive verifies an archive, restores it into an isolated temporary
// tree, and validates the archived security keypair against that backup's own
// installation secret when the keypair is present.
func TestBackupArchive(archivePath, password, runningVersion string, limits RestoreLimits) error {
	if err := VerifyBackup(archivePath, password); err != nil {
		return err
	}
	manifest, err := ReadBackupManifest(archivePath, password)
	if err != nil {
		return fmt.Errorf("reading backup manifest: %w", err)
	}
	tmpRoot, err := orgTempDir()
	if err != nil {
		return fmt.Errorf("creating backup test directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()
	configDir := filepath.Join(tmpRoot, "config")
	dataDir := filepath.Join(tmpRoot, "data")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return fmt.Errorf("creating temporary config directory: %w", err)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("creating temporary data directory: %w", err)
	}
	if err := restoreWithReport(archivePath, configDir, dataDir, password, runningVersion, limits, false); err != nil {
		return fmt.Errorf("dry-run restore: %w", err)
	}
	privatePath := filepath.Join(configDir, "security", "pgp.priv.asc.enc")
	if _, err := os.Stat(privatePath); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("checking archived private key: %w", err)
	}
	db, err := database.NewDatabase("sqlite", filepath.Join(dataDir, "db", "server.db"))
	if err != nil {
		return fmt.Errorf("opening archived database: %w", err)
	}
	installSecret, secretErr := db.EnsureAppSecret("installation_secret")
	closeErr := db.Close()
	if secretErr != nil {
		return fmt.Errorf("reading archived installation secret: %w", secretErr)
	}
	if closeErr != nil {
		return fmt.Errorf("closing archived database: %w", closeErr)
	}
	if err := TestSecurityKeypair(configDir, installSecret); err != nil {
		return fmt.Errorf("archived security keypair: %w", err)
	}
	fmt.Printf("Backup verification OK: %s (type: %s)\n", filepath.Base(archivePath), manifest.Type)
	return nil
}

// verifySQLiteMagic checks that a file begins with the SQLite3 magic header.
func verifySQLiteMagic(path string) error {
	const sqliteMagic = "SQLite format 3\x00"
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	buf := make([]byte, len(sqliteMagic))
	if _, err := io.ReadFull(f, buf); err != nil {
		return fmt.Errorf("cannot read header: %w", err)
	}
	if string(buf) != sqliteMagic {
		return fmt.Errorf("not a valid SQLite3 file")
	}
	return nil
}

// ── internal helpers ─────────────────────────────────────────────────────────

type memBuf struct {
	b []byte
}

func (m *memBuf) Write(p []byte) (int, error) {
	m.b = append(m.b, p...)
	return len(p), nil
}

func (m *memBuf) Bytes() []byte { return m.b }

func entryData(data []byte, src string) ([]byte, error) {
	if data != nil {
		return data, nil
	}
	return os.ReadFile(src)
}

func blankBackupOperatorToken(data []byte) ([]byte, error) {
	document := yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if len(document.Content) == 0 {
		return data, nil
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("secrets document must be a mapping")
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "server" || root.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		server := root.Content[i+1]
		for j := 0; j+1 < len(server.Content); j += 2 {
			if server.Content[j].Value == "token" {
				server.Content[j+1].Kind = yaml.ScalarNode
				server.Content[j+1].Tag = "!!str"
				server.Content[j+1].Value = ""
			}
		}
	}
	return yaml.Marshal(&document)
}

func existingOperatorToken(configDir string) (string, error) {
	paths := []string{filepath.Join(configDir, "secrets.yml"), filepath.Join(configDir, "server.yml")}
	var dropins []string
	if err := filepath.WalkDir(filepath.Join(configDir, "server.d"), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if entry.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext == ".yaml" || ext == ".yml" {
			dropins = append(dropins, path)
		}
		return nil
	}); err != nil {
		return "", err
	}
	sort.Strings(dropins)
	paths = append(paths, dropins...)
	var fallback string
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return "", fmt.Errorf("parse %s: %w", filepath.Base(path), err)
		}
		if len(doc.Content) == 0 {
			continue
		}
		value := strings.TrimSpace(yamlStringPath(doc.Content[0], []string{"server", "token"}))
		if value == "" {
			continue
		}
		if path == paths[0] {
			return value, nil
		}
		fallback = value
	}
	return fallback, nil
}

func persistOperatorToken(configDir, token string) error {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(configDir, "secrets.yml")
	document := yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	if data, err := os.ReadFile(path); err == nil {
		if len(data) > 0 {
			if err := yaml.Unmarshal(data, &document); err != nil {
				return err
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if len(document.Content) == 0 {
		document.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	if err := setYAMLStringPath(document.Content[0], []string{"server", "token"}, token); err != nil {
		return err
	}
	encoded, err := yaml.Marshal(&document)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(configDir, ".secrets-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	dir, err := os.Open(configDir)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func pathWithin(base, path string) bool {
	if path == "" {
		return false
	}
	baseAbs, baseErr := filepath.Abs(base)
	pathAbs, pathErr := filepath.Abs(path)
	if baseErr != nil || pathErr != nil {
		return false
	}
	rel, err := filepath.Rel(baseAbs, pathAbs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func addConnectionTLSFiles(configDir string, files []string, addFile func(string, string)) error {
	sslDir := filepath.Join(configDir, "ssl")
	for _, source := range files {
		if source == "" {
			continue
		}
		resolved := source
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(sslDir, resolved)
		}
		if !pathWithin(sslDir, resolved) {
			return fmt.Errorf("connection TLS path must stay inside config_dir/ssl")
		}
		if _, err := os.Stat(resolved); err != nil {
			return fmt.Errorf("referenced TLS file %s: %w", filepath.Base(resolved), err)
		}
		rel, err := filepath.Rel(sslDir, resolved)
		if err != nil {
			return err
		}
		addFile(resolved, filepath.ToSlash(filepath.Join("ssl", rel)))
	}
	return nil
}

func rewriteExternalTLSPaths(data []byte, configDir string, external map[string]string) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if len(document.Content) == 0 || document.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("server config must be a mapping")
	}
	root := document.Content[0]
	for _, item := range []struct{ key, name, field string }{
		{"ssl-external/cert.pem", "cert", "external/cert.pem"},
		{"ssl-external/key.pem", "key", "external/key.pem"},
	} {
		source := external[item.key]
		if source == "" {
			continue
		}
		value := yamlStringPath(root, []string{"server", "ssl", item.name})
		if value == "" {
			continue
		}
		resolved := value
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(configDir, "ssl", resolved)
		}
		if filepath.Clean(resolved) != filepath.Clean(source) {
			continue
		}
		if err := setYAMLStringPath(root, []string{"server", "ssl", item.name}, item.field); err != nil {
			return nil, err
		}
	}
	return yaml.Marshal(&document)
}

func yamlStringPath(node *yaml.Node, path []string) string {
	for _, key := range path {
		if node.Kind != yaml.MappingNode {
			return ""
		}
		var next *yaml.Node
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == key {
				next = node.Content[i+1]
				break
			}
		}
		if next == nil {
			return ""
		}
		node = next
	}
	if node.Kind != yaml.ScalarNode {
		return ""
	}
	return node.Value
}

func setYAMLStringPath(node *yaml.Node, path []string, value string) error {
	if len(path) == 0 || node.Kind != yaml.MappingNode {
		return fmt.Errorf("invalid YAML path")
	}
	key := path[0]
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value != key {
			continue
		}
		if len(path) == 1 {
			node.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
			return nil
		}
		if node.Content[i+1].Kind != yaml.MappingNode {
			return fmt.Errorf("%s is not a mapping", key)
		}
		return setYAMLStringPath(node.Content[i+1], path[1:], value)
	}
	if len(path) == 1 {
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
		return nil
	}
	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, child)
	return setYAMLStringPath(child, path[1:], value)
}

func addBytesToTar(tw *tar.Writer, data []byte, srcPath, archiveName string) error {
	mode := int64(0o600)
	modTime := time.Unix(0, 0)
	if srcPath != "" {
		info, err := os.Stat(srcPath)
		if err != nil {
			return err
		}
		mode = int64(info.Mode())
		modTime = info.ModTime()
	}
	if err := tw.WriteHeader(&tar.Header{Name: archiveName, Size: int64(len(data)), Mode: mode, ModTime: modTime}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func addToTar(tw *tar.Writer, srcPath, archiveName string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:    archiveName,
		Size:    info.Size(),
		Mode:    int64(info.Mode()),
		ModTime: info.ModTime(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

func extractEntry(tr *tar.Reader, hdr *tar.Header, configDir, dataDir string) error {
	return extractEntryBudget(tr, hdr, configDir, dataDir, &extractBudget{limits: DefaultRestoreLimits()})
}

func extractEntryBudget(tr *tar.Reader, hdr *tar.Header, configDir, dataDir string, budget *extractBudget) error {
	// Map archive names to destination paths.
	var dest string
	switch hdr.Name {
	case "server.yml":
		dest = filepath.Join(configDir, "server.yml")
	case "secrets.yml":
		dest = filepath.Join(configDir, "secrets.yml")
	case "server.db":
		dest = filepath.Join(dataDir, "db", "server.db")
	case "users.db":
		dest = filepath.Join(dataDir, "db", "users.db")
	default:
		// Sub-directory entries (template/, theme/, security/) carry a relative
		// path from a crafted archive. Guard every branch against path traversal
		// so a malicious backup cannot escape its destination base directory.
		var base, prefix string
		switch {
		case strings.HasPrefix(hdr.Name, "template/"):
			base, prefix = filepath.Join(configDir, "template"), "template/"
		case strings.HasPrefix(hdr.Name, "server.d/"):
			base, prefix = filepath.Join(configDir, "server.d"), "server.d/"
		case strings.HasPrefix(hdr.Name, "yaml.d/"):
			base, prefix = filepath.Join(configDir, "server.d"), "yaml.d/"
		case strings.HasPrefix(hdr.Name, "theme/"):
			base, prefix = filepath.Join(configDir, "theme"), "theme/"
		case strings.HasPrefix(hdr.Name, "security/"):
			base, prefix = filepath.Join(configDir, "security"), "security/"
		case strings.HasPrefix(hdr.Name, "html/"):
			base, prefix = filepath.Join(configDir, "html"), "html/"
		case strings.HasPrefix(hdr.Name, "assets/"):
			base, prefix = filepath.Join(configDir, "assets"), "assets/"
		case strings.HasPrefix(hdr.Name, "ssl/"):
			base, prefix = filepath.Join(configDir, "ssl"), "ssl/"
		case strings.HasPrefix(hdr.Name, "ssl-external/"):
			base, prefix = filepath.Join(configDir, "ssl", "external"), "ssl-external/"
		case strings.HasPrefix(hdr.Name, "data/"):
			base, prefix = dataDir, "data/"
		default:
			// unknown entry — skip
			return nil
		}
		rel := strings.TrimPrefix(hdr.Name, prefix)
		candidate := filepath.Join(base, rel)
		// Reject any entry that escapes the base directory (absolute paths,
		// "..", or symlink-style prefixes all resolve outside base).
		if candidate != base && !strings.HasPrefix(candidate, base+string(os.PathSeparator)) {
			return nil
		}
		dest = candidate
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}

	// The containment check above is purely lexical, so a symlink planted
	// anywhere along the path defeats it: MkdirAll and OpenFile both follow
	// pre-existing symlinks, letting a crafted archive write outside the
	// destination base. Re-verify against the real filesystem now that the
	// directories exist, and refuse to extract through any symlink.
	if err := rejectSymlinkedPath(dest); err != nil {
		return err
	}

	// PART 21: restored files always get mode 0600 — never trust the archive
	// header mode, which a crafted backup could set world-writable.
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	// O_CREATE mode only applies to new files — tighten pre-existing ones too.
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("chmod %s: %w", dest, err)
	}

	// Read at most one byte past the per-file limit so an entry whose header
	// understates its size is still caught; the written total feeds the
	// expanded-size and ratio checks.
	var reader io.Reader = tr
	if budget.limits.MaxFileSize > 0 {
		reader = io.LimitReader(tr, budget.limits.MaxFileSize+1)
	}
	n, err := io.Copy(f, reader)
	if err != nil {
		return err
	}
	if budget.limits.MaxFileSize > 0 && n > budget.limits.MaxFileSize {
		return fmt.Errorf("entry exceeds server.restore.max_file_size (%d)", budget.limits.MaxFileSize)
	}
	return budget.account(n)
}

func backupDestination(name, configDir, dataDir string) (string, error) {
	switch name {
	case "server.yml":
		return filepath.Join(configDir, name), nil
	case "secrets.yml":
		return filepath.Join(configDir, name), nil
	case "server.db":
		return filepath.Join(dataDir, "db", name), nil
	case "users.db":
		return filepath.Join(dataDir, "db", name), nil
	}
	for _, item := range []struct{ prefix, base string }{
		{"server.d/", filepath.Join(configDir, "server.d")},
		{"yaml.d/", filepath.Join(configDir, "server.d")},
		{"template/", filepath.Join(configDir, "template")},
		{"theme/", filepath.Join(configDir, "theme")},
		{"security/", filepath.Join(configDir, "security")},
		{"html/", filepath.Join(configDir, "html")},
		{"assets/", filepath.Join(configDir, "assets")},
		{"ssl/", filepath.Join(configDir, "ssl")},
		{"ssl-external/", filepath.Join(configDir, "ssl", "external")},
		{"data/", dataDir},
	} {
		if !strings.HasPrefix(name, item.prefix) {
			continue
		}
		rel := filepath.FromSlash(strings.TrimPrefix(name, item.prefix))
		if rel == "" || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return "", fmt.Errorf("path escapes backup directory")
		}
		dest := filepath.Join(item.base, rel)
		if !strings.HasPrefix(dest, item.base+string(os.PathSeparator)) {
			return "", fmt.Errorf("path escapes backup directory")
		}
		return dest, nil
	}
	return "", fmt.Errorf("path is not part of the backup layout")
}

// rejectSymlinkedPath walks every component of path from the filesystem root
// down and fails if any component is a symbolic link. It uses Lstat rather
// than O_NOFOLLOW because that flag is not portable across Linux, BSD, macOS,
// and Windows. A component that does not exist yet is not an error — the
// caller has already created the parent directories.
func rejectSymlinkedPath(path string) error {
	cur := filepath.Clean(path)
	for {
		info, err := os.Lstat(cur)
		if err != nil {
			// A component that does not exist cannot be a symlink, but its
			// parents still can be — keep walking up to the root.
			if !os.IsNotExist(err) {
				return err
			}
		} else if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to restore through symlink: %s", cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}

const (
	backupHeaderMagic = "BKUP1"
	backupMemoryKiB   = uint32(64 * 1024)
	backupIterations  = uint32(1)
	backupThreads     = uint32(4)
	backupHeaderFixed = 5 + 16 + 4 + 4 + 4 + 12 + 8 + 2
)

func encryptWithBase(plaintext []byte, password, baseBackup string) ([]byte, error) {
	if baseBackup != "" && (filepath.Base(baseBackup) != baseBackup || strings.ContainsAny(baseBackup, "/\\") || strings.Contains(baseBackup, "..") || !utf8.ValidString(baseBackup)) {
		return nil, fmt.Errorf("invalid incremental base filename %q", baseBackup)
	}
	if len(baseBackup) > 255 {
		return nil, fmt.Errorf("incremental base filename is too long")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(password), salt, backupIterations, backupMemoryKiB, uint8(backupThreads), 32)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	header := make([]byte, 0, backupHeaderFixed+len(baseBackup))
	header = append(header, backupHeaderMagic...)
	header = append(header, salt...)
	var params [12]byte
	binary.BigEndian.PutUint32(params[0:4], backupMemoryKiB)
	binary.BigEndian.PutUint32(params[4:8], backupIterations)
	binary.BigEndian.PutUint32(params[8:12], backupThreads)
	header = append(header, params[:]...)
	header = append(header, nonce...)
	keyMAC := hmac.New(sha256.New, key)
	_, _ = keyMAC.Write([]byte("key-id"))
	header = append(header, []byte(hex.EncodeToString(keyMAC.Sum(nil)[:4]))...)
	var nameLen [2]byte
	binary.BigEndian.PutUint16(nameLen[:], uint16(len(baseBackup)))
	header = append(header, nameLen[:]...)
	header = append(header, baseBackup...)
	ciphertext := gcm.Seal(nil, nonce, plaintext, header)
	out := append(header, ciphertext...)
	return out, nil
}

// ParseEncryptedBackupHeader parses and bounds-checks an encrypted archive's
// cleartext header. The raw header is retained as AAD for decryption.
func ParseEncryptedBackupHeader(data []byte) (EncryptedBackupHeader, error) {
	if len(data) < backupHeaderFixed || string(data[:5]) != backupHeaderMagic {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid or truncated BKUP1 header")
	}
	mem := binary.BigEndian.Uint32(data[21:25])
	iterations := binary.BigEndian.Uint32(data[25:29])
	threads := binary.BigEndian.Uint32(data[29:33])
	legacy := threads < 1 || threads > 8
	fixed := backupHeaderFixed
	nameOffset := 53
	nonceOffset, keyIDOffset := 33, 45
	if legacy {
		threads = uint32(data[29])
		fixed = 5 + 16 + 4 + 4 + 1 + 12 + 8 + 2
		nameOffset = 50
		nonceOffset, keyIDOffset = 30, 42
	}
	if mem < 8*1024 || mem > 256*1024 || iterations < 1 || iterations > 10 || threads < 1 || threads > 8 {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid BKUP1 Argon2id parameters")
	}
	if len(data) < fixed {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid or truncated BKUP1 header")
	}
	baseLen := int(binary.BigEndian.Uint16(data[nameOffset : nameOffset+2]))
	end := fixed + baseLen
	if end > len(data) || baseLen > 255 {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid BKUP1 base filename length")
	}
	baseBackup := string(data[fixed:end])
	if baseBackup != "" && (filepath.Base(baseBackup) != baseBackup || strings.ContainsAny(baseBackup, "/\\") || strings.Contains(baseBackup, "..") || !utf8.ValidString(baseBackup)) {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid BKUP1 base filename")
	}
	keyID := string(data[keyIDOffset : keyIDOffset+8])
	if _, err := hex.DecodeString(keyID); err != nil || strings.ToLower(keyID) != keyID {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid BKUP1 key id")
	}
	return EncryptedBackupHeader{
		Salt:       append([]byte(nil), data[5:21]...),
		MemoryKiB:  mem,
		Iterations: iterations,
		Threads:    threads,
		Nonce:      append([]byte(nil), data[nonceOffset:nonceOffset+12]...),
		KeyID:      keyID,
		BaseBackup: baseBackup,
		AAD:        append([]byte(nil), data[:end]...),
		Offset:     end,
	}, nil
}

// BackupKeyIDForPassword returns the key id for a password derived using the
// archive header's own salt and Argon2id parameters.
func BackupKeyIDForPassword(password string, header EncryptedBackupHeader) string {
	key := argon2.IDKey([]byte(password), header.Salt, header.Iterations, header.MemoryKiB, uint8(header.Threads), 32)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("key-id"))
	return hex.EncodeToString(mac.Sum(nil)[:4])
}

// ReadEncryptedBackupHeader reads just the cleartext metadata prefix.
func ReadEncryptedBackupHeader(path string) (header EncryptedBackupHeader, retErr error) {
	f, err := os.Open(path)
	if err != nil {
		return EncryptedBackupHeader{}, err
	}
	defer func() {
		if err := f.Close(); retErr == nil && err != nil {
			retErr = fmt.Errorf("closing encrypted backup header: %w", err)
		}
	}()
	magic := make([]byte, len(backupHeaderMagic))
	if _, err := io.ReadFull(f, magic); err != nil || string(magic) != backupHeaderMagic {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid or truncated BKUP1 header")
	}
	data := make([]byte, 33)
	copy(data, magic)
	if _, err := io.ReadFull(f, data[len(magic):]); err != nil {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid or truncated BKUP1 header")
	}
	threads := binary.BigEndian.Uint32(data[29:33])
	baseOffset, fixed := 53, backupHeaderFixed
	if threads < 1 || threads > 8 {
		baseOffset, fixed = 50, 5+16+4+4+1+12+8+2
	}
	data = append(data, make([]byte, fixed-len(data))...)
	if _, err := io.ReadFull(f, data[33:]); err != nil {
		return EncryptedBackupHeader{}, fmt.Errorf("invalid or truncated BKUP1 header")
	}
	baseLen := int(binary.BigEndian.Uint16(data[baseOffset : baseOffset+2]))
	if baseLen > 255 {
		return ParseEncryptedBackupHeader(data[:fixed])
	}
	if baseLen > 0 {
		data = append(data, make([]byte, baseLen)...)
		if _, err := io.ReadFull(f, data[fixed:]); err != nil {
			return EncryptedBackupHeader{}, fmt.Errorf("invalid or truncated BKUP1 header")
		}
	}
	return ParseEncryptedBackupHeader(data)
}

// FileSHA256 returns the SHA-256 digest of an archive file, including its
// encrypted header when present.
func FileSHA256(path string) (digest string, retErr error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() {
		if err := f.Close(); retErr == nil && err != nil {
			retErr = fmt.Errorf("closing backup archive: %w", err)
		}
	}()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// ReadBackupManifest reads the manifest from a verified or unverified backup.
// Call VerifyBackup before using this metadata for restore or retention.
func ReadBackupManifest(path, password string) (manifestResult *Manifest, retErr error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(path, ".enc") {
		data, err = decrypt(data, password)
		if err != nil {
			return nil, fmt.Errorf("decrypting backup manifest: %w", err)
		}
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := gz.Close(); retErr == nil && err != nil {
			retErr = fmt.Errorf("closing backup manifest: %w", err)
		}
	}()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Name == "manifest.json" {
			var manifest Manifest
			if err := json.NewDecoder(tr).Decode(&manifest); err != nil {
				return nil, err
			}
			return &manifest, nil
		}
	}
	return nil, fmt.Errorf("backup manifest missing")
}

// decrypt reverses encrypt and continues to accept archives written before
// BKUP1 was introduced.
func decrypt(data []byte, password string) ([]byte, error) {
	if bytes.HasPrefix(data, []byte(backupHeaderMagic)) {
		header, err := ParseEncryptedBackupHeader(data)
		if err != nil {
			return nil, err
		}
		key := argon2.IDKey([]byte(password), header.Salt, header.Iterations, header.MemoryKiB, uint8(header.Threads), 32)
		if !hmac.Equal([]byte(header.KeyID), []byte(BackupKeyIDForPassword(password, header))) {
			return nil, fmt.Errorf("backup password does not match header key id")
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		return gcm.Open(nil, header.Nonce, data[header.Offset:], header.AAD)
	}
	if len(data) < 16+12 {
		return nil, fmt.Errorf("backup too short to be valid")
	}
	salt := data[:16]
	key := argon2Key(password, salt)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonceSize := gcm.NonceSize()
	if len(data) < 16+nonceSize {
		return nil, fmt.Errorf("backup truncated")
	}
	nonce := data[16 : 16+nonceSize]
	ciphertext := data[16+nonceSize:]

	return gcm.Open(nil, nonce, ciphertext, nil)
}

// argon2Key derives a 32-byte AES key from a password and salt using Argon2id.
func argon2Key(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 1, 64*1024, 4, 32)
}

// addDataDir walks dataDir for --include-data, skipping db/ (server.db and
// users.db are always archived on their own) and the backup directory so a
// backup never contains earlier backups.
func addDataDir(addFile func(src, name string), dataDir, backupDir string) error {
	skipDB := filepath.Join(dataDir, "db")
	return filepath.Walk(dataDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if path == skipDB || (backupDir != "" && path == filepath.Clean(backupDir)) {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, relErr := filepath.Rel(dataDir, path)
		if relErr != nil {
			return relErr
		}
		addFile(path, filepath.Join("data", rel))
		return nil
	})
}

// orgTempDir creates an isolated run directory under the canonical project
// temporary root (PART 28 Temporary Directory Structure).
func orgTempDir() (string, error) {
	root, err := paths.ProjectTempRoot(orgName, projectName)
	if err != nil {
		return "", err
	}
	runsDir := filepath.Join(root, "runs")
	if err := os.MkdirAll(runsDir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(runsDir, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(runsDir, projectName+"-")
}
