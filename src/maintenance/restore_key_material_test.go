package maintenance

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/database"
)

func TestCompareRemoteKeyMaterial(t *testing.T) {
	secrets := []database.AppSecretRecord{{Key: "installation_secret", Value: "same"}}
	meta := &database.SecurityKeypair{Fingerprint: "FINGERPRINT"}
	for _, tc := range []struct {
		name               string
		archiveSecret      string
		archiveFingerprint string
		secrets            []database.AppSecretRecord
		meta               *database.SecurityKeypair
		checkSecret        bool
		checkFingerprint   bool
		wantKeep           bool
		wantCause          string
		wantCheck          bool
	}{
		{name: "matching live key material", archiveSecret: "same", archiveFingerprint: "FINGERPRINT", secrets: secrets, meta: meta, checkSecret: true, checkFingerprint: true, wantKeep: true, wantCheck: true},
		{name: "installation secret mismatch", archiveSecret: "same", archiveFingerprint: "FINGERPRINT", secrets: []database.AppSecretRecord{{Key: "installation_secret", Value: "other"}}, meta: meta, checkSecret: true, checkFingerprint: true, wantCause: "installation_secret", wantCheck: true},
		{name: "PGP fingerprint mismatch", archiveSecret: "same", archiveFingerprint: "FINGERPRINT", secrets: secrets, meta: &database.SecurityKeypair{Fingerprint: "OTHER"}, checkSecret: true, checkFingerprint: true, wantCause: "pgp_fingerprint", wantCheck: true},
		{name: "missing archived PGP key differs from live key", archiveSecret: "same", secrets: secrets, meta: meta, checkSecret: true, checkFingerprint: true, wantCause: "pgp_fingerprint", wantCheck: true},
		{name: "both installations have no PGP key", archiveSecret: "same", secrets: secrets, checkSecret: true, checkFingerprint: true, wantKeep: true, wantCheck: true},
		{name: "missing archived installation secret differs from live secret", archiveFingerprint: "FINGERPRINT", secrets: secrets, meta: meta, checkSecret: true, checkFingerprint: true, wantCause: "installation_secret", wantCheck: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keep, cause, checked, err := compareRemoteKeyMaterial(tc.archiveSecret, tc.archiveFingerprint, tc.secrets, tc.meta, tc.checkSecret, tc.checkFingerprint)
			if err != nil || keep != tc.wantKeep || cause != tc.wantCause || checked != tc.wantCheck {
				t.Fatalf("comparison = (%v, %q, %v, %v)", keep, cause, checked, err)
			}
		})
	}
}

func TestRemoteRestoreKeyMaterialChecksForIncrementals(t *testing.T) {
	cases := []struct {
		name                                string
		manifest                            Manifest
		hasSecrets, hasPublic               bool
		wantSecret, wantPublic, wantDeleted bool
	}{
		{name: "unchanged key material is inherited from base", manifest: Manifest{Type: "incremental"}},
		{name: "changed app secrets are compared", manifest: Manifest{Type: "incremental"}, hasSecrets: true, wantSecret: true},
		{name: "changed public key is compared", manifest: Manifest{Type: "incremental"}, hasPublic: true, wantPublic: true},
		{name: "deleted public key is compared as absent", manifest: Manifest{Type: "incremental", Deleted: []string{"security/pgp.pub.asc"}}, wantPublic: true, wantDeleted: true},
		{name: "full archive compares both values", manifest: Manifest{Type: "full"}, wantSecret: true, wantPublic: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			secret, public, deleted := remoteRestoreKeyMaterialChecks(tc.manifest, tc.hasSecrets, tc.hasPublic)
			if secret != tc.wantSecret || public != tc.wantPublic || deleted != tc.wantDeleted {
				t.Fatalf("checks = (%v, %v, %v), want (%v, %v, %v)", secret, public, deleted, tc.wantSecret, tc.wantPublic, tc.wantDeleted)
			}
		})
	}
}

func TestRemoteMismatchPreservesIncrementalKeyMaterialDeletion(t *testing.T) {
	policy := &restoreKeyMaterialPolicy{preserve: true}
	for _, name := range []string{"secrets.yml", "security/pgp.pub.asc", "security/pgp.priv.asc.enc", "security/keyservers.state"} {
		if !preserveRestoreKeyMaterialPath(policy, name) {
			t.Errorf("incremental restore should preserve deletion of %q", name)
		}
	}
	for _, name := range []string{"server.yml", "assets/logo.svg"} {
		if preserveRestoreKeyMaterialPath(policy, name) {
			t.Errorf("incremental restore should apply deletion of unrelated %q", name)
		}
	}
}

func TestRemoteMismatchSkipsArchivedApplicationSecrets(t *testing.T) {
	if shouldRestoreApplicationSecrets(&restoreKeyMaterialPolicy{preserve: true}, true, 1) {
		t.Fatal("archived app secrets should not replace live remote secrets after a key-material mismatch")
	}
	if !shouldRestoreApplicationSecrets(&restoreKeyMaterialPolicy{}, true, 1) {
		t.Fatal("matching or fresh remote installations should restore archived app secrets")
	}
}

func TestBackupKeyMaterialReadsSecretsAndPublicKey(t *testing.T) {
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	secrets, err := json.Marshal([]database.AppSecretRecord{{Key: "installation_secret", Value: "secret", CreatedAt: time.Now(), UpdatedAt: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{"app_secrets.json": secrets, "security/pgp.pub.asc": []byte("public-key")} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o600}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	gotSecrets, gotPublic, hasSecrets, hasPublic, err := backupKeyMaterial(archive.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(gotSecrets) != 1 || gotSecrets[0].Value != "secret" || gotPublic != "public-key" || !hasSecrets || !hasPublic {
		t.Fatalf("backup key material = (%+v, %q, %v, %v)", gotSecrets, gotPublic, hasSecrets, hasPublic)
	}
}
