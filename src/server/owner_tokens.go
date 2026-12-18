package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/common/browsercookie"
	"github.com/apimgr/cairnbin/src/common/httputil"
	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/common/secretbox"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/go-chi/chi/v5"
)

const (
	ownerCookieName     = browsercookie.OwnerTokenName
	tokenViewCookieName = "cairnbin_token_view"
	tokenViewCookieAge  = 60 * time.Second
)

func (s *Server) setTokenViewCookie(w http.ResponseWriter, r *http.Request, target string) error {
	return s.setTokenViewCookieAt(w, r, target, s.tokenPagePath(r))
}

func (s *Server) tokenPagePath(r *http.Request) string {
	return strings.TrimRight(s.assetPrefix(r), "/") + "/server/preferences/tokens"
}

func (s *Server) setTokenViewCookieAt(w http.ResponseWriter, r *http.Request, target, cookiePath string) error {
	if httputil.IsHeadRequest(r) {
		return nil
	}
	if !strings.HasPrefix(cookiePath, "/") || strings.HasPrefix(cookiePath, "//") || strings.Contains(cookiePath, "\\") {
		return fmt.Errorf("invalid token view path")
	}
	value, _, _, err := s.createTokenViewCookie(target)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: tokenViewCookieName, Value: value, Path: cookiePath, MaxAge: int(tokenViewCookieAge.Seconds()), HttpOnly: true, Secure: s.ownerCookieSecure(r), SameSite: http.SameSiteStrictMode})
	return nil
}

func (s *Server) clearTokenViewCookie(w http.ResponseWriter, r *http.Request) {
	s.clearTokenViewCookieAt(w, r, s.tokenPagePath(r))
}

func (s *Server) clearTokenViewCookieAt(w http.ResponseWriter, r *http.Request, cookiePath string) {
	if httputil.IsHeadRequest(r) {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: tokenViewCookieName, Value: "", Path: cookiePath, MaxAge: -1, HttpOnly: true, Secure: s.ownerCookieSecure(r), SameSite: http.SameSiteStrictMode})
}

func (s *Server) tokenViewRedirect(w http.ResponseWriter, r *http.Request, target string) {
	anchor := "#primary"
	if target != "primary" {
		anchor = "#token-" + target
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.tokenPagePath(r)+anchor, http.StatusSeeOther)
}

func (s *Server) createTokenViewCookie(card string) (value, nonce string, expiresAt time.Time, err error) {
	if card == "" || strings.Contains(card, ".") {
		return "", "", time.Time{}, fmt.Errorf("invalid token view target")
	}
	if s.db == nil {
		return "", "", time.Time{}, fmt.Errorf("token view signing storage unavailable")
	}
	rawNonce := make([]byte, 16)
	if _, err := rand.Read(rawNonce); err != nil {
		return "", "", time.Time{}, err
	}
	nonce = base64.RawURLEncoding.EncodeToString(rawNonce)
	expiresAt = time.Now().Add(tokenViewCookieAge).UTC()
	payload := card + "." + nonce + "." + strconv.FormatInt(expiresAt.Unix(), 10)
	key, err := s.db.EnsureAppSecret("cookie_signing_key")
	if err != nil {
		return "", "", time.Time{}, err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nonce, expiresAt, nil
}

func (s *Server) verifyTokenViewCookie(value string) (card, nonce string, expiresAt time.Time, ok bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" {
		return "", "", time.Time{}, false
	}
	expiresUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", "", time.Time{}, false
	}
	expiresAt = time.Unix(expiresUnix, 0).UTC()
	now := time.Now()
	if !expiresAt.After(now) || expiresAt.After(now.Add(tokenViewCookieAge+time.Second)) {
		return "", "", time.Time{}, false
	}
	provided, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return "", "", time.Time{}, false
	}
	if s.db == nil {
		return "", "", time.Time{}, false
	}
	key, err := s.db.EnsureAppSecret("cookie_signing_key")
	if err != nil {
		return "", "", time.Time{}, false
	}
	payload := strings.Join(parts[:3], ".")
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	if hmac.Equal(provided, mac.Sum(nil)) {
		return parts[0], parts[1], expiresAt, true
	}
	previousProvider, ok := s.db.(interface {
		PreviousAppSecret(string, time.Time) ([]byte, bool, error)
	})
	if !ok {
		return "", "", time.Time{}, false
	}
	previous, available, err := previousProvider.PreviousAppSecret("cookie_signing_key", now)
	if err != nil || !available {
		return "", "", time.Time{}, false
	}
	previousMAC := hmac.New(sha256.New, previous)
	_, _ = previousMAC.Write([]byte(payload))
	if !hmac.Equal(provided, previousMAC.Sum(nil)) {
		return "", "", time.Time{}, false
	}
	return parts[0], parts[1], expiresAt, true
}

func (s *Server) ownerDB() (database.OwnerDB, bool) {
	db, ok := s.db.(database.OwnerDB)
	return db, ok
}

func (s *Server) operatorOwnerRecord() *database.APITokenRecord {
	token := s.liveCfg().Server.Token
	var zero [32]byte
	if s.operatorTokenHash == zero || len(token) < 4 {
		return nil
	}
	return &database.APITokenRecord{
		PublicID:     "system-primary",
		OwnerID:      "system",
		Kind:         "primary",
		Scope:        "global",
		TokenPrefix:  "adm_",
		TokenSuffix:  token[len(token)-4:],
		ResourceType: "owner",
		ResourceID:   "system",
	}
}

