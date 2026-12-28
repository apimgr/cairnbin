package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateTempDirUsesCanonicalProjectRunRoot(t *testing.T) {
	tmpRoot := t.TempDir()
	t.Setenv("PROJECT_TMP_DIR", "")
	t.Setenv("TMPDIR", tmpRoot)

	dir, file, err := updateTempDir()
	if err != nil {
		t.Fatalf("updateTempDir: %v", err)
	}
	wantRoot := filepath.Join(tmpRoot, "apimgr", "cairnbin", "runs")
	if filepath.Dir(dir) != wantRoot {
		t.Fatalf("run directory parent = %q, want %q", filepath.Dir(dir), wantRoot)
	}
	if !strings.HasPrefix(filepath.Base(dir), "cairnbin-") {
		t.Fatalf("run directory name = %q, want cairnbin-*", filepath.Base(dir))
	}
	if file != filepath.Join(dir, "cli.update.tmp") {
		t.Fatalf("update file = %q, want cli.update.tmp inside %q", file, dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat update run directory: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("update run directory permissions = %04o, want 0700", info.Mode().Perm())
	}
}

func TestDownloadAndApplyUpdateVerifiesReplacesAndReexecutes(t *testing.T) {
	newBinary := []byte("updated cairnbin cli")
	sum := sha256.Sum256(newBinary)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer owner-token" {
			t.Errorf("Authorization = %q, want bearer token", got)
		}
		_, _ = w.Write(newBinary)
	}))
	defer server.Close()

	executable := filepath.Join(t.TempDir(), "cairnbin-cli")
	if err := os.WriteFile(executable, []byte("old binary"), 0o751); err != nil {
		t.Fatal(err)
	}
	reexecuted := false
	c := &client{token: "owner-token"}
	err := c.downloadAndApplyUpdateAt(server.URL, fmt.Sprintf("%x", sum), executable, func(path string) error {
		reexecuted = true
		if path != executable {
			t.Errorf("re-exec path = %q, want %q", path, executable)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("downloadAndApplyUpdateAt: %v", err)
	}
	if !reexecuted {
		t.Fatal("updated binary was not re-executed")
	}
	got, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(newBinary) {
		t.Fatalf("installed binary = %q, want %q", got, newBinary)
	}
	info, err := os.Stat(executable)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o751 {
		t.Fatalf("installed binary mode = %04o, want 0751", info.Mode().Perm())
	}
}

func TestDownloadAndApplyUpdateRejectsNonSuccessStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer server.Close()

	executable := filepath.Join(t.TempDir(), "cairnbin-cli")
	if err := os.WriteFile(executable, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (&client{}).downloadAndApplyUpdateAt(server.URL, "", executable, func(string) error {
		return nil
	}); err == nil {
		t.Fatal("downloadAndApplyUpdateAt succeeded for a non-success status")
	}
	got, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old binary" {
		t.Fatalf("binary changed after HTTP error: %q", got)
	}
}

func TestDownloadAndApplyUpdateRejectsBadChecksumBeforeReplacement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("unverified binary"))
	}))
	defer server.Close()

	executable := filepath.Join(t.TempDir(), "cairnbin-cli")
	if err := os.WriteFile(executable, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	reexecuted := false
	c := &client{}
	err := c.downloadAndApplyUpdateAt(server.URL, "invalid-checksum", executable, func(string) error {
		reexecuted = true
		return nil
	})
	if err == nil {
		t.Fatal("downloadAndApplyUpdateAt succeeded with a bad checksum")
	}
	if reexecuted {
		t.Fatal("bad-checksum binary was re-executed")
	}
	got, readErr := os.ReadFile(executable)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != "old binary" {
		t.Fatalf("binary changed after checksum failure: %q", got)
	}
}
