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

func fast(t *testing.T) {
	t.Helper()
	old := Delays
	Delays = []time.Duration{0, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { Delays = old })
}

func TestDoRetriesTransientThenSucceeds(t *testing.T) {
	fast(t)
	calls := 0
	err := Do(context.Background(), func() error {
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
	fast(t)
	calls := 0
	err := Do(context.Background(), func() error {
		calls++
		return &StatusError{Code: 404, URL: "u"}
	})
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDoRetries503AndReturnsLastError(t *testing.T) {
	fast(t)
	calls := 0
	err := Do(context.Background(), func() error {
		calls++
		return &StatusError{Code: 503, URL: "u"}
	})
	var se *StatusError
	if !errors.As(err, &se) || calls != len(Delays) {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDoStopsOnContextCancel(t *testing.T) {
	old := Delays
	Delays = []time.Duration{0, time.Hour}
	defer func() { Delays = old }()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	err := Do(ctx, func() error { return &StatusError{Code: 503} })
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
