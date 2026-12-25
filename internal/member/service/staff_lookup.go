package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// StaffProfile is what other services may learn about a staff member from a user ID: the staff ID,
// the staff role and the display name. Nothing else leaves member-service.
type StaffProfile struct {
	StaffID string
	Role    string
	Name    string
}

// StaffIDByUser returns the ID of the staff member of schoolID linked to the platform user userID,
// for other services' authorization checks (teacher scope, docs/arch/adr/004-teacher-scope.md). A
// user with no staff row, or whose employment has ended (TERMINATED), gets "" and no error: they
// hold no teaching grants. Any other failure is an error, so callers fail closed.
func (s *MemberService) StaffIDByUser(ctx context.Context, schoolID string, userID string) (string, error) {
	profile, err := s.StaffProfileByUser(ctx, schoolID, userID)
	if err != nil {
		return "", err
	}
	return profile.StaffID, nil
}

// StaffProfileByUser is StaffIDByUser with the staff role and display name, for services that show
// who a user is (a message recipient). The same rules apply: no staff row, or a TERMINATED one, gives
// an empty profile and no error.
func (s *MemberService) StaffProfileByUser(ctx context.Context, schoolID string, userID string) (StaffProfile, error) {
	if schoolID == "" || userID == "" {
		return StaffProfile{}, nil
	}
	staff, err := s.repo.GetStaffByUserID(ctx, schoolID, userID)
	if errors.Is(err, domain.ErrStaffNotFound) {
		return StaffProfile{}, nil
	}
	if err != nil {
		return StaffProfile{}, fmt.Errorf("resolve staff by user: %w", err)
	}
	if staff.SchoolID != schoolID || staff.Status == domain.StaffStatusTerminated {
		return StaffProfile{}, nil
	}
	name := strings.TrimSpace(staff.FirstName + " " + staff.LastName)
	return StaffProfile{StaffID: staff.ID, Role: string(staff.Role), Name: name}, nil
}

// PayrollStaffIDByUser returns, for payroll-service, the ID of the staff member of schoolID linked to
// the platform user userID whatever their status, TERMINATED included: a former employee who can
// still sign in keeps reading their own payslips. A user with no staff row there gets "" and no
// error. Any other failure is an error, so payroll fails closed.
func (s *MemberService) PayrollStaffIDByUser(ctx context.Context, schoolID string, userID string) (string, error) {
	if schoolID == "" || userID == "" {
		return "", nil
	}
	staff, err := s.repo.GetStaffByUserID(ctx, schoolID, userID)
	if errors.Is(err, domain.ErrStaffNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve payroll staff by user: %w", err)
	}
	if staff.SchoolID != schoolID {
		return "", nil
	}
	return staff.ID, nil
}

// MaxStaffExistsIDs caps the IDs one ExistingStaffIDs call may ask for.
const MaxStaffExistsIDs = 20

// ErrStaffExistsIDs is returned when a lookup names no ID, or more than MaxStaffExistsIDs.
var ErrStaffExistsIDs = apperr.New(fmt.Sprintf("between 1 and %d staff ids are required", MaxStaffExistsIDs))

// ExistingStaffIDs returns the IDs among ids that are staff members of schoolID, whatever their
// status, for services that store a staff ID. An ID the database cannot hold is simply not among them.
func (s *MemberService) ExistingStaffIDs(ctx context.Context, schoolID string, ids []string) ([]string, error) {
	if len(ids) == 0 || len(ids) > MaxStaffExistsIDs {
		return nil, ErrStaffExistsIDs
	}
	wanted := slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
		return id == "" || !utf8.ValidString(id) || strings.ContainsRune(id, 0)
	})
	if schoolID == "" || len(wanted) == 0 {
		return []string{}, nil
	}
	existing, err := s.repo.ListExistingStaffIDs(ctx, schoolID, wanted)
	if err != nil {
		return nil, fmt.Errorf("look up staff ids: %w", err)
	}
	return existing, nil
}

// MaxPayrollLookupIDs caps the staff IDs one payroll-profiles or approved-leaves call may name.
const MaxPayrollLookupIDs = 500

// ErrPayrollProfileIDs is returned when a profiles lookup names more than MaxPayrollLookupIDs IDs.
var ErrPayrollProfileIDs = apperr.New(fmt.Sprintf("at most %d staff ids are allowed", MaxPayrollLookupIDs))

// ErrApprovedLeaveIDs is returned when a leaves lookup names no staff ID, or more than MaxPayrollLookupIDs.
var ErrApprovedLeaveIDs = apperr.New(fmt.Sprintf("between 1 and %d staff ids are required", MaxPayrollLookupIDs))

