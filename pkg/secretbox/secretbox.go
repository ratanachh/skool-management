// Package secretbox encrypts credentials kept in the database, so a database dump or backup alone
// doesn't reveal them. The key lives outside the database, in the environment.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// prefix marks a value as encrypted, and versions the format so it can change later.
const prefix = "enc:v1:"

// MinKeyLength is the shortest key accepted.
const MinKeyLength = 32

// ErrKeyTooShort means the configured key is missing or shorter than MinKeyLength.
var ErrKeyTooShort = fmt.Errorf("encryption key must be at least %d characters", MinKeyLength)

// Box encrypts and decrypts values with one key. It is safe for concurrent use.
type Box struct {
	aead cipher.AEAD
}

// New builds a Box from key.
func New(key string) (*Box, error) {
	if len(key) < MinKeyLength {
		return nil, ErrKeyTooShort
	}
	derived := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(derived[:])
	if err != nil {
		return nil, fmt.Errorf("failed to create cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create AEAD: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plaintext. An empty value stays empty, so "not set" remains distinguishable.
func (b *Box) Seal(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("failed to generate nonce: %w", err)
	}
	sealed := b.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return prefix + base64.RawStdEncoding.EncodeToString(sealed), nil
}

// Open decrypts a value from Seal. A value without the prefix was stored before encryption existed,
// and is returned as it is; it gets encrypted the next time it's saved.
func (b *Box) Open(value string) (string, error) {
	encoded, encrypted := strings.CutPrefix(value, prefix)
	if !encrypted {
		return value, nil
	}
	sealed, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("failed to decode encrypted value: %w", err)
	}
	if len(sealed) < b.aead.NonceSize() {
		return "", errors.New("encrypted value is too short")
	}
	nonce, ciphertext := sealed[:b.aead.NonceSize()], sealed[b.aead.NonceSize():]
	plaintext, err := b.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("failed to decrypt value: wrong key or tampered data: %w", err)
	}
	return string(plaintext), nil
}
