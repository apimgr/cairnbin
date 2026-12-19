package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Coordinated-disclosure triage states (PART 11 → Coordinated Disclosure
// Pipeline). A report advances through these as maintainers work it.
const (
	SecStatusReceived  = "received"
	SecStatusTriaged   = "triaged"
	SecStatusConfirmed = "confirmed"
	SecStatusPatching  = "patching"
	SecStatusDisclosed = "disclosed"
	SecStatusWontFix   = "wont_fix"
)

// SecurityReport is the at-rest record for a coordinated-disclosure security
// report (PART 11, AI.md 14143-14161). The vulnerability content itself lives
// only in EncryptedBody (PGP or AES-256-GCM); no plaintext PII or vulnerability
// detail is stored in the other columns. The sanitized metadata columns support
// the researcher status page and the public acknowledgments page.
type SecurityReport struct {
	TrackingID         string
	IDWindow           int64
	Status             string
	ResearcherLanguage string
	// Severity is the researcher's self-assessment (Critical/High/Medium/Low/Informational).
	Severity string
	// Component is the sanitized affected-component label (no free-text PII).
	Component string
	// EncryptedBody is the full report payload encrypted at rest.
	EncryptedBody        []byte
	ResearcherContactEnc []byte
	// EncMethod records how EncryptedBody was sealed: "pgp" or "aes-256-gcm".
	EncMethod string
	// CreditPreference drives the acknowledgments page: "name", "handle",
	// "no", or "anonymous".
	CreditPreference string
	CVERequested     bool
	// CreditName is the sanitized display credit (real name or handle) shown on
	// the acknowledgments page when the researcher opted in. Empty for anonymous.
	CreditName string
	// TokenHash is the SHA-256 hex of the researcher's one-shot status-page token.
	TokenHash string
	// MaintainerComment is the note visible to the researcher on the status page.
	MaintainerComment string
	// DisclosureDays is the researcher's preferred coordinated-disclosure window.
	DisclosureDays int
	DisclosureDate *string
	CVEID          string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// DisclosedAt is set when the report reaches the Disclosed state.
	DisclosedAt *time.Time
	ClosedAt    *time.Time
	// TokenLastUsed is the last time the researcher's status-page token was
	// accepted. It enforces the single-use-per-day rule (AI.md 14161).
	TokenLastUsed *time.Time
}

// CreateSecurityReport inserts a new coordinated-disclosure report.
func (s *SQLiteDB) CreateSecurityReport(r *SecurityReport) error {
	now := time.Now()
	if r.IDWindow == 0 {
		r.IDWindow = now.UTC().Unix() / 172800
	}
	r.CreatedAt = now
	r.UpdatedAt = now
	if r.Status == "" {
		r.Status = SecStatusReceived
	}
	if r.ResearcherLanguage == "" {
		r.ResearcherLanguage = "en"
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	return s.Write(ctx, func(tx WriteTx) error {
		var creditName any = r.CreditName
		if strings.TrimSpace(r.CreditName) == "" {
			nullable, err := securityReportCreditNameNullable(ctx, tx)
			if err != nil {
				return err
			}
			if nullable {
				creditName = nil
			} else {
				creditName = ""
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO security_reports
			(tracking_id, id_window, status, severity, component, encrypted_body, contact_enc, enc_method,
			 credit_preference, credit_name, token_hash, maintainer_comment, researcher_language, cve_requested,
			 disclosure_days, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.TrackingID, r.IDWindow, r.Status, r.Severity, r.Component, r.EncryptedBody, r.ResearcherContactEnc, r.EncMethod,
			r.CreditPreference, creditName, r.TokenHash, r.MaintainerComment, r.ResearcherLanguage, r.CVERequested,
			r.DisclosureDays, r.CreatedAt, r.UpdatedAt,
		)
		return err
	})
}

func securityReportCreditNameNullable(ctx context.Context, tx WriteTx) (bool, error) {
	if provider, ok := tx.(interface{ databaseDriver() string }); ok && isRemoteDriver(provider.databaseDriver()) && normalizeDriver(provider.databaseDriver()) != "libsql" {
		query := `SELECT is_nullable FROM information_schema.columns WHERE table_name = ? AND column_name = 'credit_name'`
		switch normalizeDriver(provider.databaseDriver()) {
		case "pgx":
			query += ` AND table_schema = current_schema()`
		case "mysql":
			query += ` AND table_schema = DATABASE()`
		case "sqlserver":
			query += ` AND table_schema = 'dbo'`
		}
		var nullable string
		if err := tx.QueryRowContext(ctx, query, databaseObjectName("security_reports", provider.databaseDriver())).Scan(&nullable); err != nil {
			return false, err
		}
		return strings.EqualFold(nullable, "yes"), nil
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(security_reports)`)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return false, err
		}
		if name == "credit_name" {
			return notNull == 0, rows.Err()
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return false, fmt.Errorf("security reports: credit_name column is missing")
}

// ReencryptPGPSecurityReports rewrites every PGP-encrypted report body in one
// write transaction. Any failed conversion rolls back every earlier update.
func (s *SQLiteDB) ReencryptPGPSecurityReports(fn func(old []byte) ([]byte, error)) (updated int, err error) {
	ctx, cancel := dbCtx(5 * time.Minute)
	defer cancel()
	err = s.WriteWithTimeout(ctx, 5*time.Minute, func(tx WriteTx) error {
		updated = 0
		count, err := reencryptPGPReports(ctx, tx, fn)
		updated = count
		return err
	})
	return updated, err
}

// RotatePGPSecurityKeypair commits report re-encryption and the new key
// fingerprint marker in the same write transaction.
func (s *SQLiteDB) RotatePGPSecurityKeypair(fn func(old []byte) ([]byte, error), keypair *SecurityKeypair) (updated int, err error) {
	if keypair == nil {
		return 0, fmt.Errorf("security reports: missing PGP rotation metadata")
	}
	publishedState := keypair.KeyserversPublished
	if publishedState == nil {
		publishedState = []KeyserverPublish{}
	}
	published, err := json.Marshal(publishedState)
	if err != nil {
		return 0, fmt.Errorf("security reports: encode keyserver state: %w", err)
	}
	var expiresAt, lastRotatedAt any
	if !keypair.ExpiresAt.IsZero() {
		expiresAt = keypair.ExpiresAt
	}
	if keypair.LastRotatedAt != nil {
		lastRotatedAt = *keypair.LastRotatedAt
	}
	ctx, cancel := dbCtx(5 * time.Minute)
	defer cancel()
	err = s.WriteWithTimeout(ctx, 5*time.Minute, func(tx WriteTx) error {
		updated = 0
		count, err := reencryptPGPReports(ctx, tx, fn)
		if err != nil {
			return err
		}
		updated = count
		if _, err := tx.ExecContext(ctx, `INSERT INTO security_pgp_key_metadata
		(id, fingerprint, created_at, expires_at, last_rotated_at, keyservers_published, revoked)
		VALUES (1, ?, ?, ?, ?, ?, FALSE)
		ON CONFLICT(id) DO UPDATE SET fingerprint = excluded.fingerprint,
		created_at = excluded.created_at, expires_at = excluded.expires_at,
		last_rotated_at = excluded.last_rotated_at, keyservers_published = excluded.keyservers_published,
			revoked = FALSE`, keypair.Fingerprint, keypair.CreatedAt, expiresAt, lastRotatedAt, string(published)); err != nil {
			return fmt.Errorf("security reports: store PGP rotation marker: %w", err)
		}
		return nil
	})
	return updated, err
}

func reencryptPGPReports(ctx context.Context, tx WriteTx, fn func([]byte) ([]byte, error)) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT tracking_id, encrypted_body FROM security_reports WHERE enc_method = 'pgp'`)
	if err != nil {
		return 0, fmt.Errorf("security reports: read PGP bodies: %w", err)
	}
	type encryptedReport struct {
		id   string
		body []byte
	}
	var reports []encryptedReport
	for rows.Next() {
		var report encryptedReport
		if err := rows.Scan(&report.id, &report.body); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("security reports: read PGP row: %w", err)
		}
		reports = append(reports, report)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("security reports: scan PGP rows: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("security reports: close PGP rows: %w", err)
	}
	for _, report := range reports {
		next, err := fn(report.body)
		if err != nil {
			return 0, fmt.Errorf("security report %s: re-encrypt PGP body: %w", report.id, err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE security_reports SET encrypted_body = ? WHERE tracking_id = ? AND enc_method = 'pgp'`, next, report.id); err != nil {
			return 0, fmt.Errorf("security report %s: update PGP body: %w", report.id, err)
		}
	}
	return len(reports), nil
}

// GetSecurityReport retrieves a report by tracking id. Returns (nil, nil) when
// not found.
func (s *SQLiteDB) GetSecurityReport(trackingID string) (*SecurityReport, error) {
	r := &SecurityReport{}
	var disclosedAt, closedAt, tokenLastUsed sql.NullTime
	var disclosureDate sql.NullString
	var creditName sql.NullString
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	err := s.readDB.QueryRowContext(ctx,
		`SELECT tracking_id, id_window, status, severity, component, encrypted_body, contact_enc, enc_method,
			credit_preference, credit_name, token_hash, maintainer_comment, researcher_language, cve_requested,
			disclosure_days, disclosure_date, cve_id, created_at, updated_at, disclosed_at, closed_at, token_last_used
		 FROM security_reports WHERE tracking_id = ?`, trackingID,
	).Scan(&r.TrackingID, &r.IDWindow, &r.Status, &r.Severity, &r.Component, &r.EncryptedBody, &r.ResearcherContactEnc,
		&r.EncMethod, &r.CreditPreference, &creditName, &r.TokenHash,
		&r.MaintainerComment, &r.ResearcherLanguage, &r.CVERequested, &r.DisclosureDays, &disclosureDate, &r.CVEID, &r.CreatedAt, &r.UpdatedAt,
		&disclosedAt, &closedAt, &tokenLastUsed)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if creditName.Valid {
		r.CreditName = creditName.String
	}
	if disclosedAt.Valid {
		r.DisclosedAt = &disclosedAt.Time
	}
	if closedAt.Valid {
		r.ClosedAt = &closedAt.Time
	}
	if tokenLastUsed.Valid {
		r.TokenLastUsed = &tokenLastUsed.Time
	}
	if disclosureDate.Valid {
		value := normalizeSecurityReportDate(disclosureDate.String)
		r.DisclosureDate = &value
	}
	return r, nil
}

// ListSecurityReports returns report metadata without querying encrypted bodies.
func (s *SQLiteDB) ListSecurityReports(status string) ([]*SecurityReport, error) {
	query := `SELECT tracking_id, status, severity, component, maintainer_comment,
		disclosure_date, cve_id, created_at, updated_at FROM security_reports`
	args := []any{}
	if status != "" {
		query += ` WHERE status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC`
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var reports []*SecurityReport
	for rows.Next() {
		report := &SecurityReport{}
		var disclosureDate sql.NullString
		if err := rows.Scan(&report.TrackingID, &report.Status, &report.Severity, &report.Component,
			&report.MaintainerComment, &disclosureDate, &report.CVEID, &report.CreatedAt, &report.UpdatedAt); err != nil {
			return nil, err
		}
		if disclosureDate.Valid {
			value := normalizeSecurityReportDate(disclosureDate.String)
			report.DisclosureDate = &value
		}
		reports = append(reports, report)
	}
	return reports, rows.Err()
}

func normalizeSecurityReportDate(value string) string {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05Z07:00", "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC().Format("2006-01-02")
		}
	}
	return value
}

// SecurityReportUpdate contains operator-set report metadata. Nil fields remain unchanged.
type SecurityReportUpdate struct {
	Status         *string
	Comment        *string
	DisclosureDate *string
	Severity       *string
	CVEID          *string
}

// UpdateSecurityReportMetadata applies a monotonic status and metadata update.
func (s *SQLiteDB) UpdateSecurityReportMetadata(trackingID string, update SecurityReportUpdate) (string, error) {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	oldStatus := ""
	err := s.Write(ctx, func(tx WriteTx) error {
		if err := tx.QueryRowContext(ctx, `SELECT status FROM security_reports WHERE tracking_id = ?`, trackingID).Scan(&oldStatus); err != nil {
			return err
		}
		now := time.Now().UTC()
		disclosing := false
		sets := []string{"updated_at = ?"}
		args := []any{now}
		if update.Status != nil {
			status, ok := NormalizeSecurityReportStatus(*update.Status)
			if !ok {
				return fmt.Errorf("invalid security report status %q", *update.Status)
			}
			oldRank, _ := securityReportStatusRank(oldStatus)
			newRank, _ := securityReportStatusRank(status)
			if oldStatus == SecStatusDisclosed || oldStatus == SecStatusWontFix || newRank < oldRank {
				return fmt.Errorf("security report status cannot move from %q to %q", oldStatus, status)
			}
			sets = append(sets, "status = ?")
			args = append(args, status)
			if status == SecStatusDisclosed || status == SecStatusWontFix {
				sets = append(sets, "closed_at = COALESCE(closed_at, ?)")
				args = append(args, now)
			}
			if status == SecStatusDisclosed {
				disclosing = oldStatus != SecStatusDisclosed
				sets = append(sets, "disclosed_at = COALESCE(disclosed_at, ?)")
				args = append(args, now)
			}
		}
		if update.Comment != nil {
			if utf8.RuneCountInString(*update.Comment) > 2000 {
				return fmt.Errorf("security report comment exceeds 2000 characters")
			}
			sets = append(sets, "maintainer_comment = ?")
			args = append(args, *update.Comment)
		}
		if update.DisclosureDate != nil {
			sets = append(sets, "disclosure_date = ?")
			args = append(args, *update.DisclosureDate)
		}
		if update.Severity != nil {
			sets = append(sets, "severity = ?")
			args = append(args, *update.Severity)
		}
		if update.CVEID != nil {
			sets = append(sets, "cve_id = ?")
			args = append(args, *update.CVEID)
		}
		args = append(args, trackingID)
		_, err := tx.ExecContext(ctx, `UPDATE security_reports SET `+strings.Join(sets, ", ")+` WHERE tracking_id = ?`, args...)
		if err != nil {
			return err
		}
		if disclosing {
			return insertSecurityThanks(ctx, tx, trackingID, now)
		}
		return nil
	})
	return oldStatus, err
}

func insertSecurityThanks(ctx context.Context, tx WriteTx, trackingID string, disclosedAt time.Time) error {
	var preference string
	var creditName sql.NullString
	var severity, component string
	if err := tx.QueryRowContext(ctx, `SELECT credit_preference, credit_name, severity, component
		FROM security_reports WHERE tracking_id = ?`, trackingID).Scan(&preference, &creditName, &severity, &component); err != nil {
		return err
	}
	if preference == "no" {
		return nil
	}
	var credit, handle any
	if preference == "anon" || preference == "anonymous" {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM security_thanks
			WHERE handle IS NULL AND credit LIKE 'Anonymous Researcher #%'`).Scan(&count); err != nil {
			return err
		}
		credit = fmt.Sprintf("Anonymous Researcher #%d", count+1)
	} else {
		if !creditName.Valid || strings.TrimSpace(creditName.String) == "" {
			return nil
		}
		credit = creditName.String
		if preference == "handle" {
			handle = creditName.String
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO security_thanks
		(tracking_id, credit, handle, visible, severity, disclosed_on, component)
		VALUES (?, ?, ?, 1, ?, ?, ?)`, trackingID, credit, handle, severity,
		disclosedAt.UTC().Format("2006-01-02"), component)
	return err
}

// NormalizeSecurityReportStatus canonicalizes accepted status words.
func NormalizeSecurityReportStatus(status string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "received":
		return SecStatusReceived, true
	case "triaged":
		return SecStatusTriaged, true
	case "confirmed":
		return SecStatusConfirmed, true
	case "patching":
		return SecStatusPatching, true
	case "disclosed":
		return SecStatusDisclosed, true
	case "wont_fix", "wont-fix", "won't fix":
		return SecStatusWontFix, true
	default:
		return "", false
	}
}

func securityReportStatusRank(status string) (int, bool) {
	switch status {
	case SecStatusReceived:
		return 0, true
	case SecStatusTriaged:
		return 1, true
	case SecStatusConfirmed:
		return 2, true
	case SecStatusPatching:
		return 3, true
	case SecStatusDisclosed, SecStatusWontFix:
		return 4, true
	default:
		return 0, false
	}
}

// MarkSecurityReportTokenUsed atomically claims the researcher's status-page
// token for one UTC day (AI.md 14161), preventing concurrent replays.
func (s *SQLiteDB) MarkSecurityReportTokenUsed(trackingID string, at time.Time) (bool, error) {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	result, err := s.db.ExecContext(ctx,
		`UPDATE security_reports SET token_last_used = ?
		 WHERE tracking_id = ? AND (token_last_used IS NULL OR date(token_last_used) < date(?))`,
		at.UTC().Format(time.RFC3339Nano), trackingID, at.UTC().Format("2006-01-02"),
	)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

// UpdateSecurityReportStatus advances a report's triage state and researcher-
// visible comment. When status is Disclosed, disclosed_at is stamped.
func (s *SQLiteDB) UpdateSecurityReportStatus(trackingID, status, maintainerComment string) error {
	_, err := s.UpdateSecurityReportMetadata(trackingID, SecurityReportUpdate{
		Status:  &status,
		Comment: &maintainerComment,
	})
	return err
}

// DeleteExpiredSecurityReports removes closed reports at or before cutoff.
func (s *SQLiteDB) DeleteExpiredSecurityReports(cutoff time.Time) (int64, error) {
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	return deleteInBatches(ctx, s.db,
		`DELETE FROM security_reports WHERE rowid IN (SELECT rowid FROM security_reports WHERE closed_at IS NOT NULL AND closed_at <= ? LIMIT 500)`,
		cutoff.UTC())
}

// ListDisclosedSecurityReports returns disclosed reports whose researcher opted
// into credit, newest first — the source for the public acknowledgments page.
func (s *SQLiteDB) ListDisclosedSecurityReports() ([]*SecurityReport, error) {
	ctx, cancel := dbCtx(dbComplexTimeout)
	defer cancel()
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT tracking_id, credit, handle, severity, component, disclosed_on
		 FROM security_thanks WHERE visible = 1 ORDER BY disclosed_on DESC, tracking_id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*SecurityReport
	for rows.Next() {
		r := &SecurityReport{}
		var handle, disclosedOn sql.NullString
		if err := rows.Scan(&r.TrackingID, &r.CreditName, &handle, &r.Severity, &r.Component, &disclosedOn); err != nil {
			return nil, err
		}
		r.Status = SecStatusDisclosed
		r.CreditPreference = "name"
		if handle.Valid {
			r.CreditPreference = "handle"
		}
		if strings.HasPrefix(r.CreditName, "Anonymous Researcher #") {
			r.CreditPreference = "anon"
		}
		if disclosedOn.Valid {
			if date, err := time.Parse("2006-01-02", disclosedOn.String); err == nil {
				r.DisclosedAt = &date
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
