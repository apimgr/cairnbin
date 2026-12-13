// Package retry implements the PART 9 "Retry and Backoff" policy: transient
// failures are retried with exponential backoff (0s, 1s, 2s, 4s, 8s, capped at
// 30s); client errors and other permanent failures are returned immediately.
package retry

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// MaxBackoff caps any single wait between attempts.
const MaxBackoff = 30 * time.Second

// Delays is the wait before each attempt. It is a variable so tests can
// shorten it.
var Delays = []time.Duration{0, 1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// StatusError reports an unexpected HTTP status from an outbound request.
type StatusError struct {
	Code       int
	URL        string
	RetryAfter string
}

// DoHTTP executes an idempotent HTTP request with bounded exponential backoff.
// Only safe methods and the transient statuses in the CLI contract are retried.
func DoHTTP(client *http.Client, req *http.Request, retries int, baseDelay time.Duration) (*http.Response, error) {
	if !httpRetrySafeMethod(req.Method) {
		return client.Do(req)
	}
	if retries < 0 {
		retries = 0
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			delay := baseDelay
			for n := 1; n < attempt && delay < MaxBackoff; n++ {
				delay *= 2
			}
			if delay > MaxBackoff {
				delay = MaxBackoff
			}
			var statusErr *StatusError
			if errors.As(lastErr, &statusErr) {
				if retryAfter, ok := retryAfterDelay(statusErr.RetryAfter); ok {
					delay = retryAfter
				} else if delay > 0 {
					delay += time.Duration(rand.Int63n(int64(delay/2) + 1))
					if delay > MaxBackoff {
						delay = MaxBackoff
					}
				}
			} else if delay > 0 {
				delay += time.Duration(rand.Int63n(int64(delay/2) + 1))
				if delay > MaxBackoff {
					delay = MaxBackoff
				}
			}
			timer := time.NewTimer(delay)
			select {
			case <-req.Context().Done():
				timer.Stop()
				return nil, req.Context().Err()
			case <-timer.C:
			}
			if req.GetBody != nil {
				body, err := req.GetBody()
				if err != nil {
					return nil, err
				}
				req.Body = body
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			if !IsRetryable(err) {
				return nil, err
			}
			continue
		}
		if !httpRetryableStatus(resp.StatusCode) {
			return resp, nil
		}
		_ = resp.Body.Close()
		lastErr = &StatusError{Code: resp.StatusCode, URL: req.URL.String(), RetryAfter: resp.Header.Get("Retry-After")}
	}
	return nil, lastErr
}

func httpRetrySafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func httpRetryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests ||
		status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func retryAfterDelay(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		maxSeconds := int64((1<<63 - 1) / int64(time.Second))
		if seconds > maxSeconds {
			return time.Duration(1<<63 - 1), true
		}
		return time.Duration(seconds) * time.Second, true
	}
	if when, err := http.ParseTime(value); err == nil {
		if delay := time.Until(when); delay > 0 {
			return delay, true
		}
		return 0, true
	}
	return 0, false
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("get %s: status %d", e.URL, e.Code)
}

// IsRetryable reports whether err is transient: a deadline or timeout, a
// refused or reset connection, or an HTTP 503. 4xx responses never retry.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	var se *StatusError
	return errors.As(err, &se) && se.Code == 503
}

// Do runs fn until it succeeds, returns a non-retryable error, the schedule is
// exhausted (the last error is returned) or ctx ends.
func Do(ctx context.Context, fn func() error) error {
	var lastErr error
	for attempt, wait := range Delays {
		if attempt > 0 {
			if wait > MaxBackoff {
				wait = MaxBackoff
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		err := fn()
		if err == nil {
			return nil
		}
		if !IsRetryable(err) {
			return err
		}
		lastErr = err
	}
	return lastErr
}
