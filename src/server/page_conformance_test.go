package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/apimgr/cairnbin/src/common/httputil"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/graphql"
	"github.com/apimgr/cairnbin/src/handler"
	"github.com/apimgr/cairnbin/src/handler/compat"
	"github.com/apimgr/cairnbin/src/mcp"
	"github.com/apimgr/cairnbin/src/metric"
	"github.com/apimgr/cairnbin/src/model"
	"github.com/apimgr/cairnbin/src/swagger"
	"github.com/go-chi/chi/v5"
)

func TestRegisteredPagesConform(t *testing.T) {
	assertChromeStylesConform(t)
	cfg := config.DefaultConfig()
	cfg.Server.Pages.Contact.Enabled = true
	cfg.Server.Tokens.MaxLinked = 1
	s := newMinimalServer(cfg)
	statusTokenHash := sha256.Sum256([]byte("conformance-token"))
	s.db = &pageConformanceDB{
		stubDB: &stubDB{},
		report: &database.SecurityReport{
			TrackingID: "sec_conformance", Status: database.SecStatusReceived,
			Severity: "Low", Component: "web", TokenHash: hex.EncodeToString(statusTokenHash[:]),
			DisclosureDays: 90, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
		},
	}
	s.RefreshCoreHealthChecks()
	s.csrfSecret = bytes.Repeat([]byte{0x5a}, 32)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	s.swaggerHandler = swagger.New(cfg.Web.SiteTitle+" API", "test", "", "v1")
	s.graphqlHandler = graphql.New(nil, cfg.Web.SiteTitle)
	pageRenderer := func(w http.ResponseWriter, r *http.Request, title, lead, section, content string) {
		data := s.pageData()
		data["ViewerTitle"], data["ViewerLead"], data["ViewerSection"], data["ViewerContent"] = title, lead, section, template.HTML(content)
		switch r.URL.Path {
		case "/server/docs/swagger":
			data["ViewerTool"] = "swagger"
		case "/server/docs/graphql":
			data["ViewerTool"] = "graphql"
		}
		if httputil.IsTextBrowser(r) {
			data["ViewerTool"] = "text"
		}
		s.renderTemplate(w, r, "docs_viewer.html", data)
	}
	s.swaggerHandler.SetPageRenderer(pageRenderer)
	s.graphqlHandler.SetPageRenderer(pageRenderer)

	pages := map[string]http.HandlerFunc{
		"/server/about":           s.handleAbout,
		"/server/dpo":             s.handleDPO,
		"/server/contact":         s.handleContact,
		"/server/privacy":         s.handlePrivacy,
		"/server/terms":           s.handleTerms,
		"/server/security":        s.handleSecurityOverview,
		"/server/security/policy": s.handleSecurityPolicy,
		"/server/security/thanks": s.handleSecurityThanks,
		"/server/security/report/sec_conformance": func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("tracking_id", "sec_conformance")
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
			r.URL.RawQuery = "token=conformance-token"
			s.handleSecurityReportStatus(w, r)
		},
		"/server/healthz":            s.handleHealthz,
		"/server/preferences":        s.handlePreferences,
		"/server/preferences/sync":   s.handlePreferencesExport,
		"/server/preferences/tokens": s.handleOwnerTokensPage,
		"/server/help":               s.handleHelp,
		"/server/help/mcp":           s.handleHelpMCP,
		"/server/docs/swagger":       s.swaggerHandler.ServeUI,
		"/server/docs/graphql":       s.graphqlHandler.ServeHTTP,
	}
	pageHTML := make(map[string]string, len(pages)+1)
	for path, handler := range pages {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil)
		request.Header.Set("Accept", "text/html")
		request.Header.Set("User-Agent", "Mozilla/5.0")
		s.csrfMiddleware(handler).ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200: %s", path, response.Code, response.Body.String())
		}
		pageHTML[path] = response.Body.String()
		if !strings.Contains(response.Body.String(), `href="https://apimgr-cairnbin.readthedocs.io"`) {
			t.Errorf("%s footer omits the Read the Docs link", path)
		}
		assertPageConformance(t, path, response.Body.String())
		hasHealthScript := strings.Contains(response.Body.String(), "/static/js/pages/healthz.js")
		if hasHealthScript != (path == "/server/healthz") {
			t.Errorf("%s scoped script presence = %t", path, hasHealthScript)
		}
		if path == "/server/healthz" {
			assertHealthPageRenderingContract(t, response.Body.String())
		}
	}
	for _, viewer := range []struct {
		path     string
		tool     string
		fallback string
	}{
		{path: "/server/docs/swagger", tool: "swagger", fallback: "<ul>"},
		{path: "/server/docs/graphql", tool: "graphql", fallback: `name="query"`},
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://example.test"+viewer.path, nil)
		request.Header.Set("Accept", "text/html")
		request.Header.Set("User-Agent", "Lynx/2.9.0")
		s.csrfMiddleware(pages[viewer.path]).ServeHTTP(response, request)
		body := response.Body.String()
		if response.Code != http.StatusOK {
			t.Errorf("GET %s for text browser status = %d, want 200", viewer.path, response.Code)
		}
		if strings.Contains(body, "/static/vendor/"+viewer.tool) || strings.Contains(body, "/static/js/docs-"+viewer.tool+".js") {
			t.Errorf("text browser %s response includes viewer assets", viewer.path)
		}
		if !strings.Contains(body, viewer.fallback) {
			t.Errorf("text browser %s response omits its visible fallback", viewer.path)
		}
	}
	for path, handler := range pages {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil)
		request.Header.Set("Accept", "text/html")
		request.Header.Set("User-Agent", "Lynx/2.9.0")
		s.csrfMiddleware(handler).ServeHTTP(response, request)
		if response.Code == http.StatusOK {
			body := response.Body.String()
			if hasExecutableScriptMarkup(body) {
				t.Errorf("text-browser %s response includes script markup", path)
			}
			for _, marker := range []string{"googletagmanager.com", "google-analytics.com", "matomo.js", "umami.js"} {
				if strings.Contains(body, marker) {
					t.Errorf("text-browser %s response includes external tracking markup %q", path, marker)
				}
			}
		}
	}
	configurePageConformanceRouter(s, cfg)
	for path, body := range pageHTML {
		assertInternalPageLinksResolve(t, path, body, s.router)
	}

	if cfg.Server.Branding.Content == nil {
		cfg.Server.Branding.Content = make(map[string]config.BrandingContent)
	}
	cfg.Server.Branding.Content["header"] = config.BrandingContent{
		Format: "html", Body: `<span class="operator-header-content">Operator header content</span>`,
	}
	customHeaderResponse := httptest.NewRecorder()
	customHeaderRequest := httptest.NewRequest(http.MethodGet, "http://example.test/server/about", nil)
	customHeaderRequest.Header.Set("Accept", "text/html")
	customHeaderRequest.Header.Set("User-Agent", "Mozilla/5.0")
	s.handleAbout(customHeaderResponse, customHeaderRequest)
	assertPageConformance(t, "/server/about with operator header content", customHeaderResponse.Body.String())

	for _, hub := range []struct {
		path  string
		pages []hubPageDefinition
	}{{"/server/preferences", s.preferencePageRegistry()}, {"/server/help", s.helpPageRegistry()}} {
		body := pageHTML[hub.path]
		for _, entry := range hub.pages {
			if !strings.Contains(body, `href="`+entry.Path+`"`) {
				t.Errorf("hub %s omits registered page %s", hub.path, entry.Path)
			}
			if strings.Count(body, `href="`+entry.Path+`"`) != 1 {
				t.Errorf("hub %s must link %s exactly once", hub.path, entry.Path)
			}
			if _, ok := pageHTML[entry.Path]; !ok {
				t.Errorf("registered page %s was not rendered", entry.Path)
			}
		}
	}

	{
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://example.test/api/v1/server/help", nil)
		s.handleHelpAPI(response, request)
		var payload struct {
			Data struct {
				Pages []struct {
					Path string `json:"path"`
				} `json:"pages"`
			} `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatalf("parse help API: %v", err)
		}
		found := false
		for _, page := range payload.Data.Pages {
			if page.Path == "/server/help/mcp" {
				found = true
			}
		}
		if !found {
			t.Error("help API page registry omits /server/help/mcp")
		}
	}

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "http://example.test/not-found", nil)
	request.Header.Set("Accept", "text/html")
	request.Header.Set("User-Agent", "Mozilla/5.0")
	s.csrfMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.renderErrorPage(w, r, http.StatusNotFound, "Not found")
	})).ServeHTTP(response, request)
	assertPageConformance(t, "error", response.Body.String())
}

func TestSingleLinkNavigationStaysVisibleWithoutDrawer(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	data := map[string]interface{}{
		"CurrentPath":   "/create",
		"Lang":          "en",
		"NavLinks":      []templateNavLink{{Path: "/create", LabelKey: "nav.create"}},
		"ShowNavDrawer": false,
	}
	var markup bytes.Buffer
	if err := templates["home.html"].ExecuteTemplate(&markup, "nav", data); err != nil {
		t.Fatalf("render single-link navigation: %v", err)
	}
	doc, err := html.Parse(&markup)
	if err != nil {
		t.Fatalf("parse single-link navigation: %v", err)
	}
	links := nodesByClass(doc, "nav-link")
	if len(links) != 1 || attr(links[0], "href") != "/create" {
		t.Fatalf("single-link navigation rendered %d links, want one /create link", len(links))
	}
	if len(nodesByClass(doc, "nav-toggle")) != 0 || len(nodesByClass(doc, "nav-panel")) != 0 || len(nodesByClass(doc, "nav-overlay")) != 0 {
		t.Fatal("single-link navigation must not render a hamburger, drawer or overlay")
	}
	css, err := staticFS.ReadFile("static/css/components.css")
	if err != nil {
		t.Fatalf("read component stylesheet: %v", err)
	}
	if !regexp.MustCompile(`(?s)\.nav-links:has\(>\s*\.nav-link:only-child\)\s*\{[^}]*display:\s*flex;`).Match(css) {
		t.Fatal("shared CSS must keep a single navigation link visible below the desktop breakpoint")
	}
}

func TestPastePageRendersChromaLineTableWithoutNestedPre(t *testing.T) {
	cfg := config.DefaultConfig()
	s := newMinimalServer(cfg)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates

	paste := &model.Paste{
		ID:        "line-number-test",
		Title:     "Line number test.yaml",
		Language:  "yaml",
		Content:   "server:\nprimary: http://localhost",
		CreatedAt: time.Now().UTC(),
	}
	data := s.pageData()
	data["Paste"] = paste
	data["Content"] = handler.HighlightedContent(paste, true)
	data["ContentLabel"] = "YAML"
	data["ID"] = paste.ID
	data["OwnerTokenSaved"] = false
	data["IsImage"], data["IsAudio"], data["IsVideo"] = false, false, false
	data["IsMarkdown"], data["IsActiveContent"], data["IsBinary"] = false, false, false

	request := httptest.NewRequest(http.MethodGet, "http://example.test/line-number-test", nil)
	data["RawPath"] = "/raw/" + paste.ID + handler.RawPasteExtension(paste)
	data["RawURL"] = s.BuildURL(request, data["RawPath"].(string))
	page, err := s.renderTemplateToString(request, "paste.html", data)
	if err != nil {
		t.Fatalf("render paste page: %v", err)
	}
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatalf("parse rendered paste page: %v", err)
	}

	var pasteCode *html.Node
	var findPasteCode func(*html.Node)
	findPasteCode = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "div" && hasHTMLAttribute(node, "id", "paste-code") {
			pasteCode = node
			return
		}
		for child := node.FirstChild; child != nil && pasteCode == nil; child = child.NextSibling {
			findPasteCode(child)
		}
	}
	findPasteCode(doc)
	if pasteCode == nil {
		t.Fatal("rendered paste page has no paste-code container")
	}
	var copyButton *html.Node
	var findCopyButton func(*html.Node)
	findCopyButton = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "button" && hasHTMLAttribute(node, "id", "copyBtn") {
			copyButton = node
			return
		}
		for child := node.FirstChild; child != nil && copyButton == nil; child = child.NextSibling {
			findCopyButton(child)
		}
	}
	findCopyButton(doc)
	if copyButton == nil || !hasHTMLAttribute(copyButton, "data-copy", "http://example.test/raw/line-number-test.yaml") {
		t.Fatal("paste copy button does not contain the full raw URL")
	}
	if !strings.Contains(page, `href="/raw/line-number-test.yaml"`) {
		t.Fatal("raw action does not link to the extension-aware raw URL")
	}
	if hasHTMLAttribute(copyButton, "data-copy-target", "paste-code") {
		t.Fatal("paste copy button still targets paste content")
	}
	var firstElement *html.Node
	for child := pasteCode.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			firstElement = child
			break
		}
	}
	if firstElement == nil || firstElement.Data == "pre" || firstElement.Data == "code" {
		t.Fatalf("paste-code first element = %v, want direct Chroma markup without an extra pre/code wrapper", firstElement)
	}
	var hasLineTable bool
	var findLineTable func(*html.Node)
	findLineTable = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "table" {
			hasLineTable = true
			return
		}
		for child := node.FirstChild; child != nil && !hasLineTable; child = child.NextSibling {
			findLineTable(child)
		}
	}
	findLineTable(pasteCode)
	if !hasLineTable {
		t.Fatal("paste-code has no Chroma line-number table")
	}
}

func hasHTMLAttribute(node *html.Node, key, value string) bool {
	for _, attr := range node.Attr {
		if attr.Key == key && attr.Val == value {
			return true
		}
	}
	return false
}

type pageConformanceDB struct {
	*stubDB
	report *database.SecurityReport
}

func (d *pageConformanceDB) GetSecurityReport(trackingID string) (*database.SecurityReport, error) {
	if trackingID == d.report.TrackingID {
		return d.report, nil
	}
	return nil, nil
}

func configurePageConformanceRouter(s *Server, cfg *config.Config) {
	s.router = chi.NewRouter()
	s.metricsCollector = metric.NewWithOptions(metric.Options{})
	s.pasteHandler = handler.NewPasteHandler(s.db, cfg.Server.BaseURL, [32]byte{})
	s.compatHandler = compat.New(s.pasteHandler, s.db, "test")
	s.mcpHandler = mcp.New(mcp.Config{APIVersion: "v1", Dispatch: s.router})
	s.setupRoutes()
}

func assertInternalPageLinksResolve(t *testing.T, page, source string, router chi.Router) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatalf("parse %s HTML links: %v", page, err)
	}
	check := func(rawURL, method, kind string) {
		if rawURL == "" {
			return
		}
		reference, err := url.Parse(rawURL)
		if err != nil {
			t.Errorf("%s has invalid %s URL %q: %v", page, kind, rawURL, err)
			return
		}
		if reference.IsAbs() || reference.Host != "" {
			return
		}
		base, _ := url.Parse("https://example.test" + page)
		resolved := base.ResolveReference(reference)
		routeContext := chi.NewRouteContext()
		if !router.Match(routeContext, method, resolved.Path) {
			t.Errorf("%s %s %q does not resolve to an application route", page, kind, rawURL)
		}
	}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			switch node.Data {
			case "a":
				check(attr(node, "href"), http.MethodGet, "link")
			case "form":
				method := strings.ToUpper(attr(node, "method"))
				if method == "" {
					method = http.MethodGet
				}
				check(attr(node, "action"), method, "form action")
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
}

func assertChromeStylesConform(t *testing.T) {
	t.Helper()
	var styles strings.Builder
	for _, stylesheet := range []string{"common", "components", "public"} {
		data, err := staticFS.ReadFile("static/css/" + stylesheet + ".css")
		if err != nil {
			t.Fatalf("read %s stylesheet: %v", stylesheet, err)
		}
		css := string(data)
		styles.WriteString(css)
		withoutComments := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
		bareChrome := regexp.MustCompile(`(?m)(^|,)\s*(header|footer|nav|main)([\s,{:#.\[])`)
		if match := bareChrome.FindString(withoutComments); match != "" {
			t.Errorf("%s stylesheet uses bare chrome element selector %q", stylesheet, strings.TrimSpace(match))
		}
	}
	css := styles.String()
	for _, selector := range []string{".nav-checkbox", ".site-header", ".site-brand", ".nav-links", ".nav-toggle", ".site-header-actions", ".site-header-link", ".theme-toggle-form", ".theme-button", ".nav-panel", ".nav-close", ".nav-overlay"} {
		if !strings.Contains(css, selector) {
			t.Errorf("shared stylesheets lack chrome selector %s", selector)
		}
	}
	bodyRule := regexp.MustCompile(`(?s)body\s*\{([^}]*)\}`).FindStringSubmatch(css)
	bodyLayout := len(bodyRule) == 2 &&
		regexp.MustCompile(`min-height:\s*100dvh;`).MatchString(bodyRule[1]) &&
		regexp.MustCompile(`display:\s*flex;`).MatchString(bodyRule[1]) &&
		regexp.MustCompile(`flex-direction:\s*column;`).MatchString(bodyRule[1]) &&
		(regexp.MustCompile(`margin:\s*0;`).MatchString(bodyRule[1]) ||
			(regexp.MustCompile(`margin-block:\s*var\(--space-0\);`).MatchString(bodyRule[1]) &&
				regexp.MustCompile(`margin-inline:\s*var\(--space-0\);`).MatchString(bodyRule[1])))
	if !bodyLayout {
		t.Error("body must use the required zero-margin flex-column layout")
	}
	if !regexp.MustCompile(`(?s)\.site-main\s*\{[^}]*flex:\s*1 0 auto;`).MatchString(css) {
		t.Error(".site-main must fill available page height")
	}
}

func assertPageConformance(t *testing.T, name, source string) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatalf("parse %s HTML: %v", name, err)
	}
	count := func(tag string) int {
		n := 0
		var walk func(*html.Node)
		walk = func(node *html.Node) {
			if node.Type == html.ElementNode && node.Data == "template" {
				return
			}
			if node.Type == html.ElementNode && node.Data == tag {
				n++
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
		}
		walk(doc)
		return n
	}
	if count("main") != 1 || count("h1") != 1 {
		t.Errorf("%s must have exactly one main and one h1; got %d main, %d h1", name, count("main"), count("h1"))
	}
	if strings.Contains(source, "{app_name}") {
		t.Errorf("%s exposes an untranslated template placeholder", name)
	}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			if node.Data == "button" && hasClass(node, "copy-btn") {
				hasCopyHook := false
				for _, attribute := range node.Attr {
					if attribute.Key == "data-js-copy" {
						hasCopyHook = true
						break
					}
				}
				if !hasCopyHook {
					t.Errorf("%s contains a Copy button without data-js-copy", name)
				}
				if attr(node, "aria-live") != "polite" {
					t.Errorf("%s contains a Copy button without aria-live=polite", name)
				}
			}
			if node.Data == "style" {
				t.Errorf("%s contains a style element", name)
			}
			if node.Data == "script" && attr(node, "src") == "" && attr(node, "type") != "application/ld+json" && strings.TrimSpace(nodeText(node)) != "" {
				t.Errorf("%s contains an inline script body", name)
			}
			if node.Data == "img" && attr(node, "alt") == "" {
				t.Errorf("%s contains image %q without alt text", name, attr(node, "src"))
			}
			if node.Data == "form" && strings.EqualFold(attr(node, "method"), "post") && !hasDescendantInput(node, "csrf_token") {
				t.Errorf("%s contains a POST form without csrf_token", name)
			}
			if node.Data == "form" && hasDescendantInput(node, "submit_id") {
				t.Errorf("%s contains a form with the obsolete submit_id field", name)
			}
			if node.Data == "button" && attr(node, "id") == "confirm-dialog-confirm" {
				if formID := attr(node, "form"); formID != "" {
					target := nodeByID(doc, formID)
					if target == nil || target.Data != "form" || !strings.EqualFold(attr(target, "method"), "post") {
						t.Errorf("%s confirm button is linked to a non-POST form", name)
					}
				}
			}
			if node.Data == "table" {
				if firstChildByTag(node, "thead") == nil || !hasAncestorClass(node, "table-wrapper") {
					t.Errorf("%s contains a table without thead inside .table-wrapper", name)
				}
			}
			for _, attribute := range node.Attr {
				if attribute.Key == "style" || strings.HasPrefix(strings.ToLower(attribute.Key), "on") {
					t.Errorf("%s contains forbidden %s attribute", name, attribute.Key)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if !strings.Contains(source, `class="page-title"`) {
		t.Errorf("%s does not use .page-title", name)
	}
	assertSkipLinksFirst(t, name, doc)
	assertFormControlLabels(t, name, doc)
	assertHeaderConformance(t, name, doc)
	assertBodyConformance(t, name, doc)
	assertPageShell(t, name, doc)
}

func assertHealthPageRenderingContract(t *testing.T, source string) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatalf("parse health page: %v", err)
	}
	if strings.Contains(source, "health.check.unknown") {
		t.Error("health page rendered the unknown check translation key")
	}
	if nodes := nodesByClass(doc, "stats-grid"); len(nodes) != 1 || attr(nodes[0], "class") != "info-list stats-grid" {
		t.Error("health page must use one dl.info-list.stats-grid statistics list")
	} else if got := len(nodesByTag(nodes[0], "dt")); got != 3 {
		t.Errorf("health statistics list has %d labels, want 3", got)
	}
	if !strings.Contains(source, "Requests (24 hours)") || !strings.Contains(source, "📥 Total Requests") || !strings.Contains(source, "🔌 Active Connections") {
		t.Error("health statistics labels do not match the rendering contract")
	}
	if strings.Contains(source, `http-equiv="refresh"`) {
		t.Error("health page must not use a timed meta refresh")
	}
	if !strings.Contains(source, `data-js-health-refresh`) || !strings.Contains(source, `href="/server/healthz"`) || !strings.Contains(source, "Last checked:") {
		t.Error("health page is missing the same-URL Refresh link or last-checked line")
	}
	if strings.Contains(source, `class="auto-refresh"`) || strings.Contains(source, `id="countdown"`) {
		t.Error("health page must create the auto-refresh line only when JavaScript runs")
	}
	times := nodesByTag(doc, "time")
	if len(times) == 0 {
		t.Error("health page is missing a time element for the last-checked timestamp")
	} else if attr(times[0], "datetime") == "" {
		t.Error("health page last-checked time has no datetime attribute")
	}
	tables := nodesByClass(doc, "data-table")
	if len(tables) != 1 {
		t.Fatalf("health page has %d component tables, want 1", len(tables))
	}
	rows := nodesByTag(tables[0], "tr")
	if len(rows) < 2 {
		t.Fatal("health component table has no data rows")
	}
	for _, row := range rows[1:] {
		cells := nodesByTag(row, "td")
		if len(cells) != 2 {
			t.Errorf("health component table row has %d cells, want 2", len(cells))
			continue
		}
		badges := nodesByTag(cells[1], "span")
		if len(badges) == 0 || !hasClass(badges[0], "status") {
			t.Errorf("health check row has no status badge: %q", nodeText(cells[1]))
			continue
		}
		statusClass := false
		for _, class := range []string{"status-ok", "status-warning", "status-error"} {
			statusClass = statusClass || hasClass(badges[0], class)
		}
		if !statusClass {
			t.Errorf("health status badge has no status class: %q", attr(badges[0], "class"))
		}
		badgeText := nodeText(badges[0])
		if !strings.ContainsAny(badgeText, "✅⚠️❌") {
			t.Errorf("health status badge has no status icon: %q", badgeText)
		}
	}
}

func nodeByID(root *html.Node, id string) *html.Node {
	if id == "" {
		return nil
	}
	if root.Type == html.ElementNode && attr(root, "id") == id {
		return root
	}
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if found := nodeByID(child, id); found != nil {
			return found
		}
	}
	return nil
}

func assertBodyConformance(t *testing.T, name string, root *html.Node) {
	t.Helper()
	bodies := nodesByTag(root, "body")
	if len(bodies) != 1 {
		t.Errorf("%s must have exactly one body", name)
		return
	}
	var children []*html.Node
	for child := bodies[0].FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			children = append(children, child)
		}
	}
	index := 0
	match := func(description string, predicate func(*html.Node) bool) {
		t.Helper()
		if index >= len(children) || !predicate(children[index]) {
			got := "<end>"
			if index < len(children) {
				got = children[index].Data + "#" + attr(children[index], "id") + "." + attr(children[index], "class")
			}
			t.Errorf("%s body child %d must be %s, got %s", name, index+1, description, got)
			return
		}
		index++
	}
	match("skip-to-content link", func(n *html.Node) bool {
		return n.Data == "a" && hasClass(n, "skip-link") && attr(n, "href") == "#main-content"
	})
	match("skip-to-navigation link", func(n *html.Node) bool {
		return n.Data == "a" && hasClass(n, "skip-link") && attr(n, "href") == "#navigation"
	})
	for index < len(children) && hasClass(children[index], "site-banner") {
		index++
	}
	match("banner dock", func(n *html.Node) bool { return n.Data == "div" && hasClass(n, "banner-dock") })
	if index < len(children) && hasClass(children[index], "nav-checkbox") {
		index++
	}
	match("site header", func(n *html.Node) bool { return n.Data == "header" && hasClass(n, "site-header") })
	match("main content", func(n *html.Node) bool {
		return n.Data == "main" && attr(n, "id") == "main-content" && hasClass(n, "site-main")
	})
	match("site footer", func(n *html.Node) bool { return n.Data == "footer" && hasClass(n, "site-footer") })
	if index < len(children) && hasClass(children[index], "nav-panel") {
		if attr(children[index], "id") != "nav-panel" {
			t.Errorf("%s drawer must have id nav-panel", name)
		}
		index++
		match("navigation overlay", func(n *html.Node) bool { return n.Data == "label" && hasClass(n, "nav-overlay") })
	}
	match("toast region", func(n *html.Node) bool { return n.Data == "div" && attr(n, "id") == "toast-container" })
	confirmDialogFound := false
	for index < len(children) && children[index].Data == "dialog" {
		confirmDialogFound = confirmDialogFound || attr(children[index], "id") == "confirm-dialog"
		index++
	}
	if !confirmDialogFound {
		t.Errorf("%s body omits the confirmation dialog", name)
	}
	for _, dialog := range nodesByTag(bodies[0], "dialog") {
		if attr(dialog, "role") != "dialog" || attr(dialog, "aria-modal") != "true" || attr(dialog, "aria-labelledby") == "" {
			t.Errorf("%s dialog %q must expose modal semantics and a labelled title", name, attr(dialog, "id"))
		}
		for _, requiredClass := range []string{"modal-header", "modal-body", "modal-actions"} {
			found := false
			for _, element := range nodesByTag(dialog, "div") {
				found = found || hasClass(element, requiredClass)
			}
			if !found {
				t.Errorf("%s dialog %q omits .%s", name, attr(dialog, "id"), requiredClass)
			}
		}
	}
	if index < len(children) && children[index].Data == "noscript" {
		index++
	}
	scripts := nodesByTag(bodies[0], "script")
	lastScript := ""
	if len(scripts) > 0 {
		lastScript = strings.Split(attr(scripts[len(scripts)-1], "src"), "?")[0]
	}
	if name == "/server/healthz" {
		previousScript := ""
		if len(scripts) > 1 {
			previousScript = strings.Split(attr(scripts[len(scripts)-2], "src"), "?")[0]
		}
		if len(scripts) < 2 || !strings.HasSuffix(previousScript, "/static/js/app.js") || !strings.HasSuffix(lastScript, "/static/js/pages/healthz.js") || !hasHTMLAttribute(scripts[len(scripts)-1], "defer", "") {
			t.Errorf("%s body must emit the deferred healthz.js script after app.js", name)
		}
	} else if len(scripts) == 0 || !strings.HasSuffix(lastScript, "/static/js/app.js") {
		t.Errorf("%s body must end its scripts with the app script", name)
	}
	for index < len(children) {
		if children[index].Data != "script" {
			t.Errorf("%s has unexpected body child %s after the page dialogs", name, children[index].Data)
			break
		}
		index++
	}
}

