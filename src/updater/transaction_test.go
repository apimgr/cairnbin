package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type rewriteDownloadTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t rewriteDownloadTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	copy := request.Clone(request.Context())
	urlCopy := *request.URL
	urlCopy.Scheme = t.target.Scheme
	urlCopy.Host = t.target.Host
	copy.URL = &urlCopy
	copy.Host = t.target.Host
	return t.base.RoundTrip(copy)
}

func stagedTestClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{
		Transport: rewriteDownloadTransport{target: target, base: server.Client().Transport},
	}
}

func stagedAssetURL(path string) string {
	return "https://github.com/apimgr/cairnbin/releases/download/test/" + path
}

func TestPendingUpdateAttemptIsConsumedOnce(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "cairnbin")
	if err := os.WriteFile(binary, []byte("candidate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary+".previous", []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingUpdate(binary, "1.0.0", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "update"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{UpdateAttemptMarkerPath(root, "1.1.0"), UpdateAttemptConsumedPath(root, "1.1.0")} {
		if err := os.WriteFile(path, []byte("1.1.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	consumed, err := ConsumeUpdateAttempt(binary, "1.1.0")
	if err != nil || !consumed {
		t.Fatalf("first consume = (%v, %v), want (true, nil)", consumed, err)
	}
	consumed, err = ConsumeUpdateAttempt(binary, "1.1.0")
	if err != nil || consumed {
		t.Fatalf("replay consume = (%v, %v), want (false, nil)", consumed, err)
	}
}

func TestRecoverPendingUpdateAcceptsOneServiceStart(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "cairnbin")
	if err := os.WriteFile(binary, []byte("candidate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary+".previous", []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingUpdate(binary, "1.0.0", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	result, err := RecoverPendingUpdate(binary, root, "1.1.0", false)
	if err != nil || result.Attempted == nil {
		t.Fatalf("first recovery = (%+v, %v), want a pending candidate attempt", result, err)
	}
	pending, err := ReadPendingUpdate(binary)
	if err != nil || !pending.AttemptConsumed {
		t.Fatalf("pending attempt consumed = (%+v, %v), want true", pending, err)
	}
}

func TestWindowsAttemptMarkerIsConsumedByOneRename(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "cairnbin")
	if err := os.WriteFile(binary, []byte("candidate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary+".previous", []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingUpdate(binary, "1.0.0", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "update"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(UpdateAttemptMarkerPath(root, "1.1.0"), []byte("1.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pending, consumed, err := ConsumeWindowsUpdateAttempt(binary, root, "1.1.0")
	if err != nil || !consumed || pending == nil {
		t.Fatalf("first service consume = (%+v, %v, %v), want matching pending and true", pending, consumed, err)
	}
	if _, err := os.Stat(UpdateAttemptMarkerPath(root, "1.1.0")); !os.IsNotExist(err) {
		t.Fatalf("attempt marker still exists after consume (err=%v)", err)
	}
	if _, err := os.Stat(UpdateAttemptConsumedPath(root, "1.1.0")); err != nil {
		t.Fatalf("consumed marker missing: %v", err)
	}
	_, consumed, err = ConsumeWindowsUpdateAttempt(binary, root, "1.1.0")
	if err != nil || consumed {
		t.Fatalf("replay consume = (%v, %v), want false, nil", consumed, err)
	}
	stored, err := ReadPendingUpdate(binary)
	if err != nil || stored.AttemptConsumed {
		t.Fatalf("protected pending record changed during consume = (%+v, %v)", stored, err)
	}
}

func TestWindowsAttemptMarkerRejectsUnsafeVersions(t *testing.T) {
	for _, version := range []string{"", ".", "..", "../outside", `..\outside`, "1.0.0:stream"} {
		if err := WriteWindowsUpdateAttempt(t.TempDir(), version, "cairnbin"); err == nil {
			t.Errorf("WriteWindowsUpdateAttempt accepted unsafe version %q", version)
		}
	}
}

func TestFinalizePendingUpdateRequiresMatchingReadyMarker(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "cairnbin")
	if err := os.WriteFile(binary, []byte("candidate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary+".previous", []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingUpdate(binary, "1.0.0", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := FinalizePendingUpdate(binary, root, "1.1.0"); err == nil {
		t.Fatal("finalization succeeded without a readiness marker")
	}
	if err := MarkReady(root, "1.1.0"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{UpdateAttemptMarkerPath(root, "1.1.0"), UpdateAttemptConsumedPath(root, "1.1.0")} {
		if err := os.WriteFile(path, []byte("1.1.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := FinalizePendingUpdate(binary, root, "1.1.0"); err != nil {
		t.Fatalf("FinalizePendingUpdate: %v", err)
	}
	for _, path := range []string{PendingUpdatePath(binary), binary + ".previous", ReadyMarkerPath(root, "1.1.0"), UpdateAttemptMarkerPath(root, "1.1.0"), UpdateAttemptConsumedPath(root, "1.1.0")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("transaction artifact %q still exists (err=%v)", path, err)
		}
	}
}

func TestWaitForReadyMarkerAcceptsTimestampedMarker(t *testing.T) {
	root := t.TempDir()
	if err := MarkReady(root, "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := WaitForReadyMarker(context.Background(), root, "1.1.0"); err != nil {
		t.Fatalf("WaitForReadyMarker: %v", err)
	}
}

func TestWaitForReadyMarkerHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WaitForReadyMarker(ctx, t.TempDir(), "1.1.0"); err == nil {
		t.Fatal("WaitForReadyMarker accepted a missing marker with a canceled deadline")
	}
}

func TestRollbackRemovesWindowsAttemptMarkers(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "cairnbin")
	if err := os.WriteFile(binary, []byte("candidate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary+".previous", []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingUpdate(binary, "1.0.0", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "update"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{UpdateAttemptMarkerPath(root, "1.1.0"), UpdateAttemptConsumedPath(root, "1.1.0")} {
		if err := os.WriteFile(path, []byte("1.1.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	recovery, err := RecoverPendingUpdate(binary, root, "1.0.0", true)
	if err != nil || recovery.RolledBack == nil {
		t.Fatalf("RecoverPendingUpdate = (%+v, %v), want rollback", recovery, err)
	}
	for _, path := range []string{UpdateAttemptMarkerPath(root, "1.1.0"), UpdateAttemptConsumedPath(root, "1.1.0")} {
		if _, err := os.Lstat(path); err == nil || !os.IsNotExist(err) {
			t.Errorf("attempt marker remains after rollback: path=%s err=%v", path, err)
		}
	}
}

func TestNeverStartedWindowsCandidateCanBeRolledBack(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "cairnbin")
	if err := os.WriteFile(binary, []byte("candidate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary+".previous", []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingUpdate(binary, "1.0.0", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "update"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(UpdateAttemptMarkerPath(root, "1.1.0"), []byte("1.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ClearWindowsUpdateAttemptMarkers(root, "1.1.0"); err != nil {
		t.Fatal(err)
	}
	recovery, err := RecoverPendingUpdate(binary, root, "1.0.0", true)
	if err != nil || recovery.RolledBack == nil {
		t.Fatalf("RecoverPendingUpdate = (%+v, %v), want rollback for unstarted candidate", recovery, err)
	}
}

func TestRecoverPendingUpdateRestoresPreviousWhenNotReady(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "cairnbin")
	if err := os.WriteFile(binary, []byte("candidate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary+".previous", []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingUpdate(binary, "1.0.0", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if consumed, err := ConsumeUpdateAttempt(binary, "1.1.0"); err != nil || !consumed {
		t.Fatalf("consume first candidate start = (%v, %v), want (true, nil)", consumed, err)
	}
	result, err := RecoverPendingUpdate(binary, root, "1.1.0", false)
	if err != nil {
		t.Fatalf("RecoverPendingUpdate: %v", err)
	}
	if result.RolledBack == nil {
		t.Fatal("pending candidate without readiness was not rolled back")
	}
	contents, err := os.ReadFile(binary)
	if err != nil || string(contents) != "previous" {
		t.Fatalf("restored binary = %q, err=%v; want previous binary", contents, err)
	}
}

func TestStageUpdateVerifiesAndKeepsCandidateSeparate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("staging runs as the Unix service account")
	}
	content := []byte("verified staged update")
	digest := sha256.Sum256(content)
	checksum := hex.EncodeToString(digest[:])
	assetName := binaryAssetName()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "sha256.txt") {
			_, _ = fmt.Fprintf(w, "%s  %s\n", checksum, assetName)
			return
		}
		_, _ = w.Write(content)
	}))
	defer server.Close()
	release := &Release{TagName: "v1.2.3", Assets: []Asset{
		{Name: assetName, BrowserDownloadURL: stagedAssetURL("binary")},
		{Name: "sha256.txt", BrowserDownloadURL: stagedAssetURL("sha256.txt")},
	}}
	dataDir := t.TempDir()
	if err := StageUpdate(context.Background(), release, dataDir, stagedTestClient(t, server)); err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	staged, err := os.ReadFile(filepath.Join(dataDir, "update", stagedUpdateName))
	if err != nil || string(staged) != string(content) {
		t.Fatalf("staged content = %q, err=%v", staged, err)
	}
	version, err := os.ReadFile(filepath.Join(dataDir, "update", stagedUpdateName+".version"))
	if err != nil || strings.TrimSpace(string(version)) != "v1.2.3\nstable" {
		t.Fatalf("staged version = %q, err=%v", version, err)
	}
}

func TestStageUpdateRecordsConfiguredChannel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("staging runs as the Unix service account")
	}
	content := []byte("verified beta update")
	digest := sha256.Sum256(content)
	checksum := hex.EncodeToString(digest[:])
	assetName := binaryAssetName()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "sha256.txt") {
			_, _ = fmt.Fprintf(w, "%s  %s\n", checksum, assetName)
			return
		}
		_, _ = w.Write(content)
	}))
	defer server.Close()
	release := &Release{TagName: "20251203143000-beta", Prerelease: true, Assets: []Asset{
		{Name: assetName, BrowserDownloadURL: stagedAssetURL("binary")},
		{Name: "sha256.txt", BrowserDownloadURL: stagedAssetURL("sha256.txt")},
	}}
	dataDir := t.TempDir()
	if err := StageUpdateForBranch(context.Background(), release, "beta", dataDir, stagedTestClient(t, server)); err != nil {
		t.Fatalf("StageUpdateForBranch: %v", err)
	}
	metadata, err := os.ReadFile(filepath.Join(dataDir, "update", stagedUpdateName+".version"))
	if err != nil || strings.TrimSpace(string(metadata)) != release.TagName+"\nbeta" {
		t.Fatalf("staged metadata = %q, err=%v", metadata, err)
	}
}

