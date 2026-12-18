package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/common/browsercookie"
	"github.com/apimgr/cairnbin/src/common/httputil"
	"github.com/apimgr/cairnbin/src/common/secretbox"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/model"
)

func ownerTokenTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	base := filepath.Join(os.TempDir(), "apimgr")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "cairnbin-owner-tokens-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	db, err := database.NewDatabase("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.DefaultConfig()
	cfg.Server.Security.EncryptionKey = strings.Repeat("1", 64)
	primary := "own_test-primary-token-value-000000000000"
	hash := sha256.Sum256([]byte(primary))
	key, err := cfg.EncryptionKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secretbox.Seal(key, []byte(primary))
	if err != nil {
		t.Fatal(err)
	}
	ownerDB := db.(database.OwnerDB)
	if err := ownerDB.CreateOwnerWithPrimaryToken("owner-test", fmt.Sprintf("%x", hash[:]), primary[:12], primary[len(primary)-4:], base64.StdEncoding.EncodeToString(sealed)); err != nil {
		t.Fatal(err)
	}
	s := newMinimalServer(cfg)
	s.db = db
	return s, primary
}

func TestOwnerTokenRestoreMergesCurrentOwnerIntoPastedOwner(t *testing.T) {
	s, currentPrimary := ownerTokenTestServer(t)
	ownerDB := s.db.(database.OwnerDB)
	targetPrimary, targetHash, targetPrefix, err := createOwnerCredential()
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.liveCfg().EncryptionKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secretbox.Seal(key, []byte(targetPrimary))
	if err != nil {
		t.Fatal(err)
	}
	if err := ownerDB.CreateOwnerWithPrimaryToken("owner-target", hex.EncodeToString(targetHash[:]), targetPrefix, targetPrimary[len(targetPrimary)-4:], base64.StdEncoding.EncodeToString(sealed)); err != nil {
		t.Fatal(err)
	}
	paste := &model.Paste{ID: "merge-paste", OwnerID: "owner-test", Title: "merge", Content: "body", Language: "text", Visibility: model.VisibilityPublic}
	if err := s.db.CreatePaste(paste); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"owner_token": {targetPrimary}}
	request := httptest.NewRequest(http.MethodPost, "/server/preferences/token/restore", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(&http.Cookie{Name: ownerCookieName, Value: currentPrimary})
	response := httptest.NewRecorder()
	s.handleOwnerTokenRestore(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("restore status = %d, want 303: %s", response.Code, response.Body.String())
	}
	location := response.Header().Get("Location")
	if !strings.Contains(location, "merge_resources=1") || !strings.Contains(location, "merge_tokens=1") {
		t.Fatalf("merge redirect = %q, want moved resource and token counts", location)
	}
	oldHash := sha256.Sum256([]byte(currentPrimary))
	mergedToken, err := ownerDB.GetOwnerTokenByHashReadOnly(oldHash)
	if err != nil || mergedToken.OwnerID != "owner-target" || mergedToken.Kind != "linked" || mergedToken.Scope != "read-write" {
		t.Fatalf("previous primary token after merge = %#v, %v", mergedToken, err)
	}
	movedPaste, err := s.db.GetPasteByID(paste.ID)
	if err != nil || movedPaste.OwnerID != "owner-target" {
		t.Fatalf("paste owner after merge = %#v, %v", movedPaste, err)
	}
	var targetCookie bool
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == ownerCookieName && cookie.Value == targetPrimary {
			targetCookie = true
		}
	}
	if !targetCookie {
		t.Fatal("restore did not replace the browser owner token with the target token")
	}
}

