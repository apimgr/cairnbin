package database

import (
	crand "crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
)

// PreviousSecretSuffix is appended to an app_secrets key to hold the secret
// that was in force before the last manual rotation (PART 11 → Secret Rotation).
const PreviousSecretSuffix = "_previous"

// RotateAppSecret atomically replaces the app_secrets row for key with newRaw
// and parks the old value under key+PreviousSecretSuffix so in-flight material
// can still be validated during the grace period. The row must already exist.
func (s *SQLiteDB) RotateAppSecret(key string, newRaw []byte) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	return s.Write(ctx, func(tx WriteTx) error {
		var old string
		if err := tx.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key = ?`, key).Scan(&old); err != nil {
			return fmt.Errorf("app_secrets: read %q: %w", key, err)
		}
		now := time.Now()
		grace := time.Duration(0)
		if key == "installation_secret" {
			grace = 7 * 24 * time.Hour
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO app_secrets (key, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			key+PreviousSecretSuffix, old, now, now); err != nil {
			return fmt.Errorf("app_secrets: park previous %q: %w", key, err)
		}
		if grace > 0 {
			until := now.Add(grace).UTC().Format(time.RFC3339Nano)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO app_secrets (key, value, created_at, updated_at) VALUES (?, ?, ?, ?)
				 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
				key+PreviousSecretSuffix+"_until", until, now, now); err != nil {
				return fmt.Errorf("app_secrets: set previous-key expiry %q: %w", key, err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE app_secrets SET value = ?, updated_at = ? WHERE key = ?`,
			base64.StdEncoding.EncodeToString(newRaw), now, key); err != nil {
			return fmt.Errorf("app_secrets: update %q: %w", key, err)
		}
		return nil
	})
}

// RotateCookieSigningKeyIfDue rotates the signing key once it reaches the
// specified age and keeps the previous value valid for the grace period.
func (s *SQLiteDB) RotateCookieSigningKeyIfDue(now time.Time, age, grace time.Duration) (bool, error) {
	var newRaw [32]byte
	if _, err := crand.Read(newRaw[:]); err != nil {
		return false, fmt.Errorf("cookie key rotation: generate key: %w", err)
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	rotated := false
	err := s.Write(ctx, func(tx WriteTx) error {
		var current string
		var updated time.Time
		if err := tx.QueryRowContext(ctx, `SELECT value, updated_at FROM app_secrets WHERE key = 'cookie_signing_key'`).Scan(&current, &updated); err != nil {
			return fmt.Errorf("cookie key rotation: read current key: %w", err)
		}
		if now.Sub(updated) < age {
			return nil
		}
		var previousUntil string
		err := tx.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key = 'cookie_signing_key_previous_until'`).Scan(&previousUntil)
		if err == nil {
			until, parseErr := time.Parse(time.RFC3339Nano, previousUntil)
			if parseErr != nil || now.Before(until) {
				return nil
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM app_secrets WHERE key IN ('cookie_signing_key_previous', 'cookie_signing_key_previous_until')`); err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("cookie key rotation: read previous-key expiry: %w", err)
		} else {
			var previous string
			if err := tx.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key = 'cookie_signing_key_previous'`).Scan(&previous); err == nil {
				return nil
			} else if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("cookie key rotation: read previous key: %w", err)
			}
		}
		previousUntil = now.Add(grace).UTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_secrets (key, value, created_at, updated_at) VALUES ('cookie_signing_key_previous', ?, ?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, current, now, now); err != nil {
			return fmt.Errorf("cookie key rotation: preserve previous key: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_secrets (key, value, created_at, updated_at) VALUES ('cookie_signing_key_previous_until', ?, ?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, previousUntil, now, now); err != nil {
			return fmt.Errorf("cookie key rotation: persist grace deadline: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE app_secrets SET value=?, updated_at=? WHERE key='cookie_signing_key'`, base64.StdEncoding.EncodeToString(newRaw[:]), now); err != nil {
			return fmt.Errorf("cookie key rotation: update current key: %w", err)
		}
		rotated = true
		return nil
	})
	return rotated, err
}

// PreviousAppSecret returns an unexpired previous key, if one exists.
func (s *SQLiteDB) PreviousAppSecret(key string, now time.Time) ([]byte, bool, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var encoded, untilText string
	err := s.readDB.QueryRowContext(ctx,
		`SELECT p.value, u.value FROM app_secrets p JOIN app_secrets u ON u.key=? WHERE p.key=?`,
		key+PreviousSecretSuffix+"_until", key+PreviousSecretSuffix,
	).Scan(&encoded, &untilText)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	until, err := time.Parse(time.RFC3339Nano, untilText)
	if err != nil || !now.Before(until) {
		return nil, false, nil
	}
	value, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, false, fmt.Errorf("app_secrets: decode previous %q: %w", key, err)
	}
	return value, true, nil
}

