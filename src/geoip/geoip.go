// Package geoip provides GeoIP lookup and country-blocking middleware using
// ip-location-db MMDB files. City data is CC BY 4.0 licensed and requires attribution.
// Databases are downloaded on first use and stored in a configurable directory.
// The package uses maxminddb-golang directly because ip-location-db uses
// non-MaxMind database_type strings that geoip2-golang rejects.
package geoip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/common/retry"
	"github.com/apimgr/cairnbin/src/common/sourcehealth"
	maxminddb "github.com/oschwald/maxminddb-golang"
)

// Database URLs from sapics/ip-location-db GitHub Releases. Files are
// validated using MMDB metadata and known public IP lookups.
// PART 19 requires separate IPv4 and IPv6 city databases (dbip-city-ipv4.mmdb,
// dbip-city-ipv6.mmdb) — a single combined city.mmdb is not sufficient.
//
// Organization-name data comes from the ASN database's
// autonomous_system_organization field and identifies an AS holder.
//
// These are vars, not consts, so tests can point them at an httptest server.
// Update() refreshes every configured destination, so tests must override the
// URLs to avoid waiting for the database download timeout on the real CDN.
var (
	urlASN     = "https://github.com/sapics/ip-location-db/releases/download/latest/origin-asn.mmdb"
	urlCountry = "https://github.com/sapics/ip-location-db/releases/download/latest/user-country.mmdb"
	urlCityV4  = "https://github.com/sapics/ip-location-db/releases/download/latest/dbip-city-ipv4.mmdb"
	urlCityV6  = "https://github.com/sapics/ip-location-db/releases/download/latest/dbip-city-ipv6.mmdb"
)

var geoIPRetryBaseDelay = time.Second

const databaseDownloadTimeout = 20 * time.Minute

// ASNRecord holds ASN lookup fields from the asn.mmdb database.
type ASNRecord struct {
	ASN uint32 `maxminddb:"autonomous_system_number"`
	Org string `maxminddb:"autonomous_system_organization"`
}

// CountryRecord holds country lookup fields from the country database.
type CountryRecord struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
}

// CityRecord holds city lookup fields from the city database.
type CityRecord struct {
	City        string  `maxminddb:"city"`
	CountryCode string  `maxminddb:"country_code"`
	Latitude    float64 `maxminddb:"latitude"`
	Longitude   float64 `maxminddb:"longitude"`
	Postcode    string  `maxminddb:"postcode"`
	State1      string  `maxminddb:"state1"`
	State2      string  `maxminddb:"state2"`
	Timezone    string  `maxminddb:"timezone"`
}

// Info is the combined GeoIP result for a single IP address.
type Info struct {
	IP          string
	CountryCode string
	City        string
	State1      string
	Timezone    string
	Latitude    float64
	Longitude   float64
	ASN         uint32
	ASNOrg      string
}

// Config is consumed by Open; mirrors config.GeoIPConfig.
type Config struct {
	Dir            string
	HTTPClient     *http.Client
	DeferDownloads bool
	EnableASN      bool
	EnableCountry  bool
	EnableCity     bool
	// DenyCountries blocks the listed codes; AllowCountries allows ONLY the
	// listed ones. When both are set, AllowCountries wins; when both are empty
	// no country blocking happens.
	DenyCountries   []string
	AllowCountries  []string
	UnknownBehavior string
	TorBehavior     string
	IsTorRequest    func(*http.Request) bool
	// IPs that always bypass country blocking
	Allowlist []string
	// ContentRestrictions maps country/UNKNOWN/TOR selectors to stable
	// resource_type:canonical_id values denied to matching requests.
	ContentRestrictions map[string][]string
}

// DB holds open MMDB handles and the blocking configuration.
type DB struct {
	mu      sync.RWMutex
	asnDB   *maxminddb.Reader
	countDB *maxminddb.Reader
	// cityDB is the IPv4 city database (dbip-city-ipv4.mmdb).
	cityDB *maxminddb.Reader
	// cityDBv6 is the IPv6 city database (dbip-city-ipv6.mmdb).
	cityDBv6     *maxminddb.Reader
	cfg          Config
	updateFailed map[string]bool
	// countryOverride, when non-nil, supplies the country code for an IP in
	// place of the MMDB lookup. It lets tests exercise the country-policy paths
	// without a committed binary database fixture; it is always nil in production.
	countryOverride func(net.IP) string
}