func TestOwnerTokenRestoreOperatorReplacesCookieWithoutMerging(t *testing.T) {
	s, currentPrimary := ownerTokenTestServer(t)
	operatorToken := "adm_" + strings.Repeat("1", 32)
	s.cfg.Server.Token = operatorToken
	s.operatorTokenHash = sha256.Sum256([]byte(operatorToken))
	form := url.Values{"owner_token": {operatorToken}}
	request := httptest.NewRequest(http.MethodPost, "/server/preferences/token/restore", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(&http.Cookie{Name: ownerCookieName, Value: currentPrimary})
	response := httptest.NewRecorder()
	s.handleOwnerTokenRestore(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("restore status = %d, want 303: %s", response.Code, response.Body.String())
	}
	var operatorCookie bool
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == ownerCookieName && cookie.Value == operatorToken {
			operatorCookie = true
		}
	}
	if !operatorCookie {
		t.Fatal("restoring the operator token did not replace the owner cookie")
	}
	ownerDB := s.db.(database.OwnerDB)
	current, err := ownerDB.GetOwnerTokenByHashReadOnly(sha256.Sum256([]byte(currentPrimary)))
	if err != nil || current.OwnerID != "owner-test" || current.Kind != "primary" {
		t.Fatalf("existing owner token changed after operator restore: %#v, %v", current, err)
	}
	linked, err := ownerDB.ListOwnerTokens("system")
	if err != nil || len(linked) != 0 {
		t.Fatalf("operator restore merged an owner into system: %#v, %v", linked, err)
	}

	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	pageRequest := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	pageRequest.AddCookie(&http.Cookie{Name: ownerCookieName, Value: operatorToken})
	page := httptest.NewRecorder()
	s.handleOwnerTokensPage(page, pageRequest)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "adm_...1111") {
		t.Fatalf("system token page status=%d or masked token missing", page.Code)
	}
	apiRequest := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/tokens", nil)
	apiRequest.Header.Set("Authorization", "Bearer "+operatorToken)
	apiResponse := httptest.NewRecorder()
	s.handleOwnerTokensAPI(apiResponse, apiRequest)
	apiBody := apiResponse.Body.String()
	var apiEnvelope struct {
		Data struct {
			Primary map[string]any `json:"primary"`
		} `json:"data"`
	}
	if err := json.Unmarshal(apiResponse.Body.Bytes(), &apiEnvelope); err != nil {
		t.Fatalf("decode system token API response: %v", err)
	}
	masked, _ := apiEnvelope.Data.Primary["token_masked"].(string)
	hasMask := masked == "adm_...1111"
	leaksOperatorToken := strings.Contains(apiBody, operatorToken)
	if apiResponse.Code != http.StatusOK || !hasMask || leaksOperatorToken {
		t.Fatalf("system token API status=%d masked=%q leaks_operator_token=%t", apiResponse.Code, masked, leaksOperatorToken)
	}
	for _, forbidden := range []string{
		`action="/server/preferences/token/reveal"`,
		`action="/server/preferences/token/rotate"`,
		`action="/server/preferences/token/revoke"`,
	} {
		if strings.Contains(page.Body.String(), forbidden) {
			t.Errorf("system token page offers forbidden primary action %q", forbidden)
		}
	}
}

