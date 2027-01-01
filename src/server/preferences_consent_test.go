package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/config"
)

// TestPreferenceCookiesRespectConsent verifies PART 16's first-visit wait,
// consent grant, and decline states, plus PART 11 privacy-signal overrides.
func TestPreferenceCookiesRespectConsent(t *testing.T) {
	cases := []struct {
		name          string
		consent       string
		privacyOptOut bool
		want          bool
	}{
		{"first visit waits for consent", "", false, false},
		{"preferences granted", `{"essential":true,"preferences":true,"analytics":false,"timestamp":1}`, false, true},
		{"preferences declined", `{"essential":true,"preferences":false,"analytics":false,"timestamp":1}`, false, false},
		{"privacy signal overrides consent", `{"essential":true,"preferences":true,"analytics":true,"timestamp":1}`, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newMinimalServer(config.DefaultConfig())
			r := httptest.NewRequest(http.MethodGet, "/pastes", nil)
			if tc.consent != "" {
				addConsentCookie(r, tc.consent)
			}
			if tc.privacyOptOut {
				r = r.WithContext(context.WithValue(r.Context(), privacyOptOutKey{}, true))
			}
			w := httptest.NewRecorder()
			s.setPreferenceCookie(w, r, "theme", "light")
			s.setPreferenceCookie(w, r, "lang", "fr")
			s.rememberPreference(w, r, prefKeySort, "views")
			got := len(w.Result().Cookies()) > 0
			if got != tc.want {
				t.Errorf("cookies written = %v (%v), want %v", got, w.Result().Cookies(), tc.want)
			}
			if tc.want && len(w.Result().Cookies()) != 3 {
				t.Errorf("cookies = %v, want theme, lang and sort", w.Result().Cookies())
			}
		})
	}
}

func TestPreferencesSetAPI_ConsentBlockedWritesAreIgnored(t *testing.T) {
	s := newCSRFServer()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences", strings.NewReader(`{"theme":"light"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.handlePreferencesSetAPI(rec, req)

	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("status=%d cookies=%v, want 200 with no preference cookies before consent", rec.Code, rec.Result().Cookies())
	}
	var out prefsAPIOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Data.Theme != "dark" || len(out.Data.Applied) != 0 || len(out.Data.Ignored) != 1 || out.Data.Ignored[0] != "theme" {
		t.Errorf("response state=%+v, want default theme, no applied values, theme ignored", out.Data)
	}
	if out.Data.ConsentRequired == nil || !*out.Data.ConsentRequired {
		t.Errorf("consent_required = %v, want true", out.Data.ConsentRequired)
	}
}

func TestPreferencesImport_ConsentBlockedValuesAreIgnored(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/sync/import?theme=light", nil)
	rec := httptest.NewRecorder()
	s.handlePreferencesImport(rec, req)
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("status=%d cookies=%v, want 200 with no preference cookies before consent", rec.Code, rec.Result().Cookies())
	}
	var out prefsAPIOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Data.Theme != "dark" || len(out.Data.Applied) != 0 || len(out.Data.Ignored) != 1 || out.Data.Ignored[0] != "theme" {
		t.Errorf("response state=%+v, want default theme, no applied values, theme ignored", out.Data)
	}
	if out.Data.ConsentRequired == nil || !*out.Data.ConsentRequired {
		t.Errorf("consent_required = %v, want true", out.Data.ConsentRequired)
	}
}

func TestPreferencesAPI_PrivacySignalDoesNotRequireConsentNotice(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences", strings.NewReader(`{"theme":"light"}`))
	req.Header.Set("Content-Type", "application/json")
	addConsentCookie(req, `{"essential":true,"preferences":true,"analytics":false,"timestamp":1}`)
	req = req.WithContext(context.WithValue(req.Context(), privacyOptOutKey{}, true))
	rec := httptest.NewRecorder()
	s.handlePreferencesSetAPI(rec, req)
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("status=%d cookies=%v, want 200 with privacy-blocked writes", rec.Code, rec.Result().Cookies())
	}
	var out prefsAPIOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Data.ConsentRequired != nil {
		t.Errorf("consent_required = %v, want absent because consent was granted", *out.Data.ConsentRequired)
	}
}

