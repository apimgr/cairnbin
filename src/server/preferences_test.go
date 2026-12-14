package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/config"
)

func addConsentCookie(r *http.Request, value string) {
	var state map[string]interface{}
	if json.Unmarshal([]byte(value), &state) == nil {
		if _, ok := state["timestamp"]; !ok {
			state["timestamp"] = int64(1)
		}
		if encoded, err := json.Marshal(state); err == nil {
			value = string(encoded)
		}
	}
	r.AddCookie(&http.Cookie{Name: "cookie_consent", Value: url.PathEscape(value)})
}

func TestPreferenceCookieReadMiddlewareUsesDefaultsAndPreservesCookies(t *testing.T) {
	cases := []struct {
		name      string
		configure func(*config.Config, *http.Request) *http.Request
	}{
		{name: "no consent"},
		{name: "declined consent", configure: func(_ *config.Config, r *http.Request) *http.Request {
			addConsentCookie(r, `{"essential":true,"preferences":false}`)
			return r
		}},
		{name: "category disabled", configure: func(cfg *config.Config, r *http.Request) *http.Request {
			cfg.Server.Privacy.Cookies.PreferencesEnabled = false
			addConsentCookie(r, `{"essential":true,"preferences":true}`)
			return r
		}},
		{name: "privacy opt out", configure: func(_ *config.Config, r *http.Request) *http.Request {
			addConsentCookie(r, `{"essential":true,"preferences":true}`)
			return r.WithContext(context.WithValue(r.Context(), privacyOptOutKey{}, true))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			applyI18nConfig(cfg)
			r := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/sync?lang=es", nil)
			r.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
			r.AddCookie(&http.Cookie{Name: i18n.CookieName(), Value: "fr"})
			r.AddCookie(&http.Cookie{Name: "cairnbin_pref_order", Value: "asc"})
			if tc.configure != nil {
				r = tc.configure(cfg, r)
			}
			s := newMinimalServer(cfg)
			applyI18nConfig(cfg)
			defer applyI18nConfig(config.DefaultConfig())
			var readTheme, readLang string
			var readPrefs map[string]string
			var raw []string
			handler := s.preferenceCookieReadMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, filtered *http.Request) {
				readTheme = s.themeFromRequest(filtered)
				readLang = i18n.LangFromRequest(filtered)
				readPrefs = appPreferencesFromRequest(filtered)
				raw = make([]string, 0)
				for _, cookie := range originalRequestCookies(filtered) {
					raw = append(raw, cookie.Name+"="+cookie.Value)
				}
			}))
			handler.ServeHTTP(httptest.NewRecorder(), r)
			if readTheme != cfg.Web.Theme {
				t.Errorf("theme = %q, want configured default %q", readTheme, cfg.Web.Theme)
			}
			if readLang != "es" {
				t.Errorf("language = %q, want request-scoped query language es", readLang)
			}
			if len(readPrefs) != 0 {
				t.Errorf("app preferences = %#v, want empty", readPrefs)
			}
			for _, want := range []string{"theme=light", "lang=fr", "cairnbin_pref_order=asc"} {
				found := false
				for _, cookie := range raw {
					if cookie == want {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("original cookies lost %q: %v", want, raw)
				}
			}
		})
	}
}

