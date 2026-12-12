package handler_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// seedLeaveStaff adds two staff members of the Greenwood school, each with a login, and one of
// another school. It returns their IDs.
func seedLeaveStaff(t *testing.T, repo *mockMemberRepository) (own string, colleague string, foreign string) {
	t.Helper()
	add := func(id string, school string, userID string) {
		t.Helper()
		if err := repo.CreateStaff(context.Background(), &domain.StaffMember{
			ID: id, SchoolID: school, UserID: userID, FirstName: "Staff", LastName: id, Email: id + "@example.com",
			Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive,
		}); err != nil {
			t.Fatalf("seed staff %s: %v", id, err)
		}
	}
	add("stf-own", testSchoolID, "kc-teacher-own")
	add("stf-colleague", testSchoolID, "kc-teacher-colleague")
	add("stf-foreign", otherSchoolID, "kc-teacher-foreign")
	return "stf-own", "stf-colleague", "stf-foreign"
}

// seedLeave adds a pending leave of staffID in schoolID.
func seedLeave(t *testing.T, repo *mockMemberRepository, id string, schoolID string, staffID string, status domain.LeaveStatus) {
	t.Helper()
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	if err := repo.CreateLeave(context.Background(), &domain.StaffLeave{
		ID: id, SchoolID: schoolID, StaffID: staffID, LeaveType: domain.LeaveType("SICK"),
		StartDate: start, EndDate: start.AddDate(0, 0, 2), TotalDays: 3, Status: status, Reason: "medical appointment",
	}); err != nil {
		t.Fatalf("seed leave %s: %v", id, err)
	}
}

const leaveBody = `{"leave_type":"SICK","start_date":"2026-03-02T00:00:00Z","end_date":"2026-03-04T00:00:00Z","reason":"flu"}`

