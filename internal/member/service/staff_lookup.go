package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// StaffIDByUser returns the ID of the staff member of schoolID linked to the platform user userID,
// for other services' authorization checks (teacher scope, docs/arch/adr/004-teacher-scope.md). A
// user with no staff row, or whose employment has ended (TERMINATED), gets "" and no error: they
// hold no teaching grants. Any other failure is an error, so callers fail closed.
func (s *MemberService) StaffIDByUser(ctx context.Context, schoolID string, userID string) (string, error) {
	if schoolID == "" || userID == "" {
		return "", nil
	}
	staff, err := s.repo.GetStaffByUserID(ctx, schoolID, userID)
	if errors.Is(err, domain.ErrStaffNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve staff by user: %w", err)
	}
	if staff.SchoolID != schoolID || staff.Status == domain.StaffStatusTerminated {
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
