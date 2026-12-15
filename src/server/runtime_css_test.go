package server

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func TestRuntimeCSSIsAlwaysGeneratedWithDefaultToastTokens(t *testing.T) {
	cfg := config.DefaultConfig()
	s := newMinimalServer(cfg)
	w := httptest.NewRecorder()
	s.handleRuntimeCSS(w, httptest.NewRequest("GET", "/static/css/runtime.css", nil))
	if w.Code != 200 {
		t.Fatalf("runtime CSS status = %d, want 200", w.Code)
	}
	if !strings.Contains(w.Body.String(), "--toast-duration: 3000ms") || !strings.Contains(w.Body.String(), "--toast-duration-warning: 5000ms") {
		t.Errorf("default configuration lacks toast runtime tokens: %s", w.Body.String())
	}
	if !runtimeCSSRequired(cfg) {
		t.Error("runtime CSS must always be linked")
	}
}

func TestRuntimeCSSContainsOnlyChangedRuntimeTokens(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Notifications.WebUI.Duration++
	css := runtimeCSS(cfg)
	if !strings.Contains(css, "--toast-duration: 4000ms") {
		t.Errorf("runtime CSS lacks changed toast duration: %s", css)
	}
	if !strings.Contains(css, "--toast-duration-warning: 5000ms") || strings.Contains(css, "--color-primary:") {
		t.Errorf("runtime CSS lacks required or contains unrelated tokens: %s", css)
	}
	for _, forbidden := range []string{"--color-accent-gradient", "--color-accent-primary", "--color-accent-hover", "--accent:", "linear-gradient"} {
		if strings.Contains(css, forbidden) {
			t.Errorf("runtime CSS contains forbidden token or gradient %q: %s", forbidden, css)
		}
	}
}

func TestRuntimeCSSUsesConfigurationVersionedNetworkCache(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Web.UI.Accent = "#456789"
	s := newMinimalServer(cfg)
	assetURL := s.runtimeCSSAssetURL("", "/static/css/runtime.css")
	parsed, err := url.Parse(assetURL)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.handleRuntimeCSS(w, httptest.NewRequest("GET", assetURL, nil))
	if got, want := w.Header().Get("ETag"), `"`+runtimeCSSHash(w.Body.String())+`"`; got != want {
		t.Errorf("runtime CSS ETag = %q, want %q", got, want)
	}
	if got, want := parsed.Query().Get("v"), runtimeCSSAssetStamp(w.Body.String()); got != want {
		t.Errorf("runtime CSS URL version = %q, want %q", got, want)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("versioned runtime CSS cache policy = %q", got)
	}

	cfg.Web.UI.Accent = "#987654"
	if changed := s.runtimeCSSAssetURL("", "/static/css/runtime.css"); changed == assetURL {
		t.Error("runtime CSS URL did not change after its configuration changed")
	}
}

func TestRuntimeCSSIsNotServiceWorkerPrecached(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	w := httptest.NewRecorder()
	s.handleServiceWorker(w, httptest.NewRequest("GET", "/sw.js", nil))
	if strings.Contains(w.Body.String(), "appPath('/static/css/runtime.css?v='") {
		t.Error("configuration-dependent runtime CSS was added to the static precache")
	}
	if !strings.Contains(w.Body.String(), "appPath('/static/css/runtime.css')") ||
		!strings.Contains(w.Body.String(), "withTimeout(fetch(request), NAV_TIMEOUT_MS)") ||
		!strings.Contains(w.Body.String(), "cachedResponse(request)") {
		t.Error("service worker does not fetch runtime CSS network-first")
	}
}

func TestRuntimeCSSDerivesAccessibleAccentForEachTheme(t *testing.T) {
	base, ok := parseAccent("#777777")
	if !ok {
		t.Fatal("valid accent was rejected")
	}
	dark := accessibleAccent(base, rgbColor{40, 42, 54}, true)
	light := accessibleAccent(base, rgbColor{255, 255, 255}, false)
	if got := contrastRatio(dark, rgbColor{40, 42, 54}); got < 4.5 {
		t.Errorf("dark accent contrast = %.2f, want >= 4.5", got)
	}
	if got := contrastRatio(light, rgbColor{255, 255, 255}); got < 4.5 {
		t.Errorf("light accent contrast = %.2f, want >= 4.5", got)
	}
}
