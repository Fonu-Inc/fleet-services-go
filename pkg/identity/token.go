package identity

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
)

// Why a token was refused is not the caller's business.
var ErrInvalidToken = errors.New("invalid token")

type tokenHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

func decodeSegment(segment string, into any) bool {
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	return err == nil && json.Unmarshal(raw, into) == nil
}

func hmacSHA256(secret []byte, value string) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func hmacToken(secret []byte, claims map[string]any) string {
	payload, err := json.Marshal(claims)
	if err != nil {
		return ""
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + hmacSHA256(secret, encoded)
}

func hmacValid(secret []byte, encoded, signature string) bool {
	return hmac.Equal([]byte(signature), []byte(hmacSHA256(secret, encoded)))
}
