package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/config"
)

func homepageURL(value string) *string {
	return &value
}

func TestHomepageEndpointsShareLocalizedModel(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	apiRequest := httptest.NewRequest(http.MethodGet, "/api/v1/homepage?lang=es", nil)
	apiResponse := httptest.NewRecorder()
	s.handleHomepageAPI(apiResponse, apiRequest)
	if apiResponse.Code != http.StatusOK {
		t.Fatalf("homepage API status = %d, want %d", apiResponse.Code, http.StatusOK)
	}

	rootRequest := httptest.NewRequest(http.MethodGet, "/?lang=es", nil)
	rootRequest.Header.Set("Accept", "application/json")
	rootResponse := httptest.NewRecorder()
	s.handleHome(rootResponse, rootRequest)
	if rootResponse.Code != http.StatusOK {
		t.Fatalf("homepage root status = %d, want %d", rootResponse.Code, http.StatusOK)
	}

	var apiBody, rootBody map[string]interface{}
	if err := json.Unmarshal(apiResponse.Body.Bytes(), &apiBody); err != nil {
		t.Fatalf("decode homepage API response: %v", err)
	}
	if err := json.Unmarshal(rootResponse.Body.Bytes(), &rootBody); err != nil {
		t.Fatalf("decode homepage root response: %v", err)
	}
	if !reflect.DeepEqual(apiBody, rootBody) {
		t.Fatalf("homepage models differ: API=%#v root=%#v", apiBody, rootBody)
	}
	data, ok := apiBody["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("homepage data = %#v, want an object", apiBody["data"])
	}
	if data["title"] == "Paste Sharing" {
		t.Fatal("Spanish homepage title remained English")
	}
}