func TestStageUpdateRejectsUntrustedDownloadURLs(t *testing.T) {
	for _, downloadURL := range []string{"http://127.0.0.1/binary", "https://example.com/binary"} {
		release := &Release{TagName: "v1.2.3", Assets: []Asset{
			{Name: binaryAssetName(), BrowserDownloadURL: downloadURL},
			{Name: "sha256.txt", BrowserDownloadURL: stagedAssetURL("sha256.txt")},
		}}
		if err := StageUpdate(context.Background(), release, t.TempDir(), nil); err == nil {
			t.Errorf("StageUpdate accepted untrusted binary URL %q", downloadURL)
		}
	}
}

func TestStageUpdateRejectsUntrustedRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/binary") {
			http.Redirect(w, r, "http://127.0.0.1:1/private", http.StatusFound)
			return
		}
		_, _ = fmt.Fprintln(w, "not reached")
	}))
	defer server.Close()
	release := &Release{TagName: "v1.2.3", Assets: []Asset{
		{Name: binaryAssetName(), BrowserDownloadURL: stagedAssetURL("binary")},
		{Name: "sha256.txt", BrowserDownloadURL: stagedAssetURL("sha256.txt")},
	}}
	err := StageUpdate(context.Background(), release, t.TempDir(), stagedTestClient(t, server))
	if err == nil || !strings.Contains(err.Error(), "redirected outside verified GitHub HTTPS") {
		t.Fatalf("StageUpdate redirect error = %v, want rejected redirect", err)
	}
}

func TestStagedReleaseSelectionUsesStoredChannel(t *testing.T) {
	stable := Release{TagName: "v1.2.0", PublishedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)}
	beta := Release{TagName: "20250102000000-beta", Prerelease: true, PublishedAt: time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)}
	devel := Release{TagName: "devel", Prerelease: true, PublishedAt: time.Date(2025, 1, 3, 0, 0, 0, 0, time.UTC)}
	releases := []Release{stable, beta, devel}
	for _, tc := range []struct{ channel, want string }{
		{"stable", stable.TagName},
		{"beta", beta.TagName},
		{"devel", devel.TagName},
	} {
		got := selectUpdate(releases, "v1.0.0", tc.channel, 1, time.Time{}, false)
		if got == nil || got.TagName != tc.want {
			t.Errorf("selectUpdate(%q) = %v, want %q", tc.channel, got, tc.want)
		}
	}
}

func TestValidateManualUpdateRequiresOwnerWritableDirectory(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "cairnbin")
	if err := os.WriteFile(binary, []byte("binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ValidateManualUpdate(binary); err != nil {
		t.Fatalf("owned writable executable rejected: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(root, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := ValidateManualUpdate(binary); err == nil {
		t.Fatal("manual update accepted a non-writable install directory")
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
}
