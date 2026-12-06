package maintenance

import (
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/common/email"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/pgp"
)

func TestSecurityReportStatusMessageEncryptsWhenResearcherKeyIsSet(t *testing.T) {
	keypair, err := pgp.Generate("Cairnbin", "security@example.com", time.Now(), 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	mailer := email.New(&config.EmailConfig{}, "Cairnbin", "https://example.com", "example.com", "en")
	vars := map[string]string{"tracking_id": "sec_0123456789abcdef", "status": "Triaged", "cve_id": ""}

	subject, body, encrypted, err := securityReportStatusMessage(mailer, keypair.PublicArmored, vars)
	if err != nil {
		t.Fatal(err)
	}
	if !encrypted || !strings.Contains(body, "-----BEGIN PGP MESSAGE-----") {
		t.Fatalf("researcher-key message is not PGP encrypted: encrypted=%t body=%q", encrypted, body)
	}
	plain, err := pgp.Decrypt(keypair.PrivateArmored, body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(subject, vars["tracking_id"]) || !strings.Contains(string(plain), vars["status"]) {
		t.Fatalf("decrypted status notice lost safe metadata: subject=%q body=%q", subject, plain)
	}
}

func TestSecurityReportStatusMessageDoesNotDowngradeInvalidKey(t *testing.T) {
	mailer := email.New(&config.EmailConfig{}, "Cairnbin", "https://example.com", "example.com", "en")
	_, _, _, err := securityReportStatusMessage(mailer, "-----BEGIN PGP PUBLIC KEY BLOCK-----\ninvalid\n-----END PGP PUBLIC KEY BLOCK-----", map[string]string{
		"tracking_id": "sec_0123456789abcdef", "status": "Triaged", "cve_id": "",
	})
	if err == nil {
		t.Fatal("invalid supplied key must fail without selecting a plaintext message")
	}
}
