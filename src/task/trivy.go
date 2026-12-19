package task

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/common/sourcehealth"
	trivydb "github.com/apimgr/cairnbin/src/trivy"
)

// trivyDBLayerMediaType is the OCI layer media type carrying the Trivy
// database tarball inside the trivy-db artifact.
const trivyDBLayerMediaType = "application/vnd.aquasec.trivy.db.layer.v1.tar+gzip"

const (
	trivyDBFilename       = trivydb.DatabaseFilename
	trivyMetadataFilename = trivydb.MetadataFilename
	trivyMaxLayerSize     = 512 << 20
	trivyMaxDatabaseSize  = 1 << 30
)

type trivyMetadata = trivydb.Metadata

// ociManifestAccept lists every manifest media type the registry may return for
// an artifact reference, including both index and single-manifest forms.
const ociManifestAccept = "application/vnd.oci.image.index.v1+json," +
	"application/vnd.oci.image.manifest.v1+json," +
	"application/vnd.docker.distribution.manifest.list.v2+json," +
	"application/vnd.docker.distribution.manifest.v2+json"

// ociDescriptor is a single manifest or layer entry in an OCI manifest.
type ociDescriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

// ociManifest covers both the image-index form (Manifests) and the
// image-manifest form (Layers); only one of the two is populated per document.
type ociManifest struct {
	MediaType string          `json:"mediaType"`
	Manifests []ociDescriptor `json:"manifests"`
	Layers    []ociDescriptor `json:"layers"`
}

// ociRef is a parsed OCI repository reference such as
// "ghcr.io/aquasecurity/trivy-db:2".
type ociRef struct {
	Registry   string
	Repository string
	Tag        string
}

// parseOCIRef splits an OCI reference into registry, repository, and tag. The
// tag defaults to "latest" when the reference carries none, matching the
// registry API's own default.
func parseOCIRef(ref string) (ociRef, error) {
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "oci://")
	if ref == "" {
		return ociRef{}, fmt.Errorf("empty reference")
	}
	host, rest, ok := strings.Cut(ref, "/")
	if !ok || host == "" || rest == "" {
		return ociRef{}, fmt.Errorf("reference %q is not registry/repository[:tag]", ref)
	}
	tag := "latest"
	if name, t, found := strings.Cut(rest, ":"); found {
		if strings.Contains(t, "/") {
			return ociRef{}, fmt.Errorf("reference %q has a malformed tag", ref)
		}
		rest, tag = name, t
	}
	if tag == "" {
		return ociRef{}, fmt.Errorf("reference %q has an empty tag", ref)
	}
	return ociRef{Registry: host, Repository: rest, Tag: tag}, nil
}

// ociClient performs anonymous pull-scoped requests against an OCI registry,
// negotiating a bearer token when the registry challenges an unauthenticated
// request. Only the read paths needed to resolve a manifest and fetch a layer
// blob are implemented.
type ociClient struct {
	http  *http.Client
	ref   ociRef
	token string
}

func newOCIClient(ref ociRef) *ociClient {
	return &ociClient{http: &http.Client{Timeout: 5 * time.Minute}, ref: ref}
}

func newOCIClientWithHTTPClient(ref ociRef, client *http.Client) *ociClient {
	if client == nil {
		return newOCIClient(ref)
	}
	return &ociClient{http: client, ref: ref}
}

// get issues a GET against the registry, transparently acquiring a pull token
// and retrying once if the registry responds with a 401 challenge. The caller
// owns closing the returned body.
func (c *ociClient) get(ctx context.Context, path, accept string) (*http.Response, error) {
	do := func() (*http.Response, error) {
		url := "https://" + c.ref.Registry + path
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, fmt.Errorf("build request %s: %w", url, err)
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		return c.http.Do(req)
	}

	resp, err := do()
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", path, err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}

	challenge := resp.Header.Get("WWW-Authenticate")
	_ = resp.Body.Close()
	if err := c.authenticate(ctx, challenge); err != nil {
		return nil, err
	}
	resp, err = do()
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", path, err)
	}
	return resp, nil
}

