package compat

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/data"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/metric"
	"github.com/apimgr/cairnbin/src/model"
)

// ─── lenpaste compatibility ───────────────────────────────────────────────────

var errLenpasteAuthorTooLong = errors.New("lenpaste author metadata exceeds the target limit")

// LenCreate handles the pinned Lenpaste POST /api/v1/new route.
//
// Lenpaste form fields (per forkmgr/lcomrade-lenpaste's
// netshare.PasteAddFromForm wire protocol):
//
//	title          — paste title
//	body           — content
//	syntax         — language
//	expiration     — seconds until expiry (0/absent=never)
//	oneUse         — "true" maps to burn_after=1
//	createTokenHash — ignored (public instance)
func (c *Handler) LenCreate(w http.ResponseWriter, r *http.Request) {
	if err := c.parseFormLimited(w, r); err != nil {
		if errors.Is(err, errCompatBodyTooLarge) {
			writeLenpasteError(w, http.StatusRequestEntityTooLarge, "Payload Too Large")
			return
		}
		writeLenpasteError(w, http.StatusBadRequest, "Bad Request")
		return
	}

	content := r.FormValue("body")
	if content == "" {
		writeLenpasteError(w, http.StatusBadRequest, "Bad Request")
		return
	}

	title := strings.NewReplacer("\n", "", "\r", "", "\t", " ").Replace(r.FormValue("title"))
	if utf8.RuneCountInString(title) > 100 {
		writeLenpasteError(w, http.StatusRequestEntityTooLarge, "Payload Too Large")
		return
	}
	lang := r.FormValue("syntax")
	if lang == "" {
		lang = "plaintext"
	}
	if !lenpasteSyntaxValid(lang) {
		writeLenpasteError(w, http.StatusBadRequest, "Bad Request")
		return
	}

	burn := 0
	useOnce, boolErr := config.ParseBool(r.FormValue("oneUse"), false)
	if boolErr == nil && useOnce {
		burn = 1
	}
	content, ok := normalizeLenpasteLineEnd(content, r.FormValue("lineEnd"))
	if !ok {
		writeLenpasteError(w, http.StatusBadRequest, "Bad Request")
		return
	}

	var expiresAt *time.Time
	if rawExpiry := r.FormValue("expiration"); rawExpiry != "" {
		seconds, err := strconv.ParseInt(rawExpiry, 10, 64)
		if err != nil {
			writeLenpasteError(w, http.StatusBadRequest, "Bad Request")
			return
		}
		if seconds > int64((1<<63-1)/int64(time.Second)) {
			writeLenpasteError(w, http.StatusBadRequest, "Bad Request")
			return
		}
		if seconds > 0 {
			t := time.Now().Add(time.Duration(seconds) * time.Second)
			expiresAt = &t
		}
	}

	author, authorEmail, authorURL, err := lenpasteAuthors(r)
	if err != nil {
		writeLenpasteError(w, http.StatusRequestEntityTooLarge, "Payload Too Large")
		return
	}
	pasteID, _, err := c.ph.CreatePasteInternalWithAuthor(title, content, lang, model.VisibilityPublic, burn, expiresAt, author, authorEmail, authorURL)
	if err != nil {
		writeLenpasteError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	paste, err := c.db.GetPasteByID(pasteID)
	if err != nil || paste == nil {
		writeLenpasteError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	deleteTime := int64(0)
	if paste.ExpiresAt != nil {
		deleteTime = paste.ExpiresAt.Unix()
	}
	writeLenpasteJSON(w, http.StatusOK, struct {
		ID         string `json:"id"`
		CreateTime int64  `json:"createTime"`
		DeleteTime int64  `json:"deleteTime"`
	}{paste.ID, paste.CreatedAt.Unix(), deleteTime})
}

// LenRootCreate handles Lenpaste's browser form on its target Host.
func (c *Handler) LenRootCreate(w http.ResponseWriter, r *http.Request) {
	if err := c.parseFormLimited(w, r); err != nil {
		if errors.Is(err, errCompatBodyTooLarge) {
			http.Error(w, "Payload Too Large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	content := r.PostForm.Get("body")
	if content == "" {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	title := strings.NewReplacer("\n", "", "\r", "", "\t", " ").Replace(r.PostForm.Get("title"))
	if utf8.RuneCountInString(title) > 100 {
		http.Error(w, "Payload Too Large", http.StatusRequestEntityTooLarge)
		return
	}
	lang := r.PostForm.Get("syntax")
	if lang == "" {
		lang = "plaintext"
	}
	if !lenpasteSyntaxValid(lang) {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	content, ok := normalizeLenpasteLineEnd(content, r.PostForm.Get("lineEnd"))
	if !ok {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	var expiresAt *time.Time
	if rawExpiry := r.PostForm.Get("expiration"); rawExpiry != "" {
		seconds, err := strconv.ParseInt(rawExpiry, 10, 64)
		if err != nil || seconds < 0 || seconds > int64((1<<63-1)/int64(time.Second)) {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		if seconds > 0 {
			expires := time.Now().Add(time.Duration(seconds) * time.Second)
			expiresAt = &expires
		}
	}
	useOnce, err := config.ParseBool(r.PostForm.Get("oneUse"), false)
	if err != nil {
		useOnce = false
	}
	burn := 0
	if useOnce {
		burn = 1
	}
	author, authorEmail, authorURL, err := lenpasteAuthors(r)
	if err != nil {
		http.Error(w, "Payload Too Large", http.StatusRequestEntityTooLarge)
		return
	}
	pasteID, _, err := c.ph.CreatePasteInternalWithAuthor(title, content, lang, model.VisibilityPublic, burn, expiresAt, author, authorEmail, authorURL)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Location", "/"+pasteID)
	w.WriteHeader(http.StatusFound)
}

func lenpasteAuthors(r *http.Request) (string, string, string, error) {
	values := []string{r.PostForm.Get("author"), r.PostForm.Get("authorEmail"), r.PostForm.Get("authorURL")}
	for _, value := range values {
		if utf8.RuneCountInString(value) > 100 {
			return "", "", "", errLenpasteAuthorTooLong
		}
	}
	return values[0], values[1], values[2], nil
}

func lenpasteSyntaxValid(syntax string) bool {
	for _, language := range data.Languages() {
		if language == syntax {
			return true
		}
	}
	return false
}

func normalizeLenpasteLineEnd(content, lineEnd string) (string, bool) {
	if lineEnd != "" && !strings.EqualFold(lineEnd, "LF") && !strings.EqualFold(lineEnd, "CRLF") && !strings.EqualFold(lineEnd, "CR") {
		return "", false
	}
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	switch strings.ToLower(lineEnd) {
	case "crlf":
		return strings.ReplaceAll(content, "\n", "\r\n"), true
	case "cr":
		return strings.ReplaceAll(content, "\n", "\r"), true
	default:
		return content, true
	}
}

// LenGet handles the pinned Lenpaste GET /api/v1/get?id={id}&openOneUse=true
//
// When a paste has burn_after==1 and openOneUse is NOT set to "true", only
// {"id":"...","oneUse":true} is returned (body withheld), consistent with
// lenpaste behaviour for one-time pastes.
func (c *Handler) LenGet(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeLenpasteError(w, http.StatusBadRequest, "Bad Request")
		return
	}

	paste, err := c.db.GetPasteByID(id)
	if err != nil || paste == nil || c.ph.ContentRestricted(r, id) {
		writeLenpasteError(w, http.StatusNotFound, "Could not find ID")
		return
	}
	if paste.ExpiresAt != nil && paste.ExpiresAt.Before(time.Now()) {
		if deleteErr := c.db.DeletePaste(id); deleteErr != nil {
			writeLenpasteError(w, http.StatusInternalServerError, "Internal Server Error")
			return
		}
		writeLenpasteError(w, http.StatusNotFound, "Could not find ID")
		return
	}

	// Withhold body for one-time pastes unless the caller explicitly
	// acknowledges they want to consume it (openOneUse=true).
	if paste.BurnAfter == 1 && r.URL.Query().Get("openOneUse") != "true" {
		writeLenpastePaste(w, paste, true)
		return
	}

	views, burned, err := c.db.IncrementViewsAndCheckBurn(id)
	if err != nil {
		if errors.Is(err, database.ErrPasteNotFound) {
			writeLenpasteError(w, http.StatusNotFound, "Could not find ID")
		} else {
			writeLenpasteError(w, http.StatusInternalServerError, "Internal Server Error")
		}
		return
	}
	paste.Views = views
	if burned {
		c.ph.InvalidatePasteCache(id)
		metric.PastesDeletedTotal.Inc()
	}

	paste.DeleteTokenHash = ""
	writeLenpastePaste(w, paste, false)
}

func writeLenpastePaste(w http.ResponseWriter, paste *model.Paste, redacted bool) {
	if redacted {
		writeLenpasteJSON(w, http.StatusOK, struct {
			ID     string `json:"id"`
			OneUse bool   `json:"oneUse"`
		}{paste.ID, true})
		return
	}
	type pasteResponse struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		Body        string `json:"body"`
		CreateTime  int64  `json:"createTime"`
		DeleteTime  int64  `json:"deleteTime"`
		OneUse      bool   `json:"oneUse"`
		Syntax      string `json:"syntax"`
		Author      string `json:"author"`
		AuthorEmail string `json:"authorEmail"`
		AuthorURL   string `json:"authorURL"`
	}
	response := pasteResponse{
		ID:          paste.ID,
		Title:       paste.Title,
		Body:        paste.Content,
		CreateTime:  paste.CreatedAt.Unix(),
		DeleteTime:  expiryUnix(paste.ExpiresAt),
		OneUse:      paste.BurnAfter == 1,
		Syntax:      paste.Language,
		Author:      paste.Author,
		AuthorEmail: paste.AuthorEmail,
		AuthorURL:   paste.AuthorURL,
	}
	writeLenpasteJSON(w, http.StatusOK, response)
}

func writeLenpasteError(w http.ResponseWriter, status int, message string) {
	writeLenpasteJSON(w, status, struct {
		Code  int    `json:"code"`
		Error string `json:"error"`
	}{status, message})
}

func writeLenpasteJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("lenpaste: encode response failed: %v", err)
	}
}

// LenServerInfo handles GET /api/v1/getServerInfo (lenpaste compat).
func (c *Handler) LenServerInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"version":        c.version,
		"titleMaxlength": 100,
		"bodyMaxlength":  10 * 1024 * 1024,
		"maxLifeTime":    -1,
		"serverAbout":    "",
		"serverRules":    "",
		"adminName":      "",
		"adminMail":      "",
		"syntaxes":       data.Languages(),
	})
}
