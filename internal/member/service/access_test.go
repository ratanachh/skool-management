package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

const accessSchool = "access-school"

// seedAccessFixtures adds students of three classes, a guardian (login parent-1) of one of them,
// and a student with login pupil-1.
func seedAccessFixtures(t *testing.T, repo *mockMemberRepository) {
	t.Helper()
	ctx := context.Background()
	for _, st := range []*domain.Student{
		{ID: "s-7a", ClassID: "cls-7", SectionID: "sec-a"},
		{ID: "s-8a", ClassID: "cls-8", SectionID: "sec-a"},
		{ID: "s-8b", ClassID: "cls-8", SectionID: "sec-b", UserID: "pupil-1"},
		{ID: "s-9a", ClassID: "cls-9", SectionID: "sec-a"},
	} {
		st.SchoolID, st.FirstName, st.LastName, st.AdmissionNumber = accessSchool, "Kid", st.ID, st.ID
		st.MedicalNotes = "private"
		if err := repo.CreateStudent(ctx, st); err != nil {
			t.Fatalf("seed student: %v", err)
		}
	}
	if err := repo.CreateGuardian(ctx, &domain.Guardian{ID: "g-1", SchoolID: accessSchool, UserID: "parent-1", FirstName: "Pa", LastName: "Rent"}); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{ID: "l-1", SchoolID: accessSchool, StudentID: "s-9a", GuardianID: "g-1"}); err != nil {
		t.Fatalf("seed link: %v", err)
	}
}

