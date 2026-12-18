package server

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	deferInitialGeoIPDownloadsForTests = true
	os.Exit(m.Run())
}
