package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestRBACPermissionMatrix(t *testing.T) {
	superAdmin := &domain.UserAccount{Role: rbac.RoleSuperAdmin}
	teacher := &domain.UserAccount{
		Role: rbac.RoleTeacher,
		CustomPermissions: []string{
			rbac.PermSettingsWrite, // Custom override
		},
	}
	student := &domain.UserAccount{Role: rbac.RoleStudent}

	tests := []struct {
		name       string
		user       *domain.UserAccount
		permission string
		expected   bool
	}{
		{"superadmin has tenant write", superAdmin, rbac.PermTenantWrite, true},
		{"superadmin has all permissions", superAdmin, "non_existent:action", true},
		{"teacher has grades write", teacher, rbac.PermGradesWrite, true},
		{"teacher has attendance write", teacher, rbac.PermAttendanceWrite, true},
		{"teacher has custom settings write", teacher, rbac.PermSettingsWrite, true},
		{"teacher cannot delete tenants", teacher, rbac.PermTenantDelete, false},
		{"student has academic read", student, rbac.PermAcademicRead, true},
		{"student cannot write grades", student, rbac.PermGradesWrite, false},
		{"student cannot write attendance", student, rbac.PermAttendanceWrite, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hasPerm := tt.user.HasPermission(tt.permission)
			if hasPerm != tt.expected {
				t.Errorf("User with role %s HasPermission(%s) = %v, expected %v",
					tt.user.Role, tt.permission, hasPerm, tt.expected)
			}
		})
	}
}