func (s *Server) ownerTokenRecordByHash(db database.OwnerDB, hash [32]byte, readOnly bool) (*database.APITokenRecord, error) {
	var zero [32]byte
	if s.operatorTokenHash != zero && subtle.ConstantTimeCompare(hash[:], s.operatorTokenHash[:]) == 1 {
		if record := s.operatorOwnerRecord(); record != nil {
			return record, nil
		}
	}
	return ownerTokenByHash(db, hash, readOnly)
}

// ownerCredential resolves a primary or linked token. API handlers accept a
// bearer token only; browser management actions use the HttpOnly owner cookie.
func (s *Server) ownerCredential(r *http.Request) (*database.APITokenRecord, error) {
	db, ok := s.ownerDB()
	if !ok {
		return nil, fmt.Errorf("owner token storage unavailable")
	}
	var raw string
	if strings.HasPrefix(r.URL.Path, "/api/") {
		auth := r.Header.Get("Authorization")
		if strings.HasPrefix(auth, "Bearer ") {
			raw = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	} else {
		for _, cookie := range s.ownerTokenCookies(r) {
			rec, err := s.ownerTokenRecordByHash(db, sha256.Sum256([]byte(cookie.Value)), httputil.IsHeadRequest(r))
			if err == nil {
				return rec, nil
			}
		}
	}
	if raw == "" {
		return nil, fmt.Errorf("unauthorized")
	}
	rec, err := s.ownerTokenRecordByHash(db, sha256.Sum256([]byte(raw)), httputil.IsHeadRequest(r))
	if err != nil {
		return nil, fmt.Errorf("unauthorized")
	}
	return rec, nil
}

func ownerTokenByHash(db database.OwnerDB, hash [32]byte, readOnly bool) (*database.APITokenRecord, error) {
	if readOnly {
		return db.GetOwnerTokenByHashReadOnly(hash)
	}
	return db.GetOwnerTokenByHash(hash)
}

func (s *Server) requireOwnerForPage(r *http.Request) (*database.APITokenRecord, database.OwnerDB, bool) {
	db, ok := s.ownerDB()
	if !ok {
		return nil, nil, false
	}
	for _, c := range s.ownerTokenCookies(r) {
		rec, err := s.ownerTokenRecordByHash(db, sha256.Sum256([]byte(c.Value)), httputil.IsHeadRequest(r))
		if err == nil && rec.Kind == "primary" {
			return rec, db, true
		}
	}
	return nil, db, false
}

func (s *Server) requirePrimaryOwner(w http.ResponseWriter, r *http.Request) (*database.APITokenRecord, database.OwnerDB, bool) {
	rec, err := s.ownerCredential(r)
	db, ok := s.ownerDB()
	if err != nil || !ok {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeAPIError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "errors.unauthorized")
		} else {
			http.Redirect(w, r, s.tokenPagePath(r), http.StatusSeeOther)
		}
		return nil, db, false
	}
	if rec.Kind != "primary" {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeAPIError(w, r, http.StatusForbidden, "FORBIDDEN", "errors.forbidden")
		} else {
			s.renderErrorPage(w, r, http.StatusForbidden, i18n.Translate(i18n.LangFromRequest(r), "errors.forbidden"))
		}
		return nil, db, false
	}
	return rec, db, true
}

func (s *Server) handleOwnerTokensAPI(w http.ResponseWriter, r *http.Request) {
	primary, db, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return
	}
	tokens, err := db.ListOwnerTokens(primary.OwnerID)
	if err != nil {
		writeAPIError(w, r, http.StatusInternalServerError, "SERVER_ERROR", "errors.server_error")
		return
	}
	primaryToken := map[string]any{}
	if primary.OwnerID == "system" {
		primaryToken = tokenSummary(primary)
	}
	linked := make([]map[string]any, 0, len(tokens))
	for _, t := range tokens {
		if t.Kind == "primary" {
			primaryToken = tokenSummary(t)
		} else {
			linked = append(linked, tokenSummary(t))
		}
	}
	max := s.liveCfg().Server.Tokens.MaxLinked
	if max <= 0 {
		max = 25
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"primary": primaryToken, "linked": linked, "max_linked": max}})
}

func tokenSummary(t *database.APITokenRecord) map[string]any {
	status := "active"
	if t.RevokedAt != nil {
		status = "revoked"
	} else if t.ExpiresAt != nil && !t.ExpiresAt.After(time.Now()) {
		status = "expired"
	}
	prefix := "own_"
	if separator := strings.IndexByte(t.TokenPrefix, '_'); separator >= 0 {
		prefix = t.TokenPrefix[:separator+1]
	}
	masked := prefix + "...????"
	if len(t.TokenSuffix) == 4 {
		masked = prefix + "..." + t.TokenSuffix
	}
	var createdAt any
	if !t.CreatedAt.IsZero() {
		createdAt = t.CreatedAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{"id": t.PublicID, "kind": t.Kind, "scope": t.Scope, "name": t.Name, "token_masked": masked, "token_last4": t.TokenSuffix, "created_at": createdAt, "last_used_at": utcTimeValue(t.LastUsedAt), "expires_at": utcTimeValue(t.ExpiresAt), "status": status}
}

func utcTimeValue(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC().Format(time.RFC3339)
}

func (s *Server) revealOwnerPrimary(w http.ResponseWriter, r *http.Request) (string, bool) {
	primary, _, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return "", false
	}
	if primary.OwnerID == "system" {
		s.renderErrorPage(w, r, http.StatusForbidden, i18n.Translate(i18n.LangFromRequest(r), "errors.forbidden"))
		return "", false
	}
	key, err := s.liveCfg().EncryptionKey()
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError, i18n.Translate(i18n.LangFromRequest(r), "errors.server_error"))
		return "", false
	}
	sealed, err := base64.StdEncoding.DecodeString(primary.TokenEnc)
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError, i18n.Translate(i18n.LangFromRequest(r), "errors.server_error"))
		return "", false
	}
	plain, err := s.openAtRest(key, sealed)
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError, i18n.Translate(i18n.LangFromRequest(r), "errors.server_error"))
		return "", false
	}
	w.Header().Set("Cache-Control", "no-store")
	return string(plain), true
}

