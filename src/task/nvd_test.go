package task_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/task"
)

func TestNVDLoadsAndCachesOfficialFeeds(t *testing.T) {
	plain := []byte(`{"vulnerabilities":[{"cve":{"id":"CVE-2026-1","published":"1988-10-01T04:00:00.000","lastModified":"1988-10-01T04:00:00.000Z","descriptions":[{"lang":"en","value":"year record"}]}}]}`)
	modified := []byte(`{"vulnerabilities":[{"cve":{"id":"CVE-2026-1","published":"1988-10-01T04:00:00.000","lastModified":"1988-10-02T04:00:00.000Z","descriptions":[{"lang":"en","value":"modified record"}]}}]}`)
	compressed := gzipNVD(plain)
	modifiedCompressed := gzipNVD(modified)
	hash := sha256.Sum256(plain)
	modifiedHash := sha256.Sum256(modified)
	requests := make(map[string]int)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests[r.URL.Path]++
		isModified := strings.Contains(r.URL.Path, "-modified.")
		body, digest := compressed, hash
		if isModified {
			body, digest = modifiedCompressed, modifiedHash
		}
		if strings.HasSuffix(r.URL.Path, ".meta") {
			_, _ = fmt.Fprintf(w, "lastModifiedDate:2026-12-29T00:00:00Z\nsha256:%s\n", hex.EncodeToString(digest[:]))
			return
		}
		if !strings.Contains(r.Header.Get("Accept"), "application/x-gzip") {
			http.Error(w, "unsupported media type", http.StatusNotAcceptable)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	dir := t.TempDir()
	if err := task.NVDUpdate(dir, task.NVDConfig{Source: srv.URL}, srv.Client())(context.Background()); err != nil {
		t.Fatalf("initial feed update: %v", err)
	}
	cveDir := filepath.Join(dir, "security", "cve")
	data, err := os.ReadFile(filepath.Join(cveDir, "nvd.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "CVE-2026-1") != 1 || !strings.Contains(string(data), "modified record") || strings.Contains(string(data), "year record") {
		t.Fatalf("merged database missing CVE: %s", data)
	}
	for year := 2002; year <= time.Now().UTC().Year(); year++ {
		cached := filepath.Join(cveDir, "feeds", fmt.Sprintf("nvdcve-2.0-%d.json.gz", year))
		if _, err := os.Stat(cached); err != nil {
			t.Errorf("year feed %d was not cached: %v", year, err)
		}
	}
	if _, err := os.Stat(filepath.Join(cveDir, "feeds", "nvdcve-2.0-modified.json.gz")); err != nil {
		t.Errorf("modified feed was not cached: %v", err)
	}
	for name, count := range requests {
		if strings.HasSuffix(name, ".json.gz") && count != 1 {
			t.Errorf("feed %s requests = %d, want one download", name, count)
		}
	}
}

func TestNVDFailedBootstrapResumesFromVerifiedFeeds(t *testing.T) {
	plain := []byte(`{"vulnerabilities":[{"cve":{"id":"CVE-2026-2","published":"1988-10-01T04:00:00.000","lastModified":"1988-10-01T04:00:00.000Z"}}]}`)
	compressed := gzipNVD(plain)
	hash := sha256.Sum256(plain)
	fail2003 := true
	requests := make(map[string]int)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests[r.URL.Path]++
		if strings.HasSuffix(r.URL.Path, ".meta") {
			_, _ = fmt.Fprintf(w, "sha256:%s\n", hex.EncodeToString(hash[:]))
			return
		}
		if strings.HasSuffix(r.URL.Path, "nvdcve-2.0-2003.json.gz") && fail2003 {
			http.NotFound(w, r)
			return
		}
		if !strings.Contains(r.Header.Get("Accept"), "application/x-gzip") {
			http.Error(w, "unsupported media type", http.StatusNotAcceptable)
			return
		}
		_, _ = w.Write(compressed)
	}))
	defer srv.Close()

	dir := t.TempDir()
	update := task.NVDUpdate(dir, task.NVDConfig{Source: srv.URL}, srv.Client())
	if err := update(context.Background()); err == nil {
		t.Fatal("initial bootstrap unexpectedly succeeded with a missing year feed")
	}
	if _, err := os.Stat(filepath.Join(dir, "security", "cve", "feeds", "nvdcve-2.0-2002.json.gz")); err != nil {
		t.Fatalf("verified 2002 feed was not kept after failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "security", "cve", "nvd.json")); !os.IsNotExist(err) {
		t.Fatalf("incomplete bootstrap created nvd.json: err=%v", err)
	}
	fail2003 = false
	if err := update(context.Background()); err != nil {
		t.Fatalf("resumed bootstrap: %v", err)
	}
	if got := requests["/nvdcve-2.0-2002.json.gz"]; got != 1 {
		t.Fatalf("verified 2002 feed downloads = %d, want 1 across both runs", got)
	}
}

