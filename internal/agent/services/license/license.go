package license

import (
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"senhub-agent.go/internal/agent/services/configuration"
)

// legacyCompactPrefix is the marker of the retired compact-licence
// format (e.g. "SH-040GMS"). Compact tokens were HMAC-signed with a
// shared secret that could not survive open-sourcing the agent and the
// format was removed in 0.3.0 (see docs/LICENSE-SYSTEM.md). Detecting
// the prefix lets the validator return an actionable error instead of
// the JWT parser's opaque "invalid number of segments" — an agent
// upgraded from 0.2.x while still carrying a compact token must be told
// to re-issue a JWT licence, not left guessing why its paid probes
// dropped to free tier (#486).
const legacyCompactPrefix = "SH-"

// ErrLegacyCompactLicense is returned by ValidateLicense when the
// configured token is a retired compact (SH-XXXX) licence rather than a
// JWT. Callers can match it with errors.Is to distinguish "operator
// still on the legacy format, needs a JWT re-issue" from a generic
// malformed token.
var ErrLegacyCompactLicense = errors.New("legacy compact (SH-XXXX) license is no longer supported; re-issue a JWT license (see docs/LICENSE-SYSTEM.md)")

// ErrUnknownKeyID is returned when a token header carries a kid that is
// neither empty (the historical root key) nor one of the registered
// root keys. It distinguishes "key rotation moved on without this
// agent" from a plain signature failure.
var ErrUnknownKeyID = errors.New("unknown key id (kid) in token header")

// ErrInvalidTier is returned when a licence carries no tier or a tier
// outside the three known values; the paid-probe gating has no defined
// behaviour for an unknown tier, so it must be refused rather than
// silently degraded.
var ErrInvalidTier = errors.New("invalid license tier")

// LicenceIssuer is the expected iss of a root-signed licence. Delegated
// licences may also carry their platform as iss during the transition.
const LicenceIssuer = "SenHub"

// LicenceAudience is the expected audience of a licence token.
const LicenceAudience = "senhub-agent"

// claimClockSkew tolerates minor clock drift between the issuing
// platform and the agent when checking nbf.
const claimClockSkew = 5 * time.Minute

// looksLikeLegacyCompactLicense reports whether the token is a retired
// compact licence. A real JWT is three base64url segments separated by
// dots and never carries the "SH-" prefix, so the check is unambiguous.
func looksLikeLegacyCompactLicense(token string) bool {
	return strings.HasPrefix(strings.TrimSpace(token), legacyCompactPrefix)
}

// DelegationType is the JWT header `typ` of a delegation token. A
// delegation is never a licence, so a root-signed token carrying this
// typ is refused outright.
const DelegationType = "senhub-dlg+jwt"

// ErrDelegationMissing is returned when a delegated (EdDSA) licence
// carries no `dlg` header.
var ErrDelegationMissing = errors.New("delegated licence is missing its delegation")

// ErrDelegationInvalid is returned when the delegation chain itself is
// unsound: bad signature, wrong typ, mismatched kid, malformed scope or
// a licence issued outside the delegation's validity window.
var ErrDelegationInvalid = errors.New("invalid delegation")

// ErrDelegationScope is returned when the licence subject is not covered
// by the delegation's scope.
var ErrDelegationScope = errors.New("licence subject outside the delegation scope")

// LicenseTier represents the subscription tier
type LicenseTier string

const (
	TierFree       LicenseTier = "free"
	TierPro        LicenseTier = "pro"
	TierEnterprise LicenseTier = "enterprise"
)

// LicenseClaims represents the JWT claims for the license.
// Standard JWT fields (exp, iat, iss, sub) are handled by RegisteredClaims.
// We use jwt.WithoutClaimsValidation() at parse time so that expired tokens
// are not rejected by the library — expiry is managed manually to support
// the grace period feature.
type LicenseClaims struct {
	Tier             LicenseTier `json:"tier"`
	AuthorizedProbes []string    `json:"authorized_probes"`
	Typ              string      `json:"typ"`
	jwt.RegisteredClaims
}

// DelegationScope narrows which licence subjects a platform may issue
// for: exact matches, or prefixes.
type DelegationScope struct {
	Subjects        []string `json:"subjects"`
	SubjectPrefixes []string `json:"subject_prefixes"`
}

// DelegationClaims are the claims of a delegation token: the root key
// signs, per signing platform, which ed25519 key that platform may use
// and which subjects it may issue licences for.
type DelegationClaims struct {
	Platform string          `json:"platform"`
	KID      string          `json:"kid"`
	Pub      string          `json:"pub"`
	Scope    DelegationScope `json:"scope"`
	jwt.RegisteredClaims
}