// authenticate exchanges the registry's Bearer challenge for a pull token. A
// registry that offers no realm cannot be authenticated anonymously.
func (c *ociClient) authenticate(ctx context.Context, challenge string) error {
	params := parseBearerChallenge(challenge)
	realm := params["realm"]
	if realm == "" {
		return fmt.Errorf("registry %s requires auth but offered no realm", c.ref.Registry)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm, nil)
	if err != nil {
		return fmt.Errorf("build token request: %w", err)
	}
	q := req.URL.Query()
	if svc := params["service"]; svc != "" {
		q.Set("service", svc)
	}
	scope := params["scope"]
	if scope == "" {
		scope = "repository:" + c.ref.Repository + ":pull"
	}
	q.Set("scope", scope)
	req.URL.RawQuery = q.Encode()

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("token request: status %d", resp.StatusCode)
	}

	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return fmt.Errorf("decode token: %w", err)
	}
	c.token = body.Token
	if c.token == "" {
		c.token = body.AccessToken
	}
	if c.token == "" {
		return fmt.Errorf("registry %s returned an empty token", c.ref.Registry)
	}
	return nil
}

// parseBearerChallenge extracts the key="value" pairs from a WWW-Authenticate
// Bearer challenge. Unknown and malformed pairs are ignored.
func parseBearerChallenge(challenge string) map[string]string {
	params := map[string]string{}
	rest := strings.TrimSpace(challenge)
	if i := strings.IndexByte(rest, ' '); i >= 0 && strings.EqualFold(rest[:i], "bearer") {
		rest = rest[i+1:]
	}
	for _, part := range strings.Split(rest, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		params[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"`)
	}
	return params
}

// manifest fetches and decodes the manifest identified by reference, which is
// either a tag or a digest.
func (c *ociClient) manifest(ctx context.Context, reference string) (*ociManifest, error) {
	path := "/v2/" + c.ref.Repository + "/manifests/" + reference
	resp, err := c.get(ctx, path, ociManifestAccept)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	sourcehealth.RecordResponse("trivy", "https://"+c.ref.Registry+path, resp.StatusCode)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("manifest %s: status %d", reference, resp.StatusCode)
	}
	var m ociManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&m); err != nil {
		return nil, fmt.Errorf("decode manifest %s: %w", reference, err)
	}
	return &m, nil
}

// resolveLayer walks from the reference's manifest down to the descriptor of
// the layer carrying mediaType, following one level of image index if present.
func (c *ociClient) resolveLayer(ctx context.Context, mediaType string) (ociDescriptor, error) {
	m, err := c.manifest(ctx, c.ref.Tag)
	if err != nil {
		return ociDescriptor{}, err
	}
	if len(m.Layers) == 0 && len(m.Manifests) > 0 {
		m, err = c.manifest(ctx, m.Manifests[0].Digest)
		if err != nil {
			return ociDescriptor{}, err
		}
	}
	for _, layer := range m.Layers {
		if layer.MediaType == mediaType {
			if layer.Digest == "" {
				return ociDescriptor{}, fmt.Errorf("layer %s has no digest", mediaType)
			}
			return layer, nil
		}
	}
	return ociDescriptor{}, fmt.Errorf("no %s layer in %s/%s:%s",
		mediaType, c.ref.Registry, c.ref.Repository, c.ref.Tag)
}

