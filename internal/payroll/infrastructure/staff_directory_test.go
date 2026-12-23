package infrastructure_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/infrastructure"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func answerData(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

// newDirectory serves member-service's internal routes with handler and returns the adapter over
// them, with no retry so a failure answers at once.
func newDirectory(t *testing.T, handler http.HandlerFunc) *infrastructure.MemberStaffDirectory {
	t.Helper()
	srv := memberclienttest.NewServer(t, handler)
	return directoryAt(srv.URL)
}

func directoryAt(url string) *infrastructure.MemberStaffDirectory {
	client := memberclient.NewClient(url, servicetokentest.ServiceSigner(memberclienttest.Caller), memberclient.WithRetryDelays())
	return infrastructure.NewMemberStaffDirectory(client)
}

// The adapter asks member-service for the school of the caller's token and hands every field of the
// answer to payroll unchanged.
func TestMemberStaffDirectory_ReadsProfilesLeavesAndUsersOfTheSchool(t *testing.T) {
	t.Parallel()
	var schools []string
	dir := newDirectory(t, func(w http.ResponseWriter, r *http.Request) {
		schools = append(schools, memberclienttest.TenantID(r))
		switch r.URL.Path {
		case "/staff/payroll-profiles":
			var req struct {
				StaffIDs []string `json:"staff_ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.StaffIDs) != 1 || req.StaffIDs[0] != "st-1" {
				t.Errorf("profiles asked for %v, want [st-1]", req.StaffIDs)
			}
			answerData(w, map[string]any{"staff": []map[string]string{{
				"id": "st-1", "first_name": "Ann", "last_name": "Lee", "employee_code": "E-1", "department": "Maths",
				"designation": "Teacher", "bank_account_holder_name": "Ann Lee", "bank_account_number": "123", "bank_name": "ABA",
			}}})
		case "/staff/approved-leaves":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["from"] != "2026-09-01" || req["to"] != "2026-09-30" || req["leave_type"] != "UNPAID" {
				t.Errorf("leaves asked with %v", req)
			}
			answerData(w, map[string]any{"leaves": []map[string]string{{"staff_id": "st-1", "leave_type": "UNPAID", "start_date": "2026-09-02", "end_date": "2026-09-04"}}})
		case "/staff/payroll-by-user/u-1":
			answerData(w, map[string]string{"staff_id": "st-1", "role": "TEACHER", "name": "Ann Lee"})
		case "/staff/payroll-by-user/u-none":
			answerData(w, map[string]string{"staff_id": "", "role": "", "name": ""})
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()

	profiles, err := dir.PayrollProfiles(ctx, "school-1", []string{"st-1"})
	want := domain.StaffProfile{ID: "st-1", FirstName: "Ann", LastName: "Lee", EmployeeCode: "E-1", Department: "Maths",
		Designation: "Teacher", BankAccountHolderName: "Ann Lee", BankAccountNumber: "123", BankName: "ABA"}
	if err != nil || len(profiles) != 1 || profiles[0] != want {
		t.Errorf("profiles = %+v (%v), want [%+v]", profiles, err, want)
	}
	leaves, err := dir.ApprovedLeaves(ctx, "school-1", []string{"st-1"}, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC), domain.LeaveTypeUnpaid)
	wantLeave := domain.StaffLeave{StaffID: "st-1", LeaveType: "UNPAID", StartDate: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)}
	if err != nil || len(leaves) != 1 || leaves[0] != wantLeave {
		t.Errorf("leaves = %+v (%v), want [%+v]", leaves, err, wantLeave)
	}
	if id, err := dir.StaffIDByUser(ctx, "school-1", "u-1"); err != nil || id != "st-1" {
		t.Errorf("staff of u-1 = %q (%v), want st-1", id, err)
	}
	if id, err := dir.StaffIDByUser(ctx, "school-1", "u-none"); err != nil || id != "" {
		t.Errorf("staff of u-none = %q (%v), want none", id, err)
	}
	for _, school := range schools {
		if school != "school-1" {
			t.Errorf("asked member-service for school %q, want school-1", school)
		}
	}
}

// Every way member-service can fail to answer is ErrStaffDirectoryUnavailable, so payroll fails
// closed (503) and nothing is written; member's own error texts never reach a payroll answer.
func TestMemberStaffDirectory_EveryFailureIsUnavailable(t *testing.T) {
	t.Parallel()
	refused := newDirectory(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"success":false,"error":"This service may not use this route"}`, http.StatusForbidden)
	})
	broken := newDirectory(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	srv := memberclienttest.NewServer(t, func(http.ResponseWriter, *http.Request) {})
	srv.Close()
	down := directoryAt(srv.URL)

	ctx := context.Background()
	from, to := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)
	for name, dir := range map[string]*infrastructure.MemberStaffDirectory{"refused": refused, "broken": broken, "down": down} {
		calls := map[string]error{}
		_, calls["profiles"] = dir.PayrollProfiles(ctx, "school-1", nil)
		_, calls["leaves"] = dir.ApprovedLeaves(ctx, "school-1", []string{"st-1"}, from, to, domain.LeaveTypeUnpaid)
		_, calls["by user"] = dir.StaffIDByUser(ctx, "school-1", "u-1")
		for call, err := range calls {
			if !errors.Is(err, domain.ErrStaffDirectoryUnavailable) {
				t.Errorf("%s %s: err = %v, want ErrStaffDirectoryUnavailable", name, call, err)
			}
		}
	}
}