// DatasetStatus reports whether one configured GeoIP data set is available and
// when its current file was last modified. It contains no filesystem paths.
type DatasetStatus struct {
	ID           string
	Loaded       bool
	UpdateFailed bool
	UpdatedAt    time.Time
}

// DatabaseInfo describes the public, non-sensitive metadata for one loaded
// GeoIP database. It never includes the database path or records.
type DatabaseInfo struct {
	File         string `json:"file"`
	DatabaseType string `json:"database_type"`
	BuildEpoch   uint   `json:"build_epoch"`
	Size         int64  `json:"size"`
}

// GetDatabaseInfo returns metadata for loaded GeoIP databases without
// returning database contents or filesystem paths.
func (d *DB) GetDatabaseInfo() []DatabaseInfo {
	d.mu.RLock()
	defer d.mu.RUnlock()
	infos := make([]DatabaseInfo, 0, 4)
	for _, entry := range []struct {
		file   string
		reader *maxminddb.Reader
	}{
		{file: "origin-asn.mmdb", reader: d.asnDB},
		{file: "user-country.mmdb", reader: d.countDB},
		{file: "dbip-city-ipv4.mmdb", reader: d.cityDB},
		{file: "dbip-city-ipv6.mmdb", reader: d.cityDBv6},
	} {
		if entry.reader == nil {
			continue
		}
		info, err := os.Stat(filepath.Join(d.cfg.Dir, entry.file))
		if err != nil {
			continue
		}
		infos = append(infos, DatabaseInfo{
			File:         entry.file,
			DatabaseType: entry.reader.Metadata.DatabaseType,
			BuildEpoch:   entry.reader.Metadata.BuildEpoch,
			Size:         info.Size(),
		})
	}
	return infos
}

// DatasetStatuses returns the configured databases' cached open state and
// their file timestamps for periodic health refreshes.
func (d *DB) DatasetStatuses() []DatasetStatus {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var out []DatasetStatus
	add := func(id, filename string, enabled, loaded bool) {
		if !enabled {
			return
		}
		status := DatasetStatus{ID: id, Loaded: loaded, UpdateFailed: d.updateFailed[id]}
		if _, err := os.Stat(filepath.Join(d.cfg.Dir, filename)); err == nil && loaded {
			if stamp, err := os.ReadFile(filepath.Join(d.cfg.Dir, filename+".last_updated")); err == nil {
				status.UpdatedAt, _ = time.Parse(time.RFC3339, strings.TrimSpace(string(stamp)))
			}
			if status.UpdatedAt.IsZero() {
				status.Loaded = false
			}
		} else {
			status.Loaded = false
		}
		out = append(out, status)
	}
	add("asn", "origin-asn.mmdb", d.cfg.EnableASN, d.asnDB != nil)
	add("country", "user-country.mmdb", d.cfg.EnableCountry, d.countDB != nil)
	add("city_ipv4", "dbip-city-ipv4.mmdb", d.cfg.EnableCity, d.cityDB != nil)
	add("city_ipv6", "dbip-city-ipv6.mmdb", d.cfg.EnableCity, d.cityDBv6 != nil)
	return out
}

// SetContentRestrictions replaces the live content policy after config reload.
func (d *DB) SetContentRestrictions(restrictions map[string][]string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.cfg.ContentRestrictions = restrictions
	d.mu.Unlock()
}

