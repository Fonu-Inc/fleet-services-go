package infrastructure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

type AESTokenCipher struct {
	key []byte
}

func NewAESTokenCipher(hexKey string) (*AESTokenCipher, error) {
	trimmed := strings.TrimSpace(hexKey)
	if trimmed == "" {
		return nil, errors.New("whatsapp account encryption key is not configured")
	}
	key, err := hex.DecodeString(trimmed)
	if err != nil {
		return nil, fmt.Errorf("decode whatsapp account encryption key: %w", err)
	}
	if len(key) != 32 {
		return nil, errors.New("whatsapp account encryption key must be 32 bytes encoded as 64 hex characters")
	}
	return &AESTokenCipher{key: key}, nil
}

func (c *AESTokenCipher) Encrypt(token string) (string, string, error) {
	gcm, err := c.gcm()
	if err != nil {
		return "", "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		return "", "", fmt.Errorf("generate whatsapp token iv: %w", err)
	}
	ciphertext := gcm.Seal(nil, iv, []byte(token), nil)
	return hex.EncodeToString(ciphertext), hex.EncodeToString(iv), nil
}

func (c *AESTokenCipher) Decrypt(ciphertextHex, ivHex string) (string, error) {
	gcm, err := c.gcm()
	if err != nil {
		return "", err
	}
	iv, err := hex.DecodeString(strings.TrimSpace(ivHex))
	if err != nil {
		return "", fmt.Errorf("decode whatsapp token iv: %w", err)
	}
	ciphertext, err := hex.DecodeString(strings.TrimSpace(ciphertextHex))
	if err != nil {
		return "", fmt.Errorf("decode whatsapp encrypted token: %w", err)
	}
	plaintext, err := gcm.Open(nil, iv, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("open whatsapp encrypted token: %w", err)
	}
	return string(plaintext), nil
}

func (c *AESTokenCipher) gcm() (cipher.AEAD, error) {
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, fmt.Errorf("whatsapp token cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("whatsapp token cipher: %w", err)
	}
	return gcm, nil
}

func (c *AESTokenCipher) KeyID() string {
	sum := sha256.Sum256(c.key)
	return hex.EncodeToString(sum[:4])
}