// DeleteExpiredPreviousAppSecrets removes previous-key rows after their grace
// deadline has passed.
func (s *SQLiteDB) DeleteExpiredPreviousAppSecrets(now time.Time) (int64, error) {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	var deleted int64
	err := s.Write(ctx, func(tx WriteTx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM app_secrets WHERE key IN (SELECT key FROM app_secrets WHERE substr(key, -15) = '_previous_until' AND value <= ?) OR key IN (SELECT substr(key, 1, length(key)-6) FROM app_secrets WHERE substr(key, -15) = '_previous_until' AND value <= ?)`, now.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		deleted, err = result.RowsAffected()
		return err
	})
	return deleted, err
}

// ParkAppSecret stores raw under key, replacing any existing row. It is used to
// keep a previous secret that does not live in app_secrets itself (the
// at-rest encryption key, which lives in server.yml).
func (s *SQLiteDB) ParkAppSecret(key string, raw []byte) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	now := time.Now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO app_secrets (key, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, base64.StdEncoding.EncodeToString(raw), now, now)
	if err != nil {
		return fmt.Errorf("app_secrets: park %q: %w", key, err)
	}
	return nil
}

// FreshAppSecret returns the secret stored under key only when it was written
// within maxAge. Expired or missing rows report ok=false with no error.
func (s *SQLiteDB) FreshAppSecret(key string, maxAge time.Duration) ([]byte, bool) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var enc string
	var updated time.Time
	err := s.readDB.QueryRowContext(ctx,
		`SELECT value, updated_at FROM app_secrets WHERE key = ?`, key).Scan(&enc, &updated)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false
		}
		return nil, false
	}
	if time.Since(updated) > maxAge {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, false
	}
	return raw, true
}

// ReencryptTokens rewrites every non-empty api_tokens.token_enc through fn in
// one transaction. Rows fn rejects are left unchanged and counted as skipped.
func (s *SQLiteDB) ReencryptTokens(fn func(old string) (string, error)) (updated, skipped int, err error) {
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	err = s.Write(ctx, func(tx WriteTx) error {
		updated, skipped = 0, 0
		rows, err := tx.QueryContext(ctx, `SELECT id, token_enc FROM api_tokens WHERE token_enc != ''`)
		if err != nil {
			return err
		}
		type row struct {
			id  int64
			enc string
		}
		var all []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.enc); err != nil {
				_ = rows.Close()
				return err
			}
			all = append(all, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, r := range all {
			next, ferr := fn(r.enc)
			if ferr != nil {
				skipped++
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET token_enc = ? WHERE id = ?`, next, r.id); err != nil {
				return err
			}
			updated++
		}
		return nil
	})
	return updated, skipped, err
}

// ReencryptSecurityReports rewrites every AES-sealed security report body
// through fn in one transaction. PGP-sealed bodies are encrypted to the public
// key and are never touched. Rows fn rejects are left unchanged and counted as
// skipped.
func (s *SQLiteDB) ReencryptSecurityReports(fn func(old []byte) ([]byte, error)) (updated, skipped int, err error) {
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	err = s.Write(ctx, func(tx WriteTx) error {
		updated, skipped = 0, 0
		rows, err := tx.QueryContext(ctx,
			`SELECT tracking_id, encrypted_body, enc_method, contact_enc FROM security_reports`)
		if err != nil {
			return err
		}
		type row struct {
			id      string
			body    []byte
			method  string
			contact []byte
		}
		var all []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.body, &r.method, &r.contact); err != nil {
				_ = rows.Close()
				return err
			}
			all = append(all, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, r := range all {
			var nextBody, nextContact []byte
			updateBody := r.method == "aes-256-gcm"
			if updateBody {
				var ferr error
				nextBody, ferr = fn(r.body)
				if ferr != nil {
					skipped++
					updateBody = false
				} else {
					updated++
				}
			}
			updateContact := len(r.contact) > 0
			if updateContact {
				var ferr error
				nextContact, ferr = fn(r.contact)
				if ferr != nil {
					skipped++
					updateContact = false
				} else {
					updated++
				}
			}
			if updateBody || updateContact {
				if _, err := tx.ExecContext(ctx, `UPDATE security_reports SET
					encrypted_body = CASE WHEN ? THEN ? ELSE encrypted_body END,
					contact_enc = CASE WHEN ? THEN ? ELSE contact_enc END WHERE tracking_id = ?`,
					updateBody, nextBody, updateContact, nextContact, r.id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return updated, skipped, err
}