func TestPreferencesConsentRequiredWebRedirectAndNotice(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates

	tests := []struct {
		name string
		run  func(*httptest.ResponseRecorder)
	}{
		{
			name: "GET import",
			run: func(rec *httptest.ResponseRecorder) {
				req := httptest.NewRequest(http.MethodGet, "/server/preferences/sync/import?theme=light", nil)
				s.handlePreferencesImport(rec, req)
			},
		},
		{
			name: "POST sync",
			run: func(rec *httptest.ResponseRecorder) {
				req := httptest.NewRequest(http.MethodPost, "/server/preferences/sync", strings.NewReader("code=theme%3Dlight"))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				s.handlePreferencesSyncPost(rec, req)
			},
		},
		{
			name: "POST preferences decline",
			run: func(rec *httptest.ResponseRecorder) {
				req := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader("theme=light&consent_form=1&redirect=%2Fserver%2Fpreferences%2Fsync"))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				s.handlePreferencesSet(rec, req)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.run(rec)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status=%d, want 303", rec.Code)
			}
			location, err := url.Parse(rec.Header().Get("Location"))
			if err != nil || location.Query().Get("consent_required") != "1" {
				t.Fatalf("Location=%q, want consent_required=1", rec.Header().Get("Location"))
			}
			for _, cookie := range rec.Result().Cookies() {
				if cookie.Name == "theme" || strings.HasPrefix(cookie.Name, prefCookiePrefix) {
					t.Errorf("blocked preference cookie was written: %s", cookie.Name)
				}
			}
		})
	}

	req := httptest.NewRequest(http.MethodGet, "/server/preferences/sync?consent_required=1", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	s.handlePreferencesExport(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Preferences were not applied") || !strings.Contains(rec.Body.String(), `href="/server/preferences#preferences-privacy"`) {
		t.Errorf("sync page status=%d missing consent notice or cookie-toggle link", rec.Code)
	}
}

func TestPreferencesConsentChangesAreAudited(t *testing.T) {
	tests := []struct {
		name string
		form string
		want map[string]any
	}{
		{
			name: "consent form",
			form: "consent_form=1&consent_preferences=on",
			want: map[string]any{"essential": true, "preferences": true, "analytics": false},
		},
		{
			name: "reset",
			form: "action=reset",
			want: map[string]any{"essential": true, "preferences": false, "analytics": false},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			auditDir := t.TempDir()
			s := newMinimalServer(config.DefaultConfig())
			s.SetAuditWriter(audit.New(audit.Config{
				Enabled: true,
				Dir:     auditDir,
				Events:  audit.EventCategories{Security: true},
			}))

			req := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(tc.form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			s.handlePreferencesSet(rec, req)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
			}

			data, err := os.ReadFile(filepath.Join(auditDir, "audit.log"))
			if err != nil {
				t.Fatalf("read audit log: %v", err)
			}
			var event struct {
				Metadata struct {
					EventCode string `json:"event_code"`
				} `json:"metadata"`
				Unmapped struct {
					Details map[string]any `json:"details"`
				} `json:"unmapped"`
			}
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatalf("decode audit event: %v", err)
			}
			if event.Metadata.EventCode != "compliance.consent_updated" {
				t.Fatalf("event = %q, want compliance.consent_updated", event.Metadata.EventCode)
			}
			for key, want := range tc.want {
				if got := event.Unmapped.Details[key]; got != want {
					t.Errorf("details[%q] = %v, want %v", key, got, want)
				}
			}
			if timestamp, ok := event.Unmapped.Details["timestamp"].(float64); !ok || timestamp <= 0 {
				t.Errorf("details[timestamp] = %v, want positive Unix timestamp", event.Unmapped.Details["timestamp"])
			}
		})
	}
}

func TestConsentWithdrawalClearsOnlyWithdrawnPreferenceCookies(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Web.Headers.ClearSiteData.OnConsentWithdrawal = true
	s := newMinimalServer(cfg)
	for _, tc := range []struct {
		name string
		run  func(*httptest.ResponseRecorder, *http.Request)
	}{
		{
			name: "preferences page save",
			run: func(rec *httptest.ResponseRecorder, req *http.Request) {
				s.handlePreferencesSet(rec, req)
			},
		},
		{
			name: "consent banner decline",
			run: func(rec *httptest.ResponseRecorder, req *http.Request) {
				s.handleConsentSet(rec, req)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form := "consent_form=1"
			if tc.name == "consent banner decline" {
				form = "choice=decline"
			}
			req := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			for _, cookie := range []string{
				`cookie_consent=%7B%22essential%22:true,%22preferences%22:true,%22analytics%22:false,%22timestamp%22:1%7D`,
				"theme=light", "lang=fr", "cairnbin_pref_sort=name", "owner_token=keep",
			} {
				req.Header.Add("Cookie", cookie)
			}
			rec := httptest.NewRecorder()
			tc.run(rec, req)
			if got := rec.Header().Get("Clear-Site-Data"); got != `"cache", "storage"` {
				t.Errorf("Clear-Site-Data = %q, want cache and storage only", got)
			}
			deleted := map[string]bool{}
			for _, cookie := range rec.Result().Cookies() {
				if cookie.MaxAge < 0 {
					deleted[cookie.Name] = true
				}
				if cookie.Name == "owner_token" {
					t.Error("consent withdrawal must not clear owner_token")
				}
			}
			for _, name := range []string{"theme", "lang", "cairnbin_pref_sort"} {
				if !deleted[name] {
					t.Errorf("withdrawal did not expire %s", name)
				}
			}
		})
	}
}

