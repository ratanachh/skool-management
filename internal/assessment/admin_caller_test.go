package assessment_test

import (
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// adminCaller is a SCHOOL_ADMIN of schoolID: the scope check is bypassed, tenant scoping is not.
func adminCaller(schoolID string) service.Caller {
	return service.Caller{SchoolID: schoolID, UserID: "usr-admin-" + schoolID, Role: rbac.RoleSchoolAdmin}
}
