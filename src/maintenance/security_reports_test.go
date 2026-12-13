package maintenance_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/maintenance"
)

func TestSecurityReportListShowAndUpdateExposeMetadataOnly(t *testing.T) {
	db, err := database.NewDatabase("sqlite", filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	id := "sec_0123456789abcdef"
	secretBody := []byte("encrypted vulnerability payload")
	if err := db.CreateSecurityReport(&database.SecurityReport{
		TrackingID: id, Severity: "high", Component: "api", EncryptedBody: secretBody, ResearcherLanguage: "fr",
		ResearcherContactEnc: []byte("encrypted contact"), CVERequested: true, EncMethod: "aes-256-gcm",
	}); err != nil {
		t.Fatal(err)
	}
	var listing bytes.Buffer
	if err := maintenance.ListSecurityReports(db, "received", &listing); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listing.String(), id) || strings.Contains(listing.String(), string(secretBody)) {
		t.Fatalf("listing must contain metadata only: %q", listing.String())
	}
	var details bytes.Buffer
	if err := maintenance.ShowSecurityReport(db, id, &details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details.String(), "Status: received") || strings.Contains(details.String(), string(secretBody)) {
		t.Fatalf("show must contain metadata only: %q", details.String())
	}
	parsedID, update, err := maintenance.ParseSecurityReportUpdateArgs([]string{
		id, "--status", "triaged", "--comment", "Investigating", "--disclosure-date", "2027-01-02",
		"--severity", "critical", "--cve", "CVE-2027-1234",
	})
	if err != nil || parsedID != id {
		t.Fatalf("parse update = (%q, %v), want id %q", parsedID, err, id)
	}
	configDir := t.TempDir()
	if err := maintenance.UpdateSecurityReport(db, nil, parsedID, update, &details, maintenance.AuthOptions{ConfigDir: configDir}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"server.yml", "secrets.yml"} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Errorf("maintenance update created %s in the package directory: %v", name, err)
		}
	}
	report, err := db.GetSecurityReport(id)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "triaged" || report.MaintainerComment != "Investigating" || report.Severity != "critical" || report.CVEID != "CVE-2027-1234" || report.ResearcherLanguage != "fr" || !report.CVERequested || string(report.ResearcherContactEnc) != "encrypted contact" {
		t.Fatalf("metadata update was not stored: %+v", report)
	}
	if report.DisclosureDate == nil || *report.DisclosureDate != "2027-01-02" {
		if report.DisclosureDate == nil {
			t.Fatal("disclosure date is missing")
		}
		t.Fatalf("disclosure date = %q", *report.DisclosureDate)
	}
	if _, err := db.UpdateSecurityReportMetadata(id, database.SecurityReportUpdate{Status: securityStatusPointer("received")}); err == nil {
		t.Fatal("status regression was accepted")
	}
	if _, err := time.Parse("2006-01-02", *report.DisclosureDate); err != nil {
		t.Fatalf("stored disclosure date is invalid: %v", err)
	}
}

func securityStatusPointer(value string) *string { return &value }

func TestParseSecurityReportUpdateRejectsInvalidFields(t *testing.T) {
	id := "sec_0123456789abcdef"
	for _, args := range [][]string{
		{id, "--status", "unknown"},
		{id, "--severity", "urgent"},
		{id, "--disclosure-date", "2027-13-01"},
		{id, "--cve", "not-a-cve"},
		{id, "--comment"},
		{id, "--comment", "one", "--comment", "two"},
		{id, "--comment", strings.Repeat("é", 2001)},
		{"sec_0123456789abcdef0123456789abcdef", "--status", "triaged"},
	} {
		if _, _, err := maintenance.ParseSecurityReportUpdateArgs(args); err == nil {
			t.Errorf("accepted invalid arguments %#v", args)
		}
	}
}