// blobToFile downloads the descriptor's blob to dst atomically, verifying its
// sha256 digest before the file is put in place. A digest mismatch leaves dst
// untouched.
func (c *ociClient) blobToFile(ctx context.Context, desc ociDescriptor, dst string) error {
	algo, want, ok := strings.Cut(desc.Digest, ":")
	if !ok || algo != "sha256" || want == "" {
		return fmt.Errorf("unsupported blob digest %q", desc.Digest)
	}
	if desc.Size > trivyMaxLayerSize {
		return fmt.Errorf("layer size %d exceeds %d bytes", desc.Size, trivyMaxLayerSize)
	}

	resp, err := c.get(ctx, "/v2/"+c.ref.Repository+"/blobs/"+desc.Digest, "")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	path := "/v2/" + c.ref.Repository + "/blobs/" + desc.Digest
	sourcehealth.RecordResponse("trivy", "https://"+c.ref.Registry+path, resp.StatusCode)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("blob %s: status %d", desc.Digest, resp.StatusCode)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".cairnbin-trivy-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(resp.Body, trivyMaxLayerSize+1))
	if err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write blob: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("empty blob body")
	}
	if desc.Size > trivyMaxLayerSize {
		return fmt.Errorf("layer size %d exceeds %d bytes", desc.Size, trivyMaxLayerSize)
	}
	if n > trivyMaxLayerSize {
		return fmt.Errorf("layer exceeds %d bytes", trivyMaxLayerSize)
	}
	if desc.Size > 0 && n != desc.Size {
		return fmt.Errorf("blob size mismatch: got %d, want %d", n, desc.Size)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != want {
		return fmt.Errorf("blob digest mismatch: got sha256:%s, want %s", got, desc.Digest)
	}
	if err := os.Chmod(tmpName, 0o640); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

// TrivyUpdate refreshes the validated Trivy database directory from its OCI
// artifact. PART 18 gives Trivy no scheduled task of its own; cve_update owns it.
func TrivyUpdate(ctx context.Context, dataDir, source string, enabled bool) error {
	return TrivyUpdateWithClient(ctx, dataDir, source, enabled, nil)
}

// TrivyUpdateWithClient performs registry and token requests through the
// shared app-owned outbound client when provided.
func TrivyUpdateWithClient(ctx context.Context, dataDir, source string, enabled bool, httpClient *http.Client) (result error) {
	parent := filepath.Join(dataDir, "security")
	dir := filepath.Join(dataDir, "security", "trivy")
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return fmt.Errorf("trivy: mkdir %s: %w", parent, err)
	}
	if err := RecoverTrivyStaging(dataDir); err != nil {
		return fmt.Errorf("trivy: recover staging: %w", err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("trivy: mkdir %s: %w", dir, err)
	}
	if err := cleanupOwnedStaging(dir, ".cairnbin-trivy-", ".dl-"); err != nil {
		return fmt.Errorf("trivy: cleanup staging files: %w", err)
	}
	if !enabled {
		return nil
	}
	if sourcehealth.Gone("trivy") {
		return nil
	}
	defer func() {
		if result != nil {
			sourcehealth.RecordUpdateFailure("trivy")
		} else {
			sourcehealth.RecordUpdateSuccess("trivy")
		}
	}()
	if strings.TrimSpace(source) == "" {
		return fmt.Errorf("cve_update: trivy source is empty")
	}
	if metadata, err := trivydb.ReadMetadata(dir); err == nil && time.Now().Before(metadata.NextUpdate) {
		if err := trivydb.ValidateDirectory(dir); err == nil {
			return nil
		}
	}

	ref, err := parseOCIRef(source)
	if err != nil {
		return fmt.Errorf("cve_update: trivy: %w", err)
	}
	client := newOCIClientWithHTTPClient(ref, httpClient)
	layer, err := client.resolveLayer(ctx, trivyDBLayerMediaType)
	if err != nil {
		return fmt.Errorf("cve_update: trivy: resolve database layer: %w", err)
	}
	stage, err := os.MkdirTemp(parent, ".cairnbin-trivy-stage-*.tmp")
	if err != nil {
		return fmt.Errorf("cve_update: trivy: create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }()
	archive := filepath.Join(stage, "layer.tar.gz")
	if err := client.blobToFile(ctx, layer, archive); err != nil {
		return fmt.Errorf("cve_update: trivy: download database layer: %w", err)
	}
	if err := extractTrivyLayer(archive, stage); err != nil {
		return fmt.Errorf("cve_update: trivy: extract database: %w", err)
	}
	if err := validateTrivyDirectory(stage); err != nil {
		return fmt.Errorf("cve_update: trivy: validate database: %w", err)
	}
	if err := os.Remove(archive); err != nil {
		return fmt.Errorf("cve_update: trivy: remove downloaded layer: %w", err)
	}
	if err := os.WriteFile(filepath.Join(stage, ".last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o640); err != nil {
		return fmt.Errorf("cve_update: trivy: write .last_updated: %w", err)
	}
	if err := os.Chmod(stage, 0o750); err != nil {
		return fmt.Errorf("cve_update: trivy: set database directory permissions: %w", err)
	}
	if err := installTrivyDirectory(stage, dir); err != nil {
		return fmt.Errorf("cve_update: trivy: install database: %w", err)
	}
	log.Printf("cve_update: trivy: %s — updated from %s", dir, source)
	return nil
}

func extractTrivyLayer(archivePath, stageDir string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open layer: %w", err)
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("open layer gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	seen := make(map[string]bool, 2)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read layer tar: %w", err)
		}
		if header.Name != trivyDBFilename && header.Name != trivyMetadataFilename {
			return fmt.Errorf("unexpected layer entry %q", header.Name)
		}
		if seen[header.Name] || header.Typeflag != tar.TypeReg || header.Size < 0 {
			return fmt.Errorf("invalid layer entry %q", header.Name)
		}
		limit := int64(1 << 20)
		if header.Name == trivyDBFilename {
			limit = trivyMaxDatabaseSize
		}
		if header.Size == 0 || header.Size > limit {
			return fmt.Errorf("layer entry %q has invalid size %d", header.Name, header.Size)
		}
		path := filepath.Join(stageDir, header.Name)
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			return fmt.Errorf("create %s: %w", header.Name, err)
		}
		written, copyErr := io.CopyN(out, tr, header.Size)
		if copyErr == nil && written != header.Size {
			copyErr = io.ErrUnexpectedEOF
		}
		if copyErr == nil {
			copyErr = out.Sync()
		}
		closeErr := out.Close()
		if copyErr != nil {
			return fmt.Errorf("extract %s: %w", header.Name, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close %s: %w", header.Name, closeErr)
		}
		seen[header.Name] = true
	}
	if !seen[trivyDBFilename] || !seen[trivyMetadataFilename] {
		return fmt.Errorf("layer must contain %s and %s", trivyDBFilename, trivyMetadataFilename)
	}
	return nil
}

func validateTrivyDirectory(dir string) error {
	return trivydb.ValidateDirectory(dir)
}

func installTrivyDirectory(stage, dir string) error {
	backup := dir + ".previous"
	if _, err := os.Lstat(backup); err == nil {
		return fmt.Errorf("previous database directory already exists: %s", backup)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect previous database directory: %w", err)
	}
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("existing database path is not a directory")
		}
		if err := os.Rename(dir, backup); err != nil {
			return fmt.Errorf("preserve previous database directory: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect existing database directory: %w", err)
	}
	if err := os.Rename(stage, dir); err != nil {
		if _, statErr := os.Lstat(backup); statErr == nil {
			_ = os.Rename(backup, dir)
		}
		return fmt.Errorf("replace database directory: %w", err)
	}
	if err := os.RemoveAll(backup); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove previous database directory: %w", err)
	}
	return nil
}

