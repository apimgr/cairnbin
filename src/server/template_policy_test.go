package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// inlineHandler matches an inline event-handler attribute (onclick=, onsubmit=,
// ...). The CSP ships script-src 'self' only, so these never run, and PART 16
// forbids them: handlers are bound in static/js/app.js via addEventListener.
var inlineHandler = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)

// TestTemplatesHaveNoInlineScriptOrStyle enforces the PART 16 frontend rules on
// every template: no inline event handlers, no style="" attributes, no inline
// <style> blocks, and no inline executable <script> (data blocks such as
// application/json and <script src> are allowed).
func TestTemplatesHaveNoInlineScriptOrStyle(t *testing.T) {
	scriptTag := regexp.MustCompile(`(?is)<script\b([^>]*)>`)
	err := filepath.WalkDir("template", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".tmpl") {
			return err
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		body := string(data)
		if loc := inlineHandler.FindStringIndex(body); loc != nil {
			t.Errorf("%s: inline event handler attribute near %q", path, body[loc[0]:min(loc[1]+30, len(body))])
		}
		if strings.Contains(strings.ToLower(body), ` style="`) {
			t.Errorf("%s: inline style attribute", path)
		}
		if strings.Contains(strings.ToLower(body), "<style") {
			t.Errorf("%s: inline <style> block", path)
		}
		for _, m := range scriptTag.FindAllStringSubmatch(body, -1) {
			attrs := strings.ToLower(m[1])
			if !strings.Contains(attrs, "src=") && !strings.Contains(attrs, "application/json") {
				t.Errorf("%s: inline executable <script>", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk templates: %v", err)
	}
}

func TestPasteContentViewsDoNotRenderRawMIMEValues(t *testing.T) {
	for _, path := range []string{"template/page/paste.tmpl", "template/page/emb.tmpl", "template/page/recent.tmpl"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)
		if strings.Contains(body, `{{.FileContentType}}</code>`) || strings.Contains(body, `{{.ContentType}}`) {
			t.Errorf("%s visibly renders a raw MIME value instead of a localized format label", path)
		}
	}
}

// TestJSHasNoBlockingDialogs forbids alert(), confirm() and prompt() in the
// frontend scripts (PART 16: use native <dialog> and toasts).
func TestJSHasNoBlockingDialogs(t *testing.T) {
	files := []string{"static/js/app.js", "static/js/pages/healthz.js"}
	for _, file := range files {
		data, err := staticFS.ReadFile(file)
		if err != nil {
			t.Fatalf("read embedded JavaScript file %s: %v", file, err)
		}
		blocking := regexp.MustCompile(`(^|[^.\w])(alert|confirm|prompt)\(`)
		for i, line := range strings.Split(string(data), "\n") {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "//") || strings.HasPrefix(trim, "*") {
				continue
			}
			if blocking.MatchString(line) {
				t.Errorf("%s:%d: blocking dialog call: %s", file, i+1, trim)
			}
		}
	}
}

func TestHealthPageScopedJavaScriptContract(t *testing.T) {
	const scriptPath = "static/js/pages/healthz.js"
	script, err := staticFS.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read embedded scoped script: %v", err)
	}
	app, err := staticFS.ReadFile("static/js/app.js")
	if err != nil {
		t.Fatalf("read embedded app.js: %v", err)
	}
	if strings.Contains(string(app), "initHealthRefresh") || strings.Contains(string(app), "data-js-health-refresh") {
		t.Error("health-page refresh behavior must not be in the global app.js")
	}
	if !strings.Contains(string(script), "data-js-health-refresh") || !strings.Contains(string(script), "prefers-reduced-motion: reduce") {
		t.Error("healthz.js must initialize only its health-page marker and respect reduced motion")
	}
	nonCommentLines := 0
	for _, line := range strings.Split(string(script), "\n") {
		trim := strings.TrimSpace(line)
		if trim != "" && !strings.HasPrefix(trim, "//") && !strings.HasPrefix(trim, "/*") && !strings.HasPrefix(trim, "*") {
			nonCommentLines++
		}
	}
	if nonCommentLines > 300 {
		t.Errorf("%s has %d non-blank, non-comment lines, limit is 300", scriptPath, nonCommentLines)
	}
	for _, forbidden := range []string{"innerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "import(", "import "} {
		if strings.Contains(string(script), forbidden) {
			t.Errorf("%s contains forbidden JavaScript construct %q", scriptPath, forbidden)
		}
	}
	page, err := templatesFS.ReadFile("template/page/healthz.tmpl")
	if err != nil {
		t.Fatalf("read health page template: %v", err)
	}
	partials, err := templatesFS.ReadFile("template/partial/scripts.tmpl")
	if err != nil {
		t.Fatalf("read shared scripts partial: %v", err)
	}
	idea, err := os.ReadFile("../../IDEA.md")
	if err != nil {
		t.Fatalf("read IDEA.md JavaScript inventory: %v", err)
	}
	if !strings.Contains(string(page), `"pageScripts"`) || !strings.Contains(string(page), `/static/js/pages/healthz.js`) {
		t.Error("health page template must request healthz.js through pageScripts")
	}
	appTag := strings.Index(string(partials), `/static/js/app.js`)
	pageScriptTag := strings.Index(string(partials), `{{template "pageScripts" .}}`)
	if appTag < 0 || pageScriptTag < 0 || pageScriptTag < appTag {
		t.Error("shared scripts partial must emit pageScripts after app.js")
	}
	if !strings.Contains(string(idea), "`static/js/pages/healthz.js` | Health page (`/server/healthz`)") {
		t.Error("IDEA.md must declare healthz.js and the page it serves")
	}
}

func TestFrontendValidationAndToastContracts(t *testing.T) {
	data, err := os.ReadFile("static/js/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	script := string(data)
	for _, required := range []string{
		"form input:not([type=\"hidden\"]):not([type=\"submit\"]):not([type=\"button\"]):not([type=\"reset\"]), form select, form textarea",
		"el.value = el.value.trim()",
		"el.setCustomValidity(hasEdgeWhitespace ? el.dataset.passwordWhitespace : '')",
		"form.requestSubmit(event.submitter || undefined)",
		"function showToast(message, type, requestedDuration)",
		"requestedDuration === undefined ? TOAST_DURATIONS[toastType] : Number(requestedDuration)",
		"configuredToastDuration('duration', 3000)",
		"configuredToastDuration('warningDuration', 5000)",
		"function updateToastProgress(toast)",
		"if (duration > 0) armToastTimer(toast, duration)",
		"if (toast.__toastDuration > 0) armToastTimer(toast, toast.__toastDuration)",
		"function requestClosePreferences()",
		"dialog.__requestClose = requestClosePreferences",
		"main.dataset.offlineHeadingText",
		"main.dataset.offlineBody",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("app.js is missing frontend contract %q", required)
		}
	}
	if strings.Contains(script, "I18N_FALLBACK") || strings.Contains(script, "loadI18nBundle") {
		t.Error("app.js must use server-rendered, element-local translations")
	}
}

func TestPreferencesLanguageSelectorSubmitsItsForm(t *testing.T) {
	data, err := os.ReadFile("static/js/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	if !strings.Contains(string(data), `document.getElementById('pref-language')`) ||
		!strings.Contains(string(data), `select.form.requestSubmit()`) {
		t.Error("preferences language selector must submit its form on change")
	}
	template, err := os.ReadFile("template/page/preferences.tmpl")
	if err != nil {
		t.Fatalf("read preferences template: %v", err)
	}
	markup := string(template)
	if !strings.Contains(markup, `id="pref-language" name="lang"`) ||
		!strings.Contains(markup, `type="submit" class="btn btn-primary"`) {
		t.Error("preferences language selector must keep its no-JavaScript submit button")
	}
}

func TestBuildUpdateRecoveryContract(t *testing.T) {
	data, err := os.ReadFile("static/js/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	script := string(data)
	for _, required := range []string{
		"response.headers.get('X-Build')",
		"const FETCH_TIMEOUT_MS = 30000",
		"function pageHasDirtyForm()",
		"function reloadForNewBuild(explicit)",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("app.js is missing update recovery contract %q", required)
		}
	}
	for _, forbidden := range []string{
		"checkServerBuild",
		"scheduleBuildPoll",
		"buildPollTimer",
		"/server/version",
	} {
		if strings.Contains(script, forbidden) {
			t.Errorf("app.js must not poll the rendered server version for build changes: found %q", forbidden)
		}
	}
	if strings.Count(script, "await fetch(") != 1 {
		t.Errorf("all frontend fetches must pass through the timeout and build detector; direct fetch calls = %d", strings.Count(script, "await fetch("))
	}
}

func TestThemeTogglePersistsThroughItsCSRFFormWithoutReload(t *testing.T) {
	data, err := os.ReadFile("static/js/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	script := string(data)
	for _, required := range []string{
		"form.addEventListener('submit', async (event) => {",
		"event.preventDefault();",
		"body: new FormData(form)",
		"credentials: 'same-origin'",
		"redirect: 'manual'",
		"response.status !== 303",
		"form.submit();",
		"form.elements.theme.value = THEME_CYCLE[(THEME_CYCLE.indexOf(next) + 1) % THEME_CYCLE.length];",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("app.js is missing theme toggle contract %q", required)
		}
	}
	template, err := os.ReadFile("template/partial/public/actions_guest.tmpl")
	if err != nil {
		t.Fatalf("read guest actions template: %v", err)
	}
	markup := string(template)
	for _, required := range []string{
		`action="{{ path "/server/preferences" }}"`,
		`name="csrf_token"`,
		`name="theme"`,
	} {
		if !strings.Contains(markup, required) {
			t.Errorf("theme toggle form is missing %q", required)
		}
	}
}

func TestServiceWorkerUpdateRecoveryContract(t *testing.T) {
	data, err := os.ReadFile("static/js/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	script := string(data)
	if got := strings.Count(script, "addEventListener('controllerchange'"); got != 1 {
		t.Errorf("controllerchange listeners = %d, want exactly one", got)
	}
	for _, required := range []string{
		"function isInstalledApp() {",
		"document.querySelector('meta[name=\"service-worker\"][content=\"required\"]') !== null",
		"if (!isInstalledApp() && !workerRequired) {",
		"await removeServiceWorkers();",
		"async function removeServiceWorkers() {",
		"registration.scope === scope",
		"name.startsWith('cairnbin-')",
		"if (!installed) {",
		"registration.waiting.postMessage({ type: 'SKIP_WAITING' });",
		"updateViaCache: 'none'",
		"const checkForUpdate = () => registration.update().catch(() => {});",
		"document.visibilityState === 'visible'",
		"window.addEventListener('online', checkForUpdate);",
		"setInterval(checkForUpdate, 60 * 60 * 1000);",
		"if (serviceWorkerUpdateAccepted) reloadForServiceWorkerUpdate();",
		"serviceWorkerUpdateAccepted = true;",
		"if (registration.waiting && navigator.serviceWorker.controller) {",
		"registration.waiting.postMessage({ type: 'SKIP_WAITING' });",
		"window.setTimeout(reloadForServiceWorkerUpdate, 5000);",
		"} else {\n        reloadForServiceWorkerUpdate();",
		"if (serviceWorkerReloading) return;",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("app.js is missing service worker recovery contract %q", required)
		}
	}
}

func TestBootCacheRecoveryAndBannerOrder(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(data)
	}
	script := read("static/js/app.js")
	for _, required := range []string{
		"const bootRecoveryKey = 'cairnbin_recovered';",
		"}, 10000);",
		"navigator.serviceWorker.getRegistrations()",
		"caches.keys()",
		"window.location.reload();",
		"showBootOfflineFallback();",
		"function storeOfflineCopy()",
		"caches.open('cairnbin-offline-strings')",
		"'/offline-strings.json'",
		"currentURL.searchParams.set(bootRecoveryQueryKey, '1')",
		"`${APP_BASE_PATH}/sw.js`",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("app.js is missing cache recovery requirement %q", required)
		}
	}
	if strings.Contains(script, "/offline.html") {
		t.Error("app.js must not navigate to a static offline page")
	}

	banners := read("template/partial/banner_dock.tmpl")
	announcements := strings.Index(banners, `class="site-banner site-banner-`)
	dockStart := strings.Index(banners, `class="banner-dock"`)
	consent := strings.Index(banners, `id="cookie-consent"`)
	update := strings.Index(banners, `id="pwa-update-banner-slot"`)
	if dockStart < 0 || consent < dockStart || update < consent {
		t.Errorf("banner dock must contain consent followed by the update slot; positions: %d, %d, %d", dockStart, consent, update)
	}
	if announcements >= 0 && dockStart <= announcements {
		t.Errorf("announcements must appear before the banner dock; positions: %d, %d", announcements, dockStart)
	}
	head := read("template/partial/head.tmpl")
	if !strings.Contains(head, `name="app-baseurl" content="{{.AssetPrefix}}"`) {
		t.Error("head template is missing the request baseurl for frontend PWA registration")
	}
	if strings.Contains(head, `name="api-base"`) {
		t.Error("head template must not expose the unused API base after build polling was removed")
	}
	styles := read("static/css/components.css")
	if !strings.Contains(styles, `.banner-dock {`+"\n"+`  position: fixed;`) {
		t.Error("banner dock must be fixed to the bottom of the viewport")
	}
	for _, required := range []string{
		"padding-inline-start: calc(var(--space-4) + var(--safe-area-inline-start));",
		"padding-inline-end: calc(var(--space-4) + var(--safe-area-inline-end));",
		"--safe-area-inline-start: env(safe-area-inset-right);",
		"--safe-area-inline-end: env(safe-area-inset-left);",
	} {
		if !strings.Contains(styles, required) {
			t.Errorf("fixed UI safe-area contract missing %q", required)
		}
	}
	if !strings.Contains(styles, `.cookie-banner {`+"\n"+`  position: static;`) {
		t.Error("cookie consent must participate in the banner dock layout")
	}
}