// Open downloads any missing MMDB files and opens the configured databases.
// If no databases are enabled, a no-op DB is returned (all lookups return nil).
func Open(cfg Config) (*DB, error) {
	d := &DB{cfg: cfg}

	if err := os.MkdirAll(cfg.Dir, 0o750); err != nil {
		return nil, fmt.Errorf("geoip: create dir: %w", err)
	}
	if err := recoverGeoIPStaging(cfg.Dir); err != nil {
		return nil, fmt.Errorf("geoip: recover staged database update: %w", err)
	}
	if skipInitialDownload() {
		return d, nil
	}

	if cfg.EnableASN && (!cfg.DeferDownloads || hasMMDBFile(filepath.Join(cfg.Dir, "origin-asn.mmdb"))) {
		path := filepath.Join(cfg.Dir, "origin-asn.mmdb")
		if err := ensureFileWithClient(path, urlASN, cfg.HTTPClient); err != nil {
			log.Printf("geoip: warning: ASN database unavailable: %v", err)
		} else {
			r, err := maxminddb.Open(path)
			if err != nil {
				log.Printf("geoip: warning: open origin-asn.mmdb: %v", err)
			} else if err := validateReader(r, filepath.Base(path)); err != nil {
				_ = r.Close()
				log.Printf("geoip: warning: validate ASN database: %v", err)
			} else {
				d.asnDB = r
			}
		}
	}

	if cfg.EnableCountry && (!cfg.DeferDownloads || hasMMDBFile(filepath.Join(cfg.Dir, "user-country.mmdb"))) {
		path := filepath.Join(cfg.Dir, "user-country.mmdb")
		if err := ensureFileWithClient(path, urlCountry, cfg.HTTPClient); err != nil {
			log.Printf("geoip: warning: country database unavailable: %v", err)
		} else {
			r, err := maxminddb.Open(path)
			if err != nil {
				log.Printf("geoip: warning: open user-country.mmdb: %v", err)
			} else if err := validateReader(r, filepath.Base(path)); err != nil {
				_ = r.Close()
				log.Printf("geoip: warning: validate country database: %v", err)
			} else {
				d.countDB = r
			}
		}
	}

	if cfg.EnableCity {
		path := filepath.Join(cfg.Dir, "dbip-city-ipv4.mmdb")
		if cfg.DeferDownloads && !hasMMDBFile(path) {
			log.Printf("geoip: deferring city (IPv4) database download until Tor is ready")
		} else if err := ensureFileWithClient(path, urlCityV4, cfg.HTTPClient); err != nil {
			log.Printf("geoip: warning: city (IPv4) database unavailable: %v", err)
		} else {
			r, err := maxminddb.Open(path)
			if err != nil {
				log.Printf("geoip: warning: open dbip-city-ipv4.mmdb: %v", err)
			} else if err := validateReader(r, filepath.Base(path)); err != nil {
				_ = r.Close()
				log.Printf("geoip: warning: validate city IPv4 database: %v", err)
			} else {
				d.cityDB = r
			}
		}

		pathV6 := filepath.Join(cfg.Dir, "dbip-city-ipv6.mmdb")
		if cfg.DeferDownloads && !hasMMDBFile(pathV6) {
			log.Printf("geoip: deferring city (IPv6) database download until Tor is ready")
		} else if err := ensureFileWithClient(pathV6, urlCityV6, cfg.HTTPClient); err != nil {
			log.Printf("geoip: warning: city (IPv6) database unavailable: %v", err)
		} else {
			r, err := maxminddb.Open(pathV6)
			if err != nil {
				log.Printf("geoip: warning: open dbip-city-ipv6.mmdb: %v", err)
			} else if err := validateReader(r, filepath.Base(pathV6)); err != nil {
				_ = r.Close()
				log.Printf("geoip: warning: validate city IPv6 database: %v", err)
			} else {
				d.cityDBv6 = r
			}
		}
	}

	return d, nil
}

func hasMMDBFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// Update downloads fresh copies of all configured databases and reopens the
// handles atomically. Intended to be called by the weekly scheduler task.
func (d *DB) Update() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.updateFailed == nil {
		d.updateFailed = make(map[string]bool)
	}

	var errs []string

	if d.cfg.EnableASN {
		path := filepath.Join(d.cfg.Dir, "origin-asn.mmdb")
		reader, err := refreshMMDBWithClient(path, urlASN, d.cfg.HTTPClient)
		if err != nil {
			d.updateFailed["asn"] = true
			errs = append(errs, fmt.Sprintf("asn: %v", err))
		} else {
			d.updateFailed["asn"] = false
			if d.asnDB != nil {
				_ = d.asnDB.Close()
			}
			d.asnDB = reader
		}
	}

	if d.cfg.EnableCountry {
		path := filepath.Join(d.cfg.Dir, "user-country.mmdb")
		reader, err := refreshMMDBWithClient(path, urlCountry, d.cfg.HTTPClient)
		if err != nil {
			d.updateFailed["country"] = true
			errs = append(errs, fmt.Sprintf("country: %v", err))
		} else {
			d.updateFailed["country"] = false
			if d.countDB != nil {
				_ = d.countDB.Close()
			}
			d.countDB = reader
		}
	}

	if d.cfg.EnableCity {
		path := filepath.Join(d.cfg.Dir, "dbip-city-ipv4.mmdb")
		reader, err := refreshMMDBWithClient(path, urlCityV4, d.cfg.HTTPClient)
		if err != nil {
			d.updateFailed["city_ipv4"] = true
			errs = append(errs, fmt.Sprintf("city ipv4: %v", err))
		} else {
			d.updateFailed["city_ipv4"] = false
			if d.cityDB != nil {
				_ = d.cityDB.Close()
			}
			d.cityDB = reader
		}

		pathV6 := filepath.Join(d.cfg.Dir, "dbip-city-ipv6.mmdb")
		reader, err = refreshMMDBWithClient(pathV6, urlCityV6, d.cfg.HTTPClient)
		if err != nil {
			d.updateFailed["city_ipv6"] = true
			errs = append(errs, fmt.Sprintf("city ipv6: %v", err))
		} else {
			d.updateFailed["city_ipv6"] = false
			if d.cityDBv6 != nil {
				_ = d.cityDBv6.Close()
			}
			d.cityDBv6 = reader
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("geoip update errors: %s", strings.Join(errs, "; "))
	}
	return nil
}