func TestAnalyticsWithdrawalKeepsAcceptedPreferenceCookies(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Web.Headers.ClearSiteData.OnConsentWithdrawal = true
	cfg.Tracking = config.TrackingConfig{Type: "matomo", ID: "1", URL: "https://analytics.example.test"}
	s := newMinimalServer(cfg)
	req := httptest.NewRequest(http.MethodPost, "/server/consent", strings.NewReader("choice=save&consent_preferences=on"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "cookie_consent", Value: url.PathEscape(`{"essential":true,"preferences":true,"analytics":true,"timestamp":1}`)})
	req.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
	req.AddCookie(&http.Cookie{Name: "lang", Value: "fr"})
	req.AddCookie(&http.Cookie{Name: "cairnbin_pref_sort", Value: "name"})
	rec := httptest.NewRecorder()
	s.handleConsentSet(rec, req)
	if got := rec.Header().Get("Clear-Site-Data"); got != `"cache", "storage"` {
		t.Fatalf("Clear-Site-Data = %q, want cache and storage only", got)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.MaxAge == 0 && (cookie.Name == "theme" || cookie.Name == "lang" || cookie.Name == "cairnbin_pref_sort") {
			t.Errorf("analytics withdrawal expired still-consented cookie %q", cookie.Name)
		}
	}
}

func TestConsentSaveUsesPreferenceControlFieldNames(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Tracking = config.TrackingConfig{Type: "matomo", ID: "1", URL: "https://analytics.example.test"}
	s := newMinimalServer(cfg)
	req := httptest.NewRequest(http.MethodPost, "/server/consent", strings.NewReader("choice=save&consent_preferences=on&consent_analytics=on"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.handleConsentSet(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	var state consentState
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name != "cookie_consent" {
			continue
		}
		value, err := url.PathUnescape(cookie.Value)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(value), &state); err != nil {
			t.Fatal(err)
		}
	}
	if !state.Preferences || !state.Analytics {
		t.Fatalf("saved consent = %+v, want both categories enabled", state)
	}
}

func TestConsentPOSTUsesRenderedCSRFTokenAndNoStoreRedirect(t *testing.T) {
	s := New(&stubDB{}, config.DefaultConfig(), nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	s.csrfSecret = []byte("test-csrf-secret-key-for-unit-tests")

	pageRequest := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	pageRequest.Header.Set("Accept", "text/html")
	pageRequest.Header.Set("Sec-Fetch-Dest", "document")
	pageResponse := httptest.NewRecorder()
	s.router.ServeHTTP(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK {
		t.Fatalf("consent page status = %d, want 200", pageResponse.Code)
	}

	var csrfCookie *http.Cookie
	for _, cookie := range pageResponse.Result().Cookies() {
		if cookie.Name == s.liveCfg().Server.CSRF.CookieName {
			csrfCookie = cookie
			break
		}
	}
	if csrfCookie == nil || csrfCookie.Value == "" {
		t.Fatal("consent page did not set a CSRF cookie")
	}
	field := `name="csrf_token" value="` + csrfCookie.Value + `"`
	if !strings.Contains(pageResponse.Body.String(), field) {
		t.Fatal("consent form does not contain the CSRF cookie value")
	}

	form := url.Values{"choice": {"decline"}, "csrf_token": {csrfCookie.Value}}
	request := httptest.NewRequest(http.MethodPost, "/server/consent", strings.NewReader(form.Encode()))
	request.Header.Set("Accept", "text/html")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Referer", "http://example.com/server/about")
	request.AddCookie(csrfCookie)
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)

	if response.Code != http.StatusSeeOther {
		t.Fatalf("consent POST status = %d, want 303", response.Code)
	}
	if got := response.Header().Get("Location"); got != "/server/about" {
		t.Errorf("consent redirect = %q, want /server/about", got)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("consent redirect Cache-Control = %q, want no-store", got)
	}
	if response.Body.Len() != 0 {
		t.Errorf("consent redirect body length = %d, want 0", response.Body.Len())
	}
}

func TestConsentOfferFlagsIgnoreUnofferedChoices(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Privacy.Cookies.PreferencesEnabled = false
	cfg.Server.Privacy.Cookies.AnalyticsEnabled = false
	cfg.Tracking = config.TrackingConfig{Type: "matomo", ID: "1", URL: "https://analytics.example.test"}
	s := newMinimalServer(cfg)
	req := httptest.NewRequest(http.MethodPost, "/server/consent", strings.NewReader("choice=save&consent_preferences=on&consent_analytics=on"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.handleConsentSet(rec, req)
	var state consentState
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name != "cookie_consent" {
			continue
		}
		value, err := url.PathUnescape(cookie.Value)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(value), &state); err != nil {
			t.Fatal(err)
		}
	}
	if !state.Essential || state.Preferences || state.Analytics {
		t.Fatalf("saved consent = %+v, want essential only when optional categories are not offered", state)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	addConsentCookie(r, `{"essential":true,"analytics":true}`)
	if s.checkTrackingAllowed(r) {
		t.Error("tracking must remain disabled when analytics is not offered")
	}
}