// TestTemplatesAccessibilityBasics enforces the static half of PART 30
// "Testing Requirements": skip links that target real anchors, landmark
// elements, alt text on every image, and a programmatic label for every
// visible form control.
func TestTemplatesAccessibilityBasics(t *testing.T) {
	read := func(p string) string {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		return string(data)
	}
	nav := read("template/partial/public/nav.tmpl")
	layout := read("template/layout/public.tmpl")
	base := read("template/layout/base.tmpl")
	skipLinks := read("template/partial/skip_links.tmpl")
	footer := read("template/partial/public/footer.tmpl")

	if !strings.Contains(skipLinks, `href="#main-content"`) || !strings.Contains(layout, `id="main-content"`) {
		t.Error("skip link to #main-content or its <main id=main-content> target is missing")
	}
	if !strings.Contains(skipLinks, `href="#navigation"`) || !strings.Contains(nav, `id="navigation"`) {
		t.Error("skip link to #navigation or its id=navigation target is missing")
	}
	if strings.Index(base, `template "skipLinks"`) > strings.Index(base, `block "body"`) || strings.Index(layout, `template "header"`) > strings.Index(layout, `<main`) {
		t.Error("skip links and header must precede the main content")
	}
	for name, body := range map[string]string{"<main": layout, "<nav": nav, "<footer": footer} {
		if !strings.Contains(body, name) {
			t.Errorf("landmark element %s missing", name)
		}
	}

	img := regexp.MustCompile(`(?is)<img\b[^>]*>`)
	control := regexp.MustCompile(`(?is)<(input|select|textarea)\b[^>]*>`)
	typ := regexp.MustCompile(`(?i)\btype="(hidden|submit|button|checkbox|radio|image)"`)
	err := filepath.WalkDir("template", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".tmpl") {
			return err
		}
		body := read(path)
		for _, m := range img.FindAllString(body, -1) {
			if !strings.Contains(strings.ToLower(m), "alt=") {
				t.Errorf("%s: <img> without alt: %s", path, m)
			}
		}
		for _, loc := range control.FindAllStringIndex(body, -1) {
			m := body[loc[0]:loc[1]]
			low := strings.ToLower(m)
			if typ.MatchString(m) && !strings.Contains(low, `type="checkbox"`) && !strings.Contains(low, `type="radio"`) {
				continue
			}
			// A control wrapped in <label>...</label> is implicitly labelled.
			before := strings.ToLower(body[:loc[0]])
			if i := strings.LastIndex(before, "<label"); i != -1 && !strings.Contains(before[i:], "</label>") {
				continue
			}
			if !strings.Contains(low, "aria-label") && !strings.Contains(low, "aria-labelledby") && !strings.Contains(low, ` id=`) {
				t.Errorf("%s: form control without id/aria-label: %s", path, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk templates: %v", err)
	}
}

// TestCSSFollowsMobileFirstPolicy enforces the PART 16 stylesheet rules on the
// three embedded CSS files: mobile-first (no max-width media queries),
// only the spec breakpoints, !important only inside print styles, and the
// CSS Variable Reference custom properties defined once in common.css.
func TestCSSFollowsMobileFirstPolicy(t *testing.T) {
	files := []string{"static/css/common.css", "static/css/components.css", "static/css/public.css"}
	maxWidth := regexp.MustCompile(`@media[^{]*\(max-width`)
	minWidth := regexp.MustCompile(`@media[^{]*\(min-width:\s*(\d+)px\)`)
	allowed := map[string]bool{"768": true, "1024": true, "1280": true}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		body := string(data)
		if maxWidth.MatchString(body) {
			t.Errorf("%s: desktop-first max-width media query", f)
		}
		for _, m := range minWidth.FindAllStringSubmatch(body, -1) {
			if !allowed[m[1]] {
				t.Errorf("%s: non-spec breakpoint min-width: %spx", f, m[1])
			}
		}
		// !important is allowed only inside the @media print block, which is
		// the last block that opens with "@media print" in common.css.
		stripped := body
		if i := strings.Index(stripped, "@media print"); i != -1 {
			if j := strings.Index(stripped[i:], "\n}\n"); j != -1 {
				stripped = stripped[:i] + stripped[i+j:]
			}
		}
		if strings.Contains(stripped, "!important") {
			t.Errorf("%s: !important outside print styles", f)
		}
	}

	common, err := os.ReadFile("static/css/common.css")
	if err != nil {
		t.Fatalf("read common.css: %v", err)
	}
	for _, v := range []string{
		"--color-info-bg", "--color-secondary", "--color-accent:", "--color-on-error", "--color-overlay",
		"--z-modal", "--z-toast", "--focus-ring", "--focus-ring-offset",
		"--radius-base", "--shadow-xl", "--transition-spring", "--font-serif",
		"--font-weight-bold", "--line-height-relaxed", "--space-24", "--container-xs",
		"--container-aside-xl", "--size-field-short", "--size-dock-reserve",
	} {
		if !strings.Contains(string(common), v) {
			t.Errorf("common.css: CSS Variable Reference property %s missing", v)
		}
	}
}