func TestPreferencesExportIgnoresUnconsentedCookies(t *testing.T) {
	cfg := config.DefaultConfig()
	applyI18nConfig(cfg)
	defer applyI18nConfig(config.DefaultConfig())
	s := newMinimalServer(cfg)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/sync?lang=es", nil)
	r.Header.Set("Accept", "application/json")
	r.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
	r.AddCookie(&http.Cookie{Name: i18n.CookieName(), Value: "fr"})
	r.AddCookie(&http.Cookie{Name: "cairnbin_pref_order", Value: "asc"})
	rec := httptest.NewRecorder()
	handler := s.preferenceCookieReadMiddleware(http.HandlerFunc(s.handlePreferencesExport))
	handler.ServeHTTP(rec, r)
	var response struct {
		Data struct {
			Theme string            `json:"theme"`
			Lang  string            `json:"lang"`
			Prefs map[string]string `json:"prefs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode export response: %v", err)
	}
	if response.Data.Theme != cfg.Web.Theme || response.Data.Lang != "es" || len(response.Data.Prefs) != 0 {
		t.Errorf("export state = theme:%q lang:%q prefs:%#v, want defaults with request language and no saved prefs", response.Data.Theme, response.Data.Lang, response.Data.Prefs)
	}
}

func TestFilteredPreferenceCookiesRemainAvailableForCleanup(t *testing.T) {
	t.Run("reset deletes hidden preference cookies", func(t *testing.T) {
		s := newMinimalServer(config.DefaultConfig())
		r := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader("action=reset"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
		r.AddCookie(&http.Cookie{Name: "lang", Value: "fr"})
		r.AddCookie(&http.Cookie{Name: "cairnbin_pref_order", Value: "asc"})
		rec := httptest.NewRecorder()
		handler := s.preferenceCookieReadMiddleware(http.HandlerFunc(s.handlePreferencesSet))
		handler.ServeHTTP(rec, r)
		deleted := map[string]bool{}
		for _, cookie := range rec.Result().Cookies() {
			if cookie.MaxAge < 0 {
				deleted[cookie.Name] = true
			}
		}
		for _, name := range []string{"theme", "lang", "cairnbin_pref_order"} {
			if !deleted[name] {
				t.Errorf("reset did not delete original %s cookie", name)
			}
		}
	})
	t.Run("decline expires hidden preference cookies", func(t *testing.T) {
		s := newMinimalServer(config.DefaultConfig())
		r := httptest.NewRequest(http.MethodPost, "/server/consent", strings.NewReader("choice=decline"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		addConsentCookie(r, `{"essential":true,"preferences":true}`)
		r.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
		r.AddCookie(&http.Cookie{Name: "lang", Value: "fr"})
		r.AddCookie(&http.Cookie{Name: "cairnbin_pref_order", Value: "asc"})
		r = r.WithContext(context.WithValue(r.Context(), privacyOptOutKey{}, true))
		rec := httptest.NewRecorder()
		handler := s.preferenceCookieReadMiddleware(http.HandlerFunc(s.handleConsentSet))
		handler.ServeHTTP(rec, r)
		deleted := map[string]bool{}
		for _, cookie := range rec.Result().Cookies() {
			if cookie.MaxAge < 0 {
				deleted[cookie.Name] = true
			}
		}
		for _, name := range []string{"theme", "lang", "cairnbin_pref_order"} {
			if !deleted[name] {
				t.Errorf("decline did not expire original %s cookie", name)
			}
		}
	})
}

// TestParseAppPref verifies the cairnbin_pref_{key} name/value allowlist
// (AI.md 23485/23501) accepts well-formed pairs and rejects everything else.
func TestParseAppPref(t *testing.T) {
	cases := []struct {
		name    string
		pname   string
		pvalue  string
		wantKey string
		wantOK  bool
	}{
		{"valid", "cairnbin_pref_view_mode", "compact", "view_mode", true},
		{"wrong prefix", "theme", "dark", "", false},
		{"unrelated cookie", "cairnbin_build", "1.0.0-abc123", "", false},
		{"empty key", "cairnbin_pref_", "x", "", false},
		{"uppercase key rejected", "cairnbin_pref_ViewMode", "x", "", false},
		{"key starting with digit rejected", "cairnbin_pref_1abc", "x", "", false},
		{"empty value rejected", "cairnbin_pref_view_mode", "", "", false},
		{"value with space rejected", "cairnbin_pref_view_mode", "a b", "", false},
		{"value with semicolon rejected", "cairnbin_pref_view_mode", "a;b", "", false},
		{"value too long rejected", "cairnbin_pref_view_mode", string(make([]byte, 65)), "", false},
		// Concrete keys carry a per-key enum, so a well-formed but
		// unsupported value is rejected here rather than reaching a handler
		// as a cookie the UI has no <option> to render back.
		{"sort enum accepts a real column", "cairnbin_pref_sort", "views", "sort", true},
		{"sort enum rejects unknown column", "cairnbin_pref_sort", "bogus", "", false},
		{"sort enum rejects SQL fragment", "cairnbin_pref_sort", "date;drop", "", false},
		{"order enum accepts desc", "cairnbin_pref_order", "desc", "order", true},
		{"order enum rejects sideways", "cairnbin_pref_order", "sideways", "", false},
		{"per_page enum accepts a listed size", "cairnbin_pref_per_page", "50", "per_page", true},
		{"per_page enum rejects unlisted size", "cairnbin_pref_per_page", "37", "", false},
		{"per_page enum rejects non-numeric", "cairnbin_pref_per_page", "lots", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key, value, ok := parseAppPref(tc.pname, tc.pvalue)
			if ok != tc.wantOK {
				t.Fatalf("parseAppPref(%q, %q) ok = %v, want %v", tc.pname, tc.pvalue, ok, tc.wantOK)
			}
			if ok && (key != tc.wantKey || value != tc.pvalue) {
				t.Fatalf("parseAppPref(%q, %q) = (%q, %q), want (%q, %q)", tc.pname, tc.pvalue, key, value, tc.wantKey, tc.pvalue)
			}
		})
	}
}

// TestAppPreferencesFromRequest verifies only cairnbin_pref_* cookies are
// surfaced, non-preference cookies (theme, cookie_consent, cairnbin_build)
// are excluded, and malformed values are dropped rather than applied.
func TestAppPreferencesFromRequest(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	req.AddCookie(&http.Cookie{Name: "theme", Value: "dark"})
	addConsentCookie(req, `{"essential":true}`)
	req.AddCookie(&http.Cookie{Name: "ccpa_opt_out", Value: "true"})
	req.AddCookie(&http.Cookie{Name: "cairnbin_build", Value: "1.0.0-abc123"})
	req.AddCookie(&http.Cookie{Name: "cairnbin_pref_view_mode", Value: "compact"})
	req.AddCookie(&http.Cookie{Name: "cairnbin_pref_bad value", Value: "x"})

	got := appPreferencesFromRequest(req)
	if len(got) != 1 {
		t.Fatalf("appPreferencesFromRequest() = %v, want exactly 1 entry", got)
	}
	if got["view_mode"] != "compact" {
		t.Fatalf("appPreferencesFromRequest()[\"view_mode\"] = %q, want %q", got["view_mode"], "compact")
	}
}

// TestPreferencesExportQuery verifies theme/lang always round-trip and every
// app-specific cairnbin_pref_* entry is appended in stable (sorted) order
// (AI.md 23507/23503).
func TestPreferencesExportQuery(t *testing.T) {
	got := preferencesExportQuery("dark", "fr", nil)
	want := "lang=fr&theme=dark"
	if got != want {
		t.Fatalf("preferencesExportQuery(nil) = %q, want %q", got, want)
	}

	got = preferencesExportQuery("dark", "fr", map[string]string{
		"view_mode": "compact",
		"per_page":  "50",
	})
	want = "cairnbin_pref_per_page=50&cairnbin_pref_view_mode=compact&lang=fr&theme=dark"
	if got != want {
		t.Fatalf("preferencesExportQuery(extra) = %q, want %q", got, want)
	}
}

// TestResolvedPref verifies the preferences page reports the value the
// recents list would actually use: the visitor's cookie when valid, the
// hard default when absent or invalid (AI.md 23485 — every app-specific
// pref needs a control with a definite current value).
func TestResolvedPref(t *testing.T) {
	cases := []struct {
		name    string
		cookies []*http.Cookie
		key     string
		want    string
	}{
		{"no cookie falls back to default", nil, prefKeySort, "date"},
		{"no cookie per_page default", nil, prefKeyPerPage, "20"},
		{"valid cookie wins", []*http.Cookie{
			{Name: prefCookiePrefix + prefKeySort, Value: "views"},
		}, prefKeySort, "views"},
		{"invalid value falls back to default", []*http.Cookie{
			{Name: prefCookiePrefix + prefKeyOrder, Value: "sideways"},
		}, prefKeyOrder, "desc"},
		{"one invalid key does not affect the others", []*http.Cookie{
			{Name: prefCookiePrefix + prefKeySort, Value: "bogus"},
			{Name: prefCookiePrefix + prefKeyPerPage, Value: "100"},
		}, prefKeyPerPage, "100"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
			for _, c := range tc.cookies {
				r.AddCookie(c)
			}
			if got := resolvedPref(r, tc.key); got != tc.want {
				t.Errorf("resolvedPref(%s) = %q, want %q", tc.key, got, tc.want)
			}
		})
	}
}

// TestRememberPreference verifies a query-param choice is persisted only when
// the read-side allowlist would accept it back. /pastes accepts a wider set of
// sort columns and page sizes than the recents list's <select> offers; a value
// outside the pref enums (e.g. "title", an alias of "name") is a valid one-shot
// query but must not become a saved preference, or the preferences page would
// show a default the visitor never chose (AI.md 23485 — the page's controls must
// agree with what the list actually does).
func TestRememberPreference(t *testing.T) {
	// A "" want means no cookie is expected at all.
	cases := []struct {
		name  string
		key   string
		value string
		want  string
	}{
		{"enum-legal sort is remembered", prefKeySort, "views", "views"},
		{"enum-legal per_page is remembered", prefKeyPerPage, "50", "50"},
		// "title" is a real publicPasteSortColumns entry, so /pastes honors it,
		// but no <option> on the preferences page renders it.
		{"sort alias with no option is not remembered", prefKeySort, "title", ""},
		{"id column has no option", prefKeySort, "id", ""},
		{"unlisted page size is not remembered", prefKeyPerPage, "37", ""},
		{"non-numeric page size is not remembered", prefKeyPerPage, "lots", ""},
		{"malformed value is not remembered", prefKeyOrder, "desc;drop", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newMinimalServer(config.DefaultConfig())
			r := httptest.NewRequest(http.MethodGet, "/pastes", nil)
			w := httptest.NewRecorder()
			addConsentCookie(r, `{"essential":true,"preferences":true}`)
			s.rememberPreference(w, r, tc.key, tc.value)

			name := prefCookiePrefix + tc.key
			got, ok := setCookiesOf(w)[name]
			if tc.want == "" {
				if ok {
					t.Errorf("cookie %s = %q, want no cookie set", name, got)
				}
				return
			}
			if !ok || got != tc.want {
				t.Errorf("cookie %s = %q (set=%v), want %q", name, got, ok, tc.want)
			}
			// Whatever was written must survive the read path unchanged.
			if _, _, valid := parseAppPref(name, got); !valid {
				t.Errorf("cookie %s = %q fails parseAppPref on read", name, got)
			}
		})
	}
}

// TestPreferencesPageRenders guards the page against render-time template
// errors. A missing FuncMap helper is NOT a parse-time error in text/template
// — it only fails when the node executes — so a broken template still passes
// every other test in this package and only shows up as a 500 in production.
// (This is exactly how `(slice "dark" "light" "auto")` shipped: `slice` is a
// text/template builtin for range-slicing, not a list-maker.)
func TestPreferencesPageRenders(t *testing.T) {
	s := &Server{cfg: config.DefaultConfig()}
	pages, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("buildTemplates: %v", err)
	}
	s.templates = pages

	r := httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	w := httptest.NewRecorder()
	s.renderTemplate(w, r, "preferences.html", s.preferencesPageData(r, "dark", "en"))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}

	// AI.md 23485: a control for every app-specific cairnbin_pref_* setting.
	// Each must post to the endpoint and render its current value as selected.
	body := w.Body.String()
	if got := strings.Count(body, `method="POST"`) + strings.Count(body, `method="post"`); got != 1 {
		t.Errorf("preferences page has %d POST forms, want only the page form", got)
	}
	if strings.Count(body, `action="/server/preferences"`) != 1 || strings.Contains(body, `class="theme-toggle theme-toggle-form"`) || strings.Contains(body, `/announcements/dismiss`) {
		t.Error("preferences page must keep theme controls in its single page form and omit the header theme form")
	}
	for _, want := range []string{
		`name="cairnbin_pref_sort"`,
		`name="cairnbin_pref_order"`,
		`name="cairnbin_pref_per_page"`,
		// No cookie was sent, so each control must render the hard default as
		// its selected option rather than leaving the first <option> selected
		// by accident.
		`<option value="date" selected>`,
		`<option value="desc" selected>`,
		`<option value="20" selected>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("preferences.html missing %q", want)
		}
	}
}

