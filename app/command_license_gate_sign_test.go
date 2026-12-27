package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"senhub-agent.go/internal/agent/services/license"
)

// testIssuer mints REAL signed tokens (delegations, licences, revocation lists)
// for license gate tests. No hand-crafted state: every token is genuinely signed.
type testIssuer struct {
	root         *rsa.PrivateKey
	platformPub  ed25519.PublicKey
	platformPriv ed25519.PrivateKey
	validator    *license.JWTValidator
}

// newTestIssuer generates a fresh RSA root key and an Ed25519 platform key,
// and builds a JWT validator trusting the root public key (7-day grace period).
func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()

	root, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA root key: %v", err)
	}
	platformPub, platformPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 platform key: %v", err)
	}

	der, err := x509.MarshalPKIXPublicKey(&root.PublicKey)
	if err != nil {
		t.Fatalf("marshal root public key: %v", err)
	}
	rootPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})

	validator, err := license.NewJWTValidator(string(rootPEM), 7)
	if err != nil {
		t.Fatalf("new JWT validator: %v", err)
	}

	return &testIssuer{
		root:         root,
		platformPub:  platformPub,
		platformPriv: platformPriv,
		validator:    validator,
	}
}

// signDelegation mints a delegation token signed by the root key, authorizing
// the platform key for the given subject.
func (ti *testIssuer) signDelegation(t *testing.T, subject string) string {
	t.Helper()

	claims := jwt.MapClaims{
		"platform": "platform-a",
		"kid":      "platform-a",
		"pub":      base64.StdEncoding.EncodeToString(ti.platformPub),
		"scope": map[string]any{
			"subjects":         []string{subject},
			"subject_prefixes": []string{},
		},
		"iat": jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		"exp": jwt.NewNumericDate(time.Now().Add(31 * 24 * time.Hour)),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["typ"] = license.DelegationType

	signed, err := tok.SignedString(ti.root)
	if err != nil {
		t.Fatalf("sign delegation token: %v", err)
	}
	return signed
}

// licence mints a full licence token: a fresh delegation in the "dlg" header,
// signed with the platform Ed25519 key.
func (ti *testIssuer) licence(t *testing.T, tier license.LicenseTier, subject, jti string, exp time.Time) string {
	t.Helper()

	dlg := ti.signDelegation(t, subject)

	claims := jwt.MapClaims{
		"tier":              string(tier),
		"authorized_probes": []string{"*"},
		"sub":               subject,
		"iat":               jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		"exp":               jwt.NewNumericDate(exp),
	}
	if jti != "" {
		claims["jti"] = jti
	}

	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	tok.Header["kid"] = "platform-a"
	tok.Header["dlg"] = dlg

	signed, err := tok.SignedString(ti.platformPriv)
	if err != nil {
		t.Fatalf("sign licence token: %v", err)
	}
	return signed
}

// revocationList mints a revocation list token signed by the root key.
func (ti *testIssuer) revocationList(t *testing.T, revoked []string, ver uint64) string {
	t.Helper()

	claims := jwt.MapClaims{
		"typ":     license.RevocationsClaimType,
		"ver":     ver,
		"revoked": revoked,
		"iat":     jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		"exp":     jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["typ"] = license.RevocationsHeaderType

	signed, err := tok.SignedString(ti.root)
	if err != nil {
		t.Fatalf("sign revocation list token: %v", err)
	}
	return signed
}

// tamperToken corrupts the FIRST character of the LAST segment (the signature).
// If it is 'A' make it 'B', otherwise make it 'A', then rejoin with ".".
// Corrupt the FIRST char, never the last: the final base64url char's low bits
// are unused, so flipping it can leave the decoded signature unchanged.
// The resulting token carries an invalid signature.
func tamperToken(tok string) string {
	parts := strings.Split(tok, ".")
	sig := []byte(parts[len(parts)-1])
	if sig[0] == 'A' {
		sig[0] = 'B'
	} else {
		sig[0] = 'A'
	}
	parts[len(parts)-1] = string(sig)
	return strings.Join(parts, ".")
}

// TestTestIssuerMintsAcceptedLicence verifies the issuer tooling produces a
// licence token that the real validator accepts.
func TestTestIssuerMintsAcceptedLicence(t *testing.T) {
	ti := newTestIssuer(t)

	lic := ti.licence(t, license.TierEnterprise, "client1", "j1", time.Now().Add(30*24*time.Hour))

	got, err := ti.validator.ValidateLicense(lic)
	if err != nil {
		t.Fatalf("validator should accept minted licence: %v", err)
	}
	if got.Tier != license.TierEnterprise {
		t.Errorf("Tier = %q, want %q", got.Tier, license.TierEnterprise)
	}
	if got.Subject != "client1" {
		t.Errorf("Subject = %q, want %q", got.Subject, "client1")
	}
}
