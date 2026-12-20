package session

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// UserSession holds identity and tenant claims extracted from the JWT access token or fallback cookies.
type UserSession struct {
	UserID          string `json:"user_id"`
	Username        string `json:"username"`
	FullName        string `json:"full_name"`
	Email           string `json:"email"`
	Role            string `json:"role"`
	TenantID        string `json:"tenant_id"`
	TenantSubdomain string `json:"tenant_subdomain"`
	SchoolName      string `json:"school_name"`
	RawToken        string `json:"raw_token"`
	ExpiresAt       int64  `json:"exp"`
	IssuedAt        int64  `json:"iat"`
}

// NeedsRefresh returns true if the token is expired or has completed >= 80% of its validity period.
func (s *UserSession) NeedsRefresh(nowUnix int64) bool {
	if s == nil || s.ExpiresAt == 0 {
		return false
	}
	// If already expired
	if nowUnix >= s.ExpiresAt {
		return true
	}
	// If issued at is present, calculate 80% threshold
	if s.IssuedAt > 0 && s.ExpiresAt > s.IssuedAt {
		totalLifespan := float64(s.ExpiresAt - s.IssuedAt)
		elapsed := float64(nowUnix - s.IssuedAt)
		return (elapsed / totalLifespan) >= 0.80
	}
	// Fallback when iat is missing: refresh if 3 minutes (180s) or less remain
	return (s.ExpiresAt - nowUnix) <= 180
}

type jwtClaims struct {
	Sub           string   `json:"sub"`
	PreferredUser string   `json:"preferred_username"`
	Username      string   `json:"username"`
	Name          string   `json:"name"`
	FullName      string   `json:"full_name"`
	GivenName     string   `json:"given_name"`
	FamilyName    string   `json:"family_name"`
	Email         string   `json:"email"`
	Role          string   `json:"role"`
	Roles         []string `json:"roles"`
	RealmAccess   struct {
		Roles []string `json:"roles"`
	} `json:"realm_access"`
	// ProjectRoles is Zitadel's role assertion: role key -> {orgID: orgDomain}.
	ProjectRoles    map[string]map[string]string `json:"urn:zitadel:iam:org:project:roles"`
	TenantID        string                       `json:"tenant_id"`
	TenantSubdomain string                       `json:"tenant_subdomain"`
	SchoolName      string                       `json:"school_name"`
	TenantName      string                       `json:"tenant_name"`
	Exp             int64                        `json:"exp"`
	Iat             int64                        `json:"iat"`
	CustomClaims    map[string]interface{}       `json:"-"`
}

// ErrUnsignedToken is returned for a token that carries no signature: its header names the
// "none" algorithm (or none at all), or its signature segment is empty or missing. Such a token
// is never a session outside mock mode.
var ErrUnsignedToken = errors.New("unsigned jwt")

// ParseToken decodes a signed JWT access token string and extracts user identity and tenant
// metadata. It does not verify the signature (the gateway does, on every call), but it refuses an
// unsigned token, which nothing issues and only a forger would send.
func ParseToken(tokenString string) (*UserSession, error) {
	return parseToken(tokenString, false)
}

// ParseDemoToken is ParseToken that also accepts an unsigned token. Only the mock gateway, which
// serves demo data in development and test, may use it.
func ParseDemoToken(tokenString string) (*UserSession, error) {
	return parseToken(tokenString, true)
}

func parseToken(tokenString string, allowUnsigned bool) (*UserSession, error) {
	tokenString = strings.TrimSpace(tokenString)
	tokenString = strings.TrimPrefix(tokenString, "Bearer ")
	tokenString = strings.TrimSpace(tokenString)
	if tokenString == "" {
		return nil, fmt.Errorf("empty token string")
	}

	parts := strings.Split(tokenString, ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("malformed jwt: expected at least 2 parts, got %d", len(parts))
	}
	if !allowUnsigned && !isSigned(parts) {
		return nil, ErrUnsignedToken
	}

	decodedBytes, err := decodeSegment(parts[1])
	if err != nil {
		return nil, fmt.Errorf("failed to decode jwt payload base64: %w", err)
	}

	var claims jwtClaims
	if err := json.Unmarshal(decodedBytes, &claims); err != nil {
		return nil, fmt.Errorf("failed to unmarshal jwt payload: %w", err)
	}

	sess := &UserSession{
		UserID:          claims.Sub,
		Email:           claims.Email,
		TenantID:        claims.TenantID,
		TenantSubdomain: claims.TenantSubdomain,
		RawToken:        tokenString,
		ExpiresAt:       claims.Exp,
		IssuedAt:        claims.Iat,
	}

	// 1. Resolve Username
	if claims.PreferredUser != "" {
		sess.Username = claims.PreferredUser
	} else if claims.Username != "" {
		sess.Username = claims.Username
	} else {
		sess.Username = claims.Sub
	}

	// 2. Resolve Full Name
	if claims.FullName != "" {
		sess.FullName = claims.FullName
	} else if claims.Name != "" {
		sess.FullName = claims.Name
	} else {
		nameParts := make([]string, 0, 2)
		if claims.GivenName != "" {
			nameParts = append(nameParts, claims.GivenName)
		}
		if claims.FamilyName != "" {
			nameParts = append(nameParts, claims.FamilyName)
		}
		if len(nameParts) > 0 {
			sess.FullName = strings.Join(nameParts, " ")
		} else {
			sess.FullName = sess.Username
		}
	}

	// 3. Resolve Role
	sess.Role = resolveRole(claims)

	// 4. Resolve School/Tenant Name from token claims
	if claims.SchoolName != "" {
		sess.SchoolName = claims.SchoolName
	} else if claims.TenantName != "" {
		sess.SchoolName = claims.TenantName
	}

	return sess, nil
}