func TestPreferencesOwnerDefaultUsesSeparateAuthenticatedForm(t *testing.T) {
	s := &Server{cfg: config.DefaultConfig()}
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("buildTemplates: %v", err)
	}
	s.templates = templates
	r := httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	data := s.preferencesPageData(r, "dark", "en")
	data["HasOwnerPrimary"] = true
	data["OwnerDefaultVisibility"] = 1
	w := httptest.NewRecorder()
	s.renderTemplate(w, r, "preferences.html", data)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if got := strings.Count(body, `<form method="post"`); got != 2 {
		t.Fatalf("preferences page has %d forms, want separate owner and guest forms", got)
	}
	ownerSection := strings.Index(body, `aria-labelledby="preferences-visibility-default"`)
	guestMarker := strings.Index(body, `name="consent_form"`)
	if ownerSection < 0 || guestMarker < 0 || ownerSection > guestMarker {
		t.Fatal("owner default must be rendered before and outside the guest cookie-preferences form")
	}
	if !strings.Contains(body, `name="default_visibility"`) || !strings.Contains(body, `name="csrf_token"`) {
		t.Fatal("owner default form must include its field and CSRF token")
	}
}

func TestOwnerTokenRestoreLivesInsideSavedBrowserCard(t *testing.T) {
	s := &Server{cfg: config.DefaultConfig()}
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	r := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	data := map[string]interface{}{
		"HasOwnerPrimary":       true,
		"OwnerTokens":           []map[string]interface{}{},
		"OwnerLinkedTokenCount": 0,
		"OwnerResourceCount":    0,
		"ResourceLabelPlural":   "pastes",
		"CSRFToken":             "csrf-token",
	}
	w := httptest.NewRecorder()
	s.renderTemplate(w, r, "preferences_tokens.html", data)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	browser := strings.Index(body, `aria-labelledby="owner-browser-heading"`)
	revoke := strings.Index(body, `aria-labelledby="owner-revoke-heading"`)
	if browser < 0 || revoke < 0 || browser > revoke {
		t.Fatal("saved-token page is missing the This browser section")
	}
	browserSection := body[browser:revoke]
	for _, want := range []string{
		`<summary>Use an existing token</summary>`,
		`name="owner_token" type="password"`,
		"linked to the token you paste; nothing is deleted",
	} {
		if !strings.Contains(browserSection, want) {
			t.Errorf("This browser section missing restore content %q", want)
		}
	}
	if strings.Contains(body, `aria-labelledby="owner-restore-heading"`) {
		t.Fatal("saved-token page must not render a separate Restore card")
	}
}

