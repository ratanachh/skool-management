package domain

import (
	"strings"
	"time"
)

// LoginRequest defines credentials and tenant context for the authentication API.
type LoginRequest struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	TenantID  string `json:"tenant_id,omitempty"`
	Subdomain string `json:"subdomain,omitempty"`
}

// UserAccount represents the authenticated user profile returned by the gateway.
type UserAccount struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	FullName  string `json:"full_name"`
	Role      string `json:"role"`
	TenantID  string `json:"tenant_id"`
	Subdomain string `json:"subdomain"`
}

// AuthData represents the payload returned on successful authentication.
//
// There is deliberately no refresh-token-expiry field here: the backend's own AuthResponseDTO
// omits it (see internal/auth/service/auth_service.go's doc comment) since the IAM provider
// never supplies a real value to report.
type AuthData struct {
	AccessToken  string      `json:"access_token"`
	RefreshToken string      `json:"refresh_token"`
	ExpiresIn    int64       `json:"expires_in"`
	TokenType    string      `json:"token_type"`
	User         UserAccount `json:"user"`
	Permissions  []string    `json:"permissions"`
	// Set instead of the tokens when the user must still pass 2FA.
	MFARequired        bool   `json:"mfa_required,omitempty"`
	EnrollmentRequired bool   `json:"enrollment_required,omitempty"`
	MFAChallenge       string `json:"mfa_challenge,omitempty"`
	// SessionExpiresIn is how many seconds are left before the user must sign in again, when the
	// security policy or role window sets an absolute cap.
	SessionExpiresIn int64 `json:"session_expires_in,omitempty"`
	// SessionExpiresAt is the Unix timestamp of the absolute cap, when one applies.
	SessionExpiresAt int64 `json:"session_expires_at,omitempty"`
}

const (
	defaultAccessCookieLifetime        = 24 * time.Hour
	defaultRefreshCookieLifetime       = 7 * 24 * time.Hour
	parentStudentRefreshCookieLifetime = 30 * 24 * time.Hour
)

// roleRefreshCookieLifetime returns the rolling refresh cookie lifetime for role (S11).
// Parents and students stay signed in for 30 days of idle time; teachers, school admins, and
// super admins keep the 7-day window.
func roleRefreshCookieLifetime(role string) time.Duration {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "PARENT", "STUDENT":
		return parentStudentRefreshCookieLifetime
	default:
		return defaultRefreshCookieLifetime
	}
}

// CookieLifetimes returns how long to keep the access and refresh token cookies. Neither outlasts the
// session limit, so a browser doesn't keep using an access token after the session should have ended.
func (d *AuthData) CookieLifetimes() (access time.Duration, refresh time.Duration) {
	access = defaultAccessCookieLifetime
	refresh = roleRefreshCookieLifetime(d.User.Role)
	if d.ExpiresIn > 0 {
		access = time.Duration(d.ExpiresIn) * time.Second
	}
	if d.SessionExpiresIn > 0 {
		limit := time.Duration(d.SessionExpiresIn) * time.Second
		access, refresh = min(access, limit), min(refresh, limit)
	} else if d.SessionExpiresAt > 0 {
		limit := max(time.Until(time.Unix(d.SessionExpiresAt, 0)), 0)
		access, refresh = min(access, limit), min(refresh, limit)
	}
	return access, refresh
}

// AuthResponse represents the API gateway response wrapper.
type AuthResponse struct {
	Success bool      `json:"success"`
	Data    *AuthData `json:"data,omitempty"`
	Error   string    `json:"error,omitempty"`
}
