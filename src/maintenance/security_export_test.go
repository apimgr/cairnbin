package maintenance_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/maintenance"
)

func TestExportSecurityReportWritesCiphertextWithPrivateMode(t *testing.T) {
	dir := t.TempDir()
	db, err := database.NewDatabase("sqlite", filepath.Join(dir, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	id := "sec_0123456789abcdef"
	want := []byte("-----BEGIN PGP MESSAGE-----\nciphertext\n-----END PGP MESSAGE-----")
	if err := db.CreateSecurityReport(&database.SecurityReport{TrackingID: id, EncMethod: "pgp", EncryptedBody: want, ResearcherContactEnc: []byte("encrypted contact")}); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "report.asc")
	if err := maintenance.ExportSecurityReport(db, id, output, nil, maintenance.AuthOptions{ConfigDir: dir}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("exported body = %q, want stored ciphertext %q", got, want)
	}
	info, err := os.Stat(output)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("output permissions = %04o, want 0600", got)
	}
}

func TestExportSecurityReportStdoutAndRejectsOverwrite(t *testing.T) {
	dir := t.TempDir()
	db, err := database.NewDatabase("sqlite", filepath.Join(dir, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	id := "sec_0123456789abcdef"
	want := []byte{0, 1, 2, 3}
	if err := db.CreateSecurityReport(&database.SecurityReport{TrackingID: id, EncMethod: "aes-256-gcm", EncryptedBody: want, ResearcherContactEnc: []byte("encrypted contact")}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := maintenance.ExportSecurityReport(db, id, "-", &out, maintenance.AuthOptions{ConfigDir: dir}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("stdout body = %v, want %v", out.Bytes(), want)
	}
	path := filepath.Join(dir, "existing.asc")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := maintenance.ExportSecurityReport(db, id, path, nil, maintenance.AuthOptions{ConfigDir: dir}); err == nil {
		t.Fatal("export overwrote existing output")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "keep" {
		t.Fatalf("existing output = %q, err %v", got, err)
	}
}

func TestExportSecurityReportRejectsInvalidTrackingID(t *testing.T) {
	if err := maintenance.ExportSecurityReport(nil, "../../outside", "", nil, maintenance.AuthOptions{}); err == nil {
		t.Fatal("invalid tracking ID was accepted")
	}
}
