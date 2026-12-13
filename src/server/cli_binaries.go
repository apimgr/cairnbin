package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/go-chi/chi/v5"
)

// cliBinaryName matches the only file names the CLI download route serves:
// {project_name}-cli-{os}-{arch}[.exe] (PART 32 CLI Auto-Update).
var cliBinaryName = regexp.MustCompile(`^cairnbin-cli-(linux|darwin|windows|freebsd)-(amd64|arm64)(\.exe)?$`)

// cliBinary describes one distributable CLI build.
type cliBinary struct {
	Path    string
	SHA256  string
	Version string
}

// cliHashCache memoises SHA-256 digests keyed by path+size+mtime so
// /api/autodiscover never re-hashes an unchanged binary.
var (
	cliHashCache sync.Map
	cliWarnings  sync.Map
)

func warnCLIBinaryOnce(key, format string, args ...any) {
	if _, loaded := cliWarnings.LoadOrStore(key, struct{}{}); !loaded {
		log.Printf(format, args...)
	}
}

type cliHashEntry struct {
	info os.FileInfo
	sum  string
}

func hashCLIBinary(path string, info os.FileInfo) (string, error) {
	if v, ok := cliHashCache.Load(path); ok {
		if e := v.(cliHashEntry); os.SameFile(info, e.info) && info.Size() == e.info.Size() && info.ModTime().Equal(e.info.ModTime()) {
			return e.sum, nil
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	cliHashCache.Store(path, cliHashEntry{info: info, sum: sum})
	return sum, nil
}

// cliBinaryIndex lists operator-provisioned CLI builds from the configured
// directory, keyed by "{os}-{arch}" and verified against sha256.txt.
func (s *Server) cliBinaryIndex() map[string]cliBinary {
	out := map[string]cliBinary{}
	dir := strings.ReplaceAll(s.liveCfg().Server.CLI.BinaryDownload.Dir, "{data_dir}", s.dataDir)
	if dir == "" {
		dir = filepath.Join(s.dataDir, "cli")
	}
	if !filepath.IsAbs(dir) {
		var err error
		dir, err = filepath.Abs(dir)
		if err != nil {
			return out
		}
	}
	versionBytes, err := os.ReadFile(filepath.Join(dir, "version.txt"))
	if err != nil {
		return out
	}
	version := strings.TrimSpace(strings.SplitN(string(versionBytes), "\n", 2)[0])
	if version == "" {
		return out
	}
	hashBytes, err := os.ReadFile(filepath.Join(dir, "sha256.txt"))
	if err != nil {
		return out
	}
	expected := map[string]string{}
	for _, line := range strings.Split(string(hashBytes), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || len(fields[0]) != 64 {
			continue
		}
		expected[strings.TrimPrefix(fields[1], "*")] = strings.ToLower(fields[0])
	}
	add := func(path string) {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		m := cliBinaryName.FindStringSubmatch(filepath.Base(path))
		if m == nil {
			return
		}
		want, ok := expected[filepath.Base(path)]
		if !ok {
			warnCLIBinaryOnce("missing-hash:"+path, "[cli] release checksum missing for %s; binary is not published", filepath.Base(path))
			return
		}
		sum, err := hashCLIBinary(path, info)
		if err != nil {
			return
		}
		if !strings.EqualFold(sum, want) {
			warnCLIBinaryOnce("checksum-mismatch:"+path, "[cli] release checksum mismatch for %s; binary is not published", filepath.Base(path))
			return
		}
		out[m[1]+"-"+m[2]] = cliBinary{Path: path, SHA256: sum, Version: version}
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				add(filepath.Join(dir, e.Name()))
			}
		}
	}
	return out
}

// cliVersionsPayload builds the autodiscover cli_versions map.
func (s *Server) cliVersionsPayload() map[string]interface{} {
	payload := map[string]interface{}{}
	for key, b := range s.cliBinaryIndex() {
		payload[key] = map[string]interface{}{"version": b.Version, "sha256": b.SHA256}
	}
	return payload
}

// handleCLIBinary streams GET /api/{api_version}/cli/binaries/{filename}. Public by default;
// cli.binary_download.require_auth demands a bearer token.
func (s *Server) handleCLIBinary(w http.ResponseWriter, r *http.Request) {
	if s.liveCfg().Server.CLI.BinaryDownload.RequireAuth {
		incoming, _ := TokenFromContext(r.Context())
		if incoming == "" {
			incoming, _ = extractRequestToken(r)
		}
		sum := sha256.Sum256([]byte(incoming))
		if incoming == "" || subtle.ConstantTimeCompare(sum[:], s.operatorTokenHash[:]) != 1 {
			if strings.HasPrefix(r.UserAgent(), "cairnbin-cli/") {
				prefix := incoming
				if len(prefix) > 8 {
					prefix = prefix[:8]
				}
				prefixHash := sha256.Sum256([]byte(prefix))
				s.auditLog(r, audit.Entry{
					Event: "cli.token_rejected", Category: "security", Severity: audit.SeverityWarn,
					Result: audit.ResultFailure, Target: &audit.Target{Type: "endpoint", ID: r.URL.Path},
					Details: map[string]any{"token_prefix_sha256": hex.EncodeToString(prefixHash[:])[:8]},
				})
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="cairnbin"`)
			writeAPIError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "errors.unauthorized")
			return
		}
	}
	name := chi.URLParam(r, "filename")
	m := cliBinaryName.FindStringSubmatch(name)
	if m == nil {
		http.NotFound(w, r)
		return
	}
	bin, ok := s.cliBinaryIndex()[m[1]+"-"+m[2]]
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(bin.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	actual := sha256.New()
	if _, err := io.Copy(actual, f); err != nil || !strings.EqualFold(hex.EncodeToString(actual.Sum(nil)), bin.SHA256) {
		warnCLIBinaryOnce("changed-on-open:"+bin.Path, "[cli] release checksum changed while opening %s; download refused", filepath.Base(bin.Path))
		http.NotFound(w, r)
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		http.NotFound(w, r)
		return
	}
	s.auditLog(r, audit.Entry{
		Event: "cli.update_started", Category: "cli", Severity: audit.SeverityInfo,
		Result: audit.ResultSuccess, Target: &audit.Target{Type: "cli-binary", ID: m[1] + "-" + m[2]},
		Details: map[string]any{"os_arch": m[1] + "-" + m[2], "version": bin.Version, "client_ip": clientIP(r)},
	})
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=300")
	http.ServeContent(w, r, name, info.ModTime(), f)
}