// License represents a validated license
type License struct {
	Tier             LicenseTier
	AuthorizedProbes []string
	ExpiresAt        time.Time
	IssuedAt         time.Time
	Subject          string
	// ID is the jti claim; empty when the token has none.
	ID              string
	IsExpired       bool
	GracePeriodDays int
	// Platform is the signing platform named by the delegation; empty
	// for a root-signed licence.
	Platform string
	// DelegationKID is the key id of the delegation; empty for a
	// root-signed licence.
	DelegationKID string
	// DelegationExpiresAt is the delegation's exp; zero for a
	// root-signed licence.
	DelegationExpiresAt time.Time
}

// SignedBy says who signed the licence, for the operator: the delegating
// platform with its key id and the delegation expiry, or the root key.
func (l *License) SignedBy() string {
	if l.Platform == "" {
		return "signed by the root key"
	}
	s := fmt.Sprintf("delegated to platform %s (delegation kid %s", l.Platform, l.DelegationKID)
	if !l.DelegationExpiresAt.IsZero() {
		s += ", delegation expires " + l.DelegationExpiresAt.Format("2006-01-02")
	}
	return s + ")"
}

// Validator validates license tokens
type Validator interface {
	// ValidateLicense validates a JWT license token
	ValidateLicense(token string) (*License, error)

	// IsProbeAuthorized checks if a probe is authorized by the license
	IsProbeAuthorized(license *License, probeName string) bool

	// IsInGracePeriod checks if an expired license is still in grace period
	IsInGracePeriod(license *License) bool
}

// JWTValidator implements the Validator interface. Two kinds of signing
// key are trusted: the single root RSA key (RS256, kid ignored), and the
// per-platform ed25519 keys reached through a root-signed delegation
// carried in the licence's `dlg` header. The algorithm is pinned by the
// kind of key, so a token can never be checked against a key of the
// other kind.
type JWTValidator struct {
	publicKey *rsa.PublicKey
	// rootKeys holds additional root RSA keys, selected by the kid
	// header of the token (key rotation). An empty or absent kid always
	// means the historical root key.
	rootKeys        map[string]*rsa.PublicKey
	gracePeriodDays int
}

// delegatedLicenceMaxLifetime bounds the validity of a delegated
// licence. Platforms sign automatically renewed short-lived licences;
// the bound keeps a misused platform key from minting a long-lived
// licence, which only the root key may sign.
const delegatedLicenceMaxLifetime = 92 * 24 * time.Hour

// delegatedLicenceClockSkew is how far in the future a delegated
// licence's iat may be. Without it a forward-dated iat would move the
// lifetime bound with it.
const delegatedLicenceClockSkew = 5 * time.Minute

// NewJWTValidator creates a new JWT validator with the provided RSA public key
func NewJWTValidator(publicKeyPEM string, gracePeriodDays int) (*JWTValidator, error) {
	// Parse PEM block
	block, _ := pem.Decode([]byte(publicKeyPEM))
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM block")
	}

	// Parse RSA public key
	pubKey, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse public key: %w", err)
	}

	rsaPubKey, ok := pubKey.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("not an RSA public key")
	}

	return &JWTValidator{
		publicKey:       rsaPubKey,
		rootKeys:        map[string]*rsa.PublicKey{},
		gracePeriodDays: gracePeriodDays,
	}, nil
}

// AddRootKey registers an additional root RSA key under a key id, for
// root-key rotation. It refuses an empty kid, an unreadable or non-RSA
// PEM, and a kid already registered (a kid that silently switched keys
// would break already-distributed tokens).
func (v *JWTValidator) AddRootKey(kid, publicKeyPEM string) error {
	if kid == "" {
		return fmt.Errorf("kid must not be empty")
	}
	if _, ok := v.rootKeys[kid]; ok {
		return fmt.Errorf("kid %q already registered", kid)
	}
	block, _ := pem.Decode([]byte(publicKeyPEM))
	if block == nil {
		return fmt.Errorf("failed to decode PEM block for kid %q", kid)
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("failed to parse public key for kid %q: %w", kid, err)
	}
	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return fmt.Errorf("kid %q is not an RSA public key", kid)
	}
	v.rootKeys[kid] = rsaPub
	return nil
}

// headerKID reads the kid header. A kid that is present but not a string
// is refused rather than read as absent, which would select the historical
// key for a token that names another one.
func headerKID(header map[string]interface{}) (string, error) {
	raw, present := header["kid"]
	if !present || raw == nil {
		return "", nil
	}
	kid, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%w: kid is a %T, not a string", ErrUnknownKeyID, raw)
	}
	return kid, nil
}

// selectRootKey picks the root key for an RS256 token by its kid header:
// empty or absent kid means the historical root key; a known kid its
// registered key; an unknown kid is refused so stale agents get an
// actionable rotation error instead of a bare signature failure.
func (v *JWTValidator) selectRootKey(kid string) (*rsa.PublicKey, error) {
	if kid == "" {
		return v.publicKey, nil
	}
	key, ok := v.rootKeys[kid]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownKeyID, kid)
	}
	return key, nil
}

