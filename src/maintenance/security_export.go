package maintenance

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/apimgr/cairnbin/src/database"
)

// ExportSecurityReport writes the stored ciphertext without decrypting it.
func ExportSecurityReport(db database.DB, trackingID, output string, stdout io.Writer, auth AuthOptions) error {
	if !securityReportIDPattern.MatchString(trackingID) {
		return errors.New("security export: invalid tracking ID")
	}
	report, err := db.GetSecurityReport(trackingID)
	if err != nil {
		return fmt.Errorf("security export: load report: %w", err)
	}
	if report == nil || len(report.EncryptedBody) == 0 {
		return errors.New("security export: report not found or encrypted body is empty")
	}
	if report.EncMethod != "pgp" && report.EncMethod != "aes-256-gcm" {
		return fmt.Errorf("security export: unsupported encryption method %q", report.EncMethod)
	}
	if output == "" {
		output = trackingID + ".asc"
	}
	if output == "-" {
		if stdout == nil {
			return errors.New("security export: stdout is unavailable")
		}
		if _, err := stdout.Write(report.EncryptedBody); err != nil {
			return fmt.Errorf("security export: write stdout: %w", err)
		}
	} else {
		file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("security export: create output: %w", err)
		}
		if err := file.Chmod(0o600); err != nil {
			_ = file.Close()
			_ = os.Remove(output)
			return fmt.Errorf("security export: secure output: %w", err)
		}
		_, writeErr := file.Write(report.EncryptedBody)
		syncErr := file.Sync()
		closeErr := file.Close()
		if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
			_ = os.Remove(output)
			return fmt.Errorf("security export: write output: %w", err)
		}
	}
	AuditMaintenanceEvent(auth, "security.report_exported", map[string]any{"tracking_id": trackingID})
	return nil
}