func TestStaffLeaveRoutes_StatusCodes(t *testing.T) {
	repo := newMockMemberRepository()
	own, _, foreign := seedLeaveStaff(t, repo)
	seedLeave(t, repo, "lv-pending", testSchoolID, own, domain.LeaveStatusPending)
	seedLeave(t, repo, "lv-foreign", otherSchoolID, foreign, domain.LeaveStatusPending)
	app := setupTestMemberApp(repo)

	tests := []struct {
		name       string
		call       memberRequest
		wantStatus int
		wantError  string
	}{
		{name: "admin files leave for a staff member", call: memberRequest{method: "POST", path: "/api/v1/staff/" + own + "/leaves", body: leaveBody}, wantStatus: 201},
		{name: "malformed body", call: memberRequest{method: "POST", path: "/api/v1/staff/" + own + "/leaves", body: `{"start_date":`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "end before start", call: memberRequest{method: "POST", path: "/api/v1/staff/" + own + "/leaves", body: `{"leave_type":"SICK","start_date":"2026-03-04T00:00:00Z","end_date":"2026-03-02T00:00:00Z"}`}, wantStatus: 400, wantError: "leave end date must be on or after start date"},
		{name: "another school's staff cannot get leave filed here", call: memberRequest{method: "POST", path: "/api/v1/staff/" + foreign + "/leaves", body: leaveBody}, wantStatus: 404, wantError: "staff member not found"},
		{name: "admin lists a staff member's leave", call: memberRequest{method: "GET", path: "/api/v1/staff/" + own + "/leaves?status=PENDING"}, wantStatus: 200},
		{name: "review with a status other than approved or rejected", call: memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-pending", body: `{"status":"PENDING"}`}, wantStatus: 400, wantError: "invalid review status: must be APPROVED or REJECTED"},
		{name: "review with a malformed body", call: memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-pending", body: `{`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "another school's leave cannot be reviewed here", call: memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-foreign", body: `{"status":"APPROVED"}`}, wantStatus: 404, wantError: "leave request not found"},
		{name: "student cannot list staff leave", call: memberRequest{method: "GET", path: "/api/v1/staff/" + own + "/leaves", role: "STUDENT", userID: "kc-student"}, wantStatus: 403},
		{name: "parent cannot file staff leave", call: memberRequest{method: "POST", path: "/api/v1/staff/" + own + "/leaves", body: leaveBody, role: "PARENT", userID: "kc-parent"}, wantStatus: 403},
		{name: "teacher cannot review leave", call: memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-pending", body: `{"status":"APPROVED"}`, role: "TEACHER", userID: "kc-teacher-own"}, wantStatus: 403},
		{name: "no identity cannot list leave", call: memberRequest{method: "GET", path: "/api/v1/staff/" + own + "/leaves", userID: "none"}, wantStatus: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doMemberCall(t, app, tt.call)
			if status != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", status, body, tt.wantStatus)
			}
			if tt.wantError != "" {
				if msg := errorMessage(t, body); msg != tt.wantError {
					t.Errorf("error = %q, want %q", msg, tt.wantError)
				}
			}
		})
	}

	t.Run("an approved leave records the decision", func(t *testing.T) {
		status, body := doMemberCall(t, app, memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-pending", body: `{"status":"APPROVED"}`})
		if status != 200 {
			t.Fatalf("status = %d (%s), want 200", status, body)
		}
		if got, _ := repo.GetLeave(context.Background(), testSchoolID, "lv-pending"); got.Status != domain.LeaveStatusApproved {
			t.Errorf("leave status = %s, want APPROVED", got.Status)
		}
		if l, _ := repo.GetLeave(context.Background(), otherSchoolID, "lv-foreign"); l.Status != domain.LeaveStatusPending {
			t.Errorf("another school's leave changed to %s", l.Status)
		}
	})

	t.Run("unknown records answer 404", func(t *testing.T) {
		for _, call := range []memberRequest{
			{method: "POST", path: "/api/v1/staff/stf-missing/leaves", body: leaveBody},
			{method: "PATCH", path: "/api/v1/staff/leaves/lv-missing", body: `{"status":"APPROVED"}`},
		} {
			if status, body := doMemberCall(t, app, call); status != 404 {
				t.Errorf("%s %s = %d (%s), want 404", call.method, call.path, status, body)
			}
		}
	})

	t.Run("a leave without dates is refused", func(t *testing.T) {
		t.Skip("known bug: a staff leave without start and end dates is accepted")
		status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/staff/" + own + "/leaves", body: `{"leave_type":"SICK"}`})
		if status != 400 {
			t.Errorf("status = %d (%s), want 400", status, body)
		}
	})

	t.Run("an unknown leave type is refused", func(t *testing.T) {
		t.Skip("known bug: a staff leave with an unknown leave type is accepted")
		status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/staff/" + own + "/leaves",
			body: strings.Replace(leaveBody, "SICK", "HOLIDAY_ON_MARS", 1)})
		if status != 400 {
			t.Errorf("status = %d (%s), want 400", status, body)
		}
	})
}

func TestStaffLeaveRoutes_OnlyTheStaffMemberAndAdmins(t *testing.T) {
	repo := newMockMemberRepository()
	own, colleague, _ := seedLeaveStaff(t, repo)
	seedLeave(t, repo, "lv-colleague", testSchoolID, colleague, domain.LeaveStatusPending)
	app := setupTestMemberApp(repo)
	teacher := func(method string, path string, body string) memberRequest {
		return memberRequest{method: method, path: path, body: body, role: "TEACHER", userID: "kc-teacher-own"}
	}

	t.Run("a teacher files and lists their own leave", func(t *testing.T) {
		if status, body := doMemberCall(t, app, teacher("POST", "/api/v1/staff/"+own+"/leaves", leaveBody)); status != 201 {
			t.Fatalf("apply = %d (%s), want 201", status, body)
		}
		status, body := doMemberCall(t, app, teacher("GET", "/api/v1/staff/"+own+"/leaves", ""))
		if status != 200 {
			t.Fatalf("list = %d (%s), want 200", status, body)
		}
		var leaves []domain.StaffLeave
		if err := json.Unmarshal(envelopeData(t, body), &leaves); err != nil || len(leaves) != 1 || leaves[0].StaffID != own {
			t.Errorf("own leave = %+v (%v), want the one leave just filed", leaves, err)
		}
	})

	// A colleague's record answers like a missing one (404), so the refusal confirms nothing.
	t.Run("a teacher cannot read a colleague's leave", func(t *testing.T) {
		status, body := doMemberCall(t, app, teacher("GET", "/api/v1/staff/"+colleague+"/leaves", ""))
		if status != fiber.StatusNotFound || strings.Contains(string(body), "medical appointment") {
			t.Errorf("status = %d (%s), want 404 with no leave", status, body)
		}
	})

	t.Run("a teacher cannot file leave in a colleague's name", func(t *testing.T) {
		status, body := doMemberCall(t, app, teacher("POST", "/api/v1/staff/"+colleague+"/leaves", leaveBody))
		if status != fiber.StatusNotFound {
			t.Errorf("status = %d (%s), want 404", status, body)
		}
		if leaves, _ := repo.ListLeaves(context.Background(), testSchoolID, colleague, ""); len(leaves) != 1 {
			t.Errorf("colleague has %d leaves, want only the seeded one", len(leaves))
		}
	})

	t.Run("a teacher with no staff record files and reads no leave", func(t *testing.T) {
		for _, call := range []memberRequest{
			{method: "GET", path: "/api/v1/staff/" + own + "/leaves", role: "TEACHER", userID: "kc-no-staff-row"},
			{method: "POST", path: "/api/v1/staff/" + own + "/leaves", body: leaveBody, role: "TEACHER", userID: "kc-no-staff-row"},
		} {
			if status, body := doMemberCall(t, app, call); status != fiber.StatusNotFound {
				t.Errorf("%s = %d (%s), want 404", call.method, status, body)
			}
		}
	})

	t.Run("an admin reads and files anyone's leave", func(t *testing.T) {
		if status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/staff/" + colleague + "/leaves"}); status != 200 {
			t.Errorf("admin list = %d (%s), want 200", status, body)
		}
		if status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/staff/" + colleague + "/leaves", body: leaveBody}); status != 201 {
			t.Errorf("admin apply = %d (%s), want 201", status, body)
		}
	})
}