// ValidateLicense validates a JWT licence token: RS256 with the
// embedded root key, or EdDSA with the platform key named by the
// root-signed delegation in the licence's `dlg` header; expiry is
// checked manually so the grace-period semantics in IsInGracePeriod
// stay authoritative.
//
// The compact-licence path that used to live here was removed when
// the repository went open-source — its HMAC secret could not
// survive a public source tree. JWT is now the only supported
// format.
func (v *JWTValidator) ValidateLicense(tokenString string) (*License, error) {
	// Reject the retired compact format explicitly: a configured SH-XXXX
	// token would otherwise fail deep in the JWT parser with an opaque
	// "invalid number of segments" message, leaving the operator with no
	// hint that they are carrying a legacy licence that must be re-issued
	// as a JWT (#486).
	if looksLikeLegacyCompactLicense(tokenString) {
		return nil, ErrLegacyCompactLicense
	}

	// Parse and validate JWT token.
	// WithoutClaimsValidation: expiry is managed manually to support grace periods.
	var delegation *delegationInfo
	token, err := jwt.ParseWithClaims(tokenString, &LicenseClaims{}, func(token *jwt.Token) (interface{}, error) {
		switch method := token.Method.(type) {
		case *jwt.SigningMethodRSA:
			if method.Alg() != "RS256" {
				return nil, fmt.Errorf("unexpected signing method: %v, expected RS256 or EdDSA", token.Header["alg"])
			}
			// A delegation is never a licence.
			if typ, _ := token.Header["typ"].(string); typ == DelegationType {
				return nil, fmt.Errorf("delegation token presented as a licence")
			}
			// A revocation list shares the root key and RS256; its type
			// alone keeps it from passing as a licence.
			if typ, _ := token.Header["typ"].(string); typ == RevocationsHeaderType {
				return nil, fmt.Errorf("%w: revocation list presented as a licence", ErrWrongTokenType)
			}
			// For a root-signed licence the kid selects the root key.
			kid, err := headerKID(token.Header)
			if err != nil {
				return nil, err
			}
			return v.selectRootKey(kid)
		case *jwt.SigningMethodEd25519:
			dlg, err := v.parseDelegation(token)
			if err != nil {
				return nil, err
			}
			delegation = dlg
			return dlg.platformKey, nil
		default:
			return nil, fmt.Errorf("unexpected signing method: %v, expected RS256 or EdDSA", token.Header["alg"])
		}
	}, jwt.WithoutClaimsValidation())

	if err != nil {
		return nil, fmt.Errorf("failed to parse token: %w", err)
	}

	// Extract claims
	claims, ok := token.Claims.(*LicenseClaims)
	if !ok {
		return nil, fmt.Errorf("invalid token claims")
	}
	// A list signed without the header typ still carries its claim typ.
	if claims.Typ == RevocationsClaimType {
		return nil, fmt.Errorf("%w: revocation list presented as a licence", ErrWrongTokenType)
	}

	// Read standard fields from RegisteredClaims
	var expiresAt, issuedAt time.Time
	if claims.RegisteredClaims.ExpiresAt != nil {
		expiresAt = claims.RegisteredClaims.ExpiresAt.Time
	}
	if claims.RegisteredClaims.IssuedAt != nil {
		issuedAt = claims.RegisteredClaims.IssuedAt.Time
	}
	var platform string
	var delegationExpiresAt time.Time
	var delegationKID string
	if delegation != nil {
		if err := checkDelegatedLicenceClaims(claims, issuedAt, expiresAt, delegation); err != nil {
			return nil, err
		}
		platform = delegation.Platform
		delegationKID = delegation.KID
		if delegation.RegisteredClaims.ExpiresAt != nil {
			delegationExpiresAt = delegation.RegisteredClaims.ExpiresAt.Time
		}
	}

	if err := checkTransitionClaims(claims, platform); err != nil {
		return nil, err
	}

	// The generator capitalises tiers ("Pro"); normalise so every
	// comparison downstream sees the lowercase constants.
	tier := strings.ToLower(string(claims.Tier))
	switch tier {
	case string(TierFree), string(TierPro), string(TierEnterprise):
	default:
		return nil, fmt.Errorf("%w: %q, want one of %q, %q, %q", ErrInvalidTier, claims.Tier, TierFree, TierPro, TierEnterprise)
	}

	isExpired := time.Now().After(expiresAt)

	license := &License{
		Tier:                LicenseTier(tier),
		AuthorizedProbes:    claims.AuthorizedProbes,
		ExpiresAt:           expiresAt,
		IssuedAt:            issuedAt,
		Subject:             claims.RegisteredClaims.Subject,
		ID:                  claims.RegisteredClaims.ID,
		IsExpired:           isExpired,
		GracePeriodDays:     v.gracePeriodDays,
		Platform:            platform,
		DelegationKID:       delegationKID,
		DelegationExpiresAt: delegationExpiresAt,
	}

	return license, nil
}

