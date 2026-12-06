package server

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/common/i18n"
)

const (
	submitReplayTTL   = 10 * time.Minute
	submitReplayLimit = 10000
)

type submitReplayResponse struct {
	header http.Header
	status int
	body   []byte
}

type submitReplayEntry struct {
	done     chan struct{}
	expires  time.Time
	response submitReplayResponse
}

type submitResponseRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *submitResponseRecorder) Header() http.Header {
	return w.header
}

func (w *submitResponseRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *submitResponseRecorder) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(body)
}

func newSubmitID() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (s *Server) replayTime() time.Time {
	if s.submitReplayNow != nil {
		return s.submitReplayNow()
	}
	return time.Now()
}

func validSubmitID(value string) bool {
	if len(value) != 43 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && len(raw) == 32 && base64.RawURLEncoding.EncodeToString(raw) == value
}

func (s *Server) submitReplayMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		if !strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html") {
			next.ServeHTTP(w, r)
			return
		}
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType != "application/x-www-form-urlencoded" && mediaType != "multipart/form-data" {
			next.ServeHTTP(w, r)
			return
		}
		var parseErr error
		if mediaType == "multipart/form-data" {
			parseErr = r.ParseMultipartForm(32 << 10)
		} else {
			parseErr = r.ParseForm()
		}
		if parseErr != nil {
			writeSubmitReplayError(w, r, "errors.bad_request", http.StatusBadRequest)
			return
		}
		submitID := r.PostForm.Get("submit_id")
		if submitID == "" {
			writeSubmitReplayError(w, r, "errors.bad_request", http.StatusBadRequest)
			return
		}
		if !validSubmitID(submitID) {
			writeSubmitReplayError(w, r, "errors.invalid_format", http.StatusBadRequest)
			return
		}

		now := s.replayTime()
		s.submitReplayMu.Lock()
		if s.submitReplay == nil {
			s.submitReplay = make(map[string]*submitReplayEntry)
		}
		for id, entry := range s.submitReplay {
			select {
			case <-entry.done:
				if !entry.expires.After(now) {
					delete(s.submitReplay, id)
				}
			default:
			}
		}
		entry, exists := s.submitReplay[submitID]
		if !exists {
			if len(s.submitReplay) >= submitReplayLimit {
				s.submitReplayMu.Unlock()
				writeSubmitReplayError(w, r, "errors.server_error", http.StatusServiceUnavailable)
				return
			}
			entry = &submitReplayEntry{done: make(chan struct{})}
			s.submitReplay[submitID] = entry
		}
		s.submitReplayMu.Unlock()

		if exists {
			select {
			case <-entry.done:
				replaySubmitResponse(w, entry.response)
			case <-r.Context().Done():
				writeSubmitReplayError(w, r, "errors.server_error", http.StatusRequestTimeout)
			}
			return
		}

		recorder := &submitResponseRecorder{header: make(http.Header)}
		next.ServeHTTP(recorder, r)
		if recorder.status == 0 {
			recorder.status = http.StatusOK
		}
		response := submitReplayResponse{
			header: recorder.header.Clone(),
			status: recorder.status,
			body:   append([]byte(nil), recorder.body.Bytes()...),
		}
		s.submitReplayMu.Lock()
		entry.response = response
		entry.expires = s.replayTime().Add(submitReplayTTL)
		close(entry.done)
		s.submitReplayMu.Unlock()
		replaySubmitResponse(w, response)
	})
}

func writeSubmitReplayError(w http.ResponseWriter, r *http.Request, key string, status int) {
	http.Error(w, i18n.Translate(i18n.LangFromRequest(r), key), status)
}

func replaySubmitResponse(w http.ResponseWriter, response submitReplayResponse) {
	for key, values := range response.header {
		w.Header().Del(key)
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.status)
	_, _ = w.Write(response.body)
}
