package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/internal/auth/domain"
)

// DefaultLoginHintTTL is how long a sign-in link in an account email keeps pre-filling the form.
const DefaultLoginHintTTL = 7 * 24 * time.Hour

// ErrInvalidLoginHint covers a malformed, tampered, expired, or no-longer-matching hint token.
var ErrInvalidLoginHint = errors.New("login hint is invalid or has expired")

// LoginHintSigner issues and verifies login-hint tokens: HMAC-SHA256-signed, expiring references
// to a user. Account emails link to the sign-in page with one, and the page resolves it to the
// user's current email (ResolveLoginHint). Only an opaque token is in the URL, so the lookup
// endpoint can't be used to read arbitrary users' emails.
type LoginHintSigner struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

type loginHintClaims struct {
	UserID   string `json:"u"`
	TenantID string `json:"t"`
	Expires  int64  `json:"e"`
}

// NewLoginHintSigner signs with secret; an empty secret gets a random one (valid for this process).
func NewLoginHintSigner(secret string, ttl time.Duration, now func() time.Time) (*LoginHintSigner, error) {
	key := []byte(secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("failed to generate login hint secret: %w", err)
		}
	}
	if ttl <= 0 {
		ttl = DefaultLoginHintTTL
	}
	if now == nil {
		now = time.Now
	}
	return &LoginHintSigner{secret: key, ttl: ttl, now: now}, nil
}

// Issue returns a token for userID in tenantID that expires after the signer's TTL.
func (s *LoginHintSigner) Issue(userID string, tenantID string) (string, error) {
	payload, err := json.Marshal(loginHintClaims{UserID: userID, TenantID: tenantID, Expires: s.now().Add(s.ttl).Unix()})
	if err != nil {
		return "", fmt.Errorf("failed to encode login hint: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + s.sign(encoded), nil
}

// Verify checks the signature and expiry and returns the token's user and tenant.
func (s *LoginHintSigner) Verify(token string) (userID string, tenantID string, err error) {
	encoded, signature, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || encoded == "" || signature == "" {
		return "", "", ErrInvalidLoginHint
	}
	if !hmac.Equal([]byte(signature), []byte(s.sign(encoded))) {
		return "", "", ErrInvalidLoginHint
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", "", ErrInvalidLoginHint
	}
	var claims loginHintClaims
	if err := json.Unmarshal(payload, &claims); err != nil || claims.UserID == "" {
		return "", "", ErrInvalidLoginHint
	}
	if s.now().Unix() >= claims.Expires {
		return "", "", ErrInvalidLoginHint
	}
	return claims.UserID, claims.TenantID, nil
}

func (s *LoginHintSigner) sign(encoded string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(encoded))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// LoginHintDTO is what the sign-in page may pre-fill: the account's current email.
type LoginHintDTO struct {
	Email string `json:"email" example:"mary.morgan@gmail.com"`
}

// ResolveLoginHint turns a hint token from an account email into the user's current email. The
// user must still exist and belong to the school the request comes from (when it carries one).
func (s *AuthService) ResolveLoginHint(ctx context.Context, tenantID string, subdomain string, token string) (*LoginHintDTO, error) {
	if s.hints == nil {
		return nil, ErrInvalidLoginHint
	}
	userID, tokenTenantID, err := s.hints.Verify(token)
	if err != nil {
		return nil, ErrInvalidLoginHint
	}
	user, err := s.userRepo.FindByID(ctx, userID)
	if err != nil {
		return nil, ErrInvalidLoginHint
	}
	if user.TenantID != tokenTenantID || !belongsToRequestTenant(user, tenantID, subdomain) {
		return nil, ErrInvalidLoginHint
	}
	return &LoginHintDTO{Email: user.Email}, nil
}

// issueLoginHint returns a hint token for user, or "" if issuing fails (the email then simply
// doesn't pre-fill the form).
func (s *AuthService) issueLoginHint(user *domain.UserAccount) string {
	if s.hints == nil {
		return ""
	}
	token, err := s.hints.Issue(user.ID, user.TenantID)
	if err != nil {
		return ""
	}
	return token
}