// checkTransitionClaims enforces iss, aud and nbf when present, while
// tokens predating these claims must still validate: claims absent from
// the token are accepted, claims present with the wrong value are not.
// exp stays manual (grace periods); nbf gets the clock-skew tolerance
// here instead.
func checkTransitionClaims(claims *LicenseClaims, platform string) error {
	// TODO(ent#985): require iss, aud and nbf once every issued licence carries them.
	if iss := claims.RegisteredClaims.Issuer; iss != "" {
		// A delegated licence names the platform that signed it.
		if iss != LicenceIssuer && (platform == "" || iss != platform) {
			return fmt.Errorf("invalid iss %q, want %q", iss, LicenceIssuer)
		}
	}
	if aud := claims.RegisteredClaims.Audience; len(aud) != 0 {
		found := false
		for _, a := range aud {
			if a == LicenceAudience {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("invalid aud %v, want %q", aud, LicenceAudience)
		}
	}
	if nbf := claims.RegisteredClaims.NotBefore; nbf != nil && nbf.Time.After(time.Now().Add(claimClockSkew)) {
		return fmt.Errorf("licence not yet valid (nbf %s, now + %s tolerated)", nbf.Time.UTC().Format(time.RFC3339), claimClockSkew)
	}
	return nil
}

// parseDelegation verifies the root-signed delegation carried in the
// licence's `dlg` header and returns its claims together with the
// platform ed25519 key the licence must be signed with.
func (v *JWTValidator) parseDelegation(token *jwt.Token) (*delegationInfo, error) {
	kid, _ := token.Header["kid"].(string)
	dlgHeader, ok := token.Header["dlg"].(string)
	if !ok || dlgHeader == "" {
		return nil, ErrDelegationMissing
	}

	dlgToken, err := jwt.ParseWithClaims(dlgHeader, &DelegationClaims{}, func(t *jwt.Token) (interface{}, error) {
		method, ok := t.Method.(*jwt.SigningMethodRSA)
		if !ok || method.Alg() != "RS256" {
			return nil, fmt.Errorf("unexpected signing method: %v, expected RS256", t.Header["alg"])
		}
		// The delegation is root-signed: its kid selects the root key.
		// The licence's own kid names the platform key, not a root key.
		dlgKID, err := headerKID(t.Header)
		if err != nil {
			return nil, err
		}
		return v.selectRootKey(dlgKID)
	}, jwt.WithoutClaimsValidation())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDelegationInvalid, err)
	}
	if typ, _ := dlgToken.Header["typ"].(string); typ != DelegationType {
		return nil, fmt.Errorf("%w: delegation typ is %q, want %q", ErrDelegationInvalid, typ, DelegationType)
	}
	if !dlgToken.Valid {
		return nil, fmt.Errorf("%w: delegation token invalid", ErrDelegationInvalid)
	}
	dlg, ok := dlgToken.Claims.(*DelegationClaims)
	if !ok {
		return nil, fmt.Errorf("%w: invalid delegation claims", ErrDelegationInvalid)
	}

	if dlg.Platform == "" {
		return nil, fmt.Errorf("%w: delegation without platform", ErrDelegationInvalid)
	}
	if dlg.KID == "" {
		return nil, fmt.Errorf("%w: delegation without kid", ErrDelegationInvalid)
	}
	if dlg.KID != kid {
		return nil, fmt.Errorf("%w: delegation kid %q does not match licence kid %q", ErrDelegationInvalid, dlg.KID, kid)
	}
	rawPub, err := base64.StdEncoding.DecodeString(dlg.Pub)
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: delegation pub is not a %d-byte ed25519 key", ErrDelegationInvalid, ed25519.PublicKeySize)
	}
	if len(dlg.Scope.Subjects) == 0 && len(dlg.Scope.SubjectPrefixes) == 0 {
		return nil, fmt.Errorf("%w: delegation scope is empty", ErrDelegationInvalid)
	}
	for _, s := range dlg.Scope.Subjects {
		if s == "" {
			return nil, fmt.Errorf("%w: delegation scope has an empty subject", ErrDelegationInvalid)
		}
	}
	for _, p := range dlg.Scope.SubjectPrefixes {
		if p == "" {
			return nil, fmt.Errorf("%w: delegation scope has an empty subject prefix", ErrDelegationInvalid)
		}
	}
	if dlg.RegisteredClaims.IssuedAt == nil || dlg.RegisteredClaims.ExpiresAt == nil {
		return nil, fmt.Errorf("%w: delegation without iat or exp", ErrDelegationInvalid)
	}
	if !dlg.RegisteredClaims.ExpiresAt.Time.After(dlg.RegisteredClaims.IssuedAt.Time) {
		return nil, fmt.Errorf("%w: delegation exp is not after iat", ErrDelegationInvalid)
	}

	return &delegationInfo{
		DelegationClaims: dlg,
		platformKey:      ed25519.PublicKey(rawPub),
	}, nil
}

// delegationInfo pairs verified delegation claims with the platform key
// they authorize.
type delegationInfo struct {
	*DelegationClaims
	platformKey ed25519.PublicKey
}

