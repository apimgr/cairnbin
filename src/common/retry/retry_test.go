package retry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestDoRetriesTransientThenSucceeds(t *testing.T) {
	calls := 0
	err := withRetry(context.Background(), 2, 0, func() error {
		calls++
		if calls < 3 {
			return fmt.Errorf("dial: %w", syscall.ECONNREFUSED)
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDoDoesNotRetryClientErrors(t *testing.T) {
	calls := 0
	err := withRetry(context.Background(), 2, 0, func() error {
		calls++
		return &HTTPStatusError{Status: http.StatusNotFound, URL: "u"}
	})
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDoRetries503AndReturnsLastError(t *testing.T) {
	calls := 0
	err := withRetry(context.Background(), 2, 0, func() error {
		calls++
		return &HTTPStatusError{Status: http.StatusServiceUnavailable, URL: "u"}
	})
	var se *HTTPStatusError
	if !errors.As(err, &se) || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDoStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	err := withRetry(ctx, 2, time.Hour, func() error {
		return &HTTPStatusError{Status: http.StatusServiceUnavailable}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want canceled, got %v", err)
	}
}

func TestIsRetryable(t *testing.T) {
	if IsRetryable(nil) || IsRetryable(context.Canceled) || IsRetryable(errors.New("x")) {
		t.Error("non-transient errors must not retry")
	}
	if !IsRetryable(context.DeadlineExceeded) {
		t.Error("deadline must retry")
	}
	for _, status := range []int{408, 429, 502, 503, 504} {
		if !IsRetryable(&HTTPStatusError{Status: status}) {
			t.Errorf("status %d must retry", status)
		}
	}
	for _, status := range []int{400, 401, 500, 501} {
		if IsRetryable(&HTTPStatusError{Status: status}) {
			t.Errorf("status %d must not retry", status)
		}
	}
}

func TestDoHTTPRetriesTransientIdempotentRequests(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := DoHTTP(srv.Client(), req, 2, 0)
	if err != nil {
		t.Fatalf("DoHTTP: %v", err)
	}
	_ = resp.Body.Close()
	if got := requests.Load(); got != 3 {
		t.Fatalf("request count = %d, want 3", got)
	}
}

func TestDoHTTPDoesNotRetryNonIdempotentRequests(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	req, err := http.NewRequest(http.MethodPost, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := DoHTTP(srv.Client(), req, 3, 0)
	if err != nil {
		t.Fatalf("DoHTTP: %v", err)
	}
	_ = resp.Body.Close()
	if got := requests.Load(); got != 1 {
		t.Fatalf("request count = %d, want 1", got)
	}
}

func TestRetryDelayUsesHalfToFullBackoff(t *testing.T) {
	for _, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second} {
		got := retryDelay(want, 1)
		if got < want/2 || got > want {
			t.Fatalf("retryDelay(%s, 1) = %s, want [%s, %s]", want, got, want/2, want)
		}
	}
}

func TestRetryAfterIsParsedBeforeWithRetry(t *testing.T) {
	delay, ok := parseRetryAfter("0")
	if !ok || delay != 0 {
		t.Fatalf("parseRetryAfter(0) = %s, %t; want 0s, true", delay, ok)
	}
	if _, ok := parseRetryAfter("invalid"); ok {
		t.Fatal("invalid Retry-After was accepted")
	}
}
