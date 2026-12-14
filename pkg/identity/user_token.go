package identity

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
)

const UserTokenIssuer = "truckmoov-auth"

type UserClaims struct {
	Subject  string
	Email    string
	Role     string
	TenantID string
	Portal   Portal
	Expires  time.Time
	// Legacy tokens predate signed portals; their portal is inferred from the role.
	Legacy bool
}

type userTokenPayload struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Email    string `json:"email"`
	Role     string `json:"role"`
	TenantID string `json:"tenantId"`
	Portal   Portal `json:"portal"`
	Expiry   int64  `json:"exp"`
}

// UserTokenVerifier holds only auth's public keys, so it can never mint a token.
type UserTokenVerifier struct {
	keys         map[string]ed25519.PublicKey
	legacySecret []byte
	now          func() time.Time
}

// NewUserTokenVerifier takes publicKeys as "kid:base64url,..." so a new key can
// be published alongside the old. A non-empty legacySecret also accepts the
// older shared-secret tokens until they expire.
func NewUserTokenVerifier(publicKeys, legacySecret string) (*UserTokenVerifier, error) {
	keys, err := parsePublicKeys(publicKeys)
	if err != nil {
		return nil, err
	}
	return &UserTokenVerifier{keys: keys, legacySecret: []byte(strings.TrimSpace(legacySecret)), now: time.Now}, nil
}

// SharedSecretVerifier accepts only legacy shared-secret tokens, for local runs without keys.
func SharedSecretVerifier(secret string) *UserTokenVerifier {
	return &UserTokenVerifier{keys: map[string]ed25519.PublicKey{}, legacySecret: []byte(strings.TrimSpace(secret)), now: time.Now}
}

func parsePublicKeys(spec string) (map[string]ed25519.PublicKey, error) {
	keys := map[string]ed25519.PublicKey{}
	for _, entry := range strings.Split(spec, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		kid, encoded, ok := strings.Cut(entry, ":")
		raw, err := base64.RawURLEncoding.DecodeString(encoded)
		if !ok || err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("user token public key %q is not kid:base64url of %d bytes", kid, ed25519.PublicKeySize)
		}
		keys[kid] = ed25519.PublicKey(raw)
	}
	return keys, nil
}

func (v *UserTokenVerifier) Verify(token string) (UserClaims, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	switch len(parts) {
	case 3:
		return v.verifySigned(parts)
	case 2:
		return v.verifyLegacy(parts)
	default:
		return UserClaims{}, ErrInvalidToken
	}
}

func (v *UserTokenVerifier) verifySigned(parts []string) (UserClaims, error) {
	var header tokenHeader
	if !decodeSegment(parts[0], &header) || header.Alg != "EdDSA" {
		return UserClaims{}, ErrInvalidToken
	}
	key, ok := v.keys[header.Kid]
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if !ok || err != nil || !ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), signature) {
		return UserClaims{}, ErrInvalidToken
	}
	var payload userTokenPayload
	if !decodeSegment(parts[1], &payload) || payload.Issuer != UserTokenIssuer || !payload.Portal.valid() {
		return UserClaims{}, ErrInvalidToken
	}
	return v.claims(payload, false)
}

func (v *UserTokenVerifier) verifyLegacy(parts []string) (UserClaims, error) {
	if len(v.legacySecret) == 0 || !hmacValid(v.legacySecret, parts[0], parts[1]) {
		return UserClaims{}, ErrInvalidToken
	}
	var payload userTokenPayload
	if !decodeSegment(parts[0], &payload) {
		return UserClaims{}, ErrInvalidToken
	}
	payload.Portal = PortalFor(payload.Role, payload.TenantID)
	return v.claims(payload, true)
}

func (v *UserTokenVerifier) claims(p userTokenPayload, legacy bool) (UserClaims, error) {
	if p.Subject == "" || p.Email == "" || p.Role == "" || p.TenantID == "" || p.Expiry <= v.now().Unix() {
		return UserClaims{}, ErrInvalidToken
	}
	return UserClaims{
		Subject:  p.Subject,
		Email:    p.Email,
		Role:     p.Role,
		TenantID: p.TenantID,
		Portal:   p.Portal,
		Expires:  time.Unix(p.Expiry, 0).UTC(),
		Legacy:   legacy,
	}, nil
}