// ErrApprovedLeaveRange is returned when from or to is not a YYYY-MM-DD date, or to is before from.
var ErrApprovedLeaveRange = apperr.New("from and to must be YYYY-MM-DD dates with from not after to")

// PayrollProfiles returns, for payroll-service, the payroll profiles of the staff members of schoolID
// among ids, whatever their status; with no ids, those of every ACTIVE staff member. Unknown IDs and
// IDs of another school are left out. The answer holds bank details: callers must not log it.
func (s *MemberService) PayrollProfiles(ctx context.Context, schoolID string, ids []string) ([]domain.PayrollProfile, error) {
	if len(ids) > MaxPayrollLookupIDs {
		return nil, ErrPayrollProfileIDs
	}
	if schoolID == "" {
		return []domain.PayrollProfile{}, nil
	}
	wanted := cleanIDs(ids)
	if len(ids) > 0 && len(wanted) == 0 {
		// Every ID named was unusable: that is "none of these", never "all active staff".
		return []domain.PayrollProfile{}, nil
	}
	profiles, err := s.repo.ListPayrollProfiles(ctx, schoolID, wanted)
	if err != nil {
		return nil, fmt.Errorf("look up payroll profiles: %w", err)
	}
	if profiles == nil {
		profiles = []domain.PayrollProfile{}
	}
	return profiles, nil
}

// ApprovedLeaves returns, for payroll-service, the APPROVED leaves of schoolID's staff members among
// staffIDs that overlap from..to (YYYY-MM-DD, inclusive), only of leaveType unless it is empty.
// Unknown staff IDs and IDs of another school have no leaves in the answer.
func (s *MemberService) ApprovedLeaves(ctx context.Context, schoolID string, staffIDs []string, from string, to string, leaveType string) ([]domain.ApprovedLeave, error) {
	if len(staffIDs) == 0 || len(staffIDs) > MaxPayrollLookupIDs {
		return nil, ErrApprovedLeaveIDs
	}
	fromDate, fromErr := time.Parse(time.DateOnly, from)
	toDate, toErr := time.Parse(time.DateOnly, to)
	if fromErr != nil || toErr != nil || toDate.Before(fromDate) {
		return nil, ErrApprovedLeaveRange
	}
	lType := domain.LeaveType(leaveType)
	if lType != "" && !lType.Valid() {
		return nil, domain.ErrInvalidLeaveType
	}
	wanted := cleanIDs(staffIDs)
	if schoolID == "" || len(wanted) == 0 {
		return []domain.ApprovedLeave{}, nil
	}
	leaves, err := s.repo.ListApprovedLeaves(ctx, schoolID, wanted, fromDate, toDate, lType)
	if err != nil {
		return nil, fmt.Errorf("look up approved leaves: %w", err)
	}
	if leaves == nil {
		leaves = []domain.ApprovedLeave{}
	}
	return leaves, nil
}

// cleanIDs drops the IDs the database cannot hold (empty, invalid UTF-8, NUL) and repeats, keeping order.
func cleanIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	wanted := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || !utf8.ValidString(id) || strings.ContainsRune(id, 0) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		wanted = append(wanted, id)
	}
	return wanted
}

// ActiveTeacherIDs returns the IDs among ids (1 to MaxStaffExistsIDs) that are ACTIVE teachers of
// schoolID, for services that may name only a teacher who can teach today (academic-service's
// class-subject mappings). A staff member of another role or status, or of another school, is not
// among them.
func (s *MemberService) ActiveTeacherIDs(ctx context.Context, schoolID string, ids []string) ([]string, error) {
	if len(ids) == 0 || len(ids) > MaxStaffExistsIDs {
		return nil, ErrStaffExistsIDs
	}
	if schoolID == "" {
		return []string{}, nil
	}
	teachers, err := s.repo.ListStaff(ctx, schoolID, "", "", string(domain.StaffRoleTeacher), string(domain.StaffStatusActive))
	if err != nil {
		return nil, fmt.Errorf("list active teachers: %w", err)
	}
	active := make(map[string]bool, len(teachers))
	for _, teacher := range teachers {
		if teacher.SchoolID == schoolID && teacher.Role == domain.StaffRoleTeacher && teacher.Status == domain.StaffStatusActive {
			active[teacher.ID] = true
		}
	}
	found := []string{}
	for _, id := range ids {
		if active[id] && !slices.Contains(found, id) {
			found = append(found, id)
		}
	}
	return found, nil
}
