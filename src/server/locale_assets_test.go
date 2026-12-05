package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/go-chi/chi/v5"
)

func TestLocaleAssetRouteServesEmbeddedLanguage(t *testing.T) {
	router := chi.NewRouter()
	server := &Server{}
	router.Get("/locales/{lang}.json", server.handleLocale)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/locales/en.json", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("GET locale status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	if recorder.Body.Len() == 0 {
		t.Fatal("locale response body is empty")
	}
	want, err := i18n.LocaleFS().ReadFile("locales/en.json")
	if err != nil {
		t.Fatalf("embedded English locale is unavailable: %v", err)
	}
	if !bytes.Equal(recorder.Body.Bytes(), want) {
		t.Fatal("locale response differs from embedded English locale")
	}

	headRouter := headRequestMiddleware(router)
	headRecorder := httptest.NewRecorder()
	headRouter.ServeHTTP(headRecorder, httptest.NewRequest(http.MethodHead, "/locales/en.json", nil))
	if headRecorder.Code != http.StatusOK || headRecorder.Body.Len() != 0 {
		t.Fatalf("HEAD locale response = status %d, body length %d", headRecorder.Code, headRecorder.Body.Len())
	}
}

func TestLocaleAssetRouteRejectsUnknownLanguage(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/locales/{lang}.json", (&Server{}).handleLocale)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/locales/xx.json", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown locale status = %d, want %d", recorder.Code, http.StatusNotFound)
	}
}