func visibleIDs(t *testing.T, list any) string {
	t.Helper()
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var items []struct {
		ID           string `json:"id"`
		MedicalNotes string `json:"medical_notes"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

func TestStudentsFor_EachRoleSeesOnlyItsStudents(t *testing.T) {
	repo := newMockMemberRepository()
	seedAccessFixtures(t, repo)
	scope := &fakeTeacherScope{scopes: map[string]*academicclient.TeacherScope{
		// grade 7 through a subject mapping, 8B as head teacher (section, no subject).
		"teacher-1": {StaffID: "stf-1",
			Grants:    []academicclient.TeacherGrant{{ClassID: "cls-8", SectionID: "sec-b", Source: "head_teacher"}},
			ClassWide: []academicclient.ClassSubject{{ClassID: "cls-7", SubjectID: "sub-1"}}},
		// grants but no staff row: sees nothing.
		"ghost": {Grants: []academicclient.TeacherGrant{{ClassID: "cls-9", SubjectID: "sub-1"}}},
	}}
	svc := newMemberServiceForTest(repo, service.WithTeacherScope(scope))

	tests := []struct {
		name   string
		caller service.Caller
		want   string
	}{
		{name: "admin", caller: adminCaller(accessSchool), want: "s-7a,s-8a,s-8b,s-9a"},
		{name: "teacher: grade 7 and section 8B", caller: teacherCaller(accessSchool, "teacher-1"), want: "s-7a,s-8b"},
		{name: "teacher with grants but no staff row", caller: teacherCaller(accessSchool, "ghost"), want: ""},
		{name: "guardian: their own child", caller: service.Caller{SchoolID: accessSchool, UserID: "parent-1", Role: rbac.RoleParent}, want: "s-9a"},
		{name: "guardian with no record", caller: service.Caller{SchoolID: accessSchool, UserID: "nobody", Role: rbac.RoleParent}, want: ""},
		{name: "student: themself", caller: service.Caller{SchoolID: accessSchool, UserID: "pupil-1", Role: rbac.RoleStudent}, want: "s-8b"},
		{name: "unknown role", caller: service.Caller{SchoolID: accessSchool, UserID: "x", Role: "JANITOR"}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := svc.StudentsFor(context.Background(), tt.caller, "", "", "")
			if err != nil {
				t.Fatalf("StudentsFor: %v", err)
			}
			if got := visibleIDs(t, list); got != tt.want {
				t.Errorf("students = %q, want %q", got, tt.want)
			}
			raw, _ := json.Marshal(list)
			if !tt.caller.CanManage && strings.Contains(string(raw), "private") {
				t.Errorf("a %s sees medical notes", tt.caller.Role)
			}
		})
	}
}

func TestGuardianFor_ScopeOutageHidesWhetherTheGuardianExists(t *testing.T) {
	repo := newMockMemberRepository()
	seedAccessFixtures(t, repo)
	svc := newMemberServiceForTest(repo, service.WithTeacherScope(&fakeTeacherScope{err: errors.New("down")}))
	for _, id := range []string{"g-1", "g-missing"} {
		if _, err := svc.GuardianFor(context.Background(), teacherCaller(accessSchool, "teacher-1"), id); !errors.Is(err, domain.ErrTeacherScopeUnavailable) {
			t.Errorf("GuardianFor(%s) = %v, want ErrTeacherScopeUnavailable", id, err)
		}
	}
	if _, err := svc.GuardianFor(context.Background(), adminCaller(accessSchool), "g-missing"); !errors.Is(err, domain.ErrGuardianNotFound) {
		t.Errorf("admin GuardianFor(g-missing) = %v, want ErrGuardianNotFound", err)
	}
}

func TestStudentsFor_TeacherScopeFailsClosed(t *testing.T) {
	repo := newMockMemberRepository()
	seedAccessFixtures(t, repo)
	for name, svc := range map[string]*service.MemberService{
		"lookup fails":       newMemberServiceForTest(repo, service.WithTeacherScope(&fakeTeacherScope{err: errors.New("down")})),
		"no source wired in": newMemberServiceForTest(repo),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := svc.StudentsFor(context.Background(), teacherCaller(accessSchool, "teacher-1"), "", "", ""); !errors.Is(err, domain.ErrTeacherScopeUnavailable) {
				t.Errorf("err = %v, want ErrTeacherScopeUnavailable", err)
			}
			if _, err := svc.StudentsFor(context.Background(), adminCaller(accessSchool), "", "", ""); err != nil {
				t.Errorf("admin read needs no scope lookup, got %v", err)
			}
		})
	}
}

func TestReviewLeave_ApproverRules(t *testing.T) {
	repo := newMockMemberRepository()
	ctx := context.Background()
	if err := repo.CreateStaff(ctx, &domain.StaffMember{ID: "stf-self", SchoolID: accessSchool, UserID: "admin-self", FirstName: "A", LastName: "B", Email: "a@b.c"}); err != nil {
		t.Fatalf("seed staff: %v", err)
	}
	svc := newMemberServiceForTest(repo)
	leave, err := svc.ApplyLeave(ctx, adminCaller(accessSchool), "stf-self", service.ApplyLeaveDTO{StartDate: time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("ApplyLeave: %v", err)
	}

	tests := []struct {
		name    string
		dto     service.ReviewLeaveDTO
		wantErr error
	}{
		{name: "no approver", dto: service.ReviewLeaveDTO{Status: domain.LeaveStatusApproved}},
		{name: "the applicant approving themself", dto: service.ReviewLeaveDTO{Status: domain.LeaveStatusApproved, ApprovedBy: "admin-self"}, wantErr: domain.ErrSelfDecision},
		{name: "another admin", dto: service.ReviewLeaveDTO{Status: domain.LeaveStatusRejected, ApprovedBy: "admin-other"}},
		{name: "a second decision", dto: service.ReviewLeaveDTO{Status: domain.LeaveStatusApproved, ApprovedBy: "admin-other"}, wantErr: domain.ErrLeaveAlreadyDecided},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := svc.ReviewLeave(ctx, accessSchool, leave.ID, tt.dto)
			switch {
			case tt.name == "no approver":
				if err == nil {
					t.Errorf("a decision with no approver was accepted")
				}
			case !errors.Is(err, tt.wantErr):
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
	if got, _ := repo.GetLeave(ctx, accessSchool, leave.ID); got.Status != domain.LeaveStatusRejected || got.ApprovedBy != "admin-other" {
		t.Errorf("leave = %s by %q, want REJECTED by admin-other", got.Status, got.ApprovedBy)
	}
}

func TestCreateReview_ReviewerIsTheCallerAndNeverTheSubject(t *testing.T) {
	repo := newMockMemberRepository()
	ctx := context.Background()
	for _, s := range []*domain.StaffMember{
		{ID: "stf-subject", SchoolID: accessSchool, UserID: "teacher-x", FirstName: "Sub", LastName: "Ject", Email: "s@x.y"},
		{ID: "stf-principal", SchoolID: accessSchool, UserID: "principal", FirstName: "Prin", LastName: "Cipal", Email: "p@x.y"},
	} {
		if err := repo.CreateStaff(ctx, s); err != nil {
			t.Fatalf("seed staff: %v", err)
		}
	}
	svc := newMemberServiceForTest(repo)
	if _, err := svc.CreateReview(ctx, accessSchool, "stf-subject", service.CreateReviewDTO{Rating: 3}); err == nil {
		t.Errorf("a review with no reviewer was accepted")
	}
	if _, err := svc.CreateReview(ctx, accessSchool, "stf-subject", service.CreateReviewDTO{Rating: 5, ReviewerID: "teacher-x"}); !errors.Is(err, domain.ErrSelfDecision) {
		t.Errorf("self review err = %v, want ErrSelfDecision", err)
	}
	review, err := svc.CreateReview(ctx, accessSchool, "stf-subject", service.CreateReviewDTO{Rating: 4, ReviewerID: "principal", ReviewerName: "Someone Else"})
	if err != nil {
		t.Fatalf("CreateReview: %v", err)
	}
	if review.ReviewerID != "principal" || review.ReviewerName != "Prin Cipal" {
		t.Errorf("reviewer = %q %q, want principal named from their staff record", review.ReviewerID, review.ReviewerName)
	}
}
