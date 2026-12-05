package database

import (
	"net/url"
	"path/filepath"
	"testing"

	"github.com/apimgr/cairnbin/src/model"
)

func TestResolveSQLitePathNormalizesFileURLAndAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db file.db")
	fileURL := (&url.URL{Scheme: "file", Path: path}).String()
	fromURL, err := ResolveSQLitePath(fileURL, dir)
	if err != nil {
		t.Fatalf("resolve file URL: %v", err)
	}
	fromPath, err := ResolveSQLitePath(path, dir)
	if err != nil {
		t.Fatalf("resolve absolute path: %v", err)
	}
	if fromURL != path || fromPath != path {
		t.Fatalf("resolved URL=%q path=%q, want %q", fromURL, fromPath, path)
	}
}

func TestSQLiteFileURLAndPlainPathOpenSameFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	fileURL := (&url.URL{Scheme: "file", Path: path}).String()
	fromURL, err := NewDatabase("sqlite", fileURL)
	if err != nil {
		t.Fatalf("open SQLite file URL: %v", err)
	}
	if err := fromURL.CreatePaste(&model.Paste{ID: "samefile", Title: "same file", Content: "body", Language: "text", Visibility: model.VisibilityPublic}); err != nil {
		t.Fatalf("write through file URL: %v", err)
	}
	if err := fromURL.Close(); err != nil {
		t.Fatalf("close file URL database: %v", err)
	}
	fromPath, err := NewDatabase("sqlite", path)
	if err != nil {
		t.Fatalf("open SQLite absolute path: %v", err)
	}
	defer func() { _ = fromPath.Close() }()
	got, err := fromPath.GetPasteByID("samefile")
	if err != nil || got == nil || got.Content != "body" {
		t.Fatalf("paste read through absolute path = %#v, err=%v", got, err)
	}
}

func TestResolveSQLitePathRejectsQueryAndRootsRelativePath(t *testing.T) {
	dir := t.TempDir()
	if _, err := ResolveSQLitePath("file:///tmp/server.db?mode=ro", dir); err == nil {
		t.Fatal("SQLite URL query was accepted")
	}
	got, err := ResolveSQLitePath("nested/server.db", dir)
	if err != nil {
		t.Fatalf("resolve relative path: %v", err)
	}
	if want := filepath.Join(dir, "nested", "server.db"); got != want {
		t.Fatalf("relative path = %q, want %q", got, want)
	}
}
