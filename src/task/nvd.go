package task

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/common/sourcehealth"
)

const (
	defaultNVDSource = "https://nvd.nist.gov/feeds/json/cve/2.0"
	nvdResponseLimit = 1 << 30
	nvdPageTimeout   = 5 * time.Minute
)

var errNVDSourceGone = errors.New("NVD feed source is permanently unavailable")

// NVDConfig describes the NVD JSON 2.0 feed root.
type NVDConfig struct{ Source string }

type nvdMeta struct {
	SHA256 string `json:"sha256"`
}

type nvdFeed struct {
	Vulnerabilities []struct {
		CVE json.RawMessage `json:"cve"`
	} `json:"vulnerabilities"`
}

type nvdCVE struct {
	ID           string `json:"id"`
	Published    string `json:"published"`
	LastModified string `json:"lastModified"`
}

// NVDUpdate refreshes NVD's official JSON 2.0 data feeds.
func NVDUpdate(dataDir string, cfg NVDConfig, client *http.Client) func(context.Context) error {
	return func(ctx context.Context) error {
		err := updateNVD(ctx, dataDir, cfg, client)
		if err != nil {
			sourcehealth.RecordUpdateFailure("nvd")
			return err
		}
		sourcehealth.RecordUpdateSuccess("nvd")
		return nil
	}
}

// NVDNeedsBootstrap reports whether the local CVE database has no usable copy.
func NVDNeedsBootstrap(dataDir string) bool {
	records, err := readNVDRecords(filepath.Join(dataDir, "security", "cve", "nvd.json"))
	return err != nil || len(records) == 0
}

