package server

import (
	"net/http"
	"strings"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleLocale(w http.ResponseWriter, r *http.Request) {
	setStaticCacheHeaders(w, r)
	lang := chi.URLParam(r, "lang")
	if lang != strings.ToLower(lang) || !i18n.IsSupported(lang) {
		http.NotFound(w, r)
		return
	}
	content, err := i18n.LocaleFS().ReadFile("locales/" + lang + ".json")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}
