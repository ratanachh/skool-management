// Package rbac is the platform's authorization model: its roles, its permissions and which
// permissions each role holds. It depends on nothing but the standard library, so every service,
// domain package and shared middleware can use it without depending on another service.
package rbac

import "strings"

// PlatformTenantID is the tenant recorded for what belongs to the platform rather than a school, such as
// a super admin's account or a service-to-service read of platform settings.
const PlatformTenantID = "system-global"

// Role defines the primary authority level in the system
type Role string

const (
	RoleSuperAdmin  Role = "SUPER_ADMIN"
	RoleSchoolAdmin Role = "SCHOOL_ADMIN"
	RoleTeacher     Role = "TEACHER"
	RoleStudent     Role = "STUDENT"
	RoleParent      Role = "PARENT"
)

// Roles returns every platform role, highest authority first.
func Roles() []Role {
	return []Role{RoleSuperAdmin, RoleSchoolAdmin, RoleTeacher, RoleParent, RoleStudent}
}

// IsValid validates if a role string matches supported platform roles
func (r Role) IsValid() bool {
	switch r {
	case RoleSuperAdmin, RoleSchoolAdmin, RoleTeacher, RoleStudent, RoleParent:
		return true
	default:
		return false
	}
}

// staffRoles may use the protected file routes (upload, private download, delete). Anything else,
// including PARENT, STUDENT and a missing role, is refused (deny by default).
var staffRoles = map[Role]bool{RoleSuperAdmin: true, RoleSchoolAdmin: true, RoleTeacher: true}

// IsStaffRole reports whether a verified role is a staff role: the roles that may use the protected
// asset routes. The API gateway also uses it to grant the upload body limit.
func IsStaffRole(role Role) bool {
	return staffRoles[role]
}

// HighestRole returns the highest-authority role among candidates, matched case-insensitively. It
// returns "" when none is recognized: callers must deny access rather than assume a default role.
func HighestRole(candidates []string) Role {
	for _, role := range Roles() {
		for _, candidate := range candidates {
			if strings.EqualFold(candidate, string(role)) {
				return role
			}
		}
	}
	return ""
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
	PermAuditRead       = "audit:read"
	PermSettingsWrite   = "settings:write"
)

// IsPermission reports whether permission is one the platform defines.
func IsPermission(permission string) bool {
	switch permission {
	case PermTenantRead, PermTenantWrite, PermTenantDelete,
		PermAcademicRead, PermAcademicWrite,
		PermAttendanceRead, PermAttendanceWrite,
		PermGradesRead, PermGradesWrite,
		PermMemberRead, PermMemberWrite,
		PermAuditRead, PermSettingsWrite:
		return true
	default:
		return false
	}
}

// IsGrantable reports whether permission can be granted to a user beyond their role. Only permissions
// that some route or handler actually checks qualify: granting any other would look like access while
// opening nothing. Permissions no route checks yet stay in the role matrix, which is reported to clients.
// academic:write is not grantable: its routes also require the SCHOOL_ADMIN role, so a grant would open
// nothing, and a grant stored before that stays in the database without effect.
func IsGrantable(permission string) bool {
	switch permission {
	case PermTenantRead, PermTenantWrite,
		PermAcademicRead,
		PermAttendanceWrite,
		PermMemberRead, PermMemberWrite,
		PermAuditRead, PermSettingsWrite:
		return true
	default:
		return false
	}
}

// DefaultRolePermissions defines the standard RBAC capability matrix
var DefaultRolePermissions = map[Role][]string{
	RoleSuperAdmin: {
		PermTenantRead, PermTenantWrite, PermTenantDelete,
		PermAcademicRead, PermAcademicWrite,
		PermAttendanceRead, PermAttendanceWrite,
		PermGradesRead, PermGradesWrite,
		PermMemberRead, PermMemberWrite,
		PermAuditRead, PermSettingsWrite,
	},
	RoleSchoolAdmin: {
		PermTenantRead, PermTenantWrite,
		PermAcademicRead, PermAcademicWrite,
		PermAttendanceRead, PermAttendanceWrite,
		PermGradesRead, PermGradesWrite,
		PermMemberRead, PermMemberWrite,
		PermAuditRead, PermSettingsWrite,
	},
	RoleTeacher: {
		PermAcademicRead,
		PermAttendanceRead, PermAttendanceWrite,
		PermGradesRead, PermGradesWrite,
		PermMemberRead,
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