func refreshMMDBWithClient(path, src string, client *http.Client) (*maxminddb.Reader, error) {
	sourceID := geoIPHealthSourceID(path)
	if sourcehealth.Gone(sourceID) {
		return nil, fmt.Errorf("source is permanently unavailable (HTTP %d)", sourcehealth.Status(sourceID))
	}
	tmp := geoIPStagingPath(path)
	marker := path + ".last_updated"
	markerTmp := geoIPStagingPath(marker)
	backup := path + ".previous"
	_ = os.Remove(tmp)
	_ = os.Remove(markerTmp)
	ctx, cancel := context.WithTimeout(context.Background(), databaseDownloadTimeout)
	defer cancel()
	if err := retry.DoWithPolicy(ctx, 3, geoIPRetryBaseDelay, func() error { return downloadOnceWithClient(ctx, tmp, src, client) }); err != nil {
		_ = os.Remove(tmp)
		recordGeoIPSourceResponse(sourceID, src, err)
		return nil, err
	}
	reader, err := maxminddb.Open(tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("open replacement: %w", err)
	}
	if err := validateReader(reader, filepath.Base(path)); err != nil {
		_ = reader.Close()
		_ = os.Remove(tmp)
		return nil, err
	}
	if err := os.WriteFile(markerTmp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o640); err != nil {
		_ = reader.Close()
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("stage update marker: %w", err)
	}
	if _, err := os.Lstat(backup); err == nil {
		_ = reader.Close()
		_ = os.Remove(tmp)
		_ = os.Remove(markerTmp)
		return nil, fmt.Errorf("previous database backup already exists: %s", backup)
	} else if !os.IsNotExist(err) {
		_ = reader.Close()
		_ = os.Remove(tmp)
		_ = os.Remove(markerTmp)
		return nil, fmt.Errorf("inspect previous database backup: %w", err)
	}
	if err := os.Rename(path, backup); err != nil {
		_ = reader.Close()
		_ = os.Remove(tmp)
		_ = os.Remove(markerTmp)
		return nil, fmt.Errorf("preserve previous database: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Rename(backup, path)
		_ = reader.Close()
		_ = os.Remove(tmp)
		_ = os.Remove(markerTmp)
		return nil, fmt.Errorf("replace database: %w", err)
	}
	if err := installUpdateMarker(markerTmp, marker); err != nil {
		_ = os.Remove(path)
		_ = os.Rename(backup, path)
		_ = reader.Close()
		_ = os.Remove(markerTmp)
		return nil, fmt.Errorf("install update marker: %w", err)
	}
	_ = os.Remove(backup)
	sourcehealth.RecordResponse(sourceID, src, http.StatusOK)
	return reader, nil
}

func installUpdateMarker(staged, marker string) error {
	backup := marker + ".previous"
	if _, err := os.Lstat(backup); err == nil {
		return fmt.Errorf("previous marker backup already exists: %s", backup)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect previous marker backup: %w", err)
	}
	hadMarker := false
	if info, err := os.Lstat(marker); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("existing marker is not a regular file: %s", marker)
		}
		if err := os.Rename(marker, backup); err != nil {
			return fmt.Errorf("preserve previous marker: %w", err)
		}
		hadMarker = true
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect existing marker: %w", err)
	}
	if err := os.Rename(staged, marker); err != nil {
		if hadMarker {
			_ = os.Rename(backup, marker)
		}
		return err
	}
	if hadMarker {
		_ = os.Remove(backup)
	}
	return nil
}