// RecoverTrivyStaging restores or finalizes an interrupted directory swap.
func RecoverTrivyStaging(dataDir string) error {
	parent := filepath.Join(dataDir, "security")
	dir := filepath.Join(parent, "trivy")
	backup := dir + ".previous"
	if backupInfo, err := os.Lstat(backup); err == nil {
		if !backupInfo.IsDir() || backupInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("previous database path is not a directory")
		}
		if info, statErr := os.Lstat(dir); statErr == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("database path is not a directory")
		} else if statErr != nil && !os.IsNotExist(statErr) {
			return statErr
		}
		if err := validateTrivyDirectory(dir); err == nil {
			if err := os.RemoveAll(backup); err != nil {
				return fmt.Errorf("remove previous database directory: %w", err)
			}
		} else {
			if info, statErr := os.Lstat(dir); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("incomplete database path is a symlink")
			} else if statErr != nil && !os.IsNotExist(statErr) {
				return statErr
			}
			if err := os.RemoveAll(dir); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove incomplete database directory: %w", err)
			}
			if err := os.Rename(backup, dir); err != nil {
				return fmt.Errorf("restore previous database directory: %w", err)
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect previous database directory: %w", err)
	}
	return cleanupTrivyStageDirectories(parent)
}

func cleanupTrivyStageDirectories(parent string) error {
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".cairnbin-trivy-stage-") || !strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		path := filepath.Join(parent, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
	}
	return nil
}