func (s *Server) handleOwnerTokenRevealAPI(w http.ResponseWriter, r *http.Request) {
	token, ok := s.revealOwnerPrimary(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": map[string]string{"owner_token": token}})
	s.tokenAudit(r, "token.revealed", "primary", "")
}

func (s *Server) handleOwnerTokenRevealWeb(w http.ResponseWriter, r *http.Request) {
	if httputil.IsHeadRequest(r) {
		http.Redirect(w, r, s.tokenPagePath(r), http.StatusSeeOther)
		return
	}
	_, _, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return
	}
	if err := s.setTokenViewCookie(w, r, "primary"); err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token reveal unavailable")
		return
	}
	s.tokenViewRedirect(w, r, "primary")
	s.tokenAudit(r, "token.revealed", "primary", "")
}

func createOwnerCredential() (string, [32]byte, string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", [32]byte{}, "", err
	}
	for i, b := range raw {
		raw[i] = alphabet[int(b)%len(alphabet)]
	}
	token := "own_" + string(raw)
	sum := sha256.Sum256([]byte(token))
	prefix := token[:12]
	return token, sum, prefix, nil
}

func (s *Server) rotateOwnerPrimary(w http.ResponseWriter, r *http.Request) (string, *database.APITokenRecord, bool) {
	primary, db, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return "", nil, false
	}
	if primary.OwnerID == "system" {
		s.renderErrorPage(w, r, http.StatusForbidden, i18n.Translate(i18n.LangFromRequest(r), "errors.forbidden"))
		return "", nil, false
	}
	token, sum, prefix, err := createOwnerCredential()
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError, i18n.Translate(i18n.LangFromRequest(r), "errors.server_error"))
		return "", nil, false
	}
	key, err := s.liveCfg().EncryptionKey()
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError, i18n.Translate(i18n.LangFromRequest(r), "errors.server_error"))
		return "", nil, false
	}
	sealed, err := secretbox.Seal(key, []byte(token))
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError, i18n.Translate(i18n.LangFromRequest(r), "errors.server_error"))
		return "", nil, false
	}
	err = db.RotateOwnerToken(primary.OwnerID, primary.ID, hex.EncodeToString(sum[:]), prefix, token[len(token)-4:], base64.StdEncoding.EncodeToString(sealed))
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError, i18n.Translate(i18n.LangFromRequest(r), "errors.server_error"))
		return "", nil, false
	}
	s.tokenAuditOwner(r, primary.OwnerID, "token.rotated", "primary", prefix)
	s.setOwnerTokenFlash(w, r, "owner_token_rotated")
	w.Header().Set("Cache-Control", "no-store")
	return token, primary, true
}

func (s *Server) handleOwnerTokenRotateAPI(w http.ResponseWriter, r *http.Request) {
	token, _, ok := s.rotateOwnerPrimary(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": map[string]string{"owner_token": token}})
}

func (s *Server) handleOwnerTokenRotateWeb(w http.ResponseWriter, r *http.Request) {
	token, _, ok := s.rotateOwnerPrimary(w, r)
	if !ok {
		return
	}
	s.setOwnerCookie(w, r, token)
	if err := s.setTokenViewCookie(w, r, "primary"); err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token reveal unavailable")
		return
	}
	s.tokenViewRedirect(w, r, "primary")
}

func (s *Server) handleOwnerTokenCreate(w http.ResponseWriter, r *http.Request) {
	db, ok := s.ownerDB()
	if !ok {
		s.tokenActionError(w, r, http.StatusServiceUnavailable, "token issuance unavailable")
		return
	}
	if _, err := s.ownerCredential(r); err == nil || s.hasOperatorCredential(r) {
		s.tokenActionError(w, r, http.StatusConflict, "an owner token already exists for this request")
		return
	}
	token, sum, prefix, err := createOwnerCredential()
	if err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token creation failed")
		return
	}
	ownerID, err := newOwnerID()
	if err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token creation failed")
		return
	}
	key, err := s.liveCfg().EncryptionKey()
	if err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token creation failed")
		return
	}
	sealed, err := secretbox.Seal(key, []byte(token))
	if err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token creation failed")
		return
	}
	if err := db.CreateOwnerWithPrimaryToken(ownerID, hex.EncodeToString(sum[:]), prefix, token[len(token)-4:], base64.StdEncoding.EncodeToString(sealed)); err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token creation failed")
		return
	}
	record, err := db.GetOwnerTokenByHashReadOnly(sum)
	if err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token creation failed")
		return
	}
	s.tokenAuditIssue(r, ownerID, prefix)
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.URL.Path, "/api/") {
		data := tokenSummary(record)
		data["owner_token"] = token
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "data": data})
		return
	}
	s.setOwnerTokenFlash(w, r, "owner_token_created")
	s.setOwnerCookie(w, r, token)
	if err := s.setTokenViewCookie(w, r, "primary"); err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token presentation unavailable")
		return
	}
	s.tokenViewRedirect(w, r, "primary")
}

func (s *Server) hasOperatorCredential(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	const prefix = "Bearer "
	authorization := r.Header.Get("Authorization")
	if !strings.HasPrefix(authorization, prefix) {
		return false
	}
	incoming := strings.TrimSpace(strings.TrimPrefix(authorization, prefix))
	if incoming == "" {
		return false
	}
	hash := sha256.Sum256([]byte(incoming))
	var zero [32]byte
	return s.operatorTokenHash != zero && subtle.ConstantTimeCompare(hash[:], s.operatorTokenHash[:]) == 1
}