func TestNVDNeedsBootstrapUsesValidatedMarkerWithoutScanningIndex(t *testing.T) {
	dir := t.TempDir()
	if !task.NVDNeedsBootstrap(dir) {
		t.Fatal("missing CVE data did not request bootstrap")
	}
	cveDir := filepath.Join(dir, "security", "cve")
	if err := os.MkdirAll(cveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cveDir, "nvd.json")
	if err := os.WriteFile(path, []byte(`{"vulnerabilities":[]}`), 0o640); err != nil {
		t.Fatal(err)
	}
	if !task.NVDNeedsBootstrap(dir) {
		t.Fatal("invalid CVE response envelope did not request bootstrap")
	}
	if err := os.WriteFile(path, []byte(`[{"id":"CVE-2026-1"}]`), 0o640); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(cveDir, ".last_updated")
	if err := os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if task.NVDNeedsBootstrap(dir) {
		t.Fatal("usable CVE data requested bootstrap")
	}
	if err := os.Truncate(path, 64<<20); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if task.NVDNeedsBootstrap(dir) {
		t.Fatal("large validated CVE data requested bootstrap")
	}
}

func TestNVDGoneSourcePreservesDataAndMarker(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".meta") {
			_, _ = w.Write([]byte("sha256:" + strings.Repeat("0", 64) + "\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	cveDir := filepath.Join(dir, "security", "cve")
	if err := os.MkdirAll(cveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldRecords := []byte(`[{"id":"CVE-2026-1","published":"1988-10-01T04:00:00.000","lastModified":"1988-10-01T04:00:00.000"}]`)
	stamp := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339) + "\n"
	if err := os.WriteFile(filepath.Join(cveDir, "nvd.json"), oldRecords, 0o640); err != nil {
		t.Fatal(err)
	}
	stampPath := filepath.Join(cveDir, ".last_updated")
	if err := os.WriteFile(stampPath, []byte(stamp), 0o640); err != nil {
		t.Fatal(err)
	}
	err := task.NVDUpdate(dir, task.NVDConfig{Source: srv.URL}, srv.Client())(context.Background())
	if err == nil {
		t.Fatal("NVD update succeeded after a gone feed response")
	}
	gotRecords, err := os.ReadFile(filepath.Join(cveDir, "nvd.json"))
	if err != nil || !bytes.Equal(gotRecords, oldRecords) {
		t.Fatalf("gone source changed last good data: %s, err=%v", gotRecords, err)
	}
	gotStamp, err := os.ReadFile(stampPath)
	if err != nil || string(gotStamp) != stamp {
		t.Fatalf("gone source changed successful marker: %q, err=%v", gotStamp, err)
	}
}

func TestNVDTaskDeadlinePreservesDataAndMarker(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	dir := t.TempDir()
	cveDir := filepath.Join(dir, "security", "cve")
	if err := os.MkdirAll(cveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldRecords := []byte(`[{"id":"CVE-2026-1","published":"1988-10-01T04:00:00.000","lastModified":"1988-10-01T04:00:00.000"}]`)
	stamp := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339) + "\n"
	if err := os.WriteFile(filepath.Join(cveDir, "nvd.json"), oldRecords, 0o640); err != nil {
		t.Fatal(err)
	}
	stampPath := filepath.Join(cveDir, ".last_updated")
	if err := os.WriteFile(stampPath, []byte(stamp), 0o640); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := task.NVDUpdate(dir, task.NVDConfig{Source: srv.URL}, srv.Client())(ctx)
	if err == nil {
		t.Fatal("NVD update succeeded after the scheduler deadline")
	}
	gotRecords, _ := os.ReadFile(filepath.Join(cveDir, "nvd.json"))
	gotStamp, _ := os.ReadFile(stampPath)
	if !bytes.Equal(gotRecords, oldRecords) || string(gotStamp) != stamp {
		t.Fatal("task deadline changed last good data or its marker")
	}
}

func gzipNVD(content []byte) []byte {
	var output bytes.Buffer
	writer := gzip.NewWriter(&output)
	_, _ = writer.Write(content)
	_ = writer.Close()
	return output.Bytes()
}
