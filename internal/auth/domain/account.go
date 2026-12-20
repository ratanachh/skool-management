package domain

import (
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

var (
	ErrUserNotFound  = apperr.New("user account not found")
	ErrAccountLocked = apperr.New("account is temporarily locked due to consecutive failed login attempts")
	// ErrSchoolSuspended refuses the users of a suspended or deactivated school.
	ErrSchoolSuspended         = apperr.New("this school's account is suspended; contact the platform administrator")
	ErrInvalidCredentials      = apperr.New("invalid username or password")
	ErrIdentityProvider        = apperr.New("identity provider request failed")
	ErrPermissionDenied        = apperr.New("permission denied: insufficient privileges for requested resource")
	ErrInvalidRole             = apperr.New("invalid user role")
	ErrUserAlreadyExists       = apperr.New("a user account with this username already exists")
	ErrEmailAlreadyExists      = apperr.New("a user account with this email address already exists")
	ErrInvalidResetCode        = apperr.New("password reset link is invalid or has expired")
	ErrWeakPassword            = apperr.New("password does not meet the password policy")
	ErrInvalidPassword         = apperr.New("current password is incorrect")
	ErrInvalidInput            = apperr.New("invalid input")
	ErrInvalidUserDetails      = apperr.New("the email address, name or username is not valid")
	ErrInvalidRefreshToken     = apperr.New("your session has expired, please sign in again")
	ErrPolicyUnavailable       = apperr.New("school access policy could not be read")
	ErrInvalidMFACode          = apperr.New("that code isn't correct, please try again")
	ErrMFAChallengeInvalid     = apperr.New("your sign-in has expired, please sign in again")
	ErrMFAAlreadyEnrolled      = apperr.New("an authenticator app is already set up for this account")
	ErrRegistrationDisabled    = apperr.New("parent registration is not available for this school")
	ErrInvalidRegistrationLink = apperr.New("this registration link is invalid or has expired")
	ErrGuardianLinkFailed      = apperr.New("your account was created, but your school needs to link it to your child")
	// ErrRefreshTokenOwnerUnknown means a sign-out sent an access token, but it can't be confirmed
	// that the refresh token belongs to that user, so nothing was revoked.
	ErrRefreshTokenOwnerUnknown = apperr.New("this session can't be confirmed as yours; sign out without an access token or sign in again")
)

// UserAccount represents a platform user with RBAC claims
type UserAccount struct {
	ID                string    `json:"id"`
	ExternalID        string    `json:"external_id,omitempty"` // External IdP Subject UUID (sub claim)
	TenantID          string    `json:"tenant_id"`
	Subdomain         string    `json:"subdomain"`
	Username          string    `json:"username"`
	Email             string    `json:"email"`
	FullName          string    `json:"full_name"`
	Role              rbac.Role `json:"role"`
	CustomPermissions []string  `json:"custom_permissions,omitempty"`
	IsMFAEnabled      bool      `json:"is_mfa_enabled"`
	IsLocked          bool      `json:"is_locked"`
	// LockedUntil is when a lock ends on its own. Nil means it lasts until a password reset.
	LockedUntil         *time.Time `json:"locked_until,omitempty"`
	FailedLoginAttempts int        `json:"failed_login_attempts"`
	LastLoginAt         time.Time  `json:"last_login_at"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// HasPermission checks if the user has a specific permission (via Role or Custom Grants)
func (u *UserAccount) HasPermission(requiredPerm string) bool {
	if u.Role == rbac.RoleSuperAdmin {
		return true // Super Admins bypass all checks
	}

	// 1. Check Role Default Permissions
	if defaultPerms, exists := rbac.DefaultRolePermissions[u.Role]; exists {
		for _, perm := range defaultPerms {
			if perm == requiredPerm {
				return true
			}
		}
	}

	// 2. Check Granular Custom Permissions granted by School Admin
	for _, perm := range u.CustomPermissions {
		if perm == requiredPerm {
			return true
		}
	}

	return false
}

// AuditLog tracks sensitive security and mutation actions
type AuditLog struct {
	ID        string                 `json:"id"`
	TenantID  string                 `json:"tenant_id"`
	UserID    string                 `json:"user_id"`
	Username  string                 `json:"username"`
	Action    string                 `json:"action"`   // e.g. "USER_LOGIN", "ROLE_ASSIGNED", "GRADE_OVERRIDE"
	Resource  string                 `json:"resource"` // e.g. "auth/direct-grant", "academics/grades"
	IPAddress string                 `json:"ip_address"`
	UserAgent string                 `json:"user_agent"`
	Details   map[string]interface{} `json:"details,omitempty"`
	Timestamp time.Time              `json:"timestamp"`
}