func updateNVD(ctx context.Context, dataDir string, cfg NVDConfig, client *http.Client) error {
	dir := filepath.Join(dataDir, "security", "cve")
	feedsDir := filepath.Join(dir, "feeds")
	if err := os.MkdirAll(feedsDir, 0o700); err != nil {
		return fmt.Errorf("cve_update: create NVD feed directory: %w", err)
	}
	source := strings.TrimRight(strings.TrimSpace(cfg.Source), "/")
	if source == "" {
		source = defaultNVDSource
	}
	root, err := url.Parse(source)
	if err != nil || !validNVDSource(root) {
		return fmt.Errorf("cve_update: invalid NVD feed source")
	}
	if client == nil {
		client = &http.Client{}
	}
	finalPath := filepath.Join(dir, "nvd.json")
	stampPath := filepath.Join(dir, ".last_updated")
	lastUpdated, _ := readNVDUpdateTime(stampPath)
	records, readErr := readNVDRecords(finalPath)
	firstLoad := readErr != nil || len(records) == 0
	if firstLoad {
		records = make(map[string]json.RawMessage)
	}
	yearRefresh := firstLoad || time.Since(lastUpdated) > 7*24*time.Hour
	years := []string{}
	if yearRefresh {
		for year := 2002; year <= time.Now().UTC().Year(); year++ {
			years = append(years, strconv.Itoa(year))
		}
	}
	changed := false
	malformed, firstMalformed := 0, ""
	for _, name := range years {
		meta, fetchErr := fetchNVDMeta(ctx, client, source, name)
		if fetchErr != nil {
			return fetchErr
		}
		cachedPath := filepath.Join(feedsDir, "nvdcve-2.0-"+name+".json.gz")
		cachedHash, cacheErr := cachedNVDHash(cachedPath)
		var plain []byte
		if cacheErr != nil || !strings.EqualFold(cachedHash, meta.SHA256) {
			plain, fetchErr = fetchNVDFeed(ctx, client, source, name, meta.SHA256, cachedPath)
			if fetchErr != nil {
				return fetchErr
			}
		} else {
			plain, fetchErr = readCachedNVDFeed(cachedPath)
			if fetchErr != nil {
				return fmt.Errorf("cve_update: read cached NVD %s feed: %w", name, fetchErr)
			}
		}
		feedRecords, invalid, firstID, parseErr := decodeNVDFeed(plain)
		if parseErr != nil {
			return fmt.Errorf("cve_update: parse NVD %s feed: %w", name, parseErr)
		}
		if invalid > 0 {
			malformed += invalid
			if firstMalformed == "" {
				firstMalformed = firstID
			}
		}
		if len(plain) > 0 && len(feedRecords) == 0 {
			return fmt.Errorf("cve_update: non-empty NVD %s feed has no valid records", name)
		}
		for id, raw := range feedRecords {
			records[id] = raw
		}
		changed = changed || cacheErr != nil || !strings.EqualFold(cachedHash, meta.SHA256)
	}
	modifiedMeta, err := fetchNVDMeta(ctx, client, source, "modified")
	if err != nil {
		return err
	}
	modifiedPath := filepath.Join(feedsDir, "nvdcve-2.0-modified.json.gz")
	modifiedHash, _ := os.ReadFile(filepath.Join(feedsDir, ".modified_sha256"))
	modifiedCacheHash, modifiedCacheErr := cachedNVDHash(modifiedPath)
	shouldApplyModified := firstLoad || yearRefresh || modifiedCacheErr != nil || !strings.EqualFold(strings.TrimSpace(string(modifiedHash)), modifiedMeta.SHA256) || !strings.EqualFold(modifiedCacheHash, modifiedMeta.SHA256)
	if shouldApplyModified {
		var plain []byte
		cachedHash, cacheErr := cachedNVDHash(modifiedPath)
		if cacheErr != nil || !strings.EqualFold(cachedHash, modifiedMeta.SHA256) {
			plain, err = fetchNVDFeed(ctx, client, source, "modified", modifiedMeta.SHA256, modifiedPath)
		} else {
			plain, err = readCachedNVDFeed(modifiedPath)
		}
		fetchErr := err
		if fetchErr != nil {
			return fetchErr
		}
		feedRecords, invalid, firstID, parseErr := decodeNVDFeed(plain)
		if parseErr != nil {
			return fmt.Errorf("cve_update: parse NVD modified feed: %w", parseErr)
		}
		if invalid > 0 {
			malformed += invalid
			if firstMalformed == "" {
				firstMalformed = firstID
			}
		}
		if len(plain) > 0 && len(feedRecords) == 0 {
			return fmt.Errorf("cve_update: non-empty NVD modified feed has no valid records")
		}
		for id, raw := range feedRecords {
			records[id] = raw
		}
		changed = true
	}
	if malformed > 0 {
		log.Printf("WARN cve_update: skipped %d malformed NVD records; first CVE id %s", malformed, firstMalformed)
	}
	if firstLoad {
		for year := 2002; year <= time.Now().UTC().Year(); year++ {
			path := filepath.Join(feedsDir, "nvdcve-2.0-"+strconv.Itoa(year)+".json.gz")
			if _, err := os.Stat(path); err != nil {
				return fmt.Errorf("cve_update: NVD year feed %d is not cached", year)
			}
		}
		if _, err := os.Stat(modifiedPath); err != nil {
			return fmt.Errorf("cve_update: NVD modified feed is not cached")
		}
	}
	if len(records) == 0 {
		return fmt.Errorf("cve_update: no usable NVD records")
	}
	if changed || firstLoad {
		encoded, err := json.MarshalIndent(sortedNVDRecords(records), "", "  ")
		if err != nil {
			return fmt.Errorf("cve_update: encode NVD records: %w", err)
		}
		if err := validateNVDArray(encoded); err != nil {
			return fmt.Errorf("cve_update: validate merged NVD data: %w", err)
		}
		if err := atomicWriteNVD(finalPath, append(encoded, '\n')); err != nil {
			return fmt.Errorf("cve_update: store NVD records: %w", err)
		}
	}
	if err := atomicWriteNVD(filepath.Join(feedsDir, ".modified_sha256"), []byte(modifiedMeta.SHA256+"\n")); err != nil {
		return fmt.Errorf("cve_update: store modified feed hash: %w", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := atomicWriteNVD(stampPath, []byte(now.Format(time.RFC3339)+"\n")); err != nil {
		return fmt.Errorf("cve_update: store NVD update time: %w", err)
	}
	return nil
}

func fetchNVDMeta(ctx context.Context, client *http.Client, source, name string) (nvdMeta, error) {
	metaURL := source + "/nvdcve-2.0-" + name + ".meta"
	var meta nvdMeta
	err := retryNVDRequest(ctx, client, metaURL, func(body []byte) error {
		meta.SHA256 = ""
		for _, line := range strings.Split(string(body), "\n") {
			key, value, found := strings.Cut(strings.TrimSpace(line), ":")
			if found && strings.EqualFold(strings.TrimSpace(key), "sha256") {
				meta.SHA256 = strings.ToLower(strings.TrimSpace(value))
			}
		}
		if len(meta.SHA256) != sha256.Size*2 {
			return fmt.Errorf("cve_update: NVD %s metadata has no valid sha256", name)
		}
		if _, err := hex.DecodeString(meta.SHA256); err != nil {
			return fmt.Errorf("cve_update: NVD %s metadata has invalid sha256", name)
		}
		return nil
	})
	if err != nil {
		return nvdMeta{}, err
	}
	return meta, nil
}

func fetchNVDFeed(ctx context.Context, client *http.Client, source, name, expected, finalPath string) ([]byte, error) {
	feedURL := source + "/nvdcve-2.0-" + name + ".json.gz"
	var plain []byte
	err := retryNVDRequest(ctx, client, feedURL, func(body []byte) error {
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("cve_update: decompress NVD %s feed: %w", name, err)
		}
		decoded, readErr := io.ReadAll(io.LimitReader(reader, nvdResponseLimit+1))
		closeErr := reader.Close()
		if readErr != nil {
			return fmt.Errorf("cve_update: read NVD %s feed: %w", name, readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("cve_update: close NVD %s feed: %w", name, closeErr)
		}
		if len(decoded) > nvdResponseLimit {
			return fmt.Errorf("cve_update: NVD %s feed exceeds size limit", name)
		}
		hash := sha256.Sum256(decoded)
		if !strings.EqualFold(hex.EncodeToString(hash[:]), expected) {
			return fmt.Errorf("cve_update: NVD %s feed checksum mismatch", name)
		}
		if err := atomicWriteNVD(finalPath, body); err != nil {
			return fmt.Errorf("cve_update: cache NVD %s feed: %w", name, err)
		}
		plain = decoded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return plain, nil
}

func retryNVDRequest(ctx context.Context, client *http.Client, target string, validate func([]byte) error) error {
	if client == nil {
		client = &http.Client{}
	}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		body, status, retryAfter, err := requestNVDOnce(ctx, client, target)
		if status > 0 {
			sourcehealth.RecordResponse("nvd", target, status)
		}
		if err == nil && status != http.StatusOK {
			err = nvdStatusError(status)
		}
		if err == nil {
			err = validate(body)
		}
		if err == nil {
			return nil
		}
		if status == http.StatusNotFound || status == http.StatusGone || status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusMethodNotAllowed {
			return err
		}
		lastErr = err
		if attempt < 3 {
			delay := time.Second << attempt
			if retryAfter > delay {
				delay = retryAfter
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	return fmt.Errorf("cve_update: NVD request failed after retries: %w", lastErr)
}

func requestNVDOnce(ctx context.Context, client *http.Client, target string) ([]byte, int, time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	pageCtx, cancel := context.WithTimeout(ctx, nvdPageTimeout)
	req, err := http.NewRequestWithContext(pageCtx, http.MethodGet, target, nil)
	if err != nil {
		cancel()
		return nil, 0, 0, err
	}
	req.Header.Set("Accept", "application/json, application/gzip, application/x-gzip, text/plain")
	copyClient := *client
	copyClient.Timeout = 0
	var response *http.Response
	response, err = copyClient.Do(req)
	if err != nil {
		cancel()
		return nil, 0, 0, err
	}
	status := response.StatusCode
	retryAfter := parseNVDRetryAfter(response.Header.Get("Retry-After"))
	body, readErr := io.ReadAll(io.LimitReader(response.Body, nvdResponseLimit+1))
	closeErr := response.Body.Close()
	cancel()
	if readErr != nil {
		return nil, status, retryAfter, readErr
	}
	if closeErr != nil {
		return nil, status, retryAfter, closeErr
	}
	if len(body) > nvdResponseLimit {
		return nil, status, retryAfter, errors.New("NVD response exceeds size limit")
	}
	return body, status, retryAfter, nil
}

func nvdStatusError(status int) error {
	if status == http.StatusNotFound || status == http.StatusGone {
		return fmt.Errorf("%w: HTTP %d", errNVDSourceGone, status)
	}
	return fmt.Errorf("cve_update: NVD feed returned HTTP %d", status)
}

func parseNVDRetryAfter(value string) time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && seconds > 0 {
		return min(time.Duration(seconds)*time.Second, 5*time.Minute)
	}
	if when, err := http.ParseTime(value); err == nil {
		return min(max(time.Until(when), 0), 5*time.Minute)
	}
	return 0
}

func cachedNVDHash(path string) (string, error) {
	plain, err := readCachedNVDFeed(path)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(plain)
	return hex.EncodeToString(hash[:]), nil
}

func readCachedNVDFeed(path string) ([]byte, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	reader, err := gzip.NewReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	plain, readErr := io.ReadAll(io.LimitReader(reader, nvdResponseLimit+1))
	closeErr := reader.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(plain) > nvdResponseLimit {
		return nil, errors.New("NVD feed exceeds size limit")
	}
	return plain, nil
}

func decodeNVDFeed(content []byte) (map[string]json.RawMessage, int, string, error) {
	var feed nvdFeed
	if err := json.Unmarshal(content, &feed); err != nil {
		return nil, 0, "", err
	}
	records := make(map[string]json.RawMessage, len(feed.Vulnerabilities))
	invalid, firstID := 0, ""
	for _, item := range feed.Vulnerabilities {
		var cve nvdCVE
		if len(item.CVE) == 0 || json.Unmarshal(item.CVE, &cve) != nil || strings.TrimSpace(cve.ID) == "" || !validNVDTime(cve.Published) || !validNVDTime(cve.LastModified) {
			invalid++
			if firstID == "" && strings.TrimSpace(cve.ID) != "" {
				firstID = cve.ID
			}
			continue
		}
		records[cve.ID] = append(json.RawMessage(nil), item.CVE...)
	}
	if invalid > 0 && firstID == "" {
		firstID = "unknown"
	}
	return records, invalid, firstID, nil
}

func validNVDTime(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04:05"} {
		if _, err := time.Parse(layout, value); err == nil {
			return true
		}
	}
	return false
}

func readNVDUpdateTime(path string) (time.Time, error) {
	value, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(string(value)))
	if err != nil {
		return time.Time{}, err
	}
	return parsed.UTC(), nil
}

func readNVDRecords(path string) (map[string]json.RawMessage, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var values []json.RawMessage
	if err := json.Unmarshal(content, &values); err != nil || len(values) == 0 {
		return nil, errors.New("NVD data is not a non-empty CVE array")
	}
	records := make(map[string]json.RawMessage, len(values))
	for _, value := range values {
		var cve nvdCVE
		if json.Unmarshal(value, &cve) != nil || strings.TrimSpace(cve.ID) == "" {
			return nil, errors.New("NVD data contains malformed CVE record")
		}
		records[cve.ID] = append(json.RawMessage(nil), value...)
	}
	return records, nil
}

func sortedNVDRecords(records map[string]json.RawMessage) []json.RawMessage {
	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	values := make([]json.RawMessage, 0, len(records))
	for _, id := range ids {
		values = append(values, records[id])
	}
	return values
}

func validateNVDArray(content []byte) error {
	var records []json.RawMessage
	if err := json.Unmarshal(content, &records); err != nil {
		return err
	}
	if len(records) == 0 {
		return errors.New("empty CVE array")
	}
	for _, record := range records {
		var cve nvdCVE
		if err := json.Unmarshal(record, &cve); err != nil || cve.ID == "" {
			return errors.New("invalid CVE record")
		}
	}
	return nil
}

func atomicWriteNVD(path string, content []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".cairnbin-nvd-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()
	if err := temp.Chmod(0o640); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}
