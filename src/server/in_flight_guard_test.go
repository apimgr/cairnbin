package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func inFlightRequest(path, body, remoteAddr string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.RemoteAddr = remoteAddr
	return request
}

func TestInFlightGuardCoalescesConcurrentRequestsAndReplaysResponse(t *testing.T) {
	server := &Server{}
	var calls atomic.Int64
	entered := make(chan struct{})
	release := make(chan struct{})
	handler := server.inFlightGuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "choice=confirm" {
			t.Errorf("handler body = %q, error = %v", body, err)
		}
		close(entered)
		<-release
		w.Header().Add("Set-Cookie", "action=done; Path=/")
		w.WriteHeader(http.StatusSeeOther)
		_, _ = w.Write([]byte("redirected"))
	}))
	request := func() *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, inFlightRequest("/server/action", "choice=confirm", "192.0.2.1:1234"))
		return response
	}
	responses := make(chan *httptest.ResponseRecorder, 2)
	go func() { responses <- request() }()
	<-entered
	go func() { responses <- request() }()
	close(release)
	first, second := <-responses, <-responses
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
	for name, response := range map[string]*httptest.ResponseRecorder{"first": first, "duplicate": second} {
		if response.Code != http.StatusSeeOther || response.Body.String() != "redirected" {
			t.Errorf("%s response = %d %q", name, response.Code, response.Body.String())
		}
		if got := response.Header().Values("Set-Cookie"); len(got) != 1 || got[0] != "action=done; Path=/" {
			t.Errorf("%s Set-Cookie = %#v", name, got)
		}
	}
}

func TestInFlightGuardSeparatesRequestKeysAndExpiresCompletedKeys(t *testing.T) {
	server := &Server{inFlightRetention: 10 * time.Millisecond}
	var calls atomic.Int64
	handler := server.inFlightGuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	requests := []*http.Request{
		inFlightRequest("/server/action", "choice=confirm", "192.0.2.1:1234"),
		inFlightRequest("/server/action", "choice=cancel", "192.0.2.1:1234"),
		inFlightRequest("/server/other", "choice=confirm", "192.0.2.1:1234"),
		inFlightRequest("/server/action", "choice=confirm", "192.0.2.2:1234"),
	}
	for _, request := range requests {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusNoContent {
			t.Fatalf("response = %d, want %d", response.Code, http.StatusNoContent)
		}
	}
	if got := calls.Load(); got != int64(len(requests)) {
		t.Fatalf("separate request keys called handler %d times, want %d", got, len(requests))
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, inFlightRequest("/server/action", "choice=confirm", "192.0.2.1:1234"))
	if got := calls.Load(); got != int64(len(requests)) {
		t.Fatalf("duplicate during retention called handler %d times, want %d", got, len(requests))
	}
	deadline := time.Now().Add(time.Second)
	for calls.Load() == int64(len(requests)) && time.Now().Before(deadline) {
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, inFlightRequest("/server/action", "choice=confirm", "192.0.2.1:1234"))
		if calls.Load() == int64(len(requests)) {
			time.Sleep(time.Millisecond)
		}
	}
	if got := calls.Load(); got != int64(len(requests)+1) {
		t.Fatalf("handler calls after key expiry = %d, want %d", got, len(requests)+1)
	}
}

func TestInFlightGuardUsesBearerIdentityAndIgnoresNonPost(t *testing.T) {
	server := &Server{inFlightRetention: time.Second}
	var calls atomic.Int64
	handler := server.inFlightGuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, token := range []string{"own_first", "own_second"} {
		request := inFlightRequest("/api/v1/action", "choice=confirm", "192.0.2.1:1234")
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
	}
	get := httptest.NewRequest(http.MethodGet, "/search?q=term", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, get)
	if calls.Load() != 3 {
		t.Fatalf("handler calls = %d, want 3", calls.Load())
	}
}
