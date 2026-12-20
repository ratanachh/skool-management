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
