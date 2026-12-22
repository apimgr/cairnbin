// Package retry implements the PART 9 retry policy for outbound calls.
package retry

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const maxBackoff = 30 * time.Second

// HTTPStatusError carries an HTTP status and its parsed Retry-After delay.
type HTTPStatusError struct {
	Status        int
	RetryAfter    time.Duration
	RetryAfterSet bool
	URL           string
}

// NewHTTPStatusError parses Retry-After into the typed failure for the helper.
func NewHTTPStatusError(status int, target, retryAfter string) *HTTPStatusError {
	delay, set := parseRetryAfter(retryAfter)
	return &HTTPStatusError{Status: status, RetryAfter: delay, RetryAfterSet: set, URL: target}
}

func (e *HTTPStatusError) Error() string {
	if e.URL == "" {
		return fmt.Sprintf("http status %d", e.Status)
	}
	return fmt.Sprintf("get %s: status %d", e.URL, e.Status)
}

// IsRetryable reports whether an error belongs to the shared retry set.
func IsRetryable(err error) bool {
	retry, _ := isRetryable(err)
	return retry
}

func isRetryable(err error) (bool, time.Duration) {
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Status {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true, statusErr.RetryAfter
		default:
			return false, 0
		}
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) {
		return true, 0
	}
	return false, 0
}

// DoHTTP retries an idempotent HTTP request using the PART 9 policy.
func DoHTTP(client *http.Client, req *http.Request, retries int, baseDelay time.Duration) (*http.Response, error) {
	if !httpRetrySafeMethod(req.Method) || (req.Body != nil && req.Body != http.NoBody && req.GetBody == nil) {
		return client.Do(req)
	}
	if retries < 0 {
		retries = 0
	}
	var response *http.Response
	attempts := 0
	err := withRetry(req.Context(), retries, baseDelay, func() error {
		if attempts > 0 && req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return err
			}
			req.Body = body
		}
		attempts++
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		if !httpRetryableStatus(resp.StatusCode) {
			response = resp
			return nil
		}
		_ = resp.Body.Close()
		retryAfter, retryAfterSet := parseRetryAfter(resp.Header.Get("Retry-After"))
		return &HTTPStatusError{
			Status:        resp.StatusCode,
			RetryAfter:    retryAfter,
			RetryAfterSet: retryAfterSet,
			URL:           req.URL.String(),
		}
	})
	if err != nil {
		return nil, err
	}
	return response, nil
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
	switch status {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func parseRetryAfter(value string) (time.Duration, bool) {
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
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	if delay := time.Until(when); delay > 0 {
		return delay, true
	}
	return 0, true
}

// withRetry makes one attempt plus up to retries more.
func withRetry(ctx context.Context, retries int, delay time.Duration, fn func() error) error {
	if retries < 0 {
		retries = 0
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			wait := retryDelay(delay, attempt)
			retry, retryAfter := isRetryable(lastErr)
			if !retry {
				return lastErr
			}
			var statusErr *HTTPStatusError
			if errors.As(lastErr, &statusErr) && statusErr.RetryAfterSet {
				wait = retryAfter
			}
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
				return lastErr
			}
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
		}
		if err := fn(); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if !IsRetryable(lastErr) || attempt == retries {
			return lastErr
		}
	}
	return lastErr
}

func retryDelay(base time.Duration, retryNumber int) time.Duration {
	if base <= 0 {
		return 0
	}
	wait := base
	for i := 1; i < retryNumber && wait < maxBackoff; i++ {
		if wait > maxBackoff/2 {
			wait = maxBackoff
			break
		}
		wait *= 2
	}
	if wait > maxBackoff {
		wait = maxBackoff
	}
	half := wait / 2
	return half + time.Duration(rand.Int64N(int64(wait-half)+1))
}

// Do retries an idempotent operation with the default server retry settings.
func Do(ctx context.Context, fn func() error) error {
	return DoWithPolicy(ctx, 3, time.Second, fn)
}

// DoWithPolicy applies the shared retry rules with caller-selected limits.
func DoWithPolicy(ctx context.Context, retries int, baseDelay time.Duration, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return withRetry(ctx, retries, baseDelay, fn)
}
