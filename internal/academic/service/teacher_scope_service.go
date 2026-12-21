package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// StaffResolver resolves a verified platform user to their staff ID in a school
// (pkg/memberclient.Client.StaffByUser). "" with no error means the user has no staff row.
type StaffResolver interface {
	StaffByUser(ctx context.Context, schoolID string, userID string) (string, error)
}

// TeacherScopeService is the one place academic-service resolves a teacher's grants (ADR-004 §1,
// architecture I2-2.1). It serves the internal route assessment-service calls, the /me routes and
// the dashboard/timetable self check. There is no cache: every call reads the current data.
type TeacherScopeService struct {
	repo     domain.TeacherScopeRepository
	academic domain.AcademicRepository
	staff    StaffResolver
}

// NewTeacherScopeService builds the resolver. academic supplies class, section and subject names
// for the /me/scope view. With a nil staff resolver every lookup fails closed.
func NewTeacherScopeService(repo domain.TeacherScopeRepository, academic domain.AcademicRepository, staff StaffResolver) *TeacherScopeService {
	return &TeacherScopeService{repo: repo, academic: academic, staff: staff}
}

// StaffIDForUser returns the caller's staff ID in schoolID, or "" when they have none. A failed
// member-service call is domain.ErrTeacherScopeUnavailable, never "".
func (s *TeacherScopeService) StaffIDForUser(ctx context.Context, schoolID string, userID string) (string, error) {
	if schoolID == "" || userID == "" {
		return "", nil
	}
	if s == nil || s.staff == nil {
		return "", fmt.Errorf("%w: staff resolver is not configured", domain.ErrTeacherScopeUnavailable)
	}
	staffID, err := s.staff.StaffByUser(ctx, schoolID, userID)
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrTeacherScopeUnavailable, err)
	}
	return strings.TrimSpace(staffID), nil
}

// ResolveTeacherScope returns the grants of the platform user userID in schoolID. An unknown user,
// a user with no staff row and a teacher with nothing assigned all get an empty scope.
func (s *TeacherScopeService) ResolveTeacherScope(ctx context.Context, schoolID string, userID string) (*domain.TeacherScope, error) {
	staffID, err := s.StaffIDForUser(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	if staffID == "" {
		return domain.EmptyTeacherScope(""), nil
	}
	grants, err := s.repo.ListTeacherGrants(ctx, schoolID, staffID)
	if err != nil {
		return nil, fmt.Errorf("list teacher grants: %w", err)
	}
	sections, err := s.repo.ListSectionIDsByClass(ctx, schoolID, domain.ClassIDsOfGrants(grants))
	if err != nil {
		return nil, fmt.Errorf("list class sections: %w", err)
	}
	return domain.BuildTeacherScope(staffID, grants, sections), nil
}

// PeriodSlots returns who teaches periodID in the class section on date (YYYY-MM-DD), for
// assessment-service's PERIOD attendance check. When the timetable cannot decide, the error is a
// *domain.PeriodUndecidedError with the reason, never an empty slot list.
func (s *TeacherScopeService) PeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date string) (*domain.PeriodSlots, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("%w: teacher scope repository is not configured", domain.ErrTeacherScopeUnavailable)
	}
	day, err := time.Parse("2006-01-02", date)
	if err != nil || periodID == "" || classID == "" {
		return nil, domain.ErrPeriodSlotQuery
	}
	slots, err := s.repo.LookupPeriodSlots(ctx, schoolID, periodID, classID, sectionID, day)
	if err != nil {
		return nil, fmt.Errorf("look up period slots: %w", err)
	}
	if slots == nil {
		return nil, fmt.Errorf("look up period slots: empty answer")
	}
	if slots.Undecided != "" {
		return nil, &domain.PeriodUndecidedError{Reason: slots.Undecided}
	}
	return slots, nil
}

