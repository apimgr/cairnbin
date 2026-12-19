package task

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/common/sourcehealth"
	bolt "go.etcd.io/bbolt"
)

func TestTrivyUpdateExtractsAndValidatesOCIArchive(t *testing.T) {
	layer := trivyTestLayer(t, time.Now().Add(time.Hour), true)
	server := newTrivyTestRegistry(t, layer, nil)
	dataDir := t.TempDir()

	if err := TrivyUpdateWithClient(context.Background(), dataDir, trivyTestSource(server), true, server.Client()); err != nil {
		t.Fatalf("TrivyUpdateWithClient: %v", err)
	}
	dir := filepath.Join(dataDir, "security", "trivy")
	if err := validateTrivyDirectory(dir); err != nil {
		t.Fatalf("installed Trivy database is invalid: %v", err)
	}
	for _, name := range []string{trivyDBFilename, trivyMetadataFilename, ".last_updated"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("installed file %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "db.tar.gz")); !os.IsNotExist(err) {
		t.Errorf("OCI layer archive remains in live database: %v", err)
	}
}

func TestTrivyUpdateSkipsWhileNextUpdateIsInFuture(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "security", "trivy")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	writeTrivyDatabase(t, filepath.Join(dir, trivyDBFilename), true)
	writeTrivyMetadata(t, dir, time.Now().Add(time.Hour))
	var requests atomic.Int64
	server := newTrivyTestRegistry(t, nil, &requests)
	if err := TrivyUpdateWithClient(context.Background(), dataDir, trivyTestSource(server), true, server.Client()); err != nil {
		t.Fatalf("TrivyUpdateWithClient: %v", err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("registry requests = %d, want 0 before NextUpdate", got)
	}
}

func TestTrivyUpdateRecordsGoneAndStopsRetrying(t *testing.T) {
	t.Cleanup(func() {
		sourcehealth.RecordResponse("trivy", "https://registry.example.test", http.StatusOK)
		sourcehealth.RecordUpdateSuccess("trivy")
	})
	var requests atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.NotFound(w, nil)
	}))
	t.Cleanup(server.Close)
	dataDir := t.TempDir()
	source := trivyTestSource(server)
	if err := TrivyUpdateWithClient(context.Background(), dataDir, source, true, server.Client()); err == nil {
		t.Fatal("missing Trivy registry manifest should fail the update")
	}
	if !sourcehealth.Gone("trivy") || sourcehealth.Status("trivy") != http.StatusNotFound {
		t.Fatal("Trivy 404 response was not recorded")
	}
	if !sourcehealth.UpdateFailed("trivy") {
		t.Fatal("failed Trivy update was not recorded")
	}
	if err := TrivyUpdateWithClient(context.Background(), dataDir, source, true, server.Client()); err != nil {
		t.Fatalf("update after permanent source removal: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("registry requests after repeated update = %d, want 1", got)
	}
	if !sourcehealth.UpdateFailed("trivy") {
		t.Fatal("skipping a gone source cleared the failed update state")
	}
}

func TestTrivyUpdatePreservesExistingDirectoryOnInvalidArchive(t *testing.T) {
	t.Cleanup(func() { sourcehealth.RecordUpdateSuccess("trivy") })
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "security", "trivy")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	writeTrivyDatabase(t, filepath.Join(dir, trivyDBFilename), true)
	writeTrivyMetadata(t, dir, time.Now().Add(-time.Hour))
	before, err := os.ReadFile(filepath.Join(dir, trivyDBFilename))
	if err != nil {
		t.Fatal(err)
	}
	layer := trivyTestLayer(t, time.Now().Add(time.Hour), false)
	server := newTrivyTestRegistry(t, layer, nil)
	if err := TrivyUpdateWithClient(context.Background(), dataDir, trivyTestSource(server), true, server.Client()); err == nil {
		t.Fatal("invalid Trivy archive should fail the update")
	}
	after, err := os.ReadFile(filepath.Join(dir, trivyDBFilename))
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("invalid update changed live database: %v", err)
	}
	if err := validateTrivyDirectory(dir); err != nil {
		t.Fatalf("existing database stopped validating: %v", err)
	}
}