func TestHomepageFeatureItemSerializesNullURL(t *testing.T) {
	body, err := json.Marshal(homepageItem{ID: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"url":null`) {
		t.Fatalf("feature item URL = %s, want JSON null", body)
	}
}

func TestHomepageUsesMainPageHook(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	s.handleHome(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("homepage status = %d, want %d", w.Code, http.StatusOK)
	}
	body := w.Body.String()
	if got := strings.Count(body, `<meta name="description"`); got != 1 {
		t.Errorf("homepage has %d meta description tags, want exactly one", got)
	}
	mainStart := strings.Index(body, `<main id="main-content" class="site-main page-home">`)
	if mainStart < 0 {
		t.Fatal("homepage main element is missing the page-home hook")
	}
	if strings.Contains(body, `<div class="container stack page-home">`) {
		t.Fatal("page-home hook must not be on the inner container")
	}
	mainEnd := strings.Index(body[mainStart:], "</main>")
	if mainEnd < 0 {
		t.Fatal("homepage main element is not closed")
	}
	main := body[mainStart : mainStart+mainEnd]
	if got := strings.Count(main, `<div class="container stack">`); got != 1 {
		t.Errorf("homepage has %d containers matching the exact homepage markup, want 1", got)
	}
	homepage, err := s.resolveHomepage(r)
	if err != nil {
		t.Fatalf("resolve homepage: %v", err)
	}
	if got := strings.Count(main, `<section class="stack" id="homepage-section-`); got != len(homepage.Sections) {
		t.Errorf("homepage section count = %d, want declared count %d", got, len(homepage.Sections))
	}
	if strings.Contains(main, `class="section-card`) {
		t.Error("homepage sections must not use server-page cards")
	}
	wantItems := 0
	for _, section := range homepage.Sections {
		wantItems += len(section.Items)
	}
	if got := strings.Count(main, `class="hub-link"`); got != wantItems {
		t.Errorf("homepage item link count = %d, want declared item count %d", got, wantItems)
	}
	if strings.Count(main, `<header class="page-header page-header--hero text-center stack">`) != 1 || strings.Count(main, `<h1 class="page-title">`) != 1 {
		t.Fatal("homepage must render one centered hero page header with one page-title heading")
	}
	if !strings.Contains(main, `<div class="cluster">`) {
		t.Fatal("homepage actions must use the shared centered cluster")
	}
	css, err := staticFS.ReadFile("static/css/components.css")
	if err != nil {
		t.Fatalf("read shared component stylesheet: %v", err)
	}
	common, err := staticFS.ReadFile("static/css/common.css")
	if err != nil {
		t.Fatalf("read shared utility stylesheet: %v", err)
	}
	if !strings.Contains(string(common), `.text-center { text-align: center; --cluster-justify: center; }`) ||
		!strings.Contains(string(css), `justify-content: var(--cluster-justify, flex-start);`) {
		t.Fatal("homepage actions are not centered through shared .text-center and .cluster rules")
	}
	if !strings.Contains(string(css), `justify-items: center;`) ||
		!strings.Contains(string(css), `align-items: center;`) ||
		!strings.Contains(string(css), `.page-header--hero .page-lead { margin-inline: auto; text-align: center; }`) {
		t.Fatal("homepage hero title, lead block, and actions must stay centered at every viewport width")
	}
	if strings.Contains(string(css), ":where(.page-header.text-center) > .cluster") {
		t.Fatal("homepage action centering must not use a page-specific selector")
	}
	if !strings.Contains(main, `<a class="btn btn-primary btn-lg" href="/create">`) || !strings.Contains(main, `<a class="btn btn-secondary btn-lg" href="/recent">`) {
		t.Fatal("homepage actions do not match the declared primary and secondary actions")
	}
	for _, forbidden := range []string{"hero-stats", "15+", "100%", "No Tracking", "Tor Support", "Quick Start"} {
		if strings.Contains(main, forbidden) {
			t.Errorf("homepage contains content outside its declared data: %q", forbidden)
		}
	}
}

func TestHomepageSectionsUseHomepageMarkup(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	data := map[string]interface{}{
		"SiteTitle": "Cairnbin",
		"Homepage": homepageData{
			Title:       "Paste Sharing",
			Description: "Share code snippets and files.",
			Sections: []homepageSection{{
				ID:    "formats",
				Title: "Supported formats",
				Items: []homepageItem{
					{ID: "text", Label: "Text", URL: homepageURL("/create"), Description: "Create a text paste."},
					{ID: "feature", Label: "Feature", Description: "A card without a destination."},
				},
			}},
		},
	}
	response := httptest.NewRecorder()
	s.renderTemplate(response, r, "home.html", data)
	if response.Code != http.StatusOK {
		t.Fatalf("homepage render status = %d: %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `<section class="stack" id="homepage-section-formats"`) {
		t.Fatal("homepage section does not use the documented stack component")
	}
	if strings.Contains(response.Body.String(), `class="section-card`) {
		t.Fatal("homepage section is incorrectly wrapped in a server-page card")
	}
	if !strings.Contains(response.Body.String(), `<h2 class="text-center" id="homepage-section-title-formats">Supported formats</h2>`) {
		t.Fatal("homepage section title does not use the documented centered heading")
	}
	if !strings.Contains(response.Body.String(), `id="homepage-item-formats-text"`) {
		t.Fatal("homepage section item was not rendered")
	}
	if !strings.Contains(response.Body.String(), `<div class="hub-link" id="homepage-item-formats-feature">`) {
		t.Fatal("homepage item without a URL was not rendered as a feature card")
	}
	if strings.Contains(response.Body.String(), `id="homepage-item-formats-feature" href=`) {
		t.Fatal("homepage feature card without a URL became a link")
	}
}

func TestHomepageTranslationsExistForEveryLocale(t *testing.T) {
	for _, lang := range i18n.SupportedCodes() {
		t.Run(lang, func(t *testing.T) {
			s := newMinimalServer(&config.Config{})
			r := httptest.NewRequest(http.MethodGet, "/?lang="+lang, nil)
			data, err := s.resolveHomepage(r)
			if err != nil {
				t.Fatalf("resolve homepage: %v", err)
			}
			if data.Title == "homepage.title" || data.Description == "homepage.description" {
				t.Fatalf("homepage translation key leaked for locale %q: %#v", lang, data)
			}
			for _, section := range data.Sections {
				if section.Title == "homepage.sections."+section.ID+".title" || section.Description == "homepage.sections."+section.ID+".description" {
					t.Fatalf("section translation key leaked for locale %q: %#v", lang, section)
				}
				for _, item := range section.Items {
					if item.Label == "homepage.sections."+section.ID+".items."+item.ID+".label" || item.Description == "homepage.sections."+section.ID+".items."+item.ID+".description" {
						t.Fatalf("item translation key leaked for locale %q: %#v", lang, item)
					}
				}
			}
			for _, action := range data.Actions {
				if action.Label == "homepage.actions."+action.ID+".label" {
					t.Fatalf("action translation key leaked for locale %q: %#v", lang, action)
				}
			}
		})
	}
}

func TestResolveHomepagePrefixesLocalURLs(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.BaseURL = "/mount"
	s := newMinimalServer(cfg)
	r := httptest.NewRequest(http.MethodGet, "/mount/?lang=en", nil)
	data, err := s.resolveHomepage(r)
	if err != nil {
		t.Fatalf("resolve homepage: %v", err)
	}
	wantURLs := map[string]string{"create": "/mount/create", "recent": "/mount/recent"}
	for _, action := range data.Actions {
		want, ok := wantURLs[action.ID]
		if !ok {
			t.Errorf("unexpected homepage action %q", action.ID)
			continue
		}
		if action.URL != want {
			t.Errorf("action %q URL = %q, want %q", action.ID, action.URL, want)
		}
		delete(wantURLs, action.ID)
	}
	if len(wantURLs) != 0 {
		t.Errorf("homepage is missing actions with URLs: %#v", wantURLs)
	}
}

func TestValidateHomepage(t *testing.T) {
	valid := homepageData{Sections: []homepageSection{{
		ID: "features",
		Items: []homepageItem{
			{ID: "local", URL: homepageURL("/create")},
			{ID: "external", URL: homepageURL("https://example.com/docs")},
			{ID: "feature"},
		},
	}}}
	if err := validateHomepage(valid); err != nil {
		t.Fatalf("valid homepage rejected: %v", err)
	}

	tests := []struct {
		name string
		data homepageData
	}{
		{
			name: "duplicate sections",
			data: homepageData{Sections: []homepageSection{{ID: "features"}, {ID: "features"}}},
		},
		{
			name: "invalid section slug",
			data: homepageData{Sections: []homepageSection{{ID: "Features"}}},
		},
		{
			name: "duplicate item IDs",
			data: homepageData{Sections: []homepageSection{{ID: "features", Items: []homepageItem{{ID: "api", URL: homepageURL("/")}, {ID: "api", URL: homepageURL("/help")}}}}},
		},
		{
			name: "invalid item slug",
			data: homepageData{Sections: []homepageSection{{ID: "features", Items: []homepageItem{{ID: "API", URL: homepageURL("/")}}}}},
		},
		{
			name: "non-HTTPS external URL",
			data: homepageData{Sections: []homepageSection{{ID: "features", Items: []homepageItem{{ID: "api", URL: homepageURL("http://example.com")}}}}},
		},
		{
			name: "protocol-relative URL",
			data: homepageData{Sections: []homepageSection{{ID: "features", Items: []homepageItem{{ID: "api", URL: homepageURL("//example.com")}}}}},
		},
		{
			name: "relative URL",
			data: homepageData{Sections: []homepageSection{{ID: "features", Items: []homepageItem{{ID: "api", URL: homepageURL("docs")}}}}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := validateHomepage(test.data); err == nil {
				t.Fatal("invalid homepage accepted")
			}
		})
	}
}
