package infrastructure

import (
	"context"
	"fmt"
	"time"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/pkg/memberclient"
)

// MemberStaffDirectory reads payroll's staff data from member-service's internal routes
// (pkg/memberclient), signed with payroll-service's own service token. Every failure is
// domain.ErrStaffDirectoryUnavailable, so callers fail closed. Answers carry bank details: they are
// never logged and never cached here.
type MemberStaffDirectory struct {
	members *memberclient.Client
}

// NewMemberStaffDirectory wraps a memberclient.Client.
func NewMemberStaffDirectory(members *memberclient.Client) *MemberStaffDirectory {
	return &MemberStaffDirectory{members: members}
}

// unavailable keeps the cause for the log and answers the caller with ErrStaffDirectoryUnavailable.
func unavailable(lookup string, err error) error {
	return fmt.Errorf("%w (member-service %s: %w)", domain.ErrStaffDirectoryUnavailable, lookup, err)
}

func (d *MemberStaffDirectory) PayrollProfiles(ctx context.Context, schoolID string, staffIDs []string) ([]domain.StaffProfile, error) {
	profiles, err := d.members.PayrollProfiles(ctx, schoolID, staffIDs)
	if err != nil {
		return nil, unavailable("payroll profiles", err)
	}
	out := make([]domain.StaffProfile, len(profiles))
	for i, p := range profiles {
		out[i] = domain.StaffProfile{
			ID: p.ID, FirstName: p.FirstName, LastName: p.LastName, EmployeeCode: p.EmployeeCode,
			Department: p.Department, Designation: p.Designation, BankAccountHolderName: p.BankAccountHolderName,
			BankAccountNumber: p.BankAccountNumber, BankName: p.BankName,
		}
	}
	return out, nil
}

func (d *MemberStaffDirectory) ApprovedLeaves(ctx context.Context, schoolID string, staffIDs []string, from time.Time, to time.Time, leaveType string) ([]domain.StaffLeave, error) {
	leaves, err := d.members.ApprovedLeaves(ctx, schoolID, staffIDs, from, to, leaveType)
	if err != nil {
		return nil, unavailable("approved leaves", err)
	}
	out := make([]domain.StaffLeave, len(leaves))
	for i, l := range leaves {
		out[i] = domain.StaffLeave{StaffID: l.StaffID, LeaveType: l.LeaveType, StartDate: l.StartDate, EndDate: l.EndDate}
	}
	return out, nil
}

func (d *MemberStaffDirectory) StaffIDByUser(ctx context.Context, schoolID string, userID string) (string, error) {
	staffID, err := d.members.PayrollStaffByUser(ctx, schoolID, userID)
	if err != nil {
		return "", unavailable("staff by user", err)
	}
	return staffID, nil
}