func hasExecutableScriptMarkup(source string) bool {
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return true
	}
	for _, script := range nodesByTag(doc, "script") {
		if attr(script, "src") != "" || attr(script, "type") != "application/ld+json" {
			return true
		}
	}
	return false
}

func assertPageShell(t *testing.T, name string, root *html.Node) {
	t.Helper()
	containers := nodesByClass(root, "container")
	if name == "error" {
		if len(containers) != 0 {
			t.Errorf("%s must keep its content directly in the shared main shell, got %d .container elements", name, len(containers))
		}
	} else if len(containers) != 1 {
		t.Errorf("%s must use exactly one shared .container, got %d", name, len(containers))
	} else {
		widths := 0
		for _, width := range []string{"container-sm", "container-md", "container-lg"} {
			if hasClass(containers[0], width) {
				widths++
			}
		}
		if widths != 1 {
			t.Errorf("%s container must have exactly one width modifier", name)
		}
	}
	for _, card := range nodesByClass(root, "section-card") {
		label := attr(card, "aria-labelledby")
		if label == "" || !hasDescendantID(card, label) || countDescendantTag(card, "h2") != 1 {
			t.Errorf("%s has a section card without exactly one labelled h2 (label=%q ids=%v h2=%d)", name, label, nodeIDs(card), countDescendantTag(card, "h2"))
		}
	}
	wantHub := ""
	switch name {
	case "/server/preferences/sync", "/server/preferences/tokens":
		wantHub = "/server/preferences"
	case "/server/help/mcp":
		wantHub = "/server/help"
	case "/server/security/policy", "/server/security/thanks":
		wantHub = "/server/security"
	}
	if strings.HasPrefix(name, "/server/security/report/") {
		wantHub = "/server/security"
	}
	crumbs := nodesByClass(root, "breadcrumb")
	if wantHub == "" {
		if len(crumbs) != 0 {
			t.Errorf("%s must not have a breadcrumb", name)
		}
		return
	}
	if len(crumbs) != 1 {
		t.Errorf("%s must have exactly one breadcrumb", name)
		return
	}
	links := nodesByTag(crumbs[0], "a")
	if len(links) != 1 || attr(links[0], "href") != wantHub {
		t.Errorf("%s breadcrumb must link once to %s", name, wantHub)
	}
}

