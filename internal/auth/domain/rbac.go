package domain

import (
	"errors"
	"time"
)

var (
	ErrUserNotFound            = errors.New("user account not found")
	ErrAccountLocked           = errors.New("account is temporarily locked due to consecutive failed login attempts")
	ErrInvalidCredentials      = errors.New("invalid username or password")
	ErrIdentityProvider        = errors.New("identity provider request failed")
	ErrPermissionDenied        = errors.New("permission denied: insufficient privileges for requested resource")
	ErrInvalidRole             = errors.New("invalid user role")
	ErrUserAlreadyExists       = errors.New("a user account with this username already exists")
	ErrEmailAlreadyExists      = errors.New("a user account with this email address already exists")
	ErrInvalidResetCode        = errors.New("password reset link is invalid or has expired")
	ErrWeakPassword            = errors.New("password does not meet the password policy")
	ErrInvalidPassword         = errors.New("current password is incorrect")
	ErrInvalidInput            = errors.New("invalid input")
	ErrPolicyUnavailable       = errors.New("school access policy could not be read")
	ErrInvalidMFACode          = errors.New("that code isn't correct, please try again")
	ErrMFAChallengeInvalid     = errors.New("your sign-in has expired, please sign in again")
	ErrMFAAlreadyEnrolled      = errors.New("an authenticator app is already set up for this account")
	ErrRegistrationDisabled    = errors.New("parent registration is not available for this school")
	ErrInvalidRegistrationLink = errors.New("this registration link is invalid or has expired")
	ErrGuardianLinkFailed      = errors.New("your account was created, but your school needs to link it to your child")
)

// Role defines the primary authority level in the system
type Role string

const (
	RoleSuperAdmin  Role = "SUPER_ADMIN"
	RoleSchoolAdmin Role = "SCHOOL_ADMIN"
	RoleTeacher     Role = "TEACHER"
	RoleStudent     Role = "STUDENT"
	RoleParent      Role = "PARENT"
)

// IsValid validates if a role string matches supported platform roles
func (r Role) IsValid() bool {
	switch r {
	case RoleSuperAdmin, RoleSchoolAdmin, RoleTeacher, RoleStudent, RoleParent:
		return true
	default:
		return false
	}
}

// Standard Fine-Grained Permissions
const (
	PermTenantRead      = "tenant:read"
	PermTenantWrite     = "tenant:write"
	PermTenantDelete    = "tenant:delete"
	PermAcademicRead    = "academic:read"
	PermAcademicWrite   = "academic:write"
	PermAttendanceRead  = "attendance:read"
	PermAttendanceWrite = "attendance:write"
	PermGradesRead      = "grades:read"
	PermGradesWrite     = "grades:write"
	PermMemberRead      = "member:read"
	PermMemberWrite     = "member:write"
	PermPeopleRead      = PermMemberRead  // Alias for backward compatibility
	PermPeopleWrite     = PermMemberWrite // Alias for backward compatibility
	PermAuditRead       = "audit:read"
	PermSettingsWrite   = "settings:write"
)

// DefaultRolePermissions defines the standard RBAC capability matrix
var DefaultRolePermissions = map[Role][]string{
	RoleSuperAdmin: {
		PermTenantRead, PermTenantWrite, PermTenantDelete,
		PermAcademicRead, PermAcademicWrite,
		PermAttendanceRead, PermAttendanceWrite,
		PermGradesRead, PermGradesWrite,
		PermPeopleRead, PermPeopleWrite,
		PermAuditRead, PermSettingsWrite,
	},
	RoleSchoolAdmin: {
		PermTenantRead, PermTenantWrite,
		PermAcademicRead, PermAcademicWrite,
		PermAttendanceRead, PermAttendanceWrite,
		PermGradesRead, PermGradesWrite,
		PermPeopleRead, PermPeopleWrite,
		PermAuditRead, PermSettingsWrite,
	},
	RoleTeacher: {
		PermAcademicRead,
		PermAttendanceRead, PermAttendanceWrite,
		PermGradesRead, PermGradesWrite,
		PermPeopleRead,
	},
	RoleStudent: {
		PermAcademicRead,
		PermAttendanceRead,
		PermGradesRead,
	},
	RoleParent: {
		PermAcademicRead,
		PermAttendanceRead,
		PermGradesRead,
	},
}

// UserAccount represents a platform user with RBAC claims
type UserAccount struct {
	ID                  string    `json:"id"`
	ExternalID          string    `json:"external_id,omitempty"` // External IdP Subject UUID (sub claim)
	TenantID            string    `json:"tenant_id"`
	Subdomain           string    `json:"subdomain"`
	Username            string    `json:"username"`
	Email               string    `json:"email"`
	FullName            string    `json:"full_name"`
	Role                Role      `json:"role"`
	CustomPermissions   []string  `json:"custom_permissions,omitempty"`
	IsMFAEnabled        bool      `json:"is_mfa_enabled"`
	IsLocked            bool      `json:"is_locked"`
	FailedLoginAttempts int       `json:"failed_login_attempts"`
	LastLoginAt         time.Time `json:"last_login_at"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// HasPermission checks if the user has a specific permission (via Role or Custom Grants)
func (u *UserAccount) HasPermission(requiredPerm string) bool {
	if u.Role == RoleSuperAdmin {
		return true // Super Admins bypass all checks
	}

	// 1. Check Role Default Permissions
	if defaultPerms, exists := DefaultRolePermissions[u.Role]; exists {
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