func validateReader(reader *maxminddb.Reader, filename string) error {
	m := reader.Metadata
	want, recognized := expectedDatabaseType(filename)
	if !recognized {
		return nil
	}
	typeMatches := false
	for _, expected := range want {
		if m.DatabaseType == expected {
			typeMatches = true
			break
		}
	}
	if !typeMatches || m.BuildEpoch == 0 || m.BuildEpoch > uint(time.Now().Add(24*time.Hour).Unix()) || m.NodeCount == 0 || (m.RecordSize != 24 && m.RecordSize != 28 && m.RecordSize != 32) {
		return fmt.Errorf("invalid MMDB metadata for %s", filename)
	}
	known := net.ParseIP("8.8.8.8")
	if m.IPVersion == 6 {
		known = net.ParseIP("2001:4860:4860::8888")
	}
	var record map[string]interface{}
	if err := reader.Lookup(known, &record); err != nil {
		return fmt.Errorf("known-address lookup failed for %s: %w", filename, err)
	}
	return nil
}

func expectedDatabaseType(filename string) ([]string, bool) {
	want, ok := map[string][]string{
		"origin-asn.mmdb":     {"ASN (compat=GeoLite2-ASN)"},
		"user-country.mmdb":   {"Country (compat=GeoLite2-Country)"},
		"dbip-city-ipv4.mmdb": {"city ipv4"},
		"dbip-city-ipv6.mmdb": {"city ipv6"},
	}[filename]
	return want, ok
}

// Close releases all open database handles.
func (d *DB) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.asnDB != nil {
		_ = d.asnDB.Close()
		d.asnDB = nil
	}
	if d.countDB != nil {
		_ = d.countDB.Close()
		d.countDB = nil
	}
	if d.cityDB != nil {
		_ = d.cityDB.Close()
		d.cityDB = nil
	}
	if d.cityDBv6 != nil {
		_ = d.cityDBv6.Close()
		d.cityDBv6 = nil
	}
}