func nodeIDs(root *html.Node) []string {
	var ids []string
	for _, node := range nodesByTag(root, "h2") {
		ids = append(ids, attr(node, "id"))
	}
	return ids
}

func nodesByClass(root *html.Node, class string) []*html.Node {
	var nodes []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && hasClass(node, class) {
			nodes = append(nodes, node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return nodes
}

func nodesByTag(root *html.Node, tag string) []*html.Node {
	var nodes []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == tag {
			nodes = append(nodes, node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return nodes
}

func hasDescendantID(root *html.Node, id string) bool {
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && attr(child, "id") == id {
			return true
		}
		if hasDescendantID(child, id) {
			return true
		}
	}
	return false
}

func countDescendantTag(root *html.Node, tag string) int {
	count := 0
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == tag {
			count++
		}
		count += countDescendantTag(child, tag)
	}
	return count
}

func attr(node *html.Node, key string) string {
	for _, attribute := range node.Attr {
		if attribute.Key == key {
			return attribute.Val
		}
	}
	return ""
}

func nodeText(node *html.Node) string {
	var value strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			value.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return value.String()
}

func hasDescendantInput(node *html.Node, name string) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == "input" && attr(child, "name") == name {
			return true
		}
		if hasDescendantInput(child, name) {
			return true
		}
	}
	return false
}