// checkDelegatedLicenceClaims holds a delegated licence to what the
// delegation allows: a licence bound to an in-scope customer, issued
// while the delegation was valid, never outliving it, with an expiry no
// further than delegatedLicenceMaxLifetime from an issue time that is
// not in the future.
func checkDelegatedLicenceClaims(claims *LicenseClaims, issuedAt, expiresAt time.Time, dlg *delegationInfo) error {
	if claims.RegisteredClaims.Subject == "" {
		return fmt.Errorf("delegated licence without a subject")
	}
	if issuedAt.IsZero() || expiresAt.IsZero() {
		return fmt.Errorf("delegated licence without iat or exp")
	}
	if issuedAt.After(time.Now().Add(delegatedLicenceClockSkew)) {
		return fmt.Errorf("delegated licence issued in the future (iat %s)", issuedAt.UTC().Format(time.RFC3339))
	}
	if expiresAt.Sub(issuedAt) > delegatedLicenceMaxLifetime {
		return fmt.Errorf("delegated licence valid for %s, above the %s limit", expiresAt.Sub(issuedAt), delegatedLicenceMaxLifetime)
	}
	dlgIat := dlg.RegisteredClaims.IssuedAt.Time
	dlgExp := dlg.RegisteredClaims.ExpiresAt.Time
	if issuedAt.Before(dlgIat) || issuedAt.After(dlgExp) {
		return fmt.Errorf("%w: licence issued outside the delegation validity", ErrDelegationInvalid)
	}
	if expiresAt.After(dlgExp) {
		return fmt.Errorf("%w: licence outlives its delegation", ErrDelegationInvalid)
	}
	sub := claims.RegisteredClaims.Subject
	inScope := false
	for _, s := range dlg.Scope.Subjects {
		if sub == s {
			inScope = true
			break
		}
	}
	if !inScope {
		for _, p := range dlg.Scope.SubjectPrefixes {
			if strings.HasPrefix(sub, p) {
				inScope = true
				break
			}
		}
	}
	if !inScope {
		return fmt.Errorf("%w: subject %q", ErrDelegationScope, sub)
	}
	return nil
}

// IsProbeAuthorized checks if a probe is authorized by the license
func (v *JWTValidator) IsProbeAuthorized(license *License, probeName string) bool {
	// Check if probe is in free tier (always authorized)
	if isFreeTierProbe(probeName) {
		return true
	}

	// SECURITY: If license is nil, only free tier probes are allowed
	// Paid probes require a valid license token
	if license == nil {
		return false
	}

	// Check if expired and not in grace period
	if license.IsExpired && !v.IsInGracePeriod(license) {
		return false
	}

	// Check if probe is in authorized list
	for _, authorizedProbe := range license.AuthorizedProbes {
		if authorizedProbe == probeName || authorizedProbe == "*" {
			return true
		}
	}

	return false
}

// IsInGracePeriod checks if an expired license is still in grace period
func (v *JWTValidator) IsInGracePeriod(license *License) bool {
	if !license.IsExpired {
		return false
	}

	gracePeriodEnd := license.ExpiresAt.Add(time.Duration(v.gracePeriodDays) * 24 * time.Hour)
	return time.Now().Before(gracePeriodEnd)
}