func newOwnerID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value)
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:], nil
}

func (s *Server) handleOwnerTokenRevoke(w http.ResponseWriter, r *http.Request) {
	primary, db, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return
	}
	if primary.OwnerID == "system" {
		s.tokenActionError(w, r, http.StatusForbidden, "the system owner cannot be revoked")
		return
	}
	confirm := ""
	if strings.HasPrefix(r.URL.Path, "/api/") {
		var body struct {
			Confirm string `json:"confirm"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err == nil {
			confirm = body.Confirm
		}
	} else if err := r.ParseForm(); err == nil {
		confirm = r.PostFormValue("confirm")
	}
	if !hmac.Equal([]byte(confirm), []byte(primary.TokenSuffix)) || primary.TokenSuffix == "" {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeAPIError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", "errors.invalid_format")
		} else {
			s.renderErrorPage(w, r, http.StatusBadRequest, i18n.Translate(i18n.LangFromRequest(r), "errors.invalid_format"))
		}
		return
	}
	tokenCount, resourceCount, err := db.DeleteOwner(primary.OwnerID)
	if err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "owner revocation failed")
		return
	}
	s.tokenAuditOwnerDetails(r, primary.OwnerID, "token.revoked", map[string]any{
		"scope": "owner", "tokens": tokenCount, "resources": resourceCount,
		"source": requestTokenSource(r),
	})
	if csd := s.liveCfg().Web.Headers.ClearSiteData; csd.OnTokenRevocation {
		w.Header().Set("Clear-Site-Data", clearSiteDataValue(csd))
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": map[string]int64{"tokens": tokenCount, "resources": resourceCount}})
		return
	}
	s.setOwnerTokenFlash(w, r, "owner_token_revoked")
	for _, name := range []string{ownerCookieName, browsercookie.LegacyOwnerTokenName} {
		if name == "" {
			continue
		}
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.ownerCookieSecure(r), SameSite: http.SameSiteStrictMode})
	}
	s.clearTokenViewCookie(w, r)
	http.Redirect(w, r, s.tokenPagePath(r), http.StatusSeeOther)
}

func (s *Server) tokenAuditIssue(r *http.Request, ownerID, prefix string) {
	s.tokenAuditOwnerDetails(r, ownerID, "token.created", map[string]any{"kind": "primary", "token_prefix": prefix, "source": "issue"})
}

func (s *Server) tokenAuditOwnerDetails(r *http.Request, ownerID, event string, details map[string]any) {
	actor := s.ownerAuditActor(r, ownerID)
	s.auditLog(r, audit.Entry{Event: event, Category: "security", Severity: audit.SeverityInfo, Actor: actor, Result: audit.ResultSuccess, Target: &audit.Target{Type: "owner", ID: ownerID}, Details: details})
}

func requestTokenSource(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return "api"
	}
	return "web"
}

func (s *Server) setOwnerCookie(w http.ResponseWriter, r *http.Request, token string) {
	if httputil.IsHeadRequest(r) {
		return
	}
	maxAge := 365 * 24 * 60 * 60
	if age := s.liveCfg().Server.Tokens.CookieMaxAge; age != "" {
		if d, err := parseOwnerCookieAge(age); err == nil {
			maxAge = int(d.Seconds())
		}
	}
	http.SetCookie(w, &http.Cookie{Name: ownerCookieName, Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: s.ownerCookieSecure(r), SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: browsercookie.LegacyOwnerTokenName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.ownerCookieSecure(r), SameSite: http.SameSiteStrictMode})
}

func (s *Server) ownerCookieSecure(r *http.Request) bool {
	return s.i2pRequestB32(r) == ""
}

func (s *Server) ownerTokenCookies(r *http.Request) []*http.Cookie {
	cookies := browsercookie.OwnerTokenCookies(r)
	if s.ownerCookieMigrationActive() {
		return cookies
	}
	currentOnly := cookies[:0]
	for _, cookie := range cookies {
		if cookie.Name != browsercookie.LegacyOwnerTokenName {
			currentOnly = append(currentOnly, cookie)
		}
	}
	return currentOnly
}

func (s *Server) ownerCookieMigrationActive() bool {
	s.ownerCookieStateMu.Lock()
	if !s.ownerCookieStateLoaded {
		_ = s.loadOwnerCookieMigrationStateLocked()
	}
	s.ownerCookieStateMu.Unlock()
	return !s.ownerCookieLegacyUntil.IsZero() && time.Now().Before(s.ownerCookieLegacyUntil)
}

func (s *Server) loadOwnerCookieMigrationState() error {
	s.ownerCookieStateMu.Lock()
	defer s.ownerCookieStateMu.Unlock()
	return s.loadOwnerCookieMigrationStateLocked()
}

func (s *Server) loadOwnerCookieMigrationStateLocked() error {
	if browsercookie.LegacyOwnerTokenName == "" {
		s.ownerCookieStateLoaded = true
		return nil
	}
	stateDB, ok := s.db.(database.ServerStateDB)
	if !ok {
		return fmt.Errorf("persistent server state is unavailable")
	}
	const key = "owner_cookie_legacy_window"
	value, found, err := stateDB.GetServerState(key)
	if err != nil {
		return err
	}
	if !found {
		started := time.Now().UTC()
		window, _ := json.Marshal(map[string]string{"started_at": started.Format(time.RFC3339), "expires_at": started.Add(ownerCookieDuration(s.liveCfg())).Format(time.RFC3339)})
		if err := stateDB.PutServerStateIfAbsent(key, string(window)); err != nil {
			return err
		}
		value, found, err = stateDB.GetServerState(key)
		if err != nil {
			return err
		}
	}
	if !found {
		return fmt.Errorf("persistent migration deadline was not created")
	}
	var window struct {
		StartedAt time.Time `json:"started_at"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(value), &window); err != nil {
		return fmt.Errorf("decode migration deadline: %w", err)
	}
	if window.StartedAt.IsZero() || window.ExpiresAt.IsZero() || !window.ExpiresAt.After(window.StartedAt) {
		return fmt.Errorf("invalid persistent migration deadline")
	}
	s.ownerCookieLegacyUntil = window.ExpiresAt.UTC()
	s.ownerCookieStateLoaded = true
	return nil
}