// Lookup returns GeoIP information for the given IP address.
// Returns nil if GeoIP is not available or the IP is invalid.
func (d *DB) Lookup(ip net.IP) *Info {
	if d == nil || ip == nil {
		return nil
	}
	if isPrivate(ip) {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()

	info := &Info{IP: ip.String()}

	if d.countDB != nil {
		var rec CountryRecord
		if err := d.countDB.Lookup(ip, &rec); err == nil {
			info.CountryCode = rec.Country.ISOCode
		}
	}

	if d.asnDB != nil {
		var rec ASNRecord
		if err := d.asnDB.Lookup(ip, &rec); err == nil {
			info.ASN = rec.ASN
			info.ASNOrg = rec.Org
		}
	}

	// City lookups are split by IP family: dbip-city-ipv4.mmdb for IPv4,
	// dbip-city-ipv6.mmdb for IPv6 (AI.md PART 19).
	cityDB := d.cityDB
	if ip.To4() == nil {
		cityDB = d.cityDBv6
	}
	if cityDB != nil {
		var rec CityRecord
		if err := cityDB.Lookup(ip, &rec); err == nil {
			info.City = rec.City
			if info.CountryCode == "" {
				info.CountryCode = rec.CountryCode
			}
			info.State1 = rec.State1
			info.Timezone = rec.Timezone
			info.Latitude = rec.Latitude
			info.Longitude = rec.Longitude
		}
	}

	if d.countryOverride != nil {
		info.CountryCode = d.countryOverride(ip)
	}

	return info
}

// countryMode resolves the effective country-blocking mode.
//
// PART 19 defines the mode purely by the contents of the two lists: an
// allowlist wins when both are populated, and with neither list set there is
// no country blocking at all.
func (d *DB) countryMode() string {
	if len(d.cfg.AllowCountries) > 0 {
		return "allow"
	}
	if len(d.cfg.DenyCountries) > 0 {
		return "deny"
	}
	return "none"
}

// OnBlocked, when set, is called for every request blocked by the country
// policy so the server can record a security.country_blocked audit event.
var OnBlocked func(r *http.Request, country string)

// IsBlocked returns true if the IP should be blocked based on country policy.
//
// Blocking logic (from spec PART 19):
//   - RFC 1918 / loopback / link-local IPs are never blocked
//   - IPs in the allowlist always pass
//   - Mode "allow": block unless country is in AllowCountries, but fail-open
//     (never block) when the country cannot be determined
//   - Mode "deny": block if country is in DenyCountries
//   - Mode "none": never block
func (d *DB) IsBlocked(ip net.IP) bool {
	blocked, _ := d.isBlocked(ip, false)
	return blocked
}

func (d *DB) isBlocked(ip net.IP, tor bool) (bool, string) {
	if d == nil || ip == nil {
		return false, ""
	}

	// Never block private/loopback/link-local addresses.
	if isPrivate(ip) {
		return false, ""
	}

	// Allowlist bypass.
	ipStr := ip.String()
	for _, a := range d.cfg.Allowlist {
		if a == ipStr {
			return false, ""
		}
		if _, net, err := net.ParseCIDR(a); err == nil && net.Contains(ip) {
			return false, ""
		}
	}

	if tor && strings.EqualFold(d.cfg.TorBehavior, "deny") {
		return true, "TOR"
	}
	cc, available := d.lookupCountry(ip)
	if !available {
		return false, ""
	}
	if cc == "" {
		return strings.EqualFold(d.cfg.UnknownBehavior, "deny"), "UNKNOWN"
	}
	mode := d.countryMode()
	if mode == "none" {
		return false, cc
	}

	if mode == "allow" {
		// Fail-open: if the country cannot be determined (DB missing, stale, or
		// lookup failed) never block — GeoIP is a risk signal, not an auth gate
		// (PART 19, AI.md:27279).
		if cc == "" {
			return false, cc
		}
		for _, c := range d.cfg.AllowCountries {
			if strings.ToUpper(c) == cc {
				return false, cc
			}
		}
		return true, cc
	}

	for _, c := range d.cfg.DenyCountries {
		if strings.ToUpper(c) == cc {
			return true, cc
		}
	}

	return false, cc
}

func (d *DB) lookupCountry(ip net.IP) (string, bool) {
	if d == nil || ip == nil || isPrivate(ip) {
		return "", false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.countryOverride != nil {
		return strings.ToUpper(d.countryOverride(ip)), true
	}
	if d.countDB == nil {
		return "", false
	}
	var rec CountryRecord
	if err := d.countDB.Lookup(ip, &rec); err != nil {
		return "", false
	}
	return strings.ToUpper(rec.Country.ISOCode), true
}

// ContentRestricted reports whether the request's resolved location denies
// the requested declared resource ID. Lookup failures use the UNKNOWN selector.
func (d *DB) ContentRestricted(r *http.Request, resourceType, canonicalID string) bool {
	if d == nil || r == nil || resourceType == "" || canonicalID == "" {
		return false
	}
	d.mu.RLock()
	countryDBLoaded := d.countDB != nil || d.countryOverride != nil
	restrictions := d.cfg.ContentRestrictions
	d.mu.RUnlock()
	if !countryDBLoaded {
		return false
	}
	id := resourceType + ":" + canonicalID
	selectors := make(map[string]struct{}, 2)
	if d.cfg.IsTorRequest != nil && d.cfg.IsTorRequest(r) {
		selectors["TOR"] = struct{}{}
	} else {
		ip := realIP(r)
		if ip == nil || isPrivate(ip) {
			return false
		}
		country, ok := d.lookupCountry(ip)
		if !ok {
			return false
		}
		if country == "" {
			selectors["UNKNOWN"] = struct{}{}
		} else {
			selectors[strings.ToUpper(country)] = struct{}{}
		}
	}
	for selector := range selectors {
		for _, denied := range restrictions[selector] {
			if denied == id {
				return true
			}
		}
	}
	return false
}

// Middleware returns a chi-compatible middleware that blocks requests from
// country-blocked IPs. Must run after realIPMiddleware (which rewrites
// r.RemoteAddr to the true client IP per PART 12 trusted-proxy rules).
func (d *DB) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := realIP(r)
			tor := d != nil && d.cfg.IsTorRequest != nil && d.cfg.IsTorRequest(r)
			if ip != nil {
				blocked, class := d.isBlocked(ip, tor)
				if blocked {
					// Log the block without retaining the exact IP (redact last octet).
					log.Printf("geoip_block: ip=[redacted], class=%s", class)
					if OnBlocked != nil {
						OnBlocked(r, class)
					}
					http.Error(w, i18n.Translate(i18n.LangFromRequest(r), "errors.blocked_by_country"), http.StatusForbidden)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// LookupRequest returns GeoIP info for the remote address of an HTTP request.
// The server's realIPMiddleware (PART 12) must have already run so that
// r.RemoteAddr contains the true client IP, not the proxy's IP.
func (d *DB) LookupRequest(r *http.Request) *Info {
	ip := realIP(r)
	if ip == nil {
		return nil
	}
	return d.Lookup(ip)
}

// realIP extracts the client IP from r.RemoteAddr only. Forwarded-IP headers
// (X-Real-IP, X-Forwarded-For, etc.) are intentionally NOT read here; the
// server's realIPMiddleware already applied the PART 12 trusted-proxy gate and
// rewrote r.RemoteAddr before any of these middleware functions run.
func realIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(host)
}

// isPrivate returns true for RFC 1918, loopback, link-local, and ULA addresses.
func isPrivate(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	private := []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"fc00::/7",
		// CGNAT
		"100.64.0.0/10",
	}
	for _, cidr := range private {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			continue
		}
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// ensureFile downloads src to dst if dst does not exist or is empty.
func ensureFile(dst, src string) error {
	return ensureFileWithClient(dst, src, nil)
}

func ensureFileWithClient(dst, src string, client *http.Client) error {
	sourceID := geoIPHealthSourceID(dst)
	if info, err := os.Stat(dst); err == nil && info.Size() > 0 {
		// already present
		return nil
	}
	if sourcehealth.Gone(sourceID) {
		return fmt.Errorf("source is permanently unavailable (HTTP %d)", sourcehealth.Status(sourceID))
	}

	log.Printf("geoip: downloading %s → %s", src, dst)
	tmp := geoIPStagingPath(dst)
	marker := dst + ".last_updated"
	markerTmp := geoIPStagingPath(marker)
	_ = os.Remove(tmp)
	_ = os.Remove(markerTmp)

	ctx, cancel := context.WithTimeout(context.Background(), databaseDownloadTimeout)
	defer cancel()

	if err := retry.DoWithPolicy(ctx, 3, geoIPRetryBaseDelay, func() error { return downloadOnceWithClient(ctx, tmp, src, client) }); err != nil {
		_ = os.Remove(tmp)
		recordGeoIPSourceResponse(sourceID, src, err)
		return err
	}
	if _, recognized := expectedDatabaseType(filepath.Base(dst)); recognized {
		reader, err := maxminddb.Open(tmp)
		if err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("open initial database: %w", err)
		}
		if err := validateReader(reader, filepath.Base(dst)); err != nil {
			_ = reader.Close()
			_ = os.Remove(tmp)
			return err
		}
		_ = reader.Close()
	}
	if err := os.WriteFile(markerTmp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o640); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("stage update marker: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		_ = os.Remove(markerTmp)
		return fmt.Errorf("install database: %w", err)
	}
	if err := installUpdateMarker(markerTmp, marker); err != nil {
		_ = os.Remove(dst)
		_ = os.Remove(markerTmp)
		return fmt.Errorf("install update marker: %w", err)
	}
	sourcehealth.RecordResponse(sourceID, src, http.StatusOK)
	return nil
}

func geoIPDatasetID(path string) string {
	switch filepath.Base(path) {
	case "origin-asn.mmdb":
		return "asn"
	case "user-country.mmdb":
		return "country"
	case "dbip-city-ipv4.mmdb":
		return "city_ipv4"
	case "dbip-city-ipv6.mmdb":
		return "city_ipv6"
	default:
		return "unknown"
	}
}

func geoIPStagingPath(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp")
}

func recoverGeoIPStaging(dir string) error {
	for _, name := range []string{"origin-asn.mmdb", "user-country.mmdb", "dbip-city-ipv4.mmdb", "dbip-city-ipv6.mmdb"} {
		path := filepath.Join(dir, name)
		marker := path + ".last_updated"
		backup := path + ".previous"
		markerBackup := marker + ".previous"
		stagedMarker := geoIPStagingPath(marker)
		_, backupErr := os.Lstat(backup)
		_, stagedMarkerErr := os.Lstat(stagedMarker)
		if os.IsNotExist(stagedMarkerErr) {
			stagedMarker = marker + ".tmp"
			_, stagedMarkerErr = os.Lstat(stagedMarker)
		}
		if backupErr == nil {
			if os.IsNotExist(stagedMarkerErr) {
				if _, err := os.Lstat(path); err == nil {
					if err := os.Remove(backup); err != nil {
						return err
					}
				} else if os.IsNotExist(err) {
					if err := os.Rename(backup, path); err != nil {
						return err
					}
				} else {
					return err
				}
			} else if stagedMarkerErr == nil {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
				if err := os.Rename(backup, path); err != nil {
					return err
				}
			} else {
				return stagedMarkerErr
			}
		} else if !os.IsNotExist(backupErr) {
			return backupErr
		}
		if os.IsNotExist(backupErr) && stagedMarkerErr == nil {
			if err := recoverInitialGeoIPMarker(path, marker, stagedMarker); err != nil {
				return err
			}
		}
		if _, err := os.Lstat(markerBackup); err == nil {
			if _, currentErr := os.Lstat(marker); os.IsNotExist(currentErr) {
				if err := os.Rename(markerBackup, marker); err != nil {
					return err
				}
			} else if currentErr == nil {
				if err := os.Remove(markerBackup); err != nil {
					return err
				}
			} else {
				return currentErr
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		for _, stagingPath := range []string{
			geoIPStagingPath(path), path + ".tmp", path + ".tmp.tmp", path + ".update", path + ".install",
			geoIPStagingPath(marker), marker + ".tmp", marker + ".update", marker + ".install",
		} {
			if err := removeRegularStaging(stagingPath); err != nil {
				return err
			}
		}
	}
	return nil
}

func recoverInitialGeoIPMarker(path, marker, stagedMarker string) error {
	stageInfo, err := os.Lstat(stagedMarker)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !stageInfo.Mode().IsRegular() {
		return fmt.Errorf("staged GeoIP marker is not a regular file: %s", stagedMarker)
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("installed GeoIP database is not a regular file: %s", path)
	}
	reader, err := maxminddb.Open(path)
	if err != nil {
		if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
			return removeErr
		}
		return nil
	}
	validationErr := validateReader(reader, filepath.Base(path))
	closeErr := reader.Close()
	if validationErr != nil {
		if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
			return removeErr
		}
		return nil
	}
	if closeErr != nil {
		return closeErr
	}
	if err := installUpdateMarker(stagedMarker, marker); err != nil {
		return fmt.Errorf("finish initial GeoIP marker: %w", err)
	}
	return nil
}

func removeRegularStaging(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func geoIPHealthSourceID(path string) string {
	id := geoIPDatasetID(path)
	if id == "unknown" {
		return ""
	}
	return "geoip_" + id
}

func recordGeoIPSourceResponse(sourceID, src string, err error) {
	var statusErr *retry.HTTPStatusError
	if errors.As(err, &statusErr) {
		sourcehealth.RecordResponse(sourceID, src, statusErr.Status)
	}
}

func downloadOnceWithClient(ctx context.Context, dst, src string, client *http.Client) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "cairnbin-geoip/1.0")

	if client == nil {
		client = http.DefaultClient
	} else {
		clientCopy := *client
		if clientCopy.Timeout == 0 || clientCopy.Timeout < databaseDownloadTimeout {
			clientCopy.Timeout = databaseDownloadTimeout
		}
		client = &clientCopy
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return retry.NewHTTPStatusError(resp.StatusCode, src, resp.Header.Get("Retry-After"))
	}

	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return fmt.Errorf("create tmp file: %w", err)
	}

	// Cap download at 512 MiB to guard against runaway responses.
	lr := io.LimitReader(resp.Body, 512<<20)
	if _, err := io.Copy(f, lr); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("write: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("close: %w", err)
	}
	dbName := strings.TrimPrefix(strings.TrimSuffix(filepath.Base(dst), ".tmp"), ".")
	if _, recognized := expectedDatabaseType(dbName); recognized {
		reader, err := maxminddb.Open(tmp)
		if err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("open downloaded MMDB: %w", err)
		}
		validateErr := validateReader(reader, dbName)
		_ = reader.Close()
		if validateErr != nil {
			_ = os.Remove(tmp)
			return validateErr
		}
	}

	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename: %w", err)
	}

	log.Printf("geoip: downloaded %s (%.1f MiB)", filepath.Base(dst), float64(mustStat(dst))/float64(1<<20))
	return nil
}

func mustStat(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
