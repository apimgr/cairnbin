package app

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/geoipfixture"
)

func writeAppGeoIPFixtures(t *testing.T, root string, uid, gid int) {
	t.Helper()
	dataDir := filepath.Join(root, "data")
	securityDir := filepath.Join(dataDir, "security")
	geoIPDir := filepath.Join(securityDir, "geoip")
	if err := os.MkdirAll(geoIPDir, 0o750); err != nil {
		t.Fatalf("create GeoIP fixture directory: %v", err)
	}
	for _, path := range []string{dataDir, securityDir, geoIPDir} {
		if err := os.Chown(path, uid, gid); err != nil {
			t.Fatalf("assign GeoIP fixture directory ownership: %v", err)
		}
	}
	if err := os.Chmod(dataDir, 0o755); err != nil {
		t.Fatalf("set data fixture directory mode: %v", err)
	}
	if err := os.Chmod(securityDir, 0o700); err != nil {
		t.Fatalf("set security fixture directory mode: %v", err)
	}
	if err := os.Chmod(geoIPDir, 0o750); err != nil {
		t.Fatalf("set GeoIP fixture directory mode: %v", err)
	}
	if err := geoipfixture.WriteDatabases(geoIPDir); err != nil {
		t.Fatalf("write GeoIP fixtures: %v", err)
	}
	for _, name := range []string{"origin-asn.mmdb", "user-country.mmdb", "dbip-city-ipv4.mmdb", "dbip-city-ipv6.mmdb"} {
		if err := os.Chown(filepath.Join(geoIPDir, name), uid, gid); err != nil {
			t.Fatalf("assign GeoIP fixture ownership for %s: %v", name, err)
		}
	}
}

func startAppSMTPFixture(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("start local SMTP fixture: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = connection.Close() }()
		_, _ = io.WriteString(connection, "220 localhost ESMTP test\r\n")
		reader := bufio.NewReader(connection)
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				return
			}
			command := strings.ToUpper(strings.TrimSpace(line))
			if strings.HasPrefix(command, "QUIT") {
				_, _ = io.WriteString(connection, "221 localhost closing connection\r\n")
				return
			}
			_, _ = io.WriteString(connection, "250 localhost\r\n")
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}
