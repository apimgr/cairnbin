package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const stagedUpdateName = projectName + ".new"

// StageUpdate downloads and verifies a release in the untrusted data directory
// without touching the installed binary.
func StageUpdate(ctx context.Context, release *Release, dataDir string, sharedClient *http.Client) error {
	return StageUpdateForBranch(ctx, release, "stable", dataDir, sharedClient)
}

// StageUpdateForBranch stages the release selected for a channel. The selector
// stores only the release version; elevated startup uses the active configured
// channel when it independently confirms that release remains eligible.
func StageUpdateForBranch(ctx context.Context, release *Release, branch, dataDir string, sharedClient *http.Client) error {
	if release == nil || strings.TrimSpace(release.TagName) == "" {
		return fmt.Errorf("update release is unavailable")
	}
	if _, ok := NormalizeBranch(branch); !ok {
		return fmt.Errorf("update channel is invalid")
	}
	var binaryURL string
	for _, asset := range release.Assets {
		if asset.Name == binaryAssetName() {
			binaryURL = asset.BrowserDownloadURL
			break
		}
	}
	if binaryURL == "" {
		return fmt.Errorf("release has no binary for this platform")
	}
	if err := validateOfficialDownloadURL(binaryURL); err != nil {
		return fmt.Errorf("release binary URL is not trusted")
	}
	checksumURL := ""
	for _, asset := range release.Assets {
		if asset.Name == "sha256.txt" {
			checksumURL = asset.BrowserDownloadURL
			break
		}
	}
	if err := validateOfficialDownloadURL(checksumURL); err != nil {
		return fmt.Errorf("release checksum URL is not trusted")
	}
	client := sharedClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	} else {
		copy := *client
		copy.Timeout = 10 * time.Minute
		client = &copy
	}
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= 10 || validateOfficialDownloadURL(request.URL.String()) != nil {
			return fmt.Errorf("release request redirected outside verified GitHub HTTPS")
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, binaryURL, nil)
	if err != nil {
		return fmt.Errorf("invalid update download URL")
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("update download failed: HTTP %d", response.StatusCode)
	}
	stageDir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(stageDir, ".candidate-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if _, err := io.Copy(temp, io.LimitReader(response.Body, 256<<20)); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Chmod(0o700); err != nil {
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
	expected, err := fetchExpectedChecksum(ctx, client, release, binaryAssetName())
	if err != nil {
		return fmt.Errorf("fetch update checksum: %w", err)
	}
	if err := verifyChecksum(tempPath, expected); err != nil {
		return err
	}
	if strings.ContainsAny(release.TagName, `/\\`) || strings.TrimSpace(release.TagName) != release.TagName {
		return fmt.Errorf("release version is invalid")
	}
	if err := replaceStateFile(tempPath, filepath.Join(stageDir, stagedUpdateName)); err != nil {
		return err
	}
	if err := writeAtomicFile(filepath.Join(stageDir, stagedUpdateName+".sha256"), []byte(expected+"\n"), 0o600); err != nil {
		return err
	}
	return writeAtomicFile(filepath.Join(stageDir, stagedUpdateName+".version"), []byte(release.TagName+"\n"), 0o600)
}

func fetchReleaseList(ctx context.Context, client *http.Client) ([]Release, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, configuredAPIBase()+"?per_page=100", nil)
	if err != nil {
		return nil, fmt.Errorf("create release metadata request")
	}
	request.Header.Set("Accept", "application/vnd.github.v3+json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release metadata request failed: HTTP %d", response.StatusCode)
	}
	releases, err := decodeReleases(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("release metadata response is invalid")
	}
	return releases, nil
}

func validateOfficialDownloadURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil {
		return fmt.Errorf("release asset URL is not verified HTTPS")
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "github.com", "api.github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com":
		return nil
	default:
		return fmt.Errorf("release asset host is not trusted")
	}
}