func ownerCookieDuration(cfg *config.Config) time.Duration {
	if cfg != nil && cfg.Server.Tokens.CookieMaxAge != "" {
		if duration, err := parseOwnerCookieAge(cfg.Server.Tokens.CookieMaxAge); err == nil && duration > 0 {
			return duration
		}
	}
	return 365 * 24 * time.Hour
}

func parseOwnerCookieAge(value string) (time.Duration, error) {
	if strings.HasSuffix(value, "y") {
		n, err := time.ParseDuration(strings.TrimSuffix(value, "y") + "h")
		if err != nil {
			return 0, err
		}
		return n * 24 * 365, nil
	}
	if strings.HasSuffix(value, "d") {
		n, err := time.ParseDuration(strings.TrimSuffix(value, "d") + "h")
		if err != nil {
			return 0, err
		}
		return n * 24, nil
	}
	return time.ParseDuration(value)
}

func (s *Server) handleOwnerTokenRestore(w http.ResponseWriter, r *http.Request) {
	db, ok := s.ownerDB()
	if !ok {
		s.renderErrorPage(w, r, http.StatusServiceUnavailable, i18n.Translate(i18n.LangFromRequest(r), "errors.server_error"))
		return
	}
	value := strings.TrimSpace(r.FormValue("owner_token"))
	if value == "" {
		if s.ownerRestoreFailureLimited(w, r, value, true) {
			return
		}
		s.renderErrorPage(w, r, http.StatusBadRequest, i18n.Translate(i18n.LangFromRequest(r), "errors.token_invalid"))
		return
	}
	rec, err := s.ownerTokenRecordByHash(db, sha256.Sum256([]byte(value)), false)
	if err != nil || rec.Kind != "primary" {
		if s.ownerRestoreFailureLimited(w, r, value, err != nil) {
			return
		}
		s.renderErrorPage(w, r, http.StatusUnauthorized, i18n.Translate(i18n.LangFromRequest(r), "errors.token_invalid"))
		return
	}
	var current *database.APITokenRecord
	for _, cookie := range s.ownerTokenCookies(r) {
		candidate, lookupErr := s.ownerTokenRecordByHash(db, sha256.Sum256([]byte(cookie.Value)), true)
		if lookupErr == nil && candidate.Kind == "primary" {
			current = candidate
			break
		}
	}
	if current != nil && current.OwnerID != rec.OwnerID && current.OwnerID != "system" && rec.OwnerID != "system" {
		maxLinked := s.liveCfg().Server.Tokens.MaxLinked
		if maxLinked <= 0 {
			maxLinked = 25
		}
		linkedName := "Linked from this browser (" + time.Now().UTC().Format("2006-01-02") + ")"
		resourcesMoved, tokensMoved, mergeErr := db.MergeOwners(current.OwnerID, rec.OwnerID, linkedName, maxLinked)
		if mergeErr != nil {
			s.renderErrorPage(w, r, http.StatusConflict, i18n.Translate(i18n.LangFromRequest(r), "errors.conflict"))
			return
		}
		s.setOwnerCookie(w, r, value)
		w.Header().Set("Cache-Control", "no-store")
		s.tokenAuditOwnerDetails(r, rec.OwnerID, "token.merged", map[string]any{
			"source_owner_id": current.OwnerID, "target_owner_id": rec.OwnerID,
			"source_token_prefix": current.TokenPrefix, "target_token_prefix": rec.TokenPrefix,
			"resources_moved": resourcesMoved, "tokens_moved": tokensMoved,
		})
		returnTo := s.tokenPagePath(r) + "?merge_resources=" + strconv.FormatInt(resourcesMoved, 10) + "&merge_tokens=" + strconv.FormatInt(tokensMoved, 10)
		http.Redirect(w, r, returnTo, http.StatusSeeOther)
		return
	}
	s.setOwnerCookie(w, r, value)
	w.Header().Set("Cache-Control", "no-store")
	s.tokenAuditOwner(r, rec.OwnerID, "token.restored", "primary", rec.TokenPrefix)
	returnTo := s.tokenPagePath(r)
	if raw := strings.TrimSpace(r.FormValue("return_to")); raw != "" {
		if parsed, parseErr := url.Parse(raw); parseErr == nil && parsed.Host == "" && parsed.User == nil {
			if candidate, valid := safeRedirectPath(parsed); valid {
				returnTo = candidate
			}
		}
	}
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}

func (s *Server) handleOwnerTokenForget(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Clear-Site-Data", `"storage"`)
	for _, name := range []string{ownerCookieName, browsercookie.LegacyOwnerTokenName} {
		if name == "" {
			continue
		}
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.ownerCookieSecure(r), SameSite: http.SameSiteStrictMode})
	}
	s.clearTokenViewCookie(w, r)
	http.Redirect(w, r, s.tokenPagePath(r), http.StatusSeeOther)
}

