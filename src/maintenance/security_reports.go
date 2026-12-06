package maintenance

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/apimgr/cairnbin/src/common/email"
	"github.com/apimgr/cairnbin/src/common/secretbox"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/pgp"
	securityserver "github.com/apimgr/cairnbin/src/server"
)

var securityReportIDPattern = regexp.MustCompile(`^sec_[0-9a-f]{16}$`)
var securityCVEPattern = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,}$`)

// ListSecurityReports prints the safe metadata for reports, never report bodies.
func ListSecurityReports(db database.DB, status string, output io.Writer) error {
	if status != "" {
		requestedStatus := status
		var ok bool
		status, ok = database.NormalizeSecurityReportStatus(status)
		if !ok {
			return fmt.Errorf("invalid security report status %q", requestedStatus)
		}
	}
	reports, err := db.ListSecurityReports(status)
	if err != nil {
		return fmt.Errorf("list security reports: %w", err)
	}
	w := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(w, "TRACKING_ID\tSTATUS\tSEVERITY\tCOMPONENT\tCREATED_AT\tUPDATED_AT"); err != nil {
		return err
	}
	for _, report := range reports {
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", report.TrackingID, report.Status,
			report.Severity, report.Component, report.CreatedAt.UTC().Format(time.RFC3339),
			report.UpdatedAt.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return w.Flush()
}

// ShowSecurityReport prints report metadata and the researcher-visible comment.
func ShowSecurityReport(db database.DB, trackingID string, output io.Writer) error {
	if !securityReportIDPattern.MatchString(trackingID) {
		return errors.New("security show: invalid tracking ID")
	}
	report, err := db.GetSecurityReport(trackingID)
	if err != nil {
		return fmt.Errorf("security show: load report: %w", err)
	}
	if report == nil {
		return errors.New("security show: report not found")
	}
	var disclosureDate string
	if report.DisclosureDate != nil {
		disclosureDate = *report.DisclosureDate
	}
	_, err = fmt.Fprintf(output,
		"Tracking ID: %s\nStatus: %s\nSeverity: %s\nComponent: %s\nCreated: %s\nUpdated: %s\nMaintainer comment: %s\nDisclosure date: %s\nCVE: %s\n",
		report.TrackingID, report.Status, report.Severity, report.Component,
		report.CreatedAt.UTC().Format(time.RFC3339), report.UpdatedAt.UTC().Format(time.RFC3339),
		report.MaintainerComment, disclosureDate, report.CVEID)
	return err
}

// ParseSecurityReportUpdateArgs validates a tracking ID and metadata options.
func ParseSecurityReportUpdateArgs(args []string) (string, database.SecurityReportUpdate, error) {
	if len(args) < 1 || !securityReportIDPattern.MatchString(args[0]) {
		return "", database.SecurityReportUpdate{}, errors.New("security update: expected a valid tracking ID")
	}
	id := args[0]
	update := database.SecurityReportUpdate{}
	seen := make(map[string]bool)
	for i := 1; i < len(args); i++ {
		name := args[i]
		if !strings.HasPrefix(name, "--") || i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
			return "", update, fmt.Errorf("security update: invalid option near %q", name)
		}
		if seen[name] {
			return "", update, fmt.Errorf("security update: duplicate option %q", name)
		}
		seen[name] = true
		i++
		value := args[i]
		switch name {
		case "--status":
			status, ok := database.NormalizeSecurityReportStatus(value)
			if !ok {
				return "", update, fmt.Errorf("security update: invalid status %q", value)
			}
			update.Status = &status
		case "--comment":
			if utf8.RuneCountInString(value) > 2000 {
				return "", update, errors.New("security update: comment must be 2000 characters or fewer")
			}
			update.Comment = &value
		case "--disclosure-date":
			if _, err := time.Parse("2006-01-02", value); err != nil {
				return "", update, errors.New("security update: disclosure date must use YYYY-MM-DD")
			}
			update.DisclosureDate = &value
		case "--severity":
			value = strings.ToLower(strings.TrimSpace(value))
			switch value {
			case "critical", "high", "medium", "low", "informational":
				update.Severity = &value
			default:
				return "", update, fmt.Errorf("security update: invalid severity %q", value)
			}
		case "--cve":
			if !securityCVEPattern.MatchString(value) {
				return "", update, errors.New("security update: CVE must use CVE-YYYY-NNNN format")
			}
			update.CVEID = &value
		default:
			return "", update, fmt.Errorf("security update: unknown option %q", name)
		}
	}
	if update.Status == nil && update.Comment == nil && update.DisclosureDate == nil && update.Severity == nil && update.CVEID == nil {
		return "", update, errors.New("security update: provide at least one field to update")
	}
	return id, update, nil
}

// UpdateSecurityReport updates safe metadata, audits the change, and sends a
// content-free researcher notice when the status or CVE changes.
func UpdateSecurityReport(db database.DB, cfg *config.Config, trackingID string, update database.SecurityReportUpdate, output io.Writer, auth AuthOptions) error {
	if !securityReportIDPattern.MatchString(trackingID) {
		return errors.New("security update: invalid tracking ID")
	}
	report, err := db.GetSecurityReport(trackingID)
	if err != nil {
		return fmt.Errorf("security update: load report: %w", err)
	}
	if report == nil {
		return errors.New("security update: report not found")
	}
	oldStatus, err := db.UpdateSecurityReportMetadata(trackingID, update)
	if err != nil {
		return fmt.Errorf("security update: update report: %w", err)
	}
	newStatus := oldStatus
	if update.Status != nil {
		newStatus = *update.Status
	}
	if cfg != nil && len(report.ResearcherContactEnc) > 0 &&
		(oldStatus != newStatus || (update.CVEID != nil && report.CVEID != *update.CVEID)) {
		if err := notifySecurityReportUpdate(cfg, report.ResearcherContactEnc, report.ResearcherLanguage, trackingID, newStatus, update.CVEID); err != nil {
			log.Printf("security report: status notice failed for %s: %v", trackingID, err)
		}
	}
	AuditMaintenanceEvent(auth, "security.report_updated", map[string]any{
		"tracking_id": trackingID,
		"old_status":  oldStatus,
		"new_status":  newStatus,
	})
	_, err = fmt.Fprintf(output, "Updated security report %s.\n", trackingID)
	return err
}

func notifySecurityReportUpdate(cfg *config.Config, encryptedContact []byte, language, trackingID, status string, cve *string) error {
	key, err := cfg.EncryptionKey()
	if err != nil {
		return err
	}
	plain, err := secretbox.Open(key, encryptedContact)
	if err != nil {
		return err
	}
	var contact struct {
		Email string `json:"email"`
		GPG   string `json:"gpg,omitempty"`
	}
	if err := json.Unmarshal(plain, &contact); err != nil {
		return err
	}
	if strings.TrimSpace(contact.Email) == "" {
		return errors.New("researcher email is empty")
	}
	mailer := email.New(&cfg.Server.Notifications.Email, cfg.Web.SiteTitle, cfg.StartupBaseURL(), cfg.ResolveFQDN(), language)
	if !mailer.Enabled() {
		return nil
	}
	vars := map[string]string{"tracking_id": trackingID, "status": securityReportStatusLabel(status), "cve_id": ""}
	if cve != nil {
		vars["cve_id"] = *cve
	}
	subject, body, armored, err := securityReportStatusMessage(mailer, contact.GPG, vars)
	if err != nil {
		return err
	}
	if armored {
		return mailer.SendRawMessage(contact.Email, subject, body)
	}
	return mailer.Send(contact.Email, "security_report_status", vars)
}

func securityReportStatusMessage(mailer *email.Mailer, researcherKey string, vars map[string]string) (string, string, bool, error) {
	if strings.TrimSpace(researcherKey) == "" {
		subject, body, err := mailer.Render("security_report_status", vars)
		return subject, body, false, err
	}
	publicKey, err := securityserver.FetchResearcherPubKey(researcherKey)
	if err != nil {
		return "", "", false, err
	}
	subject, body, err := mailer.Render("security_report_status", vars)
	if err != nil {
		return "", "", false, err
	}
	armored, err := pgp.Encrypt(publicKey, []byte(body))
	if err != nil {
		return "", "", false, err
	}
	return subject, armored, true, nil
}

func securityReportStatusLabel(status string) string {
	switch status {
	case database.SecStatusReceived:
		return "Received"
	case database.SecStatusTriaged:
		return "Triaged"
	case database.SecStatusConfirmed:
		return "Confirmed"
	case database.SecStatusPatching:
		return "Patching"
	case database.SecStatusDisclosed:
		return "Disclosed"
	case database.SecStatusWontFix:
		return "Won't Fix"
	default:
		return status
	}
}
