package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// errInvalidSealedToken means a sealed token is malformed, tampered with, expired or for another use.
var errInvalidSealedToken = errors.New("sealed token is invalid or expired")

// tokenSealer encrypts short-lived state handed to a client and returned later, so a sign-in in
// progress needs no server-side storage and works across replicas. The client can't read or change
// what it holds, which matters because a sealed 2FA challenge contains the user's real tokens.
type tokenSealer struct {
	secret []byte
	now    func() time.Time
}

// newTokenSealer uses secret, shared by replicas, or a random key that lasts until the next restart.
func newTokenSealer(secret string) (*tokenSealer, error) {
	key := []byte(secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("failed to generate sealing key: %w", err)
		}
	}
	return &tokenSealer{secret: key, now: time.Now}, nil
}

// aead derives a separate key per purpose, so a token sealed for one use can't be replayed as another.
func (s *tokenSealer) aead(purpose string) (cipher.AEAD, error) {
	key := sha256.Sum256(append(append([]byte{}, s.secret...), []byte("|sealed-token|"+purpose)...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

type sealedEnvelope struct {
	ExpiresAt int64           `json:"exp"`
	Payload   json.RawMessage `json:"payload"`
}

func (s *tokenSealer) seal(purpose string, payload any, ttl time.Duration) (string, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to encode sealed payload: %w", err)
	}
	plain, err := json.Marshal(sealedEnvelope{ExpiresAt: s.now().Add(ttl).Unix(), Payload: encoded})
	if err != nil {
		return "", fmt.Errorf("failed to encode sealed envelope: %w", err)
	}
	aead, err := s.aead(purpose)
	if err != nil {
		return "", fmt.Errorf("failed to prepare sealing: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("failed to generate nonce: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, nil)), nil
}

func (s *tokenSealer) open(purpose string, token string, payload any) error {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return errInvalidSealedToken
	}
	aead, err := s.aead(purpose)
	if err != nil {
		return fmt.Errorf("failed to prepare unsealing: %w", err)
	}
	if len(raw) < aead.NonceSize() {
		return errInvalidSealedToken
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return errInvalidSealedToken
	}
	var envelope sealedEnvelope
	if err := json.Unmarshal(plain, &envelope); err != nil {
		return errInvalidSealedToken
	}
	if s.now().Unix() >= envelope.ExpiresAt {
		return errInvalidSealedToken
	}
	if err := json.Unmarshal(envelope.Payload, payload); err != nil {
		return errInvalidSealedToken
	}
	return nil
}
