package service

import (
	"context"
	"fmt"
	"time"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

// StaffDirectory reads the staff records payroll pays, which member-service owns (ADR-007). The
// school is always the caller's own. Any failure to answer is domain.ErrStaffDirectoryUnavailable,
// so a payroll write that needs staff data fails closed.
type StaffDirectory interface {
	// PayrollProfiles returns the profiles of the school's staff among staffIDs, whatever their
	// status, or of every ACTIVE staff member when staffIDs is empty. Unknown IDs and IDs of another
	// school are left out.
	PayrollProfiles(ctx context.Context, schoolID string, staffIDs []string) ([]domain.StaffProfile, error)
	// ApprovedLeaves returns the APPROVED leaves of leaveType of the school's staff among staffIDs
	// (not empty) that overlap from..to.
	ApprovedLeaves(ctx context.Context, schoolID string, staffIDs []string, from time.Time, to time.Time, leaveType string) ([]domain.StaffLeave, error)
	// StaffIDByUser returns the staff ID of the school's staff member linked to the platform user
	// userID, whatever their status (a TERMINATED one still reads their own payslips), or "" when
	// there is none.
	StaffIDByUser(ctx context.Context, schoolID string, userID string) (string, error)
}

// staffProfile returns the profile of one staff member of the school, or domain.ErrStaffNotFound.
func staffProfile(ctx context.Context, staff StaffDirectory, schoolID string, staffID string) (*domain.StaffProfile, error) {
	if staffID == "" {
		// An empty list asks for every active staff member; no ID names nobody.
		return nil, domain.ErrStaffNotFound
	}
	profiles, err := staff.PayrollProfiles(ctx, schoolID, []string{staffID})
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		if profiles[i].ID == staffID {
			return &profiles[i], nil
		}
	}
	return nil, domain.ErrStaffNotFound
}

// staffIDOfUser returns the staff ID linked to the verified user userID, or domain.ErrStaffNotFound.
func staffIDOfUser(ctx context.Context, staff StaffDirectory, schoolID string, userID string) (string, error) {
	if userID == "" {
		return "", domain.ErrStaffNotFound
	}
	staffID, err := staff.StaffIDByUser(ctx, schoolID, userID)
	if err != nil {
		return "", fmt.Errorf("resolve the caller's staff record: %w", err)
	}
	if staffID == "" {
		return "", domain.ErrStaffNotFound
	}
	return staffID, nil
}
