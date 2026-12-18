package geoipfixture

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"time"
)

var metadataMarker = []byte("\xAB\xCD\xEFMaxMind.com")

// WriteDatabases creates minimal valid GeoIP databases for isolated tests.
func WriteDatabases(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	databases := []struct {
		name      string
		typeName  string
		ipVersion uint64
	}{
		{"origin-asn.mmdb", "ASN (compat=GeoLite2-ASN)", 6},
		{"user-country.mmdb", "Country (compat=GeoLite2-Country)", 6},
		{"dbip-city-ipv4.mmdb", "city ipv4", 4},
		{"dbip-city-ipv6.mmdb", "city ipv6", 6},
	}
	for _, database := range databases {
		if err := os.WriteFile(filepath.Join(dir, database.name), minimalMMDB(database.typeName, database.ipVersion), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func minimalMMDB(databaseType string, ipVersion uint64) []byte {
	keys := []string{"binary_format_major_version", "binary_format_minor_version", "build_epoch", "database_type", "description", "ip_version", "languages", "node_count", "record_size"}
	values := [][]byte{uintValue(2), uintValue(0), uintValue(uint64(time.Now().Unix())), stringValue(databaseType), mapValue([]string{"en"}, [][]byte{stringValue("test fixture")}), uintValue(ipVersion), arrayValue([]string{"en"}), uintValue(1), uintValue(24)}
	out := []byte{0, 0, 17, 0, 0, 17}
	out = append(out, make([]byte, 16)...)
	out = append(out, mapValue(nil, nil)...)
	out = append(out, metadataMarker...)
	return append(out, mapValue(keys, values)...)
}

func control(kind byte, size int) byte { return kind<<5 | byte(size) }

func stringValue(value string) []byte {
	length := len(value)
	var encoded []byte
	switch {
	case length < 29:
		encoded = []byte{control(2, length)}
	case length <= 284:
		encoded = []byte{control(2, 29), byte(length - 29)}
	default:
		extra := length - 285
		encoded = []byte{control(2, 30), byte(extra >> 8), byte(extra)}
	}
	return append(encoded, value...)
}

func uintValue(value uint64) []byte {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	start := 0
	for start < len(encoded) && encoded[start] == 0 {
		start++
	}
	if start == len(encoded) {
		return []byte{control(5, 0)}
	}
	size := len(encoded) - start
	if size <= 2 {
		return append([]byte{control(5, size)}, encoded[start:]...)
	}
	if size <= 4 {
		return append([]byte{control(6, size)}, encoded[start:]...)
	}
	return append([]byte{byte(size), 2}, encoded[start:]...)
}

func mapValue(keys []string, values [][]byte) []byte {
	encoded := []byte{control(7, len(keys))}
	for index, key := range keys {
		encoded = append(encoded, stringValue(key)...)
		encoded = append(encoded, values[index]...)
	}
	return encoded
}

func arrayValue(values []string) []byte {
	encoded := []byte{byte(len(values)), 4}
	for _, value := range values {
		encoded = append(encoded, stringValue(value)...)
	}
	return encoded
}