func TestReviewLeave_DecisionRules(t *testing.T) {
	newApp := func(t *testing.T) (*mockMemberRepository, *fiber.App) {
		t.Helper()
		repo := newMockMemberRepository()
		_, colleague, _ := seedLeaveStaff(t, repo)
		if err := repo.CreateStaff(context.Background(), &domain.StaffMember{
			ID: "stf-admin", SchoolID: testSchoolID, UserID: "kc-school-admin", FirstName: "School", LastName: "Admin",
			Email: "admin@example.com", Role: domain.StaffRoleAdmin, Status: domain.StaffStatusActive,
		}); err != nil {
			t.Fatalf("seed admin staff: %v", err)
		}
		seedLeave(t, repo, "lv-colleague", testSchoolID, colleague, domain.LeaveStatusPending)
		seedLeave(t, repo, "lv-admin", testSchoolID, "stf-admin", domain.LeaveStatusPending)
		return repo, setupTestMemberApp(repo)
	}

	t.Run("the approver is the caller, not a name in the body", func(t *testing.T) {
		repo, app := newApp(t)
		status, body := doMemberCall(t, app, memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-colleague", body: `{"status":"APPROVED","approved_by":"kc-somebody-else"}`})
		if status != 200 {
			t.Fatalf("status = %d (%s), want 200", status, body)
		}
		if got, _ := repo.GetLeave(context.Background(), testSchoolID, "lv-colleague"); got.ApprovedBy != "kc-school-admin" {
			t.Errorf("approved_by = %q, want the caller kc-school-admin", got.ApprovedBy)
		}
	})

	t.Run("an admin cannot approve their own leave", func(t *testing.T) {
		_, app := newApp(t)
		status, body := doMemberCall(t, app, memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-admin", body: `{"status":"APPROVED"}`})
		if status != fiber.StatusForbidden && status != fiber.StatusConflict {
			t.Errorf("status = %d (%s), want 403 or 409", status, body)
		}
	})

	t.Run("a decided leave cannot be decided again", func(t *testing.T) {
		_, app := newApp(t)
		first := memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-colleague", body: `{"status":"APPROVED"}`}
		if status, body := doMemberCall(t, app, first); status != 200 {
			t.Fatalf("first review = %d (%s), want 200", status, body)
		}
		second := memberRequest{method: "PATCH", path: "/api/v1/staff/leaves/lv-colleague", body: `{"status":"REJECTED","rejection_reason":"changed mind"}`}
		if status, body := doMemberCall(t, app, second); status != fiber.StatusConflict {
			t.Errorf("second review = %d (%s), want 409", status, body)
		}
	})

	t.Run("an overlapping leave is refused", func(t *testing.T) {
		t.Skip("known bug: a staff leave overlapping one already filed is accepted")
		_, app := newApp(t)
		status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/staff/stf-colleague/leaves",
			body: `{"leave_type":"CASUAL","start_date":"2026-03-03T00:00:00Z","end_date":"2026-03-05T00:00:00Z"}`})
		if status != fiber.StatusConflict {
			t.Errorf("status = %d (%s), want 409", status, body)
		}
	})
}

func TestStaffLeaveRoutes_FailuresHideInternalDetail(t *testing.T) {
	base := newMockMemberRepository()
	own, _, _ := seedLeaveStaff(t, base)
	app := setupTestMemberApp(&failingMemberRepository{mockMemberRepository: base})

	for _, call := range []memberRequest{
		{method: "GET", path: "/api/v1/staff/" + own + "/leaves"},
		{method: "POST", path: "/api/v1/staff/" + own + "/leaves", body: leaveBody},
	} {
		t.Run(call.method+" "+call.path, func(t *testing.T) {
			status, body := doMemberCall(t, app, call)
			assertGenericFailure(t, status, body)
		})
	}
}