// Free tier probes - always available without license.
// linux_logs, windows_eventlog and filetail join the free tier as
// host-level observability sources on the same footing as cpu/memory/
// network/logicaldisk: they read logs from the machine the agent runs on,
// not a remote system (the OS log rails + generic flat-file tailing).
//
// snmp_poll is the deliberate exception to "remote = paid": it is the
// open-core wedge meant to replace PRTG's free SNMP polling, so generic
// SNMP collection is free. Deep vendor-specific SNMP (device profiles,
// discovery, vendor MIBs) remains paid — see the tiering strategy.
//
// snmp_trap follows snmp_poll: receiving generic SNMP traps is part of
// the same free PRTG-replacement wedge (the push counterpart of polling).
//
// icmp_check is free for the same wedge reason: ping/uptime is PRTG's
// most-deployed sensor class — the migration story needs it at zero cost.
//
// http_check follows: HTTP/TLS-cert checks are top-3 PRTG sensors and
// the OTel Collector gives them away (httpcheck receiver).
//
// otlp_receiver is free as universal collection: the agent acting as an
// edge collector ingesting OTLP streams from other instrumented sources
// is the same open-core "bring everything in" wedge, not a paid vendor
// integration.
var freeTierProbes = map[string]bool{
	"apache":           true,
	"activemq":         true,
	"cpu":              true,
	"memory":           true,
	"logicaldisk":      true,
	"network":          true,
	"linux_logs":       true,
	"windows_eventlog": true,
	"errpt":            true,
	"filetail":         true,
	"kubernetes_logs":  true,
	"kubelet_stats":    true,
	"dns_latency":      true,
	"http_check":       true,
	"icmp_check":       true,
	"snmp_poll":        true,
	"snmp_trap":        true,
	"tcp_dial":         true,
	"otlp_receiver":    true,
	// event: HTTP receiver for custom JSON events, forwarded as OTLP
	// logs. Its code lives in the open core and is registered in the OSS
	// build, so it is universal collection like otlp_receiver.
	"event": true,
	// prometheus_scrape: pull-side twin of otlp_receiver — scraping
	// exporters and appliances is universal collection, not a vendor
	// integration.
	"prometheus_scrape": true,
	// exec: the custom-sensor long tail every PRTG estate ends in;
	// Telegraf (exec) and Nagios (plugins) both cover it for free.
	"exec": true,
	// syslog: completes the universal log-collection set alongside
	// filetail and windows_eventlog (#298); receiving a standard
	// protocol is collection, not a vendor integration.
	"syslog": true,
	// nginx: stub_status scraping is the equivalent of a free OTel
	// Collector nginx receiver — web-server health is host-local
	// observability on the same machine the agent monitors.
	"nginx": true,
	// haproxy: HTTP-stats endpoint polling; same open-core wedge as
	// snmp_poll and prometheus_scrape — collecting from a standard
	// protocol endpoint on a local or accessible host is universal
	// collection, not a paid vendor integration.
	"haproxy": true,
	// varnish: host-local Varnish Cache observability — runs varnishstat
	// on the local machine. Same free rationale as cpu/memory/logicaldisk.
	"varnish": true,
	// phpfpm: PHP-FPM pool monitoring via the status-page JSON endpoint.
	// The agent reads a local or proxied HTTP endpoint on the same host —
	// the same "host-local observability" rationale as cpu/memory/linux_logs.
	// A free equivalent exists in otelcol-contrib (phpfpmreceiver), so
	// paywalling it would add no differentiation.
	"phpfpm": true,
	// wildfly: WildFly / JBoss monitoring via the HTTP Management API.
	// The management API is a standard feature of the open-source
	// WildFly distribution; no license is required to access it.
	"wildfly": true,
	// mongodb: free open-core database monitoring via the official Go
	// driver (serverStatus + per-database dbStats). Monitoring the most
	// popular document database is an adoption magnet; deep auth,
	// replica-set topology and Atlas-specific metrics remain a future
	// paid tier extension.
	"mongodb": true,
	// kafka: Kafka broker/topic/consumer-group monitoring via Admin API.
	// Generic message-bus observability (brokers, partition offsets, lag)
	// mirrors what the OTel Collector's kafkametricsreceiver gives away
	// for free; positioning the agent as a drop-in for PRTG users who
	// monitor Kafka today.
	"kafka": true,
	// rabbitmq: message-broker observability via the built-in HTTP
	// Management API; the same open-core rationale as snmp_poll/http_check —
	// basic queue depth and broker health should not require a licence.
	"rabbitmq": true,
	// nats: NATS Server monitoring via the HTTP management API (/varz,
	// /routez, /jsz). No external deps. Part of the open-core collection
	// wedge alongside prometheus_scrape and otlp_receiver.
	"nats": true,
	// pulsar: broker-level health monitoring via the Pulsar Admin REST
	// API. Generic message-bus observability belongs in the free open-core
	// tier alongside SNMP and Prometheus scrape: it is universal collection,
	// not a vendor-specific paid integration.
	"pulsar": true,
	// consul: service-mesh health and cluster metrics. Service discovery
	// is universal infrastructure (like SNMP), not a vendor-specific
	// deep integration — the free tier covers agent health, catalog
	// service count, raft, RPC/DNS counters and health-check states.
	"consul": true,
	// zookeeper: Apache ZooKeeper health monitoring via the mntr
	// four-letter command. Generic coordination-service observability,
	// part of the open-core universal collection wedge.
	"zookeeper": true,
	// envoy: scrapes the Envoy admin /stats?format=prometheus endpoint.
	// Envoy is a widely deployed open-source proxy; exposing its admin
	// interface locally is the same posture as prometheus_scrape — it is
	// universal collection, not a paid vendor integration.
	"envoy": true,
	// ceph: open-source storage cluster; monitoring it via the public
	// REST API is the same universal-collection wedge as snmp_poll or
	// prometheus_scrape — not a paid vendor integration.
	"ceph": true,
	// jenkins: CI health over the controller's open HTTP REST API
	// (stdlib, no vendor SDK) — same open-API wedge as http_check /
	// snmp_poll; monitoring a standard endpoint is collection, not a
	// vendor integration.
	"jenkins": true,
	// mysql: FREE open-core database probe — the standard wedge for
	// PRTG/Nagios migrations that already monitor MySQL/MariaDB.
	// Metric parity with otelcol-contrib mysqlreceiver; paid tier adds
	// deep query analytics and SLA alerting.
	"mysql": true,
	// postgresql: FREE open-core database probe — the canonical
	// database/sql monitor for PostgreSQL. Aligned with otelcol-contrib
	// postgresqlreceiver. Remote system but treated as the free PRTG-
	// replacement wedge for the most-deployed open-source RDBMS.
	"postgresql": true,
	// cassandra: Apache Cassandra monitoring via Jolokia HTTP REST.
	// Free tier alongside the universal collection wedge (snmp_poll,
	// otlp_receiver, prometheus_scrape): operators self-host Cassandra
	// and should not need a paid licence to observe their own cluster.
	"cassandra": true,
	// couchdb: database observability at the host level (same stance as
	// snmp_poll for network devices). CouchDB monitoring is the open-core
	// wedge for document-database observability.
	"couchdb": true,
	// clickhouse: a ClickHouse server is widely self-hosted and its
	// /metrics Prometheus endpoint is an open standard; monitoring
	// it follows the universal-collection posture of promscrape rather
	// than a proprietary vendor integration.
	"clickhouse": true,
	// elasticsearch: Elasticsearch / OpenSearch cluster and node metrics
	// via the REST JSON API — universal observability for a database that
	// ships with its own free distribution (same open-core wedge reasoning
	// as snmp_poll and prometheus_scrape).
	"elasticsearch": true,
	// opensearch: OpenSearch cluster and node metrics via the REST JSON
	// API (same surface as Elasticsearch) — universal observability for
	// a database that ships with its own free distribution (same
	// open-core wedge reasoning as snmp_poll and prometheus_scrape).
	"opensearch": true,
	// solr: Apache Solr is widely self-hosted alongside applications;
	// exposing its health, request and cache metrics is the same
	// open-core "bring your stack in" wedge as otlp_receiver / exec.
	"solr": true,
	// influxdb: open-core database observability wedge — monitors
	// the InfluxDB instance the agent runs alongside; scrapes the
	// standard /health and /metrics endpoints, no vendor-specific
	// paid API required.
	"influxdb": true,
	// memcached: lightweight in-memory cache health monitoring. Collecting
	// stats from a local or remote Memcached instance over the TCP text
	// protocol is universal infrastructure observability, not a paid vendor
	// integration — same wedge reasoning as http_check or tcp_dial.
	"memcached": true,
	// hyperv: host-local virtualization observability on Windows Server;
	// the Hyper-V WMI namespace reports the VMs that share the same
	// physical host as the agent, analogous to how cpu/memory/network
	// report host-local resources.
	"hyperv": true,
	// proxmox: Proxmox VE is open-source hypervisor infrastructure.
	// Basic node / VM / storage monitoring is equivalent to the host
	// observability role (cpu, memory, logicaldisk) and belongs in the
	// open-core collection wedge.  Deep cluster management (HA, backups,
	// replication) would be a paid feature but is out of scope here.
	"proxmox": true,
	// chrony: host-local NTP synchronisation health via chronyc; a
	// fundamentally local probe (reads the clock daemon on the host,
	// not a remote system).
	"chrony": true,
	// ntp: measures THIS host's clock error against a reference server the
	// operator names. It queries a remote server, but what it reports is a
	// property of the local machine — the same host observability role as
	// cpu/memory/chrony, not the monitoring of a remote system.
	"ntp": true,
	// smart: S.M.A.R.T. disk health reads the local machine's drives via
	// smartctl — host-local observability on the same footing as
	// cpu/memory/logicaldisk. smartmontools is a prerequisite the operator
	// installs; the probe itself only calls the existing local tool.
	"smart": true,
	// ipmi: host-local hardware sensor collection via ipmitool; the agent
	// reads the machine's own BMC, not a remote system. Free for the same
	// reason cpu/memory/logicaldisk are free — host self-observability.
	"ipmi": true,
	// nvidia: host-local GPU observability via nvidia-smi; the GPU is part
	// of the host like cpu/memory/logicaldisk, not a remote monitored
	// system. Free so GPU-equipped hosts have first-class monitoring.
	"nvidia": true,
	// oracle: pure-Go (go-ora, no OCI) Oracle monitoring at parity with
	// the community oracledb_exporter — the open-source baseline that
	// makes the agent a drop-in for that exporter. Deep Oracle (RAC,
	// Data Guard, ASM, per-SQL) stays paid; the generic instance
	// health/capacity surface is free collection.
	"oracle": true,
	// process: host-local process monitoring on the same footing as
	// cpu/memory/network — the agent reads the local process table, not
	// a remote system. A standard PRTG "Top Processes" sensor
	// equivalent that should require zero license.
	"process": true,
	// unifi: Ubiquiti UniFi Controller monitoring via stdlib REST (cookie
	// session auth). Free as the PRTG-migration wedge for UniFi estates —
	// PRTG's UniFi sensors are widely deployed and this probe covers the
	// same signal at zero cost for OSS users.
	"unifi": true,
	// winservices: host-local Windows Service Control Manager enumeration;
	// monitors services on the machine the agent runs on, the SCM
	// counterpart of the linux_logs / windows_eventlog host-local tier.
	"winservices": true,
	// systemd: host-local unit supervision — watches the init system of
	// the machine the agent runs on, not a remote service.
	"systemd": true,
	// kubernetes: container infrastructure supervision is the cloud-native
	// equivalent of host self-observation (cpu/memory/network); the agent
	// running inside a cluster watches the cluster it runs in, not a
	// remote paid system. Free makes it a viable alternative to
	// kube-state-metrics / node-exporter for OTel-first stacks.
	"kubernetes": true,
	// modbus: Modbus TCP register polling for IT/OT convergence —
	// PLCs, industrial sensors, smart-building controllers. The
	// protocol is open and the OTel Collector covers it; collecting
	// standard-protocol devices is universal collection, not a vendor
	// integration.
	"modbus": true,
	// mssql: generic SQL Server health/throughput over the standard
	// database/sql driver, parity with the otelcol-contrib
	// sqlserverreceiver. Free as a PRTG-replacement wedge sensor — basic
	// engine observability the OTel Collector already gives away; deep
	// vendor-specific SQL Server depth stays paid.
	"mssql": true,
	// tomcat: application-server monitoring via Jolokia REST. Free tier
	// on the same open-core wedge as snmp_poll / otlp_receiver — every
	// PRTG estate has a Tomcat sensor; this replaces it at zero cost.
	"tomcat": true,
	// docker: container monitoring with a free equivalent (cadvisor /
	// telegraf docker input) — basic collection is commoditized, so free.
	"docker": true,

	// swarm: Docker Swarm cluster state — the same commoditized-collection
	// argument as docker, and the wedge case: a small shop replacing PRTG
	// must see its cluster without buying a tier.
	"swarm": true,
	// redis: Redis/Valkey health/throughput, parity with redis_exporter —
	// free as the OTel/exporter baseline; deep Redis depth stays paid.
	"redis": true,
	// wifi_signal_strength: host-local, niche — same footing as the other
	// host self-observability probes (#476 tiering).
	"wifi_signal_strength": true,
	// os_updates: host-local patch posture — pending updates, security
	// updates and reboot-required read from the machine's own package
	// backend (apt, dnf/yum, Windows Update Agent). Free for the same
	// reason cpu/memory/logicaldisk are free — host self-observability.
	"os_updates": true,
}