func TestOwnerVisibilityDefaultPreferencesPersistAndReset(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	ownerCookie := &http.Cookie{Name: ownerCookieName, Value: primary}
	ownerDB, ok := s.ownerDB()
	if !ok {
		t.Fatal("server does not expose owner-token storage")
	}

	preferencesRequest := httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	preferencesRequest.AddCookie(ownerCookie)
	data := s.preferencesPageData(preferencesRequest, "dark", "en")
	if data["HasOwnerPrimary"] != true || data["OwnerDefaultVisibility"] != 0 {
		t.Fatalf("owner visibility preference data = %#v, want primary owner and public default", data)
	}

	form := url.Values{
		"default_visibility": {"1"},
		"redirect":           {"/server/preferences"},
	}
	post := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.Header.Set("Referer", "https://example.test/server/preferences")
	post.AddCookie(ownerCookie)
	rec := httptest.NewRecorder()
	s.handlePreferencesSet(rec, post)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save status = %d, want 303", rec.Code)
	}
	primaryRecord, err := ownerDB.GetOwnerTokenByHash(sha256.Sum256([]byte(primary)))
	if err != nil {
		t.Fatalf("resolve primary owner: %v", err)
	}
	if got, err := ownerDB.GetOwnerDefaultVisibility(primaryRecord.OwnerID); err != nil || got != 1 {
		t.Fatalf("saved default = %d, err %v; want unlisted (1)", got, err)
	}

	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	createRequest := httptest.NewRequest(http.MethodGet, "/create", nil)
	createRequest.AddCookie(ownerCookie)
	createRec := httptest.NewRecorder()
	s.handleCreatePage(createRec, createRequest)
	if createRec.Code != http.StatusOK || !strings.Contains(createRec.Body.String(), `<option value="1" selected>`) {
		t.Fatalf("create page did not select the persisted unlisted default: status=%d", createRec.Code)
	}

	resetForm := url.Values{"action": {"reset"}, "redirect": {"/server/preferences"}}
	reset := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(resetForm.Encode()))
	reset.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reset.AddCookie(ownerCookie)
	resetRec := httptest.NewRecorder()
	s.handlePreferencesSet(resetRec, reset)
	if resetRec.Code != http.StatusSeeOther {
		t.Fatalf("reset status = %d, want 303", resetRec.Code)
	}
	if got, err := ownerDB.GetOwnerDefaultVisibility(primaryRecord.OwnerID); err != nil || got != 0 {
		t.Fatalf("reset default = %d, err %v; want public (0)", got, err)
	}
}

