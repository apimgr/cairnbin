package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"time"
)

const inFlightRetention = 5 * time.Second

type inFlightResponse struct {
	header http.Header
	status int
	body   []byte
}

type inFlightEntry struct {
	done     chan struct{}
	response inFlightResponse
}

type inFlightRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *inFlightRecorder) Header() http.Header { return w.header }

func (w *inFlightRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *inFlightRecorder) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(body)
}

func (s *Server) inFlightGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		var body []byte
		var err error
		if r.Body != nil {
			body, err = io.ReadAll(r.Body)
		}
		if err != nil {
			s.rejectOversizedRequestBody(w, r)
			return
		}
		if r.Body != nil {
			_ = r.Body.Close()
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		bodyHash := sha256.Sum256(body)
		identity := inFlightRequestIdentity(r)
		keyValue := strings.Join([]string{identity, r.Method, r.URL.RequestURI(), hex.EncodeToString(bodyHash[:])}, "\x00")
		keyHash := sha256.Sum256([]byte(keyValue))
		key := hex.EncodeToString(keyHash[:])

		s.inFlightMu.Lock()
		if s.inFlight == nil {
			s.inFlight = make(map[string]*inFlightEntry)
		}
		entry, exists := s.inFlight[key]
		if !exists {
			entry = &inFlightEntry{done: make(chan struct{})}
			s.inFlight[key] = entry
		}
		s.inFlightMu.Unlock()

		if exists {
			select {
			case <-entry.done:
				replayInFlightResponse(w, entry.response)
			case <-r.Context().Done():
				return
			}
			return
		}

		recorder := &inFlightRecorder{header: make(http.Header)}
		next.ServeHTTP(recorder, r)
		if recorder.status == 0 {
			recorder.status = http.StatusOK
		}
		response := inFlightResponse{
			header: recorder.header.Clone(),
			status: recorder.status,
			body:   append([]byte(nil), recorder.body.Bytes()...),
		}

		s.inFlightMu.Lock()
		entry.response = response
		close(entry.done)
		retention := s.inFlightRetention
		if retention <= 0 {
			retention = inFlightRetention
		}
		time.AfterFunc(retention, func() {
			s.inFlightMu.Lock()
			if s.inFlight[key] == entry {
				delete(s.inFlight, key)
			}
			s.inFlightMu.Unlock()
		})
		s.inFlightMu.Unlock()
		replayInFlightResponse(w, response)
	})
}

func inFlightRequestIdentity(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		hash := sha256.Sum256([]byte(strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))))
		return "bearer:" + hex.EncodeToString(hash[:])
	}
	if cookie, err := r.Cookie(ownerCookieName); err == nil && cookie.Value != "" {
		hash := sha256.Sum256([]byte(cookie.Value))
		return "owner-cookie:" + hex.EncodeToString(hash[:])
	}
	return "ip:" + clientIP(r)
}

func replayInFlightResponse(w http.ResponseWriter, response inFlightResponse) {
	for key, values := range response.header {
		w.Header().Del(key)
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.status)
	_, _ = w.Write(response.body)
}