// ownerRestoreFailureLimited counts only failed restore attempts, separately
// from the strict limiter that also bounds successful credential operations.
func (s *Server) ownerRestoreFailureLimited(w http.ResponseWriter, r *http.Request, token string, failedComparison bool) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	var retry time.Duration
	if s.restoreFailLimiter != nil {
		allowed, window := s.restoreFailLimiter.allowWithRetry("ip:" + ip + ":auth_failures")
		if !allowed {
			retry = window
			return s.renderOwnerRestoreRateLimit(w, r, retry)
		}
	}
	if !failedComparison {
		return false
	}
	sharedRetry, sharedLimited := s.recordSharedAuthFailure(token)
	if sharedRetry > retry {
		retry = sharedRetry
	}
	if !sharedLimited {
		return false
	}
	return s.renderOwnerRestoreRateLimit(w, r, retry)
}

func (s *Server) renderOwnerRestoreRateLimit(w http.ResponseWriter, r *http.Request, retry time.Duration) bool {
	if retry <= 0 {
		retry = 15 * time.Minute
	}
	seconds := int(retry.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	s.renderErrorPage(w, r, http.StatusTooManyRequests, i18n.Translate(i18n.LangFromRequest(r), "errors.rate_limited"))
	return true
}

func (s *Server) tokenAudit(r *http.Request, event, kind, prefix string) {
	rec, err := s.ownerCredential(r)
	ownerID := ""
	if err == nil {
		ownerID = rec.OwnerID
		if prefix == "" {
			prefix = rec.TokenPrefix
		}
	}
	s.tokenAuditOwner(r, ownerID, event, kind, prefix)
}

func (s *Server) tokenAuditOwner(r *http.Request, ownerID, event, kind, prefix string) {
	details := map[string]any{"kind": kind}
	if prefix != "" {
		details["token_prefix"] = prefix
	}
	actor := s.ownerAuditActor(r, ownerID)
	s.auditLog(r, audit.Entry{Event: event, Category: "security", Severity: audit.SeverityInfo, Actor: actor, Result: audit.ResultSuccess, Target: &audit.Target{Type: "owner", ID: ownerID}, Details: details})
}

func (s *Server) ownerAuditActor(r *http.Request, ownerID string) audit.Actor {
	if ownerID == "system" {
		if rec, err := s.ownerCredential(r); err == nil && rec.OwnerID == "system" && rec.TokenPrefix != "adm_" {
			return audit.Actor{Type: "operator:" + rec.TokenPrefix}
		}
		return audit.Actor{Type: "operator"}
	}
	if ownerID != "" {
		return audit.Actor{Type: "owner", ID: ownerID}
	}
	return audit.Actor{Type: "anonymous"}
}

func (s *Server) ownerTokenByID(db database.OwnerDB, ownerID, publicID string) (*database.APITokenRecord, error) {
	return db.GetOwnerTokenByPublicID(ownerID, publicID)
}

func (s *Server) linkedTokenCreateFields(r *http.Request) (string, string, string, bool, error) {
	name, scope, expiry := "", "read-write", ""
	scopeProvided := false
	if strings.HasPrefix(r.URL.Path, "/api/") {
		var body struct {
			Name      string `json:"name"`
			Scope     string `json:"scope"`
			Expires   string `json:"expires"`
			ExpiresOn string `json:"expires_on"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
			return "", "", "", false, err
		}
		name, expiry = body.Name, body.Expires
		if body.Scope != "" {
			scope = body.Scope
			scopeProvided = true
		}
		if body.Expires != "" && body.ExpiresOn != "" {
			return "", "", "", false, fmt.Errorf("expires and expires_on cannot both be set")
		}
		if body.Expires != "" && body.Expires != "never" && body.Expires != "7d" && body.Expires != "30d" && body.Expires != "90d" && body.Expires != "1y" {
			return "", "", "", false, fmt.Errorf("expires must be never, 7d, 30d, 90d, or 1y")
		}
		if body.ExpiresOn != "" {
			expiry = body.ExpiresOn
		}
	} else {
		name, expiry = r.FormValue("name"), r.FormValue("expires")
		if submittedScope := r.FormValue("scope"); submittedScope != "" {
			scope = submittedScope
			scopeProvided = true
		}
		if date := r.FormValue("expires_on"); date != "" {
			expiry = date
		}
	}
	if scope != "read" && scope != "read-write" {
		return "", "", "", false, fmt.Errorf("scope must be read or read-write")
	}
	name = strings.TrimSpace(name)
	return name, scope, expiry, scopeProvided, nil
}

func expiryFromChoice(choice string) (*time.Time, error) {
	now := time.Now().UTC()
	var t time.Time
	switch choice {
	case "", "never":
		return nil, nil
	case "7d":
		t = now.Add(7 * 24 * time.Hour)
	case "30d":
		t = now.Add(30 * 24 * time.Hour)
	case "90d":
		t = now.Add(90 * 24 * time.Hour)
	case "1y":
		t = now.AddDate(1, 0, 0)
	default:
		day, err := time.Parse("2006-01-02", choice)
		if err != nil {
			return nil, fmt.Errorf("invalid expiry")
		}
		if day.Before(now.Truncate(24 * time.Hour)) {
			return nil, fmt.Errorf("expiry date must be today or later in UTC")
		}
		t = day.AddDate(0, 0, 1)
	}
	if !t.After(now) {
		return nil, fmt.Errorf("expiry must be in the future")
	}
	return &t, nil
}

func (s *Server) handleLinkedTokenCreate(w http.ResponseWriter, r *http.Request) {
	primary, db, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return
	}
	name, scope, choice, _, err := s.linkedTokenCreateFields(r)
	if err != nil {
		s.tokenActionError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		s.tokenActionError(w, r, http.StatusBadRequest, "name must be 1 to 64 characters")
		return
	}
	if choice == "" {
		choice = "never"
	}
	expiry, err := expiryFromChoice(choice)
	if err != nil {
		s.tokenActionError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	tokens, err := db.ListOwnerTokens(primary.OwnerID)
	if err != nil {
		s.tokenActionError(w, r, 500, "token storage error")
		return
	}
	active := 0
	for _, token := range tokens {
		if token.Kind != "linked" {
			continue
		}
		if token.Name == name {
			s.tokenActionError(w, r, http.StatusConflict, "token name already exists")
			return
		}
		if token.RevokedAt == nil && (token.ExpiresAt == nil || token.ExpiresAt.After(time.Now())) {
			active++
		}
	}
	max := s.liveCfg().Server.Tokens.MaxLinked
	if max <= 0 {
		max = 25
	}
	if active >= max {
		s.tokenActionError(w, r, http.StatusConflict, "linked token limit reached")
		return
	}
	token, sum, prefix, err := createOwnerCredential()
	if err != nil {
		s.tokenActionError(w, r, 500, "token creation failed")
		return
	}
	key, err := s.liveCfg().EncryptionKey()
	if err != nil {
		s.tokenActionError(w, r, 500, "token creation failed")
		return
	}
	sealed, err := secretbox.Seal(key, []byte(token))
	if err != nil {
		s.tokenActionError(w, r, 500, "token creation failed")
		return
	}
	id, err := db.CreateLinkedTokenWithScope(primary.OwnerID, hex.EncodeToString(sum[:]), prefix, token[len(token)-4:], name, base64.StdEncoding.EncodeToString(sealed), scope, expiry, max)
	if err != nil {
		s.tokenActionError(w, r, http.StatusConflict, "token name already exists")
		return
	}
	record, err := db.GetOwnerTokenByID(primary.OwnerID, id)
	if err != nil {
		s.tokenActionError(w, r, http.StatusInternalServerError, "token storage error")
		return
	}
	s.tokenAudit(r, "token.created", "linked", prefix)
	s.setOwnerTokenFlash(w, r, "owner_token_created")
	result := tokenSummary(record)
	result["linked_token"] = token
	s.tokenActionSuccess(w, r, result)
}

func (s *Server) handleLinkedTokenReveal(w http.ResponseWriter, r *http.Request) {
	primary, db, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return
	}
	token, err := s.ownerTokenByID(db, primary.OwnerID, chi.URLParam(r, "id"))
	if err != nil || token.Kind != "linked" || token.RevokedAt != nil {
		s.tokenActionError(w, r, 404, "token not found")
		return
	}
	s.tokenAudit(r, "token.revealed", "linked", token.TokenPrefix)
	result := tokenSummary(token)
	if strings.HasPrefix(r.URL.Path, "/api/") {
		plain, err := s.decryptOwnerToken(token.TokenEnc)
		if err != nil {
			s.tokenActionError(w, r, 500, "token unavailable")
			return
		}
		result["linked_token"] = plain
	} else {
		if err := s.setTokenViewCookie(w, r, token.PublicID); err != nil {
			s.tokenActionError(w, r, http.StatusInternalServerError, "token reveal unavailable")
			return
		}
		s.tokenViewRedirect(w, r, token.PublicID)
		return
	}
	s.tokenActionSuccess(w, r, result)
}

func (s *Server) handleLinkedTokenRotate(w http.ResponseWriter, r *http.Request) {
	primary, db, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return
	}
	old, err := s.ownerTokenByID(db, primary.OwnerID, chi.URLParam(r, "id"))
	if err != nil || old.Kind != "linked" || old.RevokedAt != nil {
		s.tokenActionError(w, r, 404, "token not found")
		return
	}
	token, sum, prefix, err := createOwnerCredential()
	if err != nil {
		s.tokenActionError(w, r, 500, "token rotation failed")
		return
	}
	key, err := s.liveCfg().EncryptionKey()
	if err != nil {
		s.tokenActionError(w, r, 500, "token rotation failed")
		return
	}
	sealed, err := secretbox.Seal(key, []byte(token))
	if err != nil {
		s.tokenActionError(w, r, 500, "token rotation failed")
		return
	}
	if err := db.RotateOwnerToken(primary.OwnerID, old.ID, hex.EncodeToString(sum[:]), prefix, token[len(token)-4:], base64.StdEncoding.EncodeToString(sealed)); err != nil {
		s.tokenActionError(w, r, 500, "token rotation failed")
		return
	}
	s.tokenAuditOwner(r, primary.OwnerID, "token.rotated", "linked", prefix)
	s.setOwnerTokenFlash(w, r, "owner_token_rotated")
	w.Header().Set("Cache-Control", "no-store")
	old.TokenPrefix, old.TokenSuffix = prefix, token[len(token)-4:]
	result := tokenSummary(old)
	result["linked_token"] = token
	s.tokenActionSuccess(w, r, result)
}

func (s *Server) handleLinkedTokenUpdate(w http.ResponseWriter, r *http.Request) {
	primary, db, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return
	}
	name, scope, choice, scopeProvided, err := s.linkedTokenCreateFields(r)
	if err != nil {
		s.tokenActionError(w, r, 400, err.Error())
		return
	}
	old, err := s.ownerTokenByID(db, primary.OwnerID, chi.URLParam(r, "id"))
	if err != nil || old.Kind != "linked" {
		s.tokenActionError(w, r, 404, "token not found")
		return
	}
	if name == "" {
		name = old.Name
	}
	if scopeProvided && scope != old.Scope {
		s.tokenActionError(w, r, http.StatusBadRequest, "token scope cannot be changed")
		return
	}
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		s.tokenActionError(w, r, 400, "name must be 1 to 64 characters")
		return
	}
	tokens, err := db.ListOwnerTokens(primary.OwnerID)
	if err != nil {
		s.tokenActionError(w, r, 500, "token storage error")
		return
	}
	for _, token := range tokens {
		if token.ID != old.ID && token.Kind == "linked" && token.Name == name {
			s.tokenActionError(w, r, http.StatusConflict, "token name already exists")
			return
		}
	}
	expiry := old.ExpiresAt
	if choice != "" {
		expiry, err = expiryFromChoice(choice)
		if err != nil {
			s.tokenActionError(w, r, 400, err.Error())
			return
		}
	}
	max := s.liveCfg().Server.Tokens.MaxLinked
	if max <= 0 {
		max = 25
	}
	if err := db.UpdateOwnerToken(primary.OwnerID, old.ID, name, expiry, max); err != nil {
		s.tokenActionError(w, r, 404, "token not found")
		return
	}
	s.setOwnerTokenFlash(w, r, "owner_token_renamed")
	old.Name, old.ExpiresAt = name, expiry
	s.tokenActionSuccess(w, r, tokenSummary(old))
}

func (s *Server) handleLinkedTokenRevoke(w http.ResponseWriter, r *http.Request) {
	primary, db, ok := s.requirePrimaryOwner(w, r)
	if !ok {
		return
	}
	token, err := s.ownerTokenByID(db, primary.OwnerID, chi.URLParam(r, "id"))
	if err != nil || token.Kind != "linked" {
		s.tokenActionError(w, r, 404, "token not found")
		return
	}
	if err := db.RevokeOwnerToken(primary.OwnerID, token.ID); err != nil {
		s.tokenActionError(w, r, 404, "token not found")
		return
	}
	s.tokenAudit(r, "token.revoked", "linked", token.TokenPrefix)
	s.setOwnerTokenFlash(w, r, "owner_token_revoked")
	// Token revocation purges the browser's cache and storage (PART 11).
	if csd := s.liveCfg().Web.Headers.ClearSiteData; csd.OnTokenRevocation {
		w.Header().Set("Clear-Site-Data", clearSiteDataValue(csd))
	}
	s.tokenActionSuccess(w, r, map[string]any{"id": token.PublicID, "status": "revoked"})
}

func (s *Server) decryptOwnerToken(encoded string) (string, error) {
	key, err := s.liveCfg().EncryptionKey()
	if err != nil {
		return "", err
	}
	sealed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	plain, err := s.openAtRest(key, sealed)
	return string(plain), err
}

func (s *Server) setOwnerTokenFlash(w http.ResponseWriter, r *http.Request, key string) {
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		setFlash(w, r, key, s.cookieSecure(r))
	}
}

func (s *Server) tokenActionError(w http.ResponseWriter, r *http.Request, status int, message string) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		code := errorCodeForStatus(status)
		writeAPIError(w, r, status, code, apiErrorTranslationKey(code, message))
		return
	}
	code := errorCodeForStatus(status)
	s.renderErrorPage(w, r, status, i18n.Translate(i18n.LangFromRequest(r), apiErrorTranslationKey(code, message)))
}

func (s *Server) tokenActionSuccess(w http.ResponseWriter, r *http.Request, data any) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		status := http.StatusOK
		if strings.HasSuffix(r.URL.Path, "/server/preferences/tokens") {
			status = http.StatusCreated
		}
		writeJSON(w, status, map[string]any{"ok": true, "data": data})
		return
	}
	if values, ok := data.(map[string]any); ok {
		if _, yes := values["linked_token"].(string); yes {
			id, _ := values["id"].(string)
			if err := s.setTokenViewCookie(w, r, id); err != nil {
				s.tokenActionError(w, r, http.StatusInternalServerError, "token reveal unavailable")
				return
			}
			s.tokenViewRedirect(w, r, id)
			return
		}
	}
	http.Redirect(w, r, s.tokenPagePath(r), http.StatusSeeOther)
}

// ownerCookieMiddleware slides valid primary cookies and clears invalid or
// revoked values. API routes deliberately ignore cookie credentials.
func (s *Server) ownerCookieMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !httputil.IsHeadRequest(r) && !strings.HasPrefix(r.URL.Path, "/api/") {
			cookies := s.ownerTokenCookies(r)
			if !s.ownerCookieMigrationActive() {
				if legacy, err := r.Cookie(browsercookie.LegacyOwnerTokenName); err == nil && legacy.Value != "" {
					http.SetCookie(w, &http.Cookie{Name: browsercookie.LegacyOwnerTokenName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.ownerCookieSecure(r), SameSite: http.SameSiteStrictMode})
					filtered := r.Clone(r.Context())
					var retained []string
					for _, cookie := range r.Cookies() {
						if cookie.Name != browsercookie.LegacyOwnerTokenName {
							retained = append(retained, cookie.Name+"="+cookie.Value)
						}
					}
					if len(retained) == 0 {
						filtered.Header.Del("Cookie")
					} else {
						filtered.Header.Set("Cookie", strings.Join(retained, "; "))
					}
					r = filtered
				}
			}
			if len(cookies) > 0 {
				valid := false
				if db, ok := s.ownerDB(); ok {
					for _, c := range cookies {
						rec, lookupErr := s.ownerTokenRecordByHash(db, sha256.Sum256([]byte(c.Value)), httputil.IsHeadRequest(r))
						if lookupErr == nil && rec.Kind == "primary" {
							s.setOwnerCookie(w, r, c.Value)
							valid = true
							break
						}
					}
				}
				if !valid {
					for _, c := range cookies {
						http.SetCookie(w, &http.Cookie{Name: c.Name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.ownerCookieSecure(r), SameSite: http.SameSiteStrictMode})
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