func postPrefsAPI(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	s := newCSRFServer()
	fullConfig := config.DefaultConfig()
	fullConfig.Server.CSRF = s.cfg.Server.CSRF
	s.cfg = fullConfig
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	addConsentCookie(req, `{"essential":true,"preferences":true}`)
	rec := httptest.NewRecorder()
	s.handlePreferencesSetAPI(rec, req)
	return rec
}

type prefsAPIOut struct {
	OK   bool `json:"ok"`
	Data struct {
		Theme           string            `json:"theme"`
		Lang            string            `json:"lang"`
		URL             string            `json:"url"`
		Code            string            `json:"code"`
		Prefs           map[string]string `json:"prefs"`
		Applied         []string          `json:"applied"`
		Ignored         []string          `json:"ignored"`
		ConsentRequired *bool             `json:"consent_required"`
	} `json:"data"`
}

// TestPreferencesSetAPI_AppliesValidFields verifies a partial update sets the
// matching cookies and reports applied/ignored as name arrays.
func TestPreferencesSetAPI_AppliesValidFields(t *testing.T) {
	rec := postPrefsAPI(t, `{"theme":"light","lang":"es","cairnbin_pref_sort":"name","cairnbin_pref_order":"bogus","cookie_consent":"x"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	cookies := setCookiesOf(rec)
	if cookies["theme"] != "light" || cookies["lang"] != "es" || cookies[prefCookiePrefix+"sort"] != "name" {
		t.Errorf("cookies = %v, want theme=light lang=es sort=name", cookies)
	}
	if _, set := cookies[prefCookiePrefix+"order"]; set {
		t.Error("invalid pref value must not be stored")
	}
	var out prefsAPIOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.OK || out.Data.Theme != "light" || out.Data.Lang != "es" || out.Data.Prefs["sort"] != "name" {
		t.Errorf("state = %+v", out.Data)
	}
	if out.Data.ConsentRequired != nil {
		t.Errorf("consent_required = %v, want absent when writes are allowed", *out.Data.ConsentRequired)
	}
	if strings.Join(out.Data.Applied, ",") != "cairnbin_pref_sort,lang,theme" {
		t.Errorf("applied = %v", out.Data.Applied)
	}
	if strings.Join(out.Data.Ignored, ",") != "cairnbin_pref_order,cookie_consent" {
		t.Errorf("ignored = %v", out.Data.Ignored)
	}
}

func TestPreferencesSetAPI_IgnoresImportCode(t *testing.T) {
	rec := postPrefsAPI(t, `{"theme":"light","code":"theme=dark"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var out prefsAPIOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Data.Theme != "light" || len(out.Data.Ignored) != 0 {
		t.Errorf("save response = %+v, want direct theme and no ignored code", out.Data)
	}
}

// TestPreferencesSetAPI_ValidationFailed verifies 400 VALIDATION_FAILED only
// when nothing supplied was valid, and 400 BAD_REQUEST for malformed JSON.
func TestPreferencesSetAPI_ValidationFailed(t *testing.T) {
	rec := postPrefsAPI(t, `{"theme":"neon","lang":"xx"}`)
	if rec.Code != http.StatusBadRequest || len(rec.Result().Cookies()) != 0 {
		t.Errorf("status=%d cookies=%d, want 400 with no cookies", rec.Code, len(rec.Result().Cookies()))
	}
	if !strings.Contains(rec.Body.String(), "VALIDATION_FAILED") {
		t.Errorf("body = %s, want VALIDATION_FAILED", rec.Body.String())
	}
	if rec := postPrefsAPI(t, `{bad`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad JSON status = %d, want 400", rec.Code)
	}
}

func importPrefs(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	s := newMinimalServer(config.DefaultConfig())
	req := httptest.NewRequest(http.MethodGet, target, nil)
	addConsentCookie(req, `{"essential":true,"preferences":true}`)
	rec := httptest.NewRecorder()
	s.handlePreferencesImport(rec, req)
	return rec
}

// TestPreferencesImport_CodeForms verifies a pasted full URL, plain query
// string, padded and unpadded base64url all import, and that direct
// parameters override code values key by key.
func TestPreferencesImport_CodeForms(t *testing.T) {
	query := "cairnbin_pref_sort=name&lang=fr&theme=light"
	unpadded := base64.RawURLEncoding.EncodeToString([]byte(query))
	padded := base64.URLEncoding.EncodeToString([]byte(query))
	for name, code := range map[string]string{
		"unpadded": unpadded,
		"padded":   padded,
		"plain":    query,
		"fullurl":  "https://h.example/server/preferences/sync/import?" + query,
	} {
		rec := importPrefs(t, "/server/preferences/sync/import?code="+url.QueryEscape(code))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%s: status = %d, want 303", name, rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Body.Len() != 0 {
			t.Errorf("%s: want no-store and empty body", name)
		}
		c := setCookiesOf(rec)
		if c["theme"] != "light" || c["lang"] != "fr" || c[prefCookiePrefix+"sort"] != "name" {
			t.Errorf("%s: cookies = %v", name, c)
		}
	}
	rec := importPrefs(t, "/server/preferences/sync/import?theme=dark&code="+unpadded)
	if c := setCookiesOf(rec); c["theme"] != "dark" || c["lang"] != "fr" {
		t.Errorf("direct param must win over code: %v", c)
	}
}

// TestPreferencesImport_InvalidAndExcluded verifies invalid values and
// excluded names are dropped (still 303), never removing existing cookies.
func TestPreferencesImport_InvalidAndExcluded(t *testing.T) {
	rec := importPrefs(t, "/server/preferences/sync/import?theme=neon&lang=xx&cookie_consent=x&cairnbin_build=1&cairnbin_pref_sort=bogus")
	if rec.Code != http.StatusSeeOther || len(rec.Result().Cookies()) != 0 {
		t.Errorf("status=%d cookies=%v, want 303 and no cookies", rec.Code, rec.Result().Cookies())
	}
	rec = importPrefs(t, "/server/preferences/sync/import?lang=FR-CA")
	if c := setCookiesOf(rec); c["lang"] != "fr" {
		t.Errorf("regional tag must fall back to base: %v", c)
	}
	_, _, ignored := validateGuestPrefs(url.Values{"token": {"secret"}})
	if len(ignored) != 1 || ignored[0] != "token" {
		t.Errorf("token parameter ignored list = %v, want token", ignored)
	}
	long := strings.Repeat("a", prefMaxCodeLen+1)
	rec = importPrefs(t, "/server/preferences/sync/import?code="+long)
	if len(rec.Result().Cookies()) != 0 {
		t.Error("oversized code must be ignored")
	}
}

// TestPreferencesImport_APIResponse verifies the API mirror answers 200 JSON
// with applied/ignored arrays and no redirect.
func TestPreferencesImport_APIResponse(t *testing.T) {
	rec := importPrefs(t, "/api/v1/server/preferences/sync/import?lang=fr&cookie_consent=x")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var out prefsAPIOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Lang != "fr" || len(out.Data.Applied) != 1 || out.Data.Applied[0] != "lang" ||
		len(out.Data.Ignored) != 1 || out.Data.Ignored[0] != "cookie_consent" || out.Data.Prefs == nil {
		t.Errorf("data = %+v", out.Data)
	}
}

// TestPrefRedirectDest verifies the redirect target rules.
func TestPrefRedirectDest(t *testing.T) {
	cases := []struct {
		name, redirect, referer, want string
	}{
		{"relative redirect", "/pastes?x=1", "", "/pastes?x=1"},
		{"protocol-relative rejected", "//evil.example", "", "/"},
		{"backslash rejected", "/\\evil", "", "/"},
		{"absolute rejected", "https://evil.example/", "", "/"},
		{"crlf rejected", "/a\r\nSet-Cookie: x=1", "", "/"},
		{"import path falls through", "/server/preferences/sync/import?x=1", "http://h.example/about", "/about"},
		{"sync save path falls through", "/server/preferences/sync", "http://h.example/about", "/about"},
		{"same-origin referer", "", "http://h.example/about?a=1", "/about?a=1"},
		{"foreign referer", "", "http://evil.example/about", "/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://h.example/server/preferences/sync/import", nil)
			if tc.referer != "" {
				r.Header.Set("Referer", tc.referer)
			}
			if got := newMinimalServer(config.DefaultConfig()).prefRedirectDest(r, tc.redirect, "/"); got != tc.want {
				t.Errorf("prefRedirectDest = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPreferencesCookieAttributes verifies rule 8 behind a TLS-terminating
// proxy: Secure follows the forwarded scheme and Max-Age is fixed.
func TestPreferencesCookieAttributes(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/server/preferences/sync/import?theme=dark", nil)
	addConsentCookie(req, `{"essential":true,"preferences":true}`)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	newMinimalServer(config.DefaultConfig()).handlePreferencesImport(rec, req)
	cs := rec.Result().Cookies()
	if len(cs) != 1 || !cs[0].Secure || cs[0].MaxAge != 31536000 || !cs[0].HttpOnly || cs[0].Path != "/" || cs[0].Domain != "" {
		t.Errorf("cookie attributes = %+v", cs)
	}
}

// TestPreferencesExportRoundTrip verifies export -> import yields identical
// cookies and the code decodes to the canonical query.
func TestPreferencesExportRoundTrip(t *testing.T) {
	q := preferencesExportQuery("light", "fr", map[string]string{"sort": "name"})
	code := base64.RawURLEncoding.EncodeToString([]byte(q))
	rec := importPrefs(t, "/server/preferences/sync/import?code="+code)
	c := setCookiesOf(rec)
	if c["theme"] != "light" || c["lang"] != "fr" || c[prefCookiePrefix+"sort"] != "name" || len(c) != 3 {
		t.Errorf("round trip cookies = %v", c)
	}
}

func TestPreferencesWebSaveAlwaysRedirectsAndIgnoresSyncCode(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	form := url.Values{"theme": {"light"}, "lang": {"en"}, "consent_form": {"1"}, "consent_preferences": {"1"}}
	form.Set("code", base64.RawURLEncoding.EncodeToString([]byte("theme=dark&lang=fr")))
	req := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "test"})
	rec := httptest.NewRecorder()
	s.handlePreferencesSet(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	cookies := setCookiesOf(rec)
	if cookies["theme"] != "light" || cookies[i18n.CookieName()] != "en" {
		t.Errorf("save must use form values and ignore sync code: %v", cookies)
	}

	empty := httptest.NewRecorder()
	s.handlePreferencesSet(empty, httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader("")))
	if empty.Code != http.StatusSeeOther {
		t.Errorf("empty save status = %d, want 303", empty.Code)
	}
}

func TestPreferencesSyncPostImportsCodeAndUsesSafeRedirect(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	form := url.Values{
		"code":       {base64.RawURLEncoding.EncodeToString([]byte("theme=light&lang=fr&cairnbin_pref_sort=name"))},
		"redirect":   {"/pastes?sort=name"},
		"csrf_token": {"test"},
	}
	req := httptest.NewRequest(http.MethodPost, "/server/preferences/sync", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	addConsentCookie(req, `{"essential":true,"preferences":true}`)
	rec := httptest.NewRecorder()
	s.handlePreferencesSyncPost(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/pastes?sort=name" || rec.Header().Get("Cache-Control") != "no-store" || rec.Body.Len() != 0 {
		t.Fatalf("sync response = status %d, location %q, cache %q, body %q", rec.Code, rec.Header().Get("Location"), rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	cookies := setCookiesOf(rec)
	if cookies["theme"] != "light" || cookies[i18n.CookieName()] != "fr" || cookies[prefCookiePrefix+"sort"] != "name" {
		t.Errorf("sync import cookies = %v", cookies)
	}
}

func TestPreferencesSyncExportUsesCanonicalImportURL(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	req := httptest.NewRequest(http.MethodGet, "http://example.test/server/preferences/sync", nil)
	req.Header.Set("Accept", "application/json")
	req.AddCookie(&http.Cookie{Name: "theme", Value: "dark"})
	rec := httptest.NewRecorder()
	s.handlePreferencesExport(rec, req)
	var out prefsAPIOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || !strings.HasPrefix(out.Data.URL, "http://example.test/server/preferences/sync/import?") || out.Data.Code == "" {
		t.Fatalf("sync export response = status %d, data %+v", rec.Code, out.Data)
	}
}

func TestPreferencesResetExpiresAppCookiesOnly(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	req := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader("action=reset"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, cookie := range []string{"theme=dark", "lang=fr", "cairnbin_pref_sort=name", "cookie_consent=x", "ccpa_opt_out=true", "cairnbin_build=old", "dismissed_announcements=x", "flash=x", "csrf_token=keep", "session=keep", "owner_token=keep"} {
		req.Header.Add("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	s.handlePreferencesSet(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Clear-Site-Data") != `"storage"` {
		t.Fatalf("reset response status=%d Clear-Site-Data=%q", rec.Code, rec.Header().Get("Clear-Site-Data"))
	}
	deleted := map[string]bool{}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.MaxAge < 0 {
			deleted[cookie.Name] = true
		}
	}
	for _, name := range []string{"theme", "lang", "cairnbin_pref_sort", "cookie_consent", "ccpa_opt_out", "cairnbin_build", "dismissed_announcements", "flash", tokenViewCookieName} {
		if !deleted[name] {
			t.Errorf("reset did not expire %s", name)
		}
	}
	for _, name := range []string{"csrf_token", "session", "owner_token"} {
		if deleted[name] {
			t.Errorf("reset expired credential cookie %s", name)
		}
	}
}
