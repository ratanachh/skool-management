package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/ratanachh/skool-management/internal/member/domain"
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
