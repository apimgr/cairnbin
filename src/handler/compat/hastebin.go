package compat

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/apimgr/cairnbin/src/metric"
	"github.com/apimgr/cairnbin/src/model"
)

const hastebinMaxLength = 400000

// HastebinCreate implements haste-server POST /documents. It accepts a raw
// body or a multipart `data` field and returns the target JSON response.
func (c *Handler) HastebinCreate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, c.effectiveReadLimit())
	var content []byte
	mediaType, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaErr == nil && mediaType == "multipart/form-data" {
		if err := r.ParseMultipartForm(32 << 10); err != nil {
			if isMaxBytesErr(err) {
				writeHasteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"message": "Document exceeds maximum length."})
			} else {
				writeHasteJSON(w, http.StatusBadRequest, map[string]string{"message": "Connection error."})
			}
			return
		}
		if r.MultipartForm != nil {
			defer func() {
				if err := r.MultipartForm.RemoveAll(); err != nil {
					log.Printf("hastebin: remove multipart temp files failed: %v", err)
				}
			}()
		}
		content = []byte(r.FormValue("data"))
	} else {
		var err error
		content, err = io.ReadAll(r.Body)
		if err != nil {
			if isMaxBytesErr(err) {
				writeHasteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"message": "Document exceeds maximum length."})
			} else {
				writeHasteJSON(w, http.StatusInternalServerError, map[string]string{"message": "Connection error."})
			}
			return
		}
	}
	if len(content) > hastebinMaxLength {
		writeHasteJSON(w, http.StatusBadRequest, map[string]string{"message": "Document exceeds maximum length."})
		return
	}

	pasteID, _, err := c.ph.CreatePasteInternal("", string(content), "text", model.VisibilityPublic, 0, nil, 10)
	if err != nil {
		writeHasteJSON(w, http.StatusInternalServerError, map[string]string{"message": "Error adding document."})
		return
	}
	writeHasteJSON(w, http.StatusOK, map[string]string{"key": pasteID})
}

// HastebinGet implements haste-server GET /documents/{id}, including the
// target's optional representation suffix.
func (c *Handler) HastebinGet(w http.ResponseWriter, r *http.Request) {
	id := strings.SplitN(chi.URLParam(r, "id"), ".", 2)[0]
	paste, err := c.db.GetPasteByID(id)
	if err != nil || paste == nil || c.ph.ContentRestricted(r, id) || (paste.ExpiresAt != nil && paste.ExpiresAt.Before(time.Now())) {
		if paste != nil && paste.ExpiresAt != nil && paste.ExpiresAt.Before(time.Now()) {
			if err := c.db.DeletePaste(id); err != nil {
				log.Printf("hastebin: delete expired paste %s failed: %v", id, err)
			}
		}
		writeHasteJSON(w, http.StatusNotFound, map[string]string{"message": "Document not found."}, r)
		return
	}
	if _, burned, err := c.db.IncrementViewsAndCheckBurn(id); err == nil && burned {
		c.ph.InvalidatePasteCache(id)
		metric.PastesDeletedTotal.Inc()
	}
	writeHasteJSON(w, http.StatusOK, map[string]string{"data": paste.Content, "key": paste.ID}, r)
}

// HastebinRaw implements the pinned target's GET /raw/{id} response contract.
func (c *Handler) HastebinRaw(w http.ResponseWriter, r *http.Request) {
	id := strings.SplitN(chi.URLParam(r, "id"), ".", 2)[0]
	paste, err := c.db.GetPasteByID(id)
	if err != nil || paste == nil || c.ph.ContentRestricted(r, id) || (paste.ExpiresAt != nil && paste.ExpiresAt.Before(time.Now())) {
		if paste != nil && paste.ExpiresAt != nil && paste.ExpiresAt.Before(time.Now()) {
			if err := c.db.DeletePaste(id); err != nil {
				log.Printf("hastebin: delete expired raw paste %s failed: %v", id, err)
			}
		}
		writeHasteJSON(w, http.StatusNotFound, map[string]string{"message": "Document not found."}, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.WriteString(w, paste.Content); err != nil {
		log.Printf("hastebin: write raw document failed: %v", err)
	}
}

func writeHasteJSON(w http.ResponseWriter, status int, value interface{}, request ...*http.Request) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		log.Printf("hastebin: encode response failed: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if len(request) > 0 && request[0].Method == http.MethodHead {
		return
	}
	if _, err := w.Write(bytes.TrimSuffix(body.Bytes(), []byte("\n"))); err != nil {
		log.Printf("hastebin: write response failed: %v", err)
	}
}
