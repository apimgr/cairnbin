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
	if strings.Contains(body, `id="ccpa-opt-out"`) {
		t.Error("privacy page renders CCPA controls while data is not sold")
	}
	if !strings.Contains(body, `id="ccpa-notice"`) || !strings.Contains(body, "We do not sell your personal information") {
		t.Error("privacy page omits the CCPA notice while data is not sold")
	}

	s.cfg.Server.Privacy.Data.Sold = true
	body = render()
	if !strings.Contains(body, `id="ccpa-opt-out"`) {
		t.Error("privacy page omits CCPA controls while data is sold")
	}
}