// isFreeTierProbe checks if a probe is in the free tier
func isFreeTierProbe(probeName string) bool {
	return freeTierProbes[probeName]
}

// GetFreeTierProbes returns the list of free tier probes
func GetFreeTierProbes() []string {
	probes := make([]string, 0, len(freeTierProbes))
	for probe := range freeTierProbes {
		probes = append(probes, probe)
	}
	return probes
}

// IsProbeAuthorizable returns true when the probe can be authorized
// by at least one supported licence mechanism — either the free
// tier (no licence needed) or the paid-probe catalogue (claimable
// by a JWT licence).
//
// This is the structural check enforced by the registry invariant
// test in internal/agent/probes/registry_invariant_test.go. It does
// NOT take a licence token; it answers the question "would any
// well-formed licence be able to grant this probe?".
func IsProbeAuthorizable(probeName string) bool {
	if isFreeTierProbe(probeName) {
		return true
	}
	return paidProbes[probeName]
}

// agentKeyPattern matches a v4-style agent key (UUID). The Subject of a
// licence is read as an agent key only when it has this exact shape;
// anything else is a customer identifier (see VerifyBinding).
var agentKeyPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// SubjectIsAgentKey reports whether a licence Subject is an agent key
// (a UUID) rather than a customer identifier. Callers use it to word an
// error correctly and to decide whether to compare against this agent.
func SubjectIsAgentKey(subject string) bool {
	return agentKeyPattern.MatchString(subject)
}

// VerifyBinding reports whether a licence may be used on the agent with
// the given key. Three cases, by the shape of the Subject claim:
//
//   - empty Subject → an unbound licence, valid on any agent (kept for
//     back-compat with dev/unsigned-tier setups);
//   - Subject is an agent key (a UUID) → a per-agent licence, valid on
//     that exact agent or on an agent whose service.instance.id derives
//     from that agent key (licences pre-dating instance ids bind the
//     agent key itself, newer ones the instance id);
//   - Subject is anything else → a customer licence (e.g. "client1"),
//     valid across that customer's whole fleet. The Subject is an
//     identifier for traceability, not a secret — the licence's trust
//     comes from its RS256 signature, which this is called after.
//
// The compact-licence binding (a 4-byte agent-key hash embedded in the
// token) was retired together with the compact format.
func VerifyBinding(_ string, agentKey string, lic *License) bool {
	if lic == nil {
		return false
	}
	if lic.Subject == "" {
		return true
	}
	if SubjectIsAgentKey(lic.Subject) {
		return lic.Subject == agentKey || lic.Subject == configuration.AgentInstanceID(agentKey)
	}
	// A customer identifier: valid fleet-wide.
	return true
}