func TestRecoverTrivyStagingRestoresPreviousDirectory(t *testing.T) {
	dataDir := t.TempDir()
	parent := filepath.Join(dataDir, "security")
	dir := filepath.Join(parent, "trivy")
	backup := dir + ".previous"
	if err := os.MkdirAll(backup, 0o750); err != nil {
		t.Fatal(err)
	}
	writeTrivyDatabase(t, filepath.Join(backup, trivyDBFilename), true)
	writeTrivyMetadata(t, backup, time.Now().Add(time.Hour))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, trivyDBFilename), []byte("partial"), 0o640); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(parent, ".cairnbin-trivy-stage-leftover.tmp")
	if err := os.Mkdir(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RecoverTrivyStaging(dataDir); err != nil {
		t.Fatalf("recover Trivy staging: %v", err)
	}
	if err := validateTrivyDirectory(dir); err != nil {
		t.Fatalf("restored database is invalid: %v", err)
	}
	if _, err := os.Lstat(stage); !os.IsNotExist(err) {
		t.Fatalf("leftover stage remains: %v", err)
	}
}

func trivyTestLayer(t *testing.T, nextUpdate time.Time, validDatabase bool) []byte {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, trivyDBFilename)
	if validDatabase {
		writeTrivyDatabase(t, dbPath, true)
	} else if err := os.WriteFile(dbPath, []byte("not a Bolt database"), 0o600); err != nil {
		t.Fatal(err)
	}
	metadata, err := json.Marshal(trivyMetadata{Version: 2, NextUpdate: nextUpdate.UTC()})
	if err != nil {
		t.Fatal(err)
	}
	var layer bytes.Buffer
	gz := gzip.NewWriter(&layer)
	w := tar.NewWriter(gz)
	for _, name := range []string{trivyDBFilename, trivyMetadataFilename} {
		body := metadata
		if name == trivyDBFilename {
			body, err = os.ReadFile(dbPath)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o640, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return layer.Bytes()
}

func writeTrivyDatabase(t *testing.T, path string, withRecord bool) {
	t.Helper()
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if withRecord {
		if err := db.Update(func(tx *bolt.Tx) error {
			bucket, err := tx.CreateBucketIfNotExists([]byte("vulnerability"))
			if err != nil {
				return err
			}
			source, err := bucket.CreateBucketIfNotExists([]byte("nvd"))
			if err != nil {
				return err
			}
			return source.Put([]byte("CVE-TEST"), []byte(`{"id":"CVE-TEST"}`))
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeTrivyMetadata(t *testing.T, dir string, nextUpdate time.Time) {
	t.Helper()
	data, err := json.Marshal(trivyMetadata{Version: 2, NextUpdate: nextUpdate.UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, trivyMetadataFilename), data, 0o640); err != nil {
		t.Fatal(err)
	}
}

func newTrivyTestRegistry(t *testing.T, layer []byte, requests *atomic.Int64) *httptest.Server {
	t.Helper()
	digestBytes := sha256.Sum256(layer)
	digest := "sha256:" + hex.EncodeToString(digestBytes[:])
	manifest, err := json.Marshal(ociManifest{Layers: []ociDescriptor{{MediaType: trivyDBLayerMediaType, Digest: digest, Size: int64(len(layer))}}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests != nil {
			requests.Add(1)
		}
		switch r.URL.Path {
		case "/v2/test/trivy/manifests/2":
			_, _ = w.Write(manifest)
		case "/v2/test/trivy/blobs/" + digest:
			_, _ = w.Write(layer)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func trivyTestSource(server *httptest.Server) string {
	return fmt.Sprintf("%s/test/trivy:2", strings.TrimPrefix(server.URL, "https://"))
}
