// Package updater implements self-update logic against GitHub Releases.
package updater

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	orgName     = "apimgr"
	projectName = "cairnbin"
	apiBase     = "https://api.github.com/repos/" + orgName + "/" + projectName + "/releases"
)

// ReplaceBinary atomically installs a verified binary staged in the same
// directory as the current executable, using the platform-specific replacement
// behavior shared by the server and companion client.
func ReplaceBinary(currentPath, newBinaryPath string) error {
	return replaceBinary(currentPath, newBinaryPath)
}

// Release represents a single GitHub release.
type Release struct {
	TagName     string    `json:"tag_name"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []Asset   `json:"assets"`
}

// Asset is a downloadable file attached to a release.
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// devel is the canonical name of the rolling nightly channel (PART 22).
const devel = "devel"

// NormalizeBranch maps a user-supplied channel name to its canonical form
// (stable, beta, devel). "daily", "rolling", "dev" and "development" are
// accepted aliases for devel; an empty value means stable. The second result
// is false for an unknown channel.
func NormalizeBranch(branch string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(branch)) {
	case "", "stable":
		return "stable", true
	case "beta":
		return "beta", true
	case devel, "daily", "rolling", "dev", "development":
		return devel, true
	}
	return "", false
}

// CheckForUpdate queries GitHub Releases for a newer version on the given
// branch ("stable", "beta", or "devel").  buildEpoch is the caller's embedded
// BuildEpoch and is only consulted for the rolling "devel" tag, whose tag name
// never changes while its contents are rebuilt nightly.  Returns nil, nil when
// already up to date or when no release is found.
func CheckForUpdate(ctx context.Context, currentVersion, branch string, buildEpoch int64) (*Release, error) {
	return CheckForUpdateWithClient(ctx, currentVersion, branch, buildEpoch, nil)
}

// CheckForUpdateWithClient queries the release API through a caller-provided
// shared client when present.
func CheckForUpdateWithClient(ctx context.Context, currentVersion, branch string, buildEpoch int64, client *http.Client) (*Release, error) {
	if canon, ok := NormalizeBranch(branch); ok {
		branch = canon
	}
	apiURL := configuredAPIBase() + "?per_page=100"
	return CheckForUpdateURLWithClient(ctx, currentVersion, branch, buildEpoch, apiURL, client)
}

// CheckForUpdateURL is the testable core of CheckForUpdate.  It queries the
// given apiURL (so tests can inject an httptest server) and otherwise behaves
// identically to CheckForUpdate.
func CheckForUpdateURL(ctx context.Context, currentVersion, branch string, buildEpoch int64, apiURL string) (*Release, error) {
	return CheckForUpdateURLWithClient(ctx, currentVersion, branch, buildEpoch, apiURL, nil)
}

// CheckForUpdateURLWithClient is CheckForUpdateURL with an injected HTTP client.
func CheckForUpdateURLWithClient(ctx context.Context, currentVersion, branch string, buildEpoch int64, apiURL string, client *http.Client) (*Release, error) {
	if canon, ok := NormalizeBranch(branch); ok {
		branch = canon
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		// no updates available
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API: HTTP %d", resp.StatusCode)
	}

	releases, err := decodeReleases(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("decode releases: %w", err)
	}
	return selectUpdate(releases, currentVersion, branch, buildEpoch, time.Time{}, false), nil
}

func decodeReleases(reader io.Reader) ([]Release, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	var releases []Release
	if err := json.Unmarshal(data, &releases); err == nil {
		return releases, nil
	}
	var release Release
	if err := json.Unmarshal(data, &release); err != nil {
		return nil, err
	}
	return []Release{release}, nil
}

func selectUpdate(releases []Release, currentVersion, branch string, buildEpoch int64, eligibleAfter time.Time, filterAge bool) *Release {
	if canonical, ok := NormalizeBranch(branch); ok {
		branch = canonical
	} else {
		branch = "stable"
	}
	if branch == "" {
		branch = "stable"
	}
	eligible := make([]Release, 0, len(releases))
	for _, release := range releases {
		if !matchesBranch(release, branch) {
			continue
		}
		if filterAge && !isDevelTag(release.TagName) &&
			(release.PublishedAt.IsZero() || release.PublishedAt.After(eligibleAfter)) {
			continue
		}
		eligible = append(eligible, release)
	}
	candidate := selectChannelCandidate(eligible, branch)
	if candidate == nil || !releaseNewerThanCurrent(*candidate, currentVersion, releases, buildEpoch) {
		return nil
	}
	return candidate
}

func selectChannelCandidate(releases []Release, branch string) *Release {
	if branch == devel {
		var newest *Release
		for i := range releases {
			release := &releases[i]
			if (isStableTag(release.TagName) && !release.Prerelease) ||
				(isBetaTag(release.TagName) && release.Prerelease) || isDevelTag(release.TagName) {
				if newest == nil || release.PublishedAt.After(newest.PublishedAt) {
					newest = release
				}
			}
		}
		return newest
	}
	var stable, beta *Release
	for i := range releases {
		release := &releases[i]
		switch {
		case isStableTag(release.TagName):
			if stable == nil || compareStableTags(release.TagName, stable.TagName) > 0 {
				stable = release
			}
		case isBetaTag(release.TagName):
			if beta == nil || compareBetaReleases(*release, *beta) > 0 {
				beta = release
			}
		}
	}
	switch branch {
	case "stable", "":
		return stable
	case "beta":
		if stable == nil {
			return beta
		}
		if beta == nil || !beta.PublishedAt.After(stable.PublishedAt) {
			return stable
		}
		return beta
	default:
		return stable
	}
}

func releaseNewerThanCurrent(candidate Release, currentVersion string, releases []Release, buildEpoch int64) bool {
	if isDevelTag(candidate.TagName) && isDevelTag(currentVersion) {
		return buildEpoch > 0 && candidate.PublishedAt.After(time.Unix(buildEpoch, 0).Add(time.Hour))
	}
	if isSameVersion(candidate.TagName, currentVersion) {
		return false
	}
	if candidateVersion, ok := stableVersion(candidate.TagName); ok {
		if current, currentOK := stableVersion(currentVersion); currentOK {
			return compareNumericVersions(candidateVersion, current) > 0
		}
	}
	if candidateTime, ok := betaVersion(candidate.TagName); ok {
		if currentTime, currentOK := betaVersion(currentVersion); currentOK {
			if !candidateTime.IsZero() && !currentTime.IsZero() {
				return candidateTime.After(currentTime)
			}
			if _, candidateSemantic := semanticBeta(candidate.TagName); candidateSemantic {
				if _, currentSemantic := semanticBeta(currentVersion); currentSemantic {
					return compareBetaTags(candidate.TagName, currentVersion) > 0
				}
			}
		}
	}
	var currentRelease *Release
	for i := range releases {
		if isSameVersion(releases[i].TagName, currentVersion) {
			if currentRelease == nil || releases[i].PublishedAt.After(currentRelease.PublishedAt) {
				currentRelease = &releases[i]
			}
		}
	}
	if currentRelease != nil {
		if candidate.TagName == devel {
			return !candidate.PublishedAt.IsZero() && candidate.PublishedAt.After(currentRelease.PublishedAt.Add(time.Hour))
		}
		return !candidate.PublishedAt.IsZero() && candidate.PublishedAt.After(currentRelease.PublishedAt)
	}
	if buildEpoch == 0 || candidate.PublishedAt.IsZero() {
		return false
	}
	comparisonTime := time.Unix(buildEpoch, 0)
	if candidate.TagName == devel {
		comparisonTime = comparisonTime.Add(time.Hour)
	}
	return candidate.PublishedAt.After(comparisonTime)
}

func stableVersion(tag string) ([3]string, bool) {
	var version [3]string
	tag = stripVersionPrefix(tag)
	if !isStableVersion(tag) {
		return version, false
	}
	parts := strings.Split(tag, ".")
	copy(version[:], parts)
	return version, true
}

func isStableTag(tag string) bool {
	if !strings.HasPrefix(tag, "v") && !strings.HasPrefix(tag, "V") {
		return false
	}
	return isStableVersion(tag[1:])
}

func stripVersionPrefix(tag string) string {
	if strings.HasPrefix(tag, "v") || strings.HasPrefix(tag, "V") {
		return tag[1:]
	}
	return tag
}

func isStableVersion(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return false
		}
		for _, digit := range part {
			if digit < '0' || digit > '9' {
				return false
			}
		}
	}
	return true
}

func compareStableTags(left, right string) int {
	lv, lok := stableVersion(left)
	rv, rok := stableVersion(right)
	if !lok || !rok {
		return 0
	}
	return compareNumericVersions(lv, rv)
}

func compareNumericVersions(left, right [3]string) int {
	for i := range left {
		if len(left[i]) < len(right[i]) {
			return -1
		}
		if len(left[i]) > len(right[i]) {
			return 1
		}
		if left[i] < right[i] {
			return -1
		}
		if left[i] > right[i] {
			return 1
		}
	}
	return 0
}

func isBetaTag(tag string) bool {
	_, ok := betaVersion(tag)
	return ok
}

func betaVersion(tag string) (time.Time, bool) {
	if len(tag) == len("20060102150405-beta") && strings.HasSuffix(tag, "-beta") {
		parsed, err := time.Parse("20060102150405-beta", tag)
		return parsed.UTC(), err == nil
	}
	base := strings.TrimSuffix(tag, "-beta")
	_, ok := stableVersion(base)
	return time.Time{}, ok && strings.HasSuffix(tag, "-beta")
}

func compareBetaTags(left, right string) int {
	leftTime, leftTimeOK := timestampBeta(left)
	rightTime, rightTimeOK := timestampBeta(right)
	if leftTimeOK && rightTimeOK {
		if leftTime.Before(rightTime) {
			return -1
		}
		if leftTime.After(rightTime) {
			return 1
		}
		return 0
	}
	leftVersion, leftVersionOK := semanticBeta(left)
	rightVersion, rightVersionOK := semanticBeta(right)
	if !leftVersionOK || !rightVersionOK {
		return 0
	}
	return compareNumericVersions(leftVersion, rightVersion)
}

func timestampBeta(tag string) (time.Time, bool) {
	if len(tag) != len("20060102150405-beta") || !strings.HasSuffix(tag, "-beta") {
		return time.Time{}, false
	}
	parsed, err := time.Parse("20060102150405-beta", tag)
	return parsed.UTC(), err == nil
}

func semanticBeta(tag string) ([3]string, bool) {
	if !strings.HasSuffix(tag, "-beta") {
		return [3]string{}, false
	}
	base := strings.TrimSuffix(tag, "-beta")
	return stableVersion(base)
}

func compareBetaReleases(left, right Release) int {
	leftTimestamp, leftIsTimestamp := timestampBeta(left.TagName)
	rightTimestamp, rightIsTimestamp := timestampBeta(right.TagName)
	if leftIsTimestamp && rightIsTimestamp {
		if leftTimestamp.Before(rightTimestamp) {
			return -1
		}
		if leftTimestamp.After(rightTimestamp) {
			return 1
		}
		return 0
	}
	leftVersion, leftIsSemantic := semanticBeta(left.TagName)
	rightVersion, rightIsSemantic := semanticBeta(right.TagName)
	if leftIsSemantic && rightIsSemantic {
		return compareNumericVersions(leftVersion, rightVersion)
	}
	if left.PublishedAt.Before(right.PublishedAt) {
		return -1
	}
	if left.PublishedAt.After(right.PublishedAt) {
		return 1
	}
	return 0
}

// isSameVersion reports whether the release tag names the version this binary
// already carries.  release.yml stamps Version from release.txt without the "v"
// prefix while publishing tag_name as "v1.0.0", so the tag is compared with and
// without that prefix rather than byte-for-byte.
func isSameVersion(tag, currentVersion string) bool {
	return stripVersionPrefix(tag) == stripVersionPrefix(currentVersion)
}

// isDevelTag reports whether tag is the rolling devel tag, which the devel
// workflow deletes and recreates every night.
func isDevelTag(tag string) bool {
	return tag == devel
}

// flagTakesValue reports whether the named flag consumes the following word
// from argv.  A word that is a flag's value is never a positional subcommand,
// even when it happens to read "check", "yes" or "help" — "--baseurl help" is
// a legitimate invocation and its value must survive the restart.
func flagTakesValue(arg string) bool {
	name := strings.TrimLeft(arg, "-")
	if strings.Contains(name, "=") {
		// "--flag=value" carries its value inline, so nothing follows it.
		return false
	}
	switch name {
	case "port", "address", "mode", "config", "data", "log",
		"cache", "backup", "pid", "baseurl", "color", "lang",
		"shell", "service", "maintenance", "update":
		return true
	}
	return false
}

// restartArgs returns the command line to re-exec after an update install.
// The update selectors must be stripped: re-execing the original argv would
// replay "--update yes" against the freshly installed binary, re-running the
// update forever and never starting the server.  Every other flag (--config,
// --port, --debug, …) is preserved so the server restarts as it was configured.
func restartArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		// "--update=yes" carries its action inline. The flag package accepts the
		// single-dash form too, so match on the name with any leading dashes
		// trimmed — otherwise "-update=yes" survives the strip and the restarted
		// process re-runs the update it just installed, looping forever.
		if name := strings.TrimLeft(arg, "-"); strings.HasPrefix(name, "update=") {
			continue
		}
		// "--maintenance update" is a documented alias for "--update yes"
		// (src/main.go) that reaches the same install path, so it is an update
		// selector too. Left in place it restarts the new binary straight back
		// into the update flow, which finds the version it just installed and
		// exits without ever starting the server.
		if strings.TrimLeft(arg, "-") == "maintenance" &&
			i+1 < len(args) && args[i+1] == "update" {
			i++
			continue
		}
		// "--update yes" consumes the following word as its action. Only consume
		// it when it actually looks like an action: a following flag belongs to
		// the server invocation and must be preserved for flagTakesValue.
		if arg == "--update" || arg == "-update" {
			if i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-") {
				action := args[i+1]
				i++
				// "--update branch devel" consumes the channel as a second word.
				if action == "branch" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					i++
				}
			}
			continue
		}
		// A bare "branch <channel>" positional names the channel too.
		if arg == "branch" {
			i++
			continue
		}
		// Preserve a flag and its value before considering the value for
		// stripping, so "--baseurl help" keeps both words.
		if strings.HasPrefix(arg, "-") {
			out = append(out, arg)
			if flagTakesValue(arg) && i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
			continue
		}
		// A bare positional such as "cairnbin yes" also selects an action.
		if arg == "check" || arg == "yes" || arg == "help" {
			continue
		}
		out = append(out, arg)
	}
	return out
}

// DoUpdate downloads the release binary, verifies it, and replaces the
// running binary. The caller must restart the process afterwards.
func DoUpdate(ctx context.Context, release *Release) error {
	return DoUpdateWithClient(ctx, release, nil)
}

// DoUpdateWithClient downloads and verifies a release through the supplied
// shared outbound client when present.
func DoUpdateWithClient(ctx context.Context, release *Release, sharedClient *http.Client) error {
	return doUpdateWithClient(ctx, release, "", sharedClient)
}

// DoUpdateVersionWithClient installs release as a readiness-gated transaction
// whose rollback record includes the currently running version.
func DoUpdateVersionWithClient(ctx context.Context, release *Release, currentVersion string, sharedClient *http.Client) error {
	return doUpdateWithClient(ctx, release, currentVersion, sharedClient)
}

func doUpdateWithClient(ctx context.Context, release *Release, currentVersion string, sharedClient *http.Client) error {
	assetName := binaryAssetName()
	var downloadURL string
	for _, a := range release.Assets {
		if a.Name == assetName {
			downloadURL = a.BrowserDownloadURL
			break
		}
	}
	if downloadURL == "" {
		return fmt.Errorf("no binary for %s/%s in release %s", runtime.GOOS, runtime.GOARCH, release.TagName)
	}

	// Download to a temp file inside the same directory as the binary so
	// os.Rename stays on the same filesystem (atomic on Unix).
	currentPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolving executable: %w", err)
	}
	currentPath, err = filepath.EvalSymlinks(currentPath)
	if err != nil {
		return fmt.Errorf("resolving symlinks: %w", err)
	}

	tmpDir := filepath.Dir(currentPath)
	tmpFile, err := os.CreateTemp(tmpDir, projectName+"-update-*")
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	// best-effort cleanup on error
	defer func() { _ = os.Remove(tmpPath) }()

	client := sharedClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	} else {
		clientCopy := *client
		clientCopy.Timeout = 10 * time.Minute
		client = &clientCopy
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		_ = tmpFile.Close()
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("downloading update: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// 256 MiB cap
	lr := io.LimitReader(resp.Body, 256<<20)
	if _, err := io.Copy(tmpFile, lr); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("writing download: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("closing downloaded update: %w", err)
	}

	// Verify SHA256 checksum against the release's sha256.txt (MANDATORY)
	expectedHash, err := fetchExpectedChecksum(ctx, client, release, assetName)
	if err != nil {
		return fmt.Errorf("failed to fetch checksum: %w", err)
	}
	if err := verifyChecksum(tmpPath, expectedHash); err != nil {
		return err
	}

	// Set executable bit (Unix).
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0o755); err != nil {
			return fmt.Errorf("chmod: %w", err)
		}
	}

	if strings.TrimSpace(currentVersion) == "" {
		return replaceBinary(currentPath, tmpPath)
	}
	attemptedVersion := strings.TrimPrefix(release.TagName, "v")
	if err := PreserveCurrentAndWritePending(currentPath, currentVersion, attemptedVersion); err != nil {
		return fmt.Errorf("prepare update transaction: %w", err)
	}
	if err := replaceBinary(currentPath, tmpPath); err != nil {
		_ = os.Remove(PendingUpdatePath(currentPath))
		_ = os.Remove(currentPath + ".previous")
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Setenv(updateAttemptEnv, attemptedVersion); err != nil {
			return fmt.Errorf("set update attempt marker")
		}
	}
	return nil
}

// fetchExpectedChecksum downloads the release's sha256.txt asset and
// returns the SHA256 hash recorded for assetName. Every published release
// MUST ship a sha256.txt — refusing an unverified binary prevents
// installing a tampered or MITM-substituted download (fail closed).
func fetchExpectedChecksum(ctx context.Context, client *http.Client, release *Release, assetName string) (string, error) {
	var checksumsURL string
	for _, a := range release.Assets {
		if a.Name == "sha256.txt" {
			checksumsURL = a.BrowserDownloadURL
			break
		}
	}
	if checksumsURL == "" {
		return "", fmt.Errorf("release has no sha256.txt asset; refusing to install unverified update")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksum download failed: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	// Each line is "{sha256}  {filename}" (sha256sum output format).
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == assetName {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("no checksum entry for %s in sha256.txt; refusing to install unverified update", assetName)
}

// verifyChecksum computes the SHA256 of the file at path and compares it
// (constant-time) to expectedHash (hex-encoded).
func verifyChecksum(path, expectedHash string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}

	actualHash := hex.EncodeToString(h.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(actualHash), []byte(expectedHash)) != 1 {
		return fmt.Errorf("checksum mismatch: downloaded binary failed verification")
	}
	return nil
}

// binaryAssetName returns the expected GitHub release asset name for the
// current platform (e.g. "cairnbin-linux-amd64").
func binaryAssetName() string {
	name := projectName + "-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// matchesBranch implements cumulative channels: each channel also accepts
// every release from all more-stable channels.
func matchesBranch(r Release, branch string) bool {
	if isStableTag(r.TagName) && !r.Prerelease {
		return true
	}
	isBeta := isBetaTag(r.TagName) && r.Prerelease
	// The devel channel is a single rolling release: tag "devel", rebuilt nightly.
	isDevel := isDevelTag(r.TagName)
	switch branch {
	case "beta":
		return isBeta
	case devel:
		return isBeta || isDevel
	default:
		return false
	}
}

// CheckForUpdateDeferred is the scheduled-task variant of CheckForUpdate
// (PART 22 "Defer Semantics"): it selects the newest release on the channel
// that is newer than the running version AND at least deferDuration old
// (published_at, UTC). The devel channel ignores deferDuration because its rolling
// release is recreated nightly. Manual --update check/yes never use this.
func CheckForUpdateDeferred(ctx context.Context, currentVersion, branch string, buildEpoch int64, deferDuration time.Duration) (*Release, error) {
	return CheckForUpdateDeferredWithClient(ctx, currentVersion, branch, buildEpoch, deferDuration, nil)
}

// CheckForUpdateDeferredWithClient applies deferred eligibility with an
// injected client for the release API request.
func CheckForUpdateDeferredWithClient(ctx context.Context, currentVersion, branch string, buildEpoch int64, deferDuration time.Duration, client *http.Client) (*Release, error) {
	if deferDuration <= 0 {
		return CheckForUpdateWithClient(ctx, currentVersion, branch, buildEpoch, client)
	}
	canon, ok := NormalizeBranch(branch)
	if !ok {
		canon = "stable"
	}
	if canon == devel {
		return CheckForUpdateWithClient(ctx, currentVersion, canon, buildEpoch, client)
	}
	return checkDeferredURLWithClient(ctx, currentVersion, canon, deferDuration, configuredAPIBase()+"?per_page=100", time.Now(), client)
}

// checkDeferredURL lists releases from apiURL (newest first) and returns the
// newest eligible one newer than currentVersion. Scanning stops at the running
// version, since everything after it is older.
func checkDeferredURL(ctx context.Context, currentVersion, branch string, deferDuration time.Duration, apiURL string, now time.Time) (*Release, error) {
	return checkDeferredURLWithClient(ctx, currentVersion, branch, deferDuration, apiURL, now, nil)
}

func checkDeferredURLWithClient(ctx context.Context, currentVersion, branch string, deferDuration time.Duration, apiURL string, now time.Time, client *http.Client) (*Release, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API: HTTP %d", resp.StatusCode)
	}
	releases, err := decodeReleases(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("decode releases: %w", err)
	}
	eligibleAfter := now.Add(-deferDuration)
	return selectUpdate(releases, currentVersion, branch, 0, eligibleAfter, deferDuration > 0), nil
}
