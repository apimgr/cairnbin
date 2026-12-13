package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func TestPrivacyPageShowsDeploymentSpecificStorageAndConditionalCCPA(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Privacy.Data.StoredOnServer = false
	s := newMinimalServer(cfg)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	render := func() string {
		t.Helper()
		response := httptest.NewRecorder()
		s.handlePrivacy(response, httptest.NewRequest(http.MethodGet, "http://example.test/server/privacy", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("GET /server/privacy status = %d", response.Code)
		}
		return response.Body.String()
	}

	body := render()
	if !strings.Contains(body, "store data outside its own server") {
		t.Error("privacy page does not disclose the configured offsite storage")
	}
	if !strings.Contains(body, "Your data is stored outside this server") {
		t.Error("privacy summary does not identify configured offsite storage")
	}
	if !strings.Contains(body, "Delete resources you created anytime with your owner token.") {
		t.Error("privacy summary omits the owner-token deletion explanation")
	}
	for _, markup := range []string{`id="summary" class="section-card privacy-summary"`, `class="grid key-points"`, `class="alert alert-info key-point"`} {
		if !strings.Contains(body, markup) {
			t.Errorf("privacy summary is missing required AI.md markup %q", markup)
		}
	}
	if strings.Contains(body, `id="ccpa-opt-out"`) {
		t.Error("privacy page renders CCPA controls while data is not sold")
	}
	if !strings.Contains(body, `id="ccpa-notice"`) || !strings.Contains(body, "We do not sell your personal information") {
		t.Error("privacy page omits the CCPA notice while data is not sold")
	}

	s.cfg.Server.Privacy.Data.Sold = true
	body = render()
	if !strings.Contains(body, `class="alert alert-warning key-point key-point-warning"`) {
		t.Error("privacy summary omits the warning key point when data is sold")
	}
	if !strings.Contains(body, `id="ccpa-opt-out"`) {
		t.Error("privacy page omits CCPA controls while data is sold")
	}
}
