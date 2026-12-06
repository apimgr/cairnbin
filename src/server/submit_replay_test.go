package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func submitRequest(id string) *http.Request {
	form := url.Values{"submit_id": {id}, "choice": {"confirm"}}
	request := httptest.NewRequest(http.MethodPost, "/server/action", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "text/html")
	return request
}

func TestSubmitReplayReturnsFirstResultWithoutRepeatingAction(t *testing.T) {
	id, err := newSubmitID()
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	server := &Server{}
	handler := server.submitReplayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Set-Cookie", "action=done; Path=/")
		http.Redirect(w, httptest.NewRequest(http.MethodGet, "/result", nil), "/result", http.StatusSeeOther)
	}))
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, submitRequest(id))
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, submitRequest(id))

	if calls.Load() != 1 {
		t.Fatalf("action calls = %d, want 1", calls.Load())
	}
	for name, response := range map[string]*httptest.ResponseRecorder{"first": first, "replay": second} {
		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/result" {
			t.Errorf("%s response = %d Location %q", name, response.Code, response.Header().Get("Location"))
		}
		if response.Header().Get("Set-Cookie") != "action=done; Path=/" {
			t.Errorf("%s Set-Cookie = %q", name, response.Header().Get("Set-Cookie"))
		}
	}
}

func TestSubmitReplayExpiresAfterTenMinutes(t *testing.T) {
	id, err := newSubmitID()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)
	server := &Server{submitReplayNow: func() time.Time { return now }}
	var calls atomic.Int64
	handler := server.submitReplayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Redirect(w, httptest.NewRequest(http.MethodGet, "/done", nil), "/done", http.StatusSeeOther)
	}))
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, submitRequest(id))
	now = now.Add(submitReplayTTL + time.Second)
	afterExpiry := httptest.NewRecorder()
	handler.ServeHTTP(afterExpiry, submitRequest(id))
	if calls.Load() != 2 {
		t.Fatalf("action calls after replay expiry = %d, want 2", calls.Load())
	}
	if first.Code != http.StatusSeeOther || afterExpiry.Code != http.StatusSeeOther {
		t.Fatalf("responses = %d and %d, want redirects", first.Code, afterExpiry.Code)
	}
}

func TestSubmitReplaySerializesConcurrentDuplicates(t *testing.T) {
	id, err := newSubmitID()
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	entered := make(chan struct{})
	release := make(chan struct{})
	handler := (&Server{}).submitReplayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		http.Redirect(w, httptest.NewRequest(http.MethodGet, "/done", nil), "/done", http.StatusSeeOther)
	}))
	responses := make(chan *httptest.ResponseRecorder, 2)
	go func() {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, submitRequest(id))
		responses <- recorder
	}()
	<-entered
	go func() {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, submitRequest(id))
		responses <- recorder
	}()
	close(release)
	first, second := <-responses, <-responses
	if calls.Load() != 1 {
		t.Fatalf("action calls = %d, want 1", calls.Load())
	}
	if first.Code != http.StatusSeeOther || second.Code != http.StatusSeeOther || first.Header().Get("Location") != second.Header().Get("Location") {
		t.Fatalf("concurrent responses differ: first=%d %q second=%d %q", first.Code, first.Header().Get("Location"), second.Code, second.Header().Get("Location"))
	}
}

func TestSubmitReplayRequiresIDForHTMLFormAndIgnoresNonHTMLAndGet(t *testing.T) {
	var calls atomic.Int64
	handler := (&Server{}).submitReplayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	missing := httptest.NewRequest(http.MethodPost, "/server/action", strings.NewReader("choice=confirm"))
	missing.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	missing.Header.Set("Accept", "text/html")
	missingRecorder := httptest.NewRecorder()
	handler.ServeHTTP(missingRecorder, missing)
	if missingRecorder.Code != http.StatusBadRequest || calls.Load() != 0 {
		t.Fatalf("missing submit_id response = %d, handler calls = %d", missingRecorder.Code, calls.Load())
	}
	noAccept := httptest.NewRequest(http.MethodPost, "/server/action", strings.NewReader("choice=confirm"))
	noAccept.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noAcceptRecorder := httptest.NewRecorder()
	handler.ServeHTTP(noAcceptRecorder, noAccept)
	if noAcceptRecorder.Code != http.StatusNoContent || calls.Load() != 1 {
		t.Fatalf("non-HTML form response = %d, handler calls = %d", noAcceptRecorder.Code, calls.Load())
	}
	get := httptest.NewRequest(http.MethodGet, "/search?q=term", nil)
	getRecorder := httptest.NewRecorder()
	handler.ServeHTTP(getRecorder, get)
	if getRecorder.Code != http.StatusNoContent || calls.Load() != 2 {
		t.Fatalf("GET response = %d, handler calls = %d", getRecorder.Code, calls.Load())
	}
}
