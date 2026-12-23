package rbac_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

func TestIsGrantable(t *testing.T) {
	t.Parallel()

	grantable := []string{
		rbac.PermTenantRead, rbac.PermTenantWrite, rbac.PermAcademicRead, rbac.PermAttendanceWrite,
		rbac.PermMemberRead, rbac.PermMemberWrite, rbac.PermAuditRead, rbac.PermSettingsWrite,
	}
	for _, permission := range grantable {
		if !rbac.IsGrantable(permission) || !rbac.IsPermission(permission) {
			t.Errorf("%q should be grantable", permission)
		}
	}
	if rbac.IsGrantable(rbac.PermAcademicWrite) {
		t.Error("academic:write must not be grantable: its routes are school-admin only by role")
	}
	for _, permission := range []string{rbac.PermGradesRead, rbac.PermGradesWrite, rbac.PermAttendanceRead, rbac.PermTenantDelete, "wizard:fly", ""} {
		if rbac.IsGrantable(permission) {
			t.Errorf("%q opens no route, so it must not be grantable", permission)
		}
	}
}

// TestGrantableMatchesWhatRoutesCheck reads the handlers, so a route starting to check a permission,
// or the last one to check it going away, has to update IsGrantable too.
func TestGrantableMatchesWhatRoutesCheck(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"PermTenantRead": rbac.PermTenantRead, "PermTenantWrite": rbac.PermTenantWrite, "PermTenantDelete": rbac.PermTenantDelete,
		"PermAcademicRead": rbac.PermAcademicRead, "PermAcademicWrite": rbac.PermAcademicWrite,
		"PermAttendanceRead": rbac.PermAttendanceRead, "PermAttendanceWrite": rbac.PermAttendanceWrite,
		"PermGradesRead": rbac.PermGradesRead, "PermGradesWrite": rbac.PermGradesWrite,
		"PermMemberRead": rbac.PermMemberRead, "PermMemberWrite": rbac.PermMemberWrite,
		"PermAuditRead": rbac.PermAuditRead, "PermSettingsWrite": rbac.PermSettingsWrite,
	}
	check := regexp.MustCompile(`(?:RequirePermission\(|HasPermission\(c, )rbac\.(Perm\w+)`)
	checked := map[string]bool{}
	err := filepath.WalkDir("../../internal", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range check.FindAllSubmatch(source, -1) {
			checked[values[string(match[1])]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(checked) == 0 {
		t.Fatal("found no permission checks: has the handler pattern changed?")
	}
	// academic:write is checked, but its routes also require the SCHOOL_ADMIN role, so a grant opens
	// nothing and it is not grantable.
	delete(checked, rbac.PermAcademicWrite)
	for name, permission := range values {
		if rbac.IsGrantable(permission) != checked[permission] {
			t.Errorf("%s: grantable = %v, but checked by a route = %v", name, rbac.IsGrantable(permission), checked[permission])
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

func TestIsStaffRole(t *testing.T) {
	for role, want := range map[rbac.Role]bool{rbac.RoleSuperAdmin: true, rbac.RoleSchoolAdmin: true, rbac.RoleTeacher: true, rbac.RoleStudent: false, rbac.RoleParent: false, "": false, "teacher": false} {
		if rbac.IsStaffRole(role) != want {
			t.Errorf("IsStaffRole(%q) = %v", role, !want)
		}
	}
}
