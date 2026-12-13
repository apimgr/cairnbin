package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/model"
)

type largeSitemapDB struct {
	*stubDB
	total int
}

type sitemapItemsDB struct {
	*stubDB
	items []model.PasteListItem
	paste *model.Paste
}

func (d *largeSitemapDB) GetPublicPastes(page, limit int) ([]model.PasteListItem, int, error) {
	return nil, d.total, nil
}

func (d *sitemapItemsDB) GetPublicPastes(page, limit int) ([]model.PasteListItem, int, error) {
	return d.items, len(d.items), nil
}

func (d *sitemapItemsDB) GetPasteByID(id string) (*model.Paste, error) {
	return d.paste, nil
}

func TestHandleSitemap_XML(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())

	r := httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	r.Host = "paste.example.com"
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("/sitemap.xml status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/xml") {
		t.Errorf("Content-Type = %q, want application/xml", ct)
	}
	body := w.Body.String()
	if !strings.Contains(body, "<urlset") {
		t.Errorf("body missing <urlset>: %s", body)
	}
	// Homepage present with priority 1.0.
	if !strings.Contains(body, "<priority>1.0</priority>") {
		t.Errorf("body missing homepage priority 1.0")
	}
	// A public page must be listed.
	if !strings.Contains(body, "/server/about") {
		t.Errorf("body missing /server/about")
	}
	// Never expose /api/* endpoints.
	if strings.Contains(body, "/api/") {
		t.Errorf("sitemap must not include /api/ endpoints: %s", body)
	}
	if strings.Contains(body, "<lastmod>") {
		t.Errorf("static sitemap pages must omit lastmod without a source timestamp: %s", body)
	}
}

func TestHandleSitemapUsesStoredPasteModificationTime(t *testing.T) {
	createdAt := time.Date(2025, time.January, 2, 3, 4, 5, 0, time.FixedZone("test", -5*60*60))
	updatedAt := time.Date(2025, time.February, 3, 4, 5, 6, 0, time.FixedZone("test", -5*60*60))
	db := &sitemapItemsDB{
		stubDB: &stubDB{},
		items:  []model.PasteListItem{{ID: "public01"}},
		paste:  &model.Paste{ID: "public01", Visibility: model.VisibilityPublic, CreatedAt: createdAt, UpdatedAt: updatedAt},
	}
	s := New(db, config.DefaultConfig(), nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("/sitemap.xml status = %d, want 200", w.Code)
	}
	if got := strings.Count(w.Body.String(), "<lastmod>"); got != 1 {
		t.Fatalf("lastmod count = %d, want one paste timestamp: %s", got, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "<lastmod>2025-02-03</lastmod>") {
		t.Fatalf("sitemap missing stored updated_at in UTC: %s", w.Body.String())
	}
}

func TestHandleSitemapBuildsIndexAndChildFiles(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.SEO.Sitemap.MaxURLs = 12
	db := &largeSitemapDB{stubDB: &stubDB{}, total: 3}
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "sitemapindex") || !strings.Contains(w.Body.String(), "/sitemap-2.xml") {
		t.Fatalf("unexpected sitemap index: status=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sitemap-2.xml", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "urlset") {
		t.Fatalf("child sitemap response=%d body=%s", w.Code, w.Body.String())
	}
}

func TestHandleSitemapHonorsRobotsDeny(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Web.Robots.Deny = []string{"/server"}
	s := New(&stubDB{}, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "/server/") {
		t.Fatalf("robots deny not applied to sitemap: %d %s", w.Code, w.Body.String())
	}
}

func TestHandleRobots_ReferencesSitemap(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())

	r := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	r.Host = "paste.example.com"
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("/robots.txt status = %d, want 200", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Sitemap: ") || !strings.Contains(w.Body.String(), "/sitemap.xml") {
		t.Errorf("robots.txt missing Sitemap reference: %s", w.Body.String())
	}
}

func TestHandleLLMs_WellKnownAndAlias(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())

	for _, path := range []string{"/.well-known/llms.txt", "/llms.txt"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Host = "paste.example.com"
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Errorf("%s Content-Type = %q, want text/plain", path, ct)
		}
		body := w.Body.String()
		for _, want := range []string{"## API", "Base URL:", "## Endpoints", "## Capabilities", "## Contact"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s body missing section %q", path, want)
			}
		}
		// Metrics endpoint is never advertised.
		if strings.Contains(body, "/metrics") {
			t.Errorf("%s must not advertise /metrics", path)
		}
	}
}

func TestHandleLLMs_DisabledAndCustomSections(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Web.LLMs.Enabled = false
	s := New(&stubDB{}, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	r := httptest.NewRequest(http.MethodGet, "/llms.txt", nil)
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled llms.txt status = %d, want 404", w.Code)
	}

	cfg = config.DefaultConfig()
	cfg.Web.LLMs.IncludeEndpoints = false
	cfg.Web.LLMs.CustomSections = []string{"## Extra\nHello"}
	s = New(&stubDB{}, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/llms.txt", nil))
	body := w.Body.String()
	if strings.Contains(body, "## Endpoints") || !strings.Contains(body, "## Extra\nHello") {
		t.Errorf("unexpected llms body: %s", body)
	}
}

func TestHandleLLMs_IncludeSchemas(t *testing.T) {
	for _, on := range []bool{false, true} {
		cfg := config.DefaultConfig()
		cfg.Web.LLMs.IncludeSchemas = on
		s := New(&stubDB{}, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/llms.txt", nil))
		if got := strings.Contains(w.Body.String(), "## Schemas"); got != on {
			t.Errorf("include_schemas=%v: Schemas section present=%v", on, got)
		}
		if on && !strings.Contains(w.Body.String(), `"visibility": string (public|unlisted)`) {
			t.Errorf("llms schema does not describe the accepted create visibility values: %s", w.Body.String())
		}
	}
}

func TestWellKnownNamespaceContract(t *testing.T) {
	s := New(&stubDB{}, config.DefaultConfig(), nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	s.csrfSecret = []byte("test-csrf-secret-key-for-unit-tests")
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/unknown-entry", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown entry status = %d, want 404", w.Code)
	}
	w = httptest.NewRecorder()
	request := requestWithValidCSRF(t, s, httptest.NewRequest(http.MethodPost, "/.well-known/unknown-entry", nil))
	s.router.ServeHTTP(w, request)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", w.Code)
	}
}

func TestHandleRobots_DeniedAIBot(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Web.Robots.AIBots.Bots = map[string]string{"GPTBot": "deny"}
	s := New(&stubDB{}, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
	if !strings.Contains(w.Body.String(), "User-agent: GPTBot\nDisallow: /\n") {
		t.Errorf("robots.txt missing GPTBot stanza: %s", w.Body.String())
	}
}
