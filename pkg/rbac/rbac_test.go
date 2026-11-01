package rbac_test

import (
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestRole_IsValid(t *testing.T) {
	t.Parallel()

	for _, role := range rbac.Roles() {
		if !role.IsValid() {
			t.Errorf("%s must be valid", role)
		}
	}
	for _, role := range []rbac.Role{"", "WIZARD", "teacher"} {
		if role.IsValid() {
			t.Errorf("%q must not be valid", role)
		}
	}
}

func TestIsPermission(t *testing.T) {
	t.Parallel()

	for role, permissions := range rbac.DefaultRolePermissions {
		for _, permission := range permissions {
			if !rbac.IsPermission(permission) {
				t.Errorf("%s holds %q, which IsPermission doesn't know", role, permission)
			}
		}
	}
	for _, permission := range []string{"", "wizard:fly", "GRADES:WRITE", "grades:write "} {
		if rbac.IsPermission(permission) {
			t.Errorf("%q must not be a permission", permission)
		}
	}
}

func TestHighestRole(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		candidates []string
		want       rbac.Role
	}{
		{name: "no candidates", want: ""},
		{name: "only unknown roles", candidates: []string{"WIZARD", ""}, want: ""},
		{name: "single role", candidates: []string{"TEACHER"}, want: rbac.RoleTeacher},
		{name: "case-insensitive", candidates: []string{"school_admin"}, want: rbac.RoleSchoolAdmin},
		{name: "unknown beside known", candidates: []string{"WIZARD", "PARENT"}, want: rbac.RoleParent},
		{name: "super admin outranks school admin", candidates: []string{"SCHOOL_ADMIN", "SUPER_ADMIN"}, want: rbac.RoleSuperAdmin},
		{name: "school admin outranks teacher", candidates: []string{"TEACHER", "SCHOOL_ADMIN"}, want: rbac.RoleSchoolAdmin},
		{name: "teacher outranks parent", candidates: []string{"PARENT", "TEACHER"}, want: rbac.RoleTeacher},
		{name: "parent outranks student", candidates: []string{"STUDENT", "PARENT"}, want: rbac.RoleParent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := rbac.HighestRole(tt.candidates); got != tt.want {
				t.Errorf("HighestRole(%v) = %q, want %q", tt.candidates, got, tt.want)
			}
		})
	}
}

// TestDefaultRolePermissions pins the capability matrix: a change here changes what real users may
// do, so it has to be deliberate.
func TestDefaultRolePermissions(t *testing.T) {
	t.Parallel()

	shared := []string{rbac.PermAcademicRead, rbac.PermAttendanceRead, rbac.PermGradesRead}
	tests := []struct {
		role rbac.Role
		want []string
	}{
		{role: rbac.RoleSuperAdmin, want: []string{
			rbac.PermTenantRead, rbac.PermTenantWrite, rbac.PermTenantDelete, rbac.PermAcademicRead, rbac.PermAcademicWrite,
			rbac.PermAttendanceRead, rbac.PermAttendanceWrite, rbac.PermGradesRead, rbac.PermGradesWrite,
			rbac.PermMemberRead, rbac.PermMemberWrite, rbac.PermAuditRead, rbac.PermSettingsWrite,
		}},
		{role: rbac.RoleSchoolAdmin, want: []string{
			rbac.PermTenantRead, rbac.PermTenantWrite, rbac.PermAcademicRead, rbac.PermAcademicWrite,
			rbac.PermAttendanceRead, rbac.PermAttendanceWrite, rbac.PermGradesRead, rbac.PermGradesWrite,
			rbac.PermMemberRead, rbac.PermMemberWrite, rbac.PermAuditRead, rbac.PermSettingsWrite,
		}},
		{role: rbac.RoleTeacher, want: []string{
			rbac.PermAcademicRead, rbac.PermAttendanceRead, rbac.PermAttendanceWrite,
			rbac.PermGradesRead, rbac.PermGradesWrite, rbac.PermMemberRead,
		}},
		{role: rbac.RoleStudent, want: shared},
		{role: rbac.RoleParent, want: shared},
	}
	if len(tests) != len(rbac.Roles()) || len(rbac.DefaultRolePermissions) != len(rbac.Roles()) {
		t.Fatalf("matrix covers %d roles, test covers %d, platform has %d", len(rbac.DefaultRolePermissions), len(tests), len(rbac.Roles()))
	}
	for _, tt := range tests {
		t.Run(string(tt.role), func(t *testing.T) {
			t.Parallel()
			got := slices.Sorted(slices.Values(rbac.DefaultRolePermissions[tt.role]))
			want := slices.Sorted(slices.Values(tt.want))
			if !slices.Equal(got, want) {
				t.Errorf("permissions = %v, want %v", got, want)
			}
		})
	}
}