func TestSystemOwnerCanCreateLinkedTokenForModeration(t *testing.T) {
	s, _ := ownerTokenTestServer(t)
	operatorToken := "adm_" + strings.Repeat("2", 32)
	s.cfg.Server.Token = operatorToken
	s.operatorTokenHash = sha256.Sum256([]byte(operatorToken))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences/tokens", strings.NewReader(`{"name":"moderation","scope":"read-write"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+operatorToken)
	response := httptest.NewRecorder()
	s.handleLinkedTokenCreate(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("linked-token creation status = %d: %s", response.Code, response.Body.String())
	}
	var body struct {
		Data struct {
			Token string `json:"linked_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode linked-token response: %v", err)
	}
	if body.Data.Token == "" {
		t.Fatal("linked-token response omitted its one-time token")
	}
	linked, err := s.db.(database.OwnerDB).GetOwnerTokenByHashReadOnly(sha256.Sum256([]byte(body.Data.Token)))
	if err != nil || linked.OwnerID != "system" || linked.Kind != "linked" || linked.Scope != "read-write" {
		t.Fatalf("created moderation token = %#v, %v", linked, err)
	}
}

func TestOwnerCookieSecureOnI2P(t *testing.T) {
	cfg := config.DefaultConfig()
	s := newMinimalServer(cfg)
	s.i2pHostname = "abc123.b32.i2p"
	for _, tc := range []struct {
		host string
		want bool
	}{{host: "abc123.b32.i2p", want: false}, {host: "example.com", want: true}} {
		r := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/", nil)
		w := httptest.NewRecorder()
		s.setOwnerCookie(w, r, "own_test")
		var found bool
		for _, cookie := range w.Result().Cookies() {
			if cookie.Name == ownerCookieName {
				found = true
				if cookie.Secure != tc.want || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
					t.Errorf("owner cookie for %s = Secure:%t HttpOnly:%t SameSite:%d", tc.host, cookie.Secure, cookie.HttpOnly, cookie.SameSite)
				}
			}
		}
		if !found {
			t.Errorf("owner cookie was not set for %s", tc.host)
		}
	}
}

func TestLinkedTokenAPIUsesOpaqueIDAndReturnsCanonicalShape(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences/tokens", strings.NewReader(`{"name":"automation","expires_on":""}`))
	req.Header.Set("Authorization", "Bearer "+primary)
	rec := httptest.NewRecorder()
	s.handleLinkedTokenCreate(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	id, _ := envelope.Data["id"].(string)
	raw, _ := envelope.Data["linked_token"].(string)
	if len(id) != 36 || id[8] != '-' || id[14] != '4' || (id[19] != '8' && id[19] != '9' && id[19] != 'a' && id[19] != 'b') {
		t.Errorf("public token ID=%q, want UUID v4", id)
	}
	if !strings.HasPrefix(raw, "own_") || envelope.Data["token_masked"] == "" || envelope.Data["kind"] != "linked" {
		t.Errorf("linked token response has wrong fields: %#v", envelope.Data)
	}
	for _, key := range []string{"created_at", "last_used_at", "expires_at", "status"} {
		if _, ok := envelope.Data[key]; !ok {
			t.Errorf("linked token response omitted %q", key)
		}
	}
	listed := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/tokens", nil)
	listReq.Header.Set("Authorization", "Bearer "+primary)
	s.handleOwnerTokensAPI(listed, listReq)
	if strings.Contains(listed.Body.String(), raw) || !strings.Contains(listed.Body.String(), id) {
		t.Errorf("token list leaked the raw credential or omitted its ID: %s", listed.Body.String())
	}
}

func TestLinkedTokenAPIRejectsDateInExpiresField(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences/tokens", strings.NewReader(`{"name":"automation","expires":"2030-01-01"}`))
	req.Header.Set("Authorization", "Bearer "+primary)
	rec := httptest.NewRecorder()
	s.handleLinkedTokenCreate(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expires date status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
}

func TestReadScopeBlocksAPIMutations(t *testing.T) {
	s, _ := ownerTokenTestServer(t)
	readToken := "own_read-scope-token-value-000000"
	hash := sha256.Sum256([]byte(readToken))
	ownerDB := s.db.(database.OwnerDB)
	if _, err := ownerDB.CreateLinkedTokenWithScope("owner-test", hex.EncodeToString(hash[:]), readToken[:12], readToken[len(readToken)-4:], "read-only", "", "read", nil, 25); err != nil {
		t.Fatalf("create read token: %v", err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, tc := range []struct {
		method string
		want   int
	}{{http.MethodGet, http.StatusNoContent}, {http.MethodPost, http.StatusForbidden}, {http.MethodDelete, http.StatusForbidden}} {
		req := httptest.NewRequest(tc.method, "/api/v1/pastes", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+readToken)
		rec := httptest.NewRecorder()
		s.authMiddleware(next).ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s status=%d, want %d", tc.method, rec.Code, tc.want)
		}
		if tc.want == http.StatusForbidden && rec.Header().Get("WWW-Authenticate") != `Bearer error="insufficient_scope"` {
			t.Errorf("%s WWW-Authenticate=%q", tc.method, rec.Header().Get("WWW-Authenticate"))
		}
	}
	preferences := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences", strings.NewReader(`{"theme":"dark"}`))
	preferences.Header.Set("Authorization", "Bearer "+readToken)
	preferencesResponse := httptest.NewRecorder()
	s.authMiddleware(next).ServeHTTP(preferencesResponse, preferences)
	if preferencesResponse.Code != http.StatusNoContent {
		t.Fatalf("read token preferences write status=%d, want public preferences route to pass through", preferencesResponse.Code)
	}
	issue := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences/tokens/primary", nil)
	issue.Header.Set("Authorization", "Bearer "+readToken)
	issueResponse := httptest.NewRecorder()
	s.authMiddleware(http.HandlerFunc(s.handleOwnerTokenCreate)).ServeHTTP(issueResponse, issue)
	if issueResponse.Code != http.StatusConflict {
		t.Fatalf("read token primary-issue status=%d body=%s, want 409", issueResponse.Code, issueResponse.Body.String())
	}
}

func TestOwnerTokenRevealUsesOneUseViewCookie(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	post := httptest.NewRequest(http.MethodPost, "/server/preferences/token/reveal", nil)
	post.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	rec := httptest.NewRecorder()
	s.handleOwnerTokenRevealWeb(rec, post)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/server/preferences/tokens#primary" {
		t.Fatalf("reveal response status=%d location=%q, want 303 to primary", rec.Code, rec.Header().Get("Location"))
	}
	var viewCookie *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == tokenViewCookieName {
			viewCookie = cookie
		}
	}
	if viewCookie == nil {
		t.Fatal("reveal did not set a token view cookie")
	}
	card, nonce, expiresAt, signed := s.verifyTokenViewCookie(viewCookie.Value)
	if !signed || card != "primary" || nonce == "" || viewCookie.Path != "/server/preferences/tokens" || viewCookie.MaxAge != 60 || !viewCookie.HttpOnly || !viewCookie.Secure || viewCookie.SameSite != http.SameSiteStrictMode || !expiresAt.After(time.Now()) {
		t.Fatalf("view cookie=%#v, want secure one-use primary cookie", viewCookie)
	}

	get := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	get.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	get.AddCookie(viewCookie)
	if cookie, err := get.Cookie(tokenViewCookieName); err != nil || cookie.Value != viewCookie.Value {
		t.Fatalf("GET token view cookie=%#v err=%v", cookie, err)
	}
	owner, ownerDB, ownerOK := s.requireOwnerForPage(get)
	if !ownerOK {
		t.Fatal("test owner cookie did not resolve")
	}
	record, err := ownerDB.GetOwnerTokenByID(owner.OwnerID, owner.ID)
	if err != nil || record.Kind != "primary" || record.TokenEnc == "" {
		t.Fatalf("primary token record=%#v err=%v", record, err)
	}
	decrypted, err := s.decryptOwnerToken(record.TokenEnc)
	if err != nil || decrypted != primary {
		t.Fatalf("primary token decrypt=%q err=%v", decrypted, err)
	}
	viewData := map[string]interface{}{}
	page := httptest.NewRecorder()
	s.consumeTokenView(page, get, viewData)
	if viewData["RevealedOwnerToken"] != primary || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("consumed token view data=%#v cache=%q", viewData, page.Header().Get("Cache-Control"))
	}
	cleared := false
	for _, cookie := range page.Result().Cookies() {
		if cookie.Name == tokenViewCookieName && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("token view cookie was not cleared after consumption")
	}
	replayData := map[string]interface{}{}
	replay := httptest.NewRecorder()
	replayRequest := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	replayRequest.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	replayRequest.AddCookie(viewCookie)
	s.consumeTokenView(replay, replayRequest, replayData)
	if _, ok := replayData["RevealedOwnerToken"]; ok {
		t.Fatal("one-use token view cookie disclosed the token a second time")
	}

	reloadData := map[string]interface{}{}
	reload := httptest.NewRecorder()
	reloadRequest := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	reloadRequest.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	s.consumeTokenView(reload, reloadRequest, reloadData)
	if _, ok := reloadData["RevealedOwnerToken"]; ok {
		t.Fatal("token page reload disclosed the primary token without a view cookie")
	}
}

func TestHeadDoesNotConsumeOwnerTokenRevealCookie(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	req := httptest.NewRequest(http.MethodHead, "/server/preferences/tokens", nil)
	req = req.WithContext(httputil.WithHeadRequest(req.Context()))
	req.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	viewCookie, _, _, err := s.createTokenViewCookie("primary")
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: tokenViewCookieName, Value: viewCookie})
	rec := httptest.NewRecorder()
	data := map[string]interface{}{}
	s.consumeTokenView(rec, req, data)
	if _, revealed := data["RevealedOwnerToken"]; revealed {
		t.Fatal("HEAD revealed the owner token")
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("HEAD consumed a one-use cookie: %#v", rec.Result().Cookies())
	}
}

func TestForgetOwnerTokenClearsBrowserCredentials(t *testing.T) {
	s, _ := ownerTokenTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/server/preferences/token/forget", strings.NewReader("return_to=%2Fserver%2Fpreferences%2Ftokens"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.handleOwnerTokenForget(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/server/preferences/tokens" {
		t.Fatalf("forget response=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
	if got := rec.Header().Get("Clear-Site-Data"); got != `"storage"` {
		t.Fatalf("Clear-Site-Data = %q, want %q", got, `"storage"`)
	}
	cleared := map[string]string{}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.MaxAge < 0 {
			cleared[cookie.Name] = cookie.Path
		}
	}
	if cleared[ownerCookieName] != "/" || cleared[browsercookie.LegacyOwnerTokenName] != "/" || cleared[tokenViewCookieName] != "/server/preferences/tokens" {
		t.Fatalf("forget response did not clear all owner credentials: %#v", rec.Result().Cookies())
	}

	rootReturn := httptest.NewRequest(http.MethodPost, "/server/preferences/token/forget", strings.NewReader("return_to=%2F"))
	rootReturn.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rootResponse := httptest.NewRecorder()
	s.handleOwnerTokenForget(rootResponse, rootReturn)
	if got := rootResponse.Header().Get("Location"); got != "/server/preferences/tokens" {
		t.Fatalf("forget redirect with return_to=/ = %q, want /server/preferences/tokens", got)
	}
}

func TestPrimaryTokenRevocationUsesConfiguredClearSiteData(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	s.cfg.Web.Headers.ClearSiteData.OnTokenRevocation = true
	s.cfg.Web.Headers.ClearSiteData.ExecutionContexts = true
	req := httptest.NewRequest(http.MethodPost, "/server/preferences/token/revoke", strings.NewReader("confirm=0000"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	rec := httptest.NewRecorder()
	s.handleOwnerTokenRevoke(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("revoke response status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if got, want := rec.Header().Get("Clear-Site-Data"), `"cache", "storage", "executionContexts"`; got != want {
		t.Fatalf("Clear-Site-Data = %q, want %q", got, want)
	}
}

func TestOwnerCookieMiddlewareMigratesLegacyPrimaryCookie(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	s.ownerCookieLegacyUntil = time.Now().Add(time.Hour)
	s.ownerCookieStateLoaded = true
	request := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	request.AddCookie(&http.Cookie{Name: browsercookie.LegacyOwnerTokenName, Value: primary})
	recorder := httptest.NewRecorder()
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	s.ownerCookieMiddleware(next).ServeHTTP(recorder, request)
	var migrated, clearedLegacy bool
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == browsercookie.OwnerTokenName && cookie.Value == primary && cookie.MaxAge > 0 && cookie.HttpOnly && cookie.Secure {
			migrated = true
		}
		if cookie.Name == browsercookie.LegacyOwnerTokenName && cookie.MaxAge < 0 {
			clearedLegacy = true
		}
	}
	if !migrated || !clearedLegacy {
		t.Fatalf("legacy cookie migration did not set current and clear legacy cookie: %#v", recorder.Result().Cookies())
	}
}

func TestOwnerCookieMigrationExpiresAfterConfiguredMaxAge(t *testing.T) {
	s, _ := ownerTokenTestServer(t)
	s.ownerCookieLegacyUntil = time.Now().Add(-time.Second)
	s.ownerCookieStateLoaded = true
	request := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	request.AddCookie(&http.Cookie{Name: browsercookie.LegacyOwnerTokenName, Value: "legacy"})
	if cookies := s.ownerTokenCookies(request); len(cookies) != 0 {
		t.Fatalf("legacy cookie remained accepted after the migration window: %#v", cookies)
	}
	recorder := httptest.NewRecorder()
	s.ownerCookieMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie(browsercookie.LegacyOwnerTokenName); err == nil {
			t.Error("expired legacy cookie reached the handler")
		}
	})).ServeHTTP(recorder, request)
	cleared := false
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == browsercookie.LegacyOwnerTokenName && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("expired legacy cookie was not cleared")
	}
}

func TestExpiryDateUsesFollowingUTCmidnight(t *testing.T) {
	date := time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")
	got, err := expiryFromChoice(date)
	if err != nil {
		t.Fatal(err)
	}
	day, err := time.Parse("2006-01-02", date)
	if err != nil {
		t.Fatal(err)
	}
	want := day.AddDate(0, 0, 1)
	if got == nil || !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("expiry=%v, want %v UTC", got, want)
	}
}

func TestTokenViewCookieSurvivesCookieKeyRotationGrace(t *testing.T) {
	s, _ := ownerTokenTestServer(t)
	cookie, _, _, err := s.createTokenViewCookie("primary")
	if err != nil {
		t.Fatalf("create token view cookie: %v", err)
	}
	rotator, ok := s.db.(interface {
		RotateCookieSigningKeyIfDue(time.Time, time.Duration, time.Duration) (bool, error)
	})
	if !ok {
		t.Fatal("database does not support cookie key rotation")
	}
	now := time.Now().UTC()
	rotated, err := rotator.RotateCookieSigningKeyIfDue(now, -time.Hour, 7*24*time.Hour)
	if err != nil || !rotated {
		t.Fatalf("rotate cookie signing key: rotated=%t err=%v", rotated, err)
	}
	if _, _, _, ok := s.verifyTokenViewCookie(cookie); !ok {
		t.Fatal("token view cookie signed by the previous key was rejected during grace")
	}
}

func TestOwnerTokenRevealRespectsBaseURLPrefix(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	s.cfg.Server.BaseURL = "/mounted"

	post := httptest.NewRequest(http.MethodPost, "/server/preferences/token/reveal", nil)
	post.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	response := httptest.NewRecorder()
	s.handleOwnerTokenRevealWeb(response, post)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/mounted/server/preferences/tokens#primary" {
		t.Fatalf("reveal response status=%d location=%q, want mounted token page", response.Code, response.Header().Get("Location"))
	}

	var viewCookie *http.Cookie
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == tokenViewCookieName {
			viewCookie = cookie
		}
	}
	if viewCookie == nil || viewCookie.Path != "/mounted/server/preferences/tokens" {
		t.Fatalf("token view cookie=%#v, want mounted token page path", viewCookie)
	}

	get := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	get.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	get.AddCookie(viewCookie)
	page := httptest.NewRecorder()
	data := map[string]interface{}{}
	s.consumeTokenView(page, get, data)
	if data["RevealedOwnerToken"] != primary {
		t.Fatalf("mounted token page did not consume reveal cookie: %#v", data)
	}
	cleared := false
	for _, cookie := range page.Result().Cookies() {
		if cookie.Name == tokenViewCookieName && cookie.MaxAge < 0 && cookie.Path == viewCookie.Path {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("mounted token view cookie was not cleared at its original path: %#v", page.Result().Cookies())
	}
}
