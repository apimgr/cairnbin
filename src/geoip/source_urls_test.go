package geoip

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestRemoteDataSourceURLs(t *testing.T) {
	urls := map[string]string{
		"asn":       urlASN,
		"country":   urlCountry,
		"city_ipv4": urlCityV4,
		"city_ipv6": urlCityV6,
	}
	client := &http.Client{Timeout: 10 * time.Second}
	for id, sourceURL := range urls {
		t.Run(id, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			request, err := http.NewRequestWithContext(ctx, http.MethodHead, sourceURL, nil)
			if err != nil {
				t.Fatalf("source %s URL %s: %v", id, sourceURL, err)
			}
			response, err := client.Do(request)
			if err != nil {
				t.Skipf("network unavailable; skipped source %s URL %s: %v", id, sourceURL, err)
			}
			if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
				_ = response.Body.Close()
				t.Fatalf("source %s URL %s returned HTTP %d", id, sourceURL, response.StatusCode)
			}
			fallback := response.StatusCode == http.StatusMethodNotAllowed || response.StatusCode == http.StatusNotImplemented
			_ = response.Body.Close()
			if !fallback {
				return
			}

			request, err = http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
			if err != nil {
				t.Fatalf("source %s URL %s: %v", id, sourceURL, err)
			}
			request.Header.Set("Range", "bytes=0-0")
			response, err = client.Do(request)
			if err != nil {
				t.Skipf("network unavailable; skipped ranged check for source %s URL %s: %v", id, sourceURL, err)
			}
			defer func() { _ = response.Body.Close() }()
			if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
				t.Fatalf("source %s URL %s returned HTTP %d", id, sourceURL, response.StatusCode)
			}
			if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, 1)); err != nil {
				t.Fatalf("read first byte from source %s URL %s: %v", id, sourceURL, err)
			}
		})
	}
}