// AuthorizeTeacherRecord decides whether the caller may read teacherID's dashboard or timetable.
// SCHOOL_ADMIN may read any teacher of their school (the data reads stay school-scoped). A TEACHER
// may read only their own: another staff ID, or no staff row at all, is domain.ErrNotOwnTeacherRecord.
// Every other role is refused too (defence in depth behind the route guard).
func (s *TeacherScopeService) AuthorizeTeacherRecord(ctx context.Context, schoolID string, userID string, role rbac.Role, teacherID string) error {
	switch role {
	case rbac.RoleSchoolAdmin:
		return nil
	case rbac.RoleTeacher:
		staffID, err := s.StaffIDForUser(ctx, schoolID, userID)
		if err != nil {
			return err
		}
		if staffID == "" || staffID != teacherID {
			return domain.ErrNotOwnTeacherRecord
		}
		return nil
	default:
		return domain.ErrNotOwnTeacherRecord
	}
}

// MyScope expands the caller's grants into one entry per (class, section) with display names, for
// the teacher pickers (api contract, teacher scope). A whole-class grant is listed once per section of its
// class. Sorted by class name, section name, then subject name.
func (s *TeacherScopeService) MyScope(ctx context.Context, schoolID string, userID string) (*domain.TeacherScopeView, error) {
	scope, err := s.ResolveTeacherScope(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	view := &domain.TeacherScopeView{Classes: []domain.TeacherScopeClass{}}
	if len(scope.Grants) == 0 {
		return view, nil
	}

	classNames, err := s.classNames(ctx, schoolID)
	if err != nil {
		return nil, err
	}
	subjectNames, err := s.subjectNames(ctx, schoolID, scope.Grants)
	if err != nil {
		return nil, err
	}

	for _, classID := range domain.ClassIDsOfGrants(scope.Grants) {
		className, ok := classNames[classID]
		if !ok {
			continue // a grant on a class this school does not have grants nothing to show
		}
		sections, err := s.academic.ListSections(ctx, schoolID, classID)
		if err != nil {
			return nil, fmt.Errorf("list sections: %w", err)
		}
		type sectionRef struct{ id, name string }
		refs := make([]sectionRef, 0, len(sections))
		for _, sec := range sections {
			if sec.ClassID == classID {
				refs = append(refs, sectionRef{id: sec.ID, name: sec.Name})
			}
		}
		if len(refs) == 0 {
			refs = append(refs, sectionRef{}) // a class with no sections is taken as a whole
		}
		for _, ref := range refs {
			entry := domain.TeacherScopeClass{
				ClassID: classID, ClassName: className, SectionID: ref.id, SectionName: ref.name,
				Subjects: []domain.TeacherScopeSubject{},
			}
			seenSubject := make(map[string]struct{})
			for _, g := range scope.Grants {
				if g.ClassID != classID {
					continue
				}
				if g.Source == domain.GrantSourceHeadTeacher {
					if g.SectionID == ref.id && ref.id != "" {
						entry.IsHeadTeacher = true
					}
					continue
				}
				if g.SectionID != "" && g.SectionID != ref.id {
					continue
				}
				if _, dup := seenSubject[g.SubjectID]; dup {
					continue
				}
				seenSubject[g.SubjectID] = struct{}{}
				entry.Subjects = append(entry.Subjects, domain.TeacherScopeSubject{
					SubjectID: g.SubjectID, Name: subjectNames[g.SubjectID].Name, NameKm: subjectNames[g.SubjectID].NameKm,
				})
			}
			if !entry.IsHeadTeacher && len(entry.Subjects) == 0 {
				continue
			}
			sort.Slice(entry.Subjects, func(i int, j int) bool {
				if entry.Subjects[i].Name != entry.Subjects[j].Name {
					return entry.Subjects[i].Name < entry.Subjects[j].Name
				}
				return entry.Subjects[i].SubjectID < entry.Subjects[j].SubjectID
			})
			entry.CanTakePeriod = len(entry.Subjects) > 0
			entry.CanTakeDaily = entry.IsHeadTeacher || entry.CanTakePeriod
			view.Classes = append(view.Classes, entry)
		}
	}

	sort.SliceStable(view.Classes, func(i int, j int) bool {
		a, b := view.Classes[i], view.Classes[j]
		if a.ClassName != b.ClassName {
			return a.ClassName < b.ClassName
		}
		return a.SectionName < b.SectionName
	})
	return view, nil
}

func (s *TeacherScopeService) classNames(ctx context.Context, schoolID string) (map[string]string, error) {
	classes, err := s.academic.ListClasses(ctx, schoolID)
	if err != nil {
		return nil, fmt.Errorf("list classes: %w", err)
	}
	names := make(map[string]string, len(classes))
	for _, c := range classes {
		if c.SchoolID == schoolID {
			names[c.ID] = c.Name
		}
	}
	return names, nil
}

// subjectName is a subject's display names, in English and in Khmer ("" when none).
type subjectName struct {
	Name   string
	NameKm string
}

func (s *TeacherScopeService) subjectNames(ctx context.Context, schoolID string, grants []domain.TeacherGrant) (map[string]subjectName, error) {
	var ids []string
	seen := make(map[string]struct{})
	for _, g := range grants {
		if _, dup := seen[g.SubjectID]; g.SubjectID == "" || dup {
			continue
		}
		seen[g.SubjectID] = struct{}{}
		ids = append(ids, g.SubjectID)
	}
	names := make(map[string]subjectName, len(ids))
	if len(ids) == 0 {
		return names, nil
	}
	subjects, err := s.academic.ListSubjectsByIDs(ctx, schoolID, ids)
	if err != nil {
		return nil, fmt.Errorf("list subjects: %w", err)
	}
	for _, sub := range subjects {
		if sub.SchoolID == schoolID {
			names[sub.ID] = subjectName{Name: sub.Name, NameKm: sub.NameKm}
		}
	}
	return names, nil
}

// EmptyTeacherSchedule is the timetable of a teacher with no staff row: no slots.
func EmptyTeacherSchedule() *domain.TeacherSchedule {
	return &domain.TeacherSchedule{Slots: []*domain.TimetableSlot{}}
}

// EmptyTeacherDashboard is the dashboard of a teacher with no staff row: every count 0.
func EmptyTeacherDashboard(targetDate time.Time) *domain.TeacherDashboard {
	if targetDate.IsZero() {
		targetDate = time.Now()
	}
	return &domain.TeacherDashboard{
		Date:             targetDate.Format("2006-01-02"),
		DayOfWeek:        dayOfWeek(targetDate),
		TodayPeriods:     []domain.TeacherScheduleSlot{},
		SyllabusProgress: []domain.SyllabusSubjectProgress{},
	}
}

// FilterScheduleByDate keeps only the slots held on date's weekday (slots marked ALL stay).
func FilterScheduleByDate(schedule *domain.TeacherSchedule, date time.Time) *domain.TeacherSchedule {
	day := dayOfWeek(date)
	out := &domain.TeacherSchedule{TeacherID: schedule.TeacherID, Slots: []*domain.TimetableSlot{}}
	for _, slot := range schedule.Slots {
		// A row stored before days were normalised may be lower-case.
		if slotDay := domain.NormalizeDayOfWeek(slot.DayOfWeek); slotDay == day || slotDay == domain.DayAll {
			out.Slots = append(out.Slots, slot)
		}
	}
	out.TotalPeriods = len(out.Slots)
	return out
}

func dayOfWeek(t time.Time) domain.DayOfWeek {
	switch t.Weekday() {
	case time.Monday:
		return domain.DayMonday
	case time.Tuesday:
		return domain.DayTuesday
	case time.Wednesday:
		return domain.DayWednesday
	case time.Thursday:
		return domain.DayThursday
	case time.Friday:
		return domain.DayFriday
	case time.Saturday:
		return domain.DaySaturday
	default:
		return domain.DaySunday
	}
}
