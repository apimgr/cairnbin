package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/cache"
	"github.com/apimgr/cairnbin/src/config"
)

func TestRefreshMetadataCacheWritesSummariesOnly(t *testing.T) {
	dir := t.TempDir()
	blocklistDir := filepath.Join(dir, "security", "blocklists")
	if err := os.MkdirAll(blocklistDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "sample.txt"), []byte("# source\n192.0.2.1\n198.51.100.0/24\nnot-an-ip\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	updatedAt := time.Date(2026, time.December, 12, 12, 0, 0, 0, time.UTC)
	if err := os.WriteFile(filepath.Join(blocklistDir, "sample.last_updated"), []byte(updatedAt.Format(time.RFC3339)+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	store, err := cache.New(cache.Config{Type: "memory", Prefix: "test:"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	cfg := config.DefaultConfig()
	cfg.Server.Security.Blocklists.ExtraSources = []config.BlocklistSource{{
		ID:   "sample",
		Type: "ip",
		URL:  "https://lists.example/sample.txt",
	}}
	s := &Server{cfg: cfg, dataDir: dir, cacheStore: store}
	s.refreshMetadataCache()

	ctx := context.Background()
	blocklistJSON, err := store.Get(ctx, "security:blocklist")
	if err != nil {
		t.Fatalf("read blocklist summary: %v", err)
	}
	var blocklist map[string]any
	if err := json.Unmarshal([]byte(blocklistJSON), &blocklist); err != nil {
		t.Fatalf("decode blocklist summary: %v", err)
	}
	sources, ok := blocklist["sources"].([]any)
	if !ok || len(sources) != 1 || blocklist["total_rules"] != float64(2) {
		t.Fatalf("blocklist summary = %#v, want one source and two rules", blocklist)
	}
	geoJSON, err := store.Get(ctx, "geoip:info")
	if err != nil {
		t.Fatalf("read GeoIP summary: %v", err)
	}
	var geoInfo map[string]any
	if err := json.Unmarshal([]byte(geoJSON), &geoInfo); err != nil {
		t.Fatalf("decode GeoIP summary: %v", err)
	}
	if databases, ok := geoInfo["databases"].([]any); !ok || len(databases) != 0 {
		t.Fatalf("GeoIP metadata = %#v, want an empty database list when unloaded", geoInfo)
	}
}

func TestRefreshMetadataCacheDeletesDisabledBlocklistSummary(t *testing.T) {
	store, err := cache.New(cache.Config{Type: "memory", Prefix: "test:"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	if err := store.Set(ctx, "security:blocklist", `{"sources":[{"id":"old"}]}`, time.Hour); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Server.Security.Blocklists.Enabled = false
	s := &Server{cfg: cfg, cacheStore: store}
	s.refreshMetadataCache()

	if _, err := store.Get(ctx, "security:blocklist"); !errors.Is(err, cache.ErrCacheMiss) {
		t.Fatalf("disabled blocklist summary lookup error = %v, want cache miss", err)
	}
}
