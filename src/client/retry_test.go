package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/common/retry"
)

func TestDoWithRetryRetriesIdempotentRequestStatuses(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := &client{retry: 2, retryDelay: time.Nanosecond}
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.doWithRetry(srv.Client(), req)
	if err != nil {
		t.Fatalf("doWithRetry: %v", err)
	}
	_ = resp.Body.Close()
	if got := requests.Load(); got != 3 {
		t.Fatalf("request count = %d, want 3", got)
	}
}

func TestDoWithRetryDoesNotRetryNonIdempotentRequest(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c := &client{retry: 3, retryDelay: time.Nanosecond}
	req, err := http.NewRequest(http.MethodPost, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.doWithRetry(srv.Client(), req)
	if err != nil {
		t.Fatalf("doWithRetry: %v", err)
	}
	_ = resp.Body.Close()
	if got := requests.Load(); got != 1 {
		t.Fatalf("request count = %d, want 1", got)
	}
}

func TestDoWithRetryReturnsLocalizedFinalStatus(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := &client{retry: 3, retryDelay: time.Nanosecond}
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	setUILang("en")
	resp, err := c.doWithRetry(srv.Client(), req)
	if resp != nil {
		_ = resp.Body.Close()
		t.Fatal("response = non-nil, want exhausted retry status error")
	}
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("error = %v, want localized status error containing 503", err)
	}
	if got := requests.Load(); got != 4 {
		t.Fatalf("request count = %d, want 4", got)
	}
}

func TestHTTPStatusErrorCarriesRetryAfter(t *testing.T) {
	want := 2 * time.Second
	err := &retry.HTTPStatusError{Status: http.StatusTooManyRequests, RetryAfter: want, RetryAfterSet: true}
	var got *retry.HTTPStatusError
	if !errors.As(err, &got) || got.Status != http.StatusTooManyRequests || got.RetryAfter != want || !got.RetryAfterSet {
		t.Fatalf("typed status = %#v, want status and parsed Retry-After", got)
	}
}