func firstChildByTag(node *html.Node, tag string) *html.Node {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == tag {
			return child
		}
	}
	return nil
}

func hasAncestorClass(node *html.Node, class string) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type != html.ElementNode {
			continue
		}
		for _, value := range strings.Fields(attr(parent, "class")) {
			if value == class {
				return true
			}
		}
	}
	return false
}

func assertSkipLinksFirst(t *testing.T, name string, root *html.Node) {
	t.Helper()
	var focusable []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			focusableElement := false
			switch node.Data {
			case "a":
				focusableElement = attr(node, "href") != ""
			case "button", "select", "textarea", "summary":
				focusableElement = true
			case "input":
				focusableElement = attr(node, "type") != "hidden"
			}
			if tabindex := attr(node, "tabindex"); tabindex != "" && tabindex != "-1" {
				focusableElement = true
			}
			if focusableElement {
				focusable = append(focusable, node)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	if len(focusable) < 2 || attr(focusable[0], "class") != "skip-link" || attr(focusable[0], "href") != "#main-content" || attr(focusable[1], "class") != "skip-link" || attr(focusable[1], "href") != "#navigation" {
		t.Errorf("%s must begin with skip-to-content and skip-to-navigation as its first focusable controls", name)
	}
}

func assertFormControlLabels(t *testing.T, name string, root *html.Node) {
	t.Helper()
	ids := make(map[string]bool)
	labelledIDs := make(map[string]bool)
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			if id := attr(node, "id"); id != "" {
				ids[id] = true
			}
			if node.Data == "label" {
				if target := attr(node, "for"); target != "" {
					labelledIDs[target] = true
				}
				for child := node.FirstChild; child != nil; child = child.NextSibling {
					if child.Type == html.ElementNode && (child.Data == "input" || child.Data == "select" || child.Data == "textarea") {
						labelledIDs[attr(child, "id")] = true
					}
				}
			}
			if node.Data == "input" && attr(node, "type") != "hidden" {
				if attr(node, "aria-label") == "" && attr(node, "aria-labelledby") == "" && !labelledIDs[attr(node, "id")] {
					if !hasLabelAncestor(node) {
						t.Errorf("%s contains an input without a label", name)
					}
				}
			}
			if node.Data == "select" || node.Data == "textarea" {
				if attr(node, "aria-label") == "" && attr(node, "aria-labelledby") == "" && !labelledIDs[attr(node, "id")] && !hasLabelAncestor(node) {
					t.Errorf("%s contains a %s without a label", name, node.Data)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	for id := range labelledIDs {
		if id != "" && !ids[id] {
			t.Errorf("%s has a label for missing control %q", name, id)
		}
	}
}

func hasLabelAncestor(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && parent.Data == "label" {
			return true
		}
	}
	return false
}

func assertHeaderConformance(t *testing.T, name string, root *html.Node) {
	t.Helper()
	var header *html.Node
	var find func(*html.Node)
	find = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "header" && hasClass(node, "site-header") {
			header = node
			return
		}
		for child := node.FirstChild; child != nil && header == nil; child = child.NextSibling {
			find(child)
		}
	}
	find(root)
	if header == nil {
		t.Errorf("%s has no shared header", name)
		return
	}
	checkboxes := nodesByClass(root, "nav-checkbox")
	if len(checkboxes) != 1 {
		t.Errorf("%s must have exactly one shared navigation checkbox, got %d", name, len(checkboxes))
	} else if checkboxes[0].Parent != header.Parent || nextElementSibling(checkboxes[0]) != header {
		t.Errorf("%s navigation checkbox must be a body sibling immediately before the header", name)
	}
	var children []*html.Node
	for child := header.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			children = append(children, child)
		}
	}
	if len(children) < 4 || children[0].Data != "a" || !hasClass(children[0], "site-brand") || children[1].Data != "nav" || !hasClass(children[1], "nav-links") || children[2].Data != "label" || !hasClass(children[2], "nav-toggle") || children[3].Data != "div" || !hasClass(children[3], "site-header-actions") {
		t.Errorf("%s header does not follow the shared brand, navigation, menu, actions order", name)
		return
	}
	if len(children) == 4 && strings.Contains(name, "operator header content") {
		t.Errorf("%s omitted the configured operator header fragment", name)
	}
	if len(children) > 4 && (len(children) != 5 || !hasClass(children[len(children)-1], "operator-header-content")) {
		t.Errorf("%s has unexpected header content after the shared header actions", name)
	}
	brands := nodesByClass(root, "site-brand")
	if len(brands) != 1 {
		t.Errorf("%s must have exactly one brand element, got %d", name, len(brands))
	} else {
		images := nodesByTag(brands[0], "img")
		brandHasText := false
		var inspectBrand func(*html.Node)
		inspectBrand = func(node *html.Node) {
			if node.Type == html.TextNode && strings.TrimSpace(node.Data) != "" {
				brandHasText = true
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				inspectBrand(child)
			}
		}
		inspectBrand(brands[0])
		if len(images) != 1 || attr(images[0], "alt") == "" || brandHasText {
			t.Errorf("%s brand must use one named logo or application name as text", name)
		}
	}
	for _, class := range []string{"nav-toggle", "nav-close", "nav-overlay"} {
		for _, label := range nodesByClass(root, class) {
			if label.Data == "label" && attr(label, "aria-label") != "" {
				t.Errorf("%s %s label must not carry aria-label", name, class)
			}
		}
	}
}

func nextElementSibling(node *html.Node) *html.Node {
	for sibling := node.NextSibling; sibling != nil; sibling = sibling.NextSibling {
		if sibling.Type == html.ElementNode {
			return sibling
		}
	}
	return nil
}

func hasClass(node *html.Node, class string) bool {
	for _, value := range strings.Fields(attr(node, "class")) {
		if value == class {
			return true
		}
	}
	return false
}