// ApplyStagedUpdate verifies the untrusted staged candidate against fresh
// release metadata and installs it transactionally. Call only during the
// elevated startup phase, before privilege drop.
func ApplyStagedUpdate(ctx context.Context, binary, dataDir, currentVersion, branch string, buildEpoch int64, client *http.Client) (applied bool, returnErr error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	} else {
		copy := *client
		copy.Timeout = 15 * time.Second
		client = &copy
	}
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= 10 || validateOfficialDownloadURL(request.URL.String()) != nil {
			return fmt.Errorf("release request redirected outside verified GitHub HTTPS")
		}
		return nil
	}
	binary, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return false, fmt.Errorf("resolve installed binary")
	}
	stageDir := filepath.Join(dataDir, "update")
	candidate := filepath.Join(stageDir, stagedUpdateName)
	versionPath := candidate + ".version"
	if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = removeStaged(candidate)
		}
	}()
	versionFile, err := openStagedCandidate(versionPath)
	if err != nil {
		return true, err
	}
	versionInfo, err := versionFile.Stat()
	if err != nil || !versionInfo.Mode().IsRegular() {
		_ = versionFile.Close()
		return true, fmt.Errorf("staged update metadata is not a regular file")
	}
	if err := validateStagedOwner(versionInfo); err != nil {
		_ = versionFile.Close()
		return true, err
	}
	versionBytes, err := io.ReadAll(io.LimitReader(versionFile, 257))
	closeErr := versionFile.Close()
	if err != nil || closeErr != nil || len(versionBytes) > 256 {
		return true, fmt.Errorf("staged update metadata is invalid")
	}
	versionText := strings.TrimSuffix(string(versionBytes), "\n")
	if strings.ContainsAny(versionText, "\r\n") || !validUpdateVersion(versionText) {
		return true, fmt.Errorf("staged update version is invalid")
	}
	tag := versionText
	canonicalBranch, ok := NormalizeBranch(branch)
	if !ok {
		return true, fmt.Errorf("active update channel is invalid")
	}
	branch = canonicalBranch
	staged, err := openStagedCandidate(candidate)
	if err != nil {
		_ = removeStaged(candidate)
		return true, err
	}
	defer func() {
		if closeErr := staged.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close staged update: %w", closeErr))
		}
	}()
	info, err := staged.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = removeStaged(candidate)
		return true, fmt.Errorf("staged update is not a regular file")
	}
	if err := validateStagedOwner(info); err != nil {
		_ = removeStaged(candidate)
		return true, err
	}
	metadataCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	releases, err := fetchReleaseList(metadataCtx, client)
	if err != nil {
		_ = removeStaged(candidate)
		return true, err
	}
	var release *Release
	for i := range releases {
		if releases[i].TagName == tag {
			release = &releases[i]
			break
		}
	}
	newest := selectUpdate(releases, currentVersion, branch, buildEpoch, time.Time{}, false)
	if release == nil || newest == nil || newest.TagName != tag {
		_ = removeStaged(candidate)
		return true, fmt.Errorf("staged update is not newer than the running version")
	}
	checksumURL := ""
	for _, asset := range release.Assets {
		if asset.Name == "sha256.txt" {
			checksumURL = asset.BrowserDownloadURL
			break
		}
	}
	if err := validateOfficialDownloadURL(checksumURL); err != nil {
		return true, fmt.Errorf("official update checksum URL is invalid")
	}
	protected, err := os.CreateTemp(filepath.Dir(binary), "."+projectName+"-verified-*")
	if err != nil {
		_ = removeStaged(candidate)
		return true, err
	}
	protectedPath := protected.Name()
	defer func() { _ = os.Remove(protectedPath) }()
	if err := protected.Chmod(0o700); err != nil {
		_ = protected.Close()
		return true, err
	}
	if _, err := io.Copy(protected, staged); err != nil {
		_ = protected.Close()
		_ = removeStaged(candidate)
		return true, err
	}
	if err := protected.Sync(); err != nil {
		_ = protected.Close()
		return true, err
	}
	if err := protected.Close(); err != nil {
		return true, err
	}
	expectedHash, err := fetchExpectedChecksum(metadataCtx, client, release, binaryAssetName())
	if err != nil {
		_ = removeStaged(candidate)
		return true, err
	}
	if err := verifyChecksum(protectedPath, expectedHash); err != nil {
		_ = removeStaged(candidate)
		return true, err
	}
	if err := ClearReadyMarker(dataDir, strings.TrimPrefix(tag, "v")); err != nil {
		return true, fmt.Errorf("clear stale update readiness marker")
	}
	if err := PreserveCurrentAndWritePending(binary, currentVersion, strings.TrimPrefix(tag, "v")); err != nil {
		_ = removeStaged(candidate)
		return true, err
	}
	if err := replaceBinary(binary, protectedPath); err != nil {
		_ = os.Remove(PendingUpdatePath(binary))
		_ = os.Remove(binary + ".previous")
		_ = removeStaged(candidate)
		return true, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Setenv(updateAttemptEnv, strings.TrimPrefix(tag, "v")); err != nil {
			return true, fmt.Errorf("set update attempt marker")
		}
	}
	keepStage = true
	if err := removeStaged(candidate); err != nil {
		return true, nil
	}
	return true, nil
}

func removeStaged(candidate string) error {
	for _, path := range []string{candidate, candidate + ".sha256", candidate + ".version"} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