// isSigned reports whether a split JWT has a signature segment and a header naming a signing
// algorithm other than "none".
func isSigned(parts []string) bool {
	if len(parts) != 3 || strings.TrimSpace(parts[2]) == "" {
		return false
	}
	headerBytes, err := decodeSegment(parts[0])
	if err != nil {
		return false
	}
	var header struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return false
	}
	alg := strings.TrimSpace(header.Alg)
	return alg != "" && !strings.EqualFold(alg, "none")
}

// decodeSegment decodes a base64url JWT segment, padded or not.
func decodeSegment(segment string) ([]byte, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(segment)
	if err == nil {
		return decoded, nil
	}
	if pad := len(segment) % 4; pad != 0 {
		segment += strings.Repeat("=", 4-pad)
	}
	return base64.URLEncoding.DecodeString(segment)
}

// resolveRole finds the most appropriate normalized role from claims, or "" when there is none.
func resolveRole(c jwtClaims) string {
	candidates := make([]string, 0, len(c.Roles)+len(c.RealmAccess.Roles)+1)
	if c.Role != "" {
		candidates = append(candidates, c.Role)
	}
	candidates = append(candidates, c.Roles...)
	candidates = append(candidates, c.RealmAccess.Roles...)
	for role := range c.ProjectRoles {
		candidates = append(candidates, role)
	}

	rolePriority := []string{"SUPER_ADMIN", "SUPERADMIN", "SCHOOL_ADMIN", "ADMIN", "TEACHER", "PARENT", "STUDENT"}
	for _, target := range rolePriority {
		for _, cand := range candidates {
			if strings.EqualFold(strings.TrimSpace(cand), target) {
				return normalizeRole(target)
			}
		}
	}

	// No recognized role means no access: treating it as a student would show portal pages to someone
	// the API refuses anyway.
	return ""
}

// normalizeRole standardizes downstream IAM role strings into web client role slugs.
func normalizeRole(rawRole string) string {
	switch strings.ToUpper(strings.TrimSpace(rawRole)) {
	case "SUPER_ADMIN", "SUPERADMIN":
		return "superadmin"
	case "SCHOOL_ADMIN", "ADMIN":
		return "admin"
	case "TEACHER":
		return "teacher"
	case "STUDENT":
		return "student"
	case "PARENT":
		return "parent"
	default:
		return ""
	}
}

// FormatSchoolName generates a clean fallback display name from a subdomain slug without hardcoded schools.
func FormatSchoolName(subdomain string) string {
	clean := strings.TrimSpace(strings.ToLower(subdomain))
	switch clean {
	case "", "admin", "global", "system":
		return "Skool Cloud"
	default:
		words := strings.Split(clean, "-")
		for i, w := range words {
			if len(w) > 0 {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		return strings.Join(words, " ")
	}
}

// demoTokensKey marks a request on which an unsigned demo token may be a session.
const demoTokensKey = "session_demo_tokens"

// AllowDemoTokens lets FromContext accept unsigned demo tokens on the requests it handles. The web
// client installs it only in mock mode, which config.Validate refuses outside development and test.
func AllowDemoTokens() fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Locals(demoTokensKey, true)
		return c.Next()
	}
}

// FromContext extracts the UserSession from the request by decoding the JWT access_token cookie.
// It never relies on unverified plaintext role, name, or tenant cookies, and it refuses an unsigned
// token unless AllowDemoTokens runs on the request.
func FromContext(c *fiber.Ctx) *UserSession {
	token := c.Cookies("access_token")
	if token == "" {
		return nil
	}

	allowUnsigned, _ := c.Locals(demoTokensKey).(bool)
	sess, err := parseToken(token, allowUnsigned)
	if err != nil || sess == nil {
		return nil
	}

	return sess
}
