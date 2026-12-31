package task

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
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
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/common/sourcehealth"
	_ "modernc.org/sqlite"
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
	dir := filepath.Join(dataDir, "security", "cve")
	info, err := os.Stat(filepath.Join(dir, "nvd.json"))
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return true
	}
	updatedAt, err := readNVDUpdateTime(filepath.Join(dir, ".last_updated"))
	return err != nil || updatedAt.IsZero() || info.ModTime().After(updatedAt.Add(time.Second))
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
	firstLoad := NVDNeedsBootstrap(dataDir)
	yearRefresh := firstLoad || time.Since(lastUpdated) > 7*24*time.Hour
	mergeDB, closeMergeDB, err := openNVDMergeDB(feedsDir)
	if err != nil {
		return fmt.Errorf("cve_update: create NVD merge database: %w", err)
	}
	defer closeMergeDB()
	if !firstLoad {
		if err := mergeNVDArrayFile(finalPath, mergeDB); err != nil {
			return fmt.Errorf("cve_update: read existing NVD database: %w", err)
		}
	}
	changed := false
	malformed, firstMalformed := 0, ""
	if yearRefresh {
		for year := 2002; year <= time.Now().UTC().Year(); year++ {
			name := strconv.Itoa(year)
			meta, fetchErr := fetchNVDMeta(ctx, client, source, name)
			if fetchErr != nil {
				return fetchErr
			}
			cachedPath := filepath.Join(feedsDir, "nvdcve-2.0-"+name+".json.gz")
			cachedHash, cacheErr := cachedNVDHash(cachedPath)
			feedChanged := cacheErr != nil || !strings.EqualFold(cachedHash, meta.SHA256)
			if feedChanged {
				if fetchErr = fetchNVDFeed(ctx, client, source, name, meta.SHA256, cachedPath); fetchErr != nil {
					return fetchErr
				}
				changed = true
			}
			if firstLoad || feedChanged {
				count, invalid, firstID, parseErr := mergeNVDFeed(cachedPath, mergeDB)
				if parseErr != nil {
					return fmt.Errorf("cve_update: parse NVD %s feed: %w", name, parseErr)
				}
				if invalid > 0 {
					malformed += invalid
					if firstMalformed == "" {
						firstMalformed = firstID
					}
				}
				if count == 0 {
					return fmt.Errorf("cve_update: non-empty NVD %s feed has no valid records", name)
				}
				changed = true
			}
		}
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
		cachedHash, cacheErr := cachedNVDHash(modifiedPath)
		if cacheErr != nil || !strings.EqualFold(cachedHash, modifiedMeta.SHA256) {
			err = fetchNVDFeed(ctx, client, source, "modified", modifiedMeta.SHA256, modifiedPath)
			if err != nil {
				return err
			}
		}
		count, invalid, firstID, parseErr := mergeNVDFeed(modifiedPath, mergeDB)
		if parseErr != nil {
			return fmt.Errorf("cve_update: parse NVD modified feed: %w", parseErr)
		}
		if invalid > 0 {
			malformed += invalid
			if firstMalformed == "" {
				firstMalformed = firstID
			}
		}
		if count == 0 {
			return fmt.Errorf("cve_update: non-empty NVD modified feed has no valid records")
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
	var recordCount int
	if err := mergeDB.QueryRow("SELECT COUNT(*) FROM nvd_cves").Scan(&recordCount); err != nil {
		return fmt.Errorf("cve_update: count merged NVD records: %w", err)
	}
	if recordCount == 0 {
		return fmt.Errorf("cve_update: no usable NVD records")
	}
	if changed || firstLoad {
		if err := writeNVDArrayAtomic(finalPath, mergeDB); err != nil {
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

func fetchNVDFeed(ctx context.Context, client *http.Client, source, name, expected, finalPath string) error {
	feedURL := source + "/nvdcve-2.0-" + name + ".json.gz"
	err := retryNVDRequest(ctx, client, feedURL, func(body []byte) error {
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("cve_update: decompress NVD %s feed: %w", name, err)
		}
		hash := sha256.New()
		decodedSize, readErr := io.Copy(hash, io.LimitReader(reader, nvdResponseLimit+1))
		closeErr := reader.Close()
		if readErr != nil {
			return fmt.Errorf("cve_update: read NVD %s feed: %w", name, readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("cve_update: close NVD %s feed: %w", name, closeErr)
		}
		if decodedSize > nvdResponseLimit {
			return fmt.Errorf("cve_update: NVD %s feed exceeds size limit", name)
		}
		if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), expected) {
			return fmt.Errorf("cve_update: NVD %s feed checksum mismatch", name)
		}
		if err := atomicWriteNVD(finalPath, body); err != nil {
			return fmt.Errorf("cve_update: cache NVD %s feed: %w", name, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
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

func cachedNVDHash(path string) (digest string, retErr error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	decodedSize, readErr := io.Copy(hash, io.LimitReader(reader, nvdResponseLimit+1))
	closeErr := reader.Close()
	if readErr != nil {
		return "", readErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if decodedSize > nvdResponseLimit {
		return "", errors.New("NVD feed exceeds size limit")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func openNVDMergeDB(dir string) (*sql.DB, func(), error) {
	file, err := os.CreateTemp(dir, ".cairnbin-nvd-merge-*.tmp")
	if err != nil {
		return nil, nil, err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return nil, nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		_ = os.Remove(path)
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	for _, statement := range []string{
		"PRAGMA journal_mode=OFF",
		"PRAGMA synchronous=OFF",
		"PRAGMA temp_store=FILE",
		"PRAGMA cache_size=-8192",
		"CREATE TABLE nvd_cves (id TEXT PRIMARY KEY, record BLOB NOT NULL) WITHOUT ROWID",
	} {
		if _, err := db.Exec(statement); err != nil {
			_ = db.Close()
			_ = os.Remove(path)
			return nil, nil, err
		}
	}
	cleanup := func() {
		_ = db.Close()
		_ = os.Remove(path)
		_ = os.Remove(path + "-journal")
	}
	return db, cleanup, nil
}

func mergeNVDFeed(path string, db *sql.DB) (count, invalid int, firstID string, retErr error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, 0, "", err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return 0, 0, "", err
	}
	count, invalid, firstID, mergeErr := mergeNVDReader(reader, db)
	closeErr := reader.Close()
	if mergeErr != nil {
		return 0, 0, "", mergeErr
	}
	if closeErr != nil {
		return 0, 0, "", closeErr
	}
	return count, invalid, firstID, nil
}

func mergeNVDReader(reader io.Reader, db *sql.DB) (count, invalid int, firstID string, retErr error) {
	decoder := json.NewDecoder(reader)
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return 0, 0, "", errors.New("NVD feed is not a JSON object")
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, 0, "", err
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			retErr = errors.Join(retErr, rollbackErr)
		}
	}()
	statement, err := tx.Prepare("INSERT INTO nvd_cves (id, record) VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET record = excluded.record")
	if err != nil {
		return 0, 0, "", err
	}
	defer func() {
		if closeErr := statement.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	vulnerabilitiesSeen := false
	for decoder.More() {
		keyToken, err := decoder.Token()
		key, ok := keyToken.(string)
		if err != nil || !ok {
			return 0, 0, "", errors.New("NVD feed has an invalid object key")
		}
		if key != "vulnerabilities" {
			var ignored json.RawMessage
			if err := decoder.Decode(&ignored); err != nil {
				return 0, 0, "", err
			}
			continue
		}
		if vulnerabilitiesSeen {
			return 0, 0, "", errors.New("NVD feed repeats vulnerabilities field")
		}
		vulnerabilitiesSeen = true
		arrayToken, err := decoder.Token()
		if err != nil || arrayToken != json.Delim('[') {
			return 0, 0, "", errors.New("NVD feed vulnerabilities is not an array")
		}
		for decoder.More() {
			var item struct {
				CVE json.RawMessage `json:"cve"`
			}
			if err := decoder.Decode(&item); err != nil {
				return 0, 0, "", err
			}
			var cve nvdCVE
			if len(item.CVE) == 0 || json.Unmarshal(item.CVE, &cve) != nil || strings.TrimSpace(cve.ID) == "" || !validNVDTime(cve.Published) || !validNVDTime(cve.LastModified) {
				invalid++
				if firstID == "" && strings.TrimSpace(cve.ID) != "" {
					firstID = cve.ID
				}
				continue
			}
			if _, err := statement.Exec(cve.ID, item.CVE); err != nil {
				return 0, 0, "", err
			}
			count++
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
			return 0, 0, "", errors.New("NVD feed vulnerabilities array is not closed")
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return 0, 0, "", errors.New("NVD feed object is not closed")
	}
	if !vulnerabilitiesSeen {
		return 0, 0, "", errors.New("NVD feed has no vulnerabilities field")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return 0, 0, "", errors.New("NVD feed has trailing JSON")
		}
		return 0, 0, "", err
	}
	if invalid > 0 && firstID == "" {
		firstID = "unknown"
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, "", err
	}
	return count, invalid, firstID, nil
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

func mergeNVDArrayFile(path string, db *sql.DB) (retErr error) {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	decoder := json.NewDecoder(file)
	token, err := decoder.Token()
	if err != nil || token != json.Delim('[') {
		return errors.New("NVD data is not a CVE array")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			retErr = errors.Join(retErr, rollbackErr)
		}
	}()
	statement, err := tx.Prepare("INSERT INTO nvd_cves (id, record) VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET record = excluded.record")
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := statement.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	count := 0
	for decoder.More() {
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return fmt.Errorf("NVD data contains malformed JSON: %w", err)
		}
		var cve nvdCVE
		if json.Unmarshal(value, &cve) != nil || strings.TrimSpace(cve.ID) == "" {
			return errors.New("NVD data contains malformed CVE record")
		}
		if _, err := statement.Exec(cve.ID, value); err != nil {
			return err
		}
		count++
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
		return errors.New("NVD data array is not closed")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errors.New("NVD data has trailing JSON")
		}
		return err
	}
	if count == 0 {
		return errors.New("empty NVD data array")
	}
	return tx.Commit()
}

func validateNVDArrayFile(path string) (retErr error) {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	decoder := json.NewDecoder(file)
	token, err := decoder.Token()
	if err != nil || token != json.Delim('[') {
		return errors.New("NVD data is not a CVE array")
	}
	count := 0
	for decoder.More() {
		var record json.RawMessage
		if err := decoder.Decode(&record); err != nil {
			return fmt.Errorf("NVD data contains malformed JSON: %w", err)
		}
		var cve nvdCVE
		if err := json.Unmarshal(record, &cve); err != nil || strings.TrimSpace(cve.ID) == "" {
			return errors.New("invalid CVE record")
		}
		count++
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
		return errors.New("NVD data array is not closed")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errors.New("NVD data has trailing JSON")
		}
		return err
	}
	if count == 0 {
		return errors.New("empty CVE array")
	}
	return nil
}

func writeNVDArrayAtomic(path string, db *sql.DB) error {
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
	writer := bufio.NewWriterSize(temp, 64*1024)
	if _, err := writer.WriteString("["); err != nil {
		_ = temp.Close()
		return err
	}
	rows, err := db.Query("SELECT record FROM nvd_cves ORDER BY id")
	if err != nil {
		_ = temp.Close()
		return err
	}
	count := 0
	for rows.Next() {
		var record []byte
		if err := rows.Scan(&record); err != nil {
			_ = rows.Close()
			_ = temp.Close()
			return err
		}
		if count > 0 {
			if err := writer.WriteByte(','); err != nil {
				_ = rows.Close()
				_ = temp.Close()
				return err
			}
		}
		if _, err := writer.Write(record); err != nil {
			_ = rows.Close()
			_ = temp.Close()
			return err
		}
		count++
	}
	rowsErr := rows.Err()
	closeErr := rows.Close()
	if rowsErr != nil || closeErr != nil {
		_ = temp.Close()
		if rowsErr != nil {
			return rowsErr
		}
		return closeErr
	}
	if count == 0 {
		_ = temp.Close()
		return errors.New("empty NVD data array")
	}
	if _, err := writer.WriteString("\n]\n"); err != nil {
		_ = temp.Close()
		return err
	}
	if err := writer.Flush(); err != nil {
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
	if err := validateNVDArrayFile(tempName); err != nil {
		return fmt.Errorf("validate merged NVD data: %w", err)
	}
	return os.Rename(tempName, path)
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
