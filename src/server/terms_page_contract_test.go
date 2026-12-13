package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func TestBuiltInTermsUseApplicationNameAndUnitedStatesDefaults(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Web.SiteTitle = "Test Cairnbin"
	s := newMinimalServer(cfg)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	response := httptest.NewRecorder()
	s.handleTerms(response, httptest.NewRequest(http.MethodGet, "http://example.test/server/terms", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /server/terms status = %d", response.Code)
	}
	body := response.Body.String()
	for _, required := range []string{
		"Using Test Cairnbin means accepting these terms",
		"United States",
		"bypass rate limits or access controls",
		"/server/security/policy",
	} {
		if !strings.Contains(body, required) {
			t.Errorf("built-in terms omit %q", required)
		}
	}
	if strings.Contains(body, "jurisdiction in which the service operator is established") {
		t.Error("built-in terms still use an unspecified operator jurisdiction")
	}
}
