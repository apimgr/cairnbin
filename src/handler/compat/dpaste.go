package compat

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/apimgr/cairnbin/src/model"
)

//go:embed testdata/dpaste_not_found.html
var dpasteNotFoundPage string

// DpasteCreate implements the current documented POST /api/v2/ endpoint.
func (c *Handler) DpasteCreate(w http.ResponseWriter, r *http.Request) {
	if err := c.parseFormLimited(w, r); err != nil {
		if errors.Is(err, errCompatBodyTooLarge) {
			http.Error(w, "content exceeds the maximum allowed size", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	content := r.FormValue("content")
	if strings.TrimSpace(content) == "" {
		http.Error(w, "This field is required.", http.StatusBadRequest)
		return
	}
	title := r.FormValue("title")
	syntax := r.FormValue("syntax")
	if syntax == "" {
		syntax = "text"
	}
	var expiresAt *time.Time
	if raw := r.FormValue("expiry_days"); raw != "" {
		days, err := strconv.Atoi(raw)
		if err != nil || days < 0 {
			http.Error(w, "invalid expiry_days", http.StatusBadRequest)
			return
		}
		if days > 0 {
			expires := time.Now().Add(time.Duration(days) * 24 * time.Hour)
			expiresAt = &expires
		}
	}
	id, _, err := c.ph.CreatePasteInternal(title, content, syntax, model.VisibilityPublic, 0, expiresAt)
	if err != nil {
		http.Error(w, "could not create snippet", http.StatusInternalServerError)
		return
	}
	itemURL := strings.TrimRight(c.origin(r), "/") + "/" + id
	w.Header().Set("Location", itemURL)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if expiresAt != nil {
		w.Header().Set("Expires", expiresAt.UTC().Format(http.TimeFormat))
	}
	w.WriteHeader(http.StatusCreated)
	if _, err := w.Write([]byte(itemURL)); err != nil {
		log.Printf("dpaste: write create response failed: %v", err)
	}
}

func (c *Handler) dpasteNotFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	w.WriteHeader(http.StatusNotFound)
	if _, err := io.WriteString(w, dpasteNotFoundPage); err != nil {
		log.Printf("dpaste: write unsupported-route response failed: %v", err)
	}
}

// DpasteItemDetail returns public paste metadata in dpaste's keyed JSON shape.
func (c *Handler) DpasteItemDetail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	paste, err := c.db.GetPasteByID(id)
	if err != nil || paste == nil || paste.Visibility != model.VisibilityPublic || c.ph.ContentRestricted(r, id) || (paste.ExpiresAt != nil && paste.ExpiresAt.Before(time.Now())) {
		c.dpasteNotFound(w)
		return
	}
	var expiry string
	if paste.ExpiresAt != nil {
		expiry = paste.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	response := map[string]any{
		id: map[string]any{
			"title":     paste.Title,
			"syntax":    paste.Language,
			"expiry":    expiry,
			"size":      utf8.RuneCountInString(paste.Content),
			"poster_id": nil,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(response); err != nil {
		log.Printf("dpaste: encode item detail response failed: %v", err)
	}
}
