package geoip

import (
	"os"
	"testing"
	"time"
)

// TestMain shortens GeoIP download retries so unreachable-source tests remain fast.
func TestMain(m *testing.M) {
	geoIPRetryBaseDelay = time.Millisecond
	os.Exit(m.Run())
}
