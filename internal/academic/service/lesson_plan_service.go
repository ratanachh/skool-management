package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// -------------------------------------------------------------
// Who may see and change lesson plans and study materials
// -------------------------------------------------------------

// Caller is the verified user and role of a request, read from the token by the handler.
type Caller struct {
	UserID string
	Role   rbac.Role
}

type accessKind int

const (
	// accessAll: a school admin, who sees and changes every record of their school.
	accessAll accessKind = iota
	// accessOwn: a teacher, who sees and changes only the records they own (teacher_id = staffID).
	accessOwn
	// accessLearner: everyone else (students, parents), who see only visible study materials.
	accessLearner
)

type access struct {
	kind    accessKind
	staffID string // the teacher's staff ID; "" for a teacher with no staff row, who owns nothing
}

// owns reports whether the caller may see and change a record owned by teacherID.
func (a access) owns(teacherID string) bool {
	switch a.kind {
	case accessAll:
		return true
	case accessOwn:
		return a.staffID != "" && a.staffID == teacherID
	default:
		return false
	}
}

func isSchoolAdmin(role rbac.Role) bool {
	return role == rbac.RoleSchoolAdmin || role == rbac.RoleSuperAdmin
}

// accessOf decides how far the caller reaches. A teacher's staff ID comes from TeacherScopeService;
// when it cannot be resolved the request fails closed.
func (s *AcademicService) accessOf(ctx context.Context, schoolID string, caller Caller) (access, error) {
	switch {
	case isSchoolAdmin(caller.Role):
		return access{kind: accessAll}, nil
	case caller.Role == rbac.RoleTeacher:
		if s.scope == nil {
			return access{}, fmt.Errorf("%w: teacher scope is not configured", domain.ErrTeacherScopeUnavailable)
		}
		staffID, err := s.scope.StaffIDForUser(ctx, schoolID, caller.UserID)
		if err != nil {
			return access{}, err
		}
		return access{kind: accessOwn, staffID: staffID}, nil
	default:
		return access{kind: accessLearner}, nil
	}
}

// authorFor checks who a new lesson plan or study material is written for. A school admin may name
// any teacher of the school. A teacher writes only for themself: an empty teacherID is taken as
// their own staff ID and any other is refused; the class section and subject must be one
// TeacherScopeService grants them. It returns the teacher ID to store and, for a teacher, their
// staff ID (empty for an admin).
func (s *AcademicService) authorFor(ctx context.Context, schoolID string, caller Caller, teacherID string, classID string, sectionID string, subjectID string) (string, string, error) {
	if isSchoolAdmin(caller.Role) {
		return teacherID, "", nil
	}
	if caller.Role != rbac.RoleTeacher {
		return "", "", domain.ErrNotLessonAuthor
	}
	if s.scope == nil {
		return "", "", fmt.Errorf("%w: teacher scope is not configured", domain.ErrTeacherScopeUnavailable)
	}
	scope, err := s.scope.ResolveTeacherScope(ctx, schoolID, caller.UserID)
	if err != nil {
		return "", "", err
	}
	if scope.StaffID == "" || (teacherID != "" && teacherID != scope.StaffID) {
		return "", "", domain.ErrNotLessonAuthor
	}
	if !scope.CanTeach(classID, sectionID, subjectID) {
		return "", "", domain.ErrNotLessonAuthor
	}
	return scope.StaffID, scope.StaffID, nil
}

// -------------------------------------------------------------
// Lesson Plans & Curriculum Tracking
// -------------------------------------------------------------

func (s *AcademicService) CreateLessonPlan(ctx context.Context, schoolID string, caller Caller, dto CreateLessonPlanDTO) (*domain.LessonPlan, error) {
	teacherID, _, err := s.authorFor(ctx, schoolID, caller, dto.TeacherID, dto.ClassID, dto.SectionID, dto.SubjectID)
	if err != nil {
		return nil, err
	}
	dto.TeacherID = teacherID
	if dto.DurationPeriods <= 0 {
		dto.DurationPeriods = 1
	}

	plan := &domain.LessonPlan{
		ID:                   uuid.New().String(),
		SchoolID:             schoolID,
		TeacherID:            dto.TeacherID,
		AcademicYearID:       dto.AcademicYearID,
		ClassID:              dto.ClassID,
		SectionID:            dto.SectionID,
		SubjectID:            dto.SubjectID,
		Title:                dto.Title,
		UnitChapter:          dto.UnitChapter,
		Topic:                dto.Topic,
		LearningObjectives:   dto.LearningObjectives,
		PlannedActivities:    dto.PlannedActivities,
		ResourcesNeeded:      dto.ResourcesNeeded,
		DurationPeriods:      dto.DurationPeriods,
		TargetDate:           dto.TargetDate,
		Status:               domain.LessonPlanStatusPlanned,
		CompletionPercentage: 0,
		CreatedAt:            time.Now(),
		UpdatedAt:            time.Now(),
	}

	if err := plan.Validate(); err != nil {
		return nil, err
	}

	if err := s.checkStaff(ctx, schoolID, plan.TeacherID); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{
			AcademicYearID: plan.AcademicYearID, ClassID: plan.ClassID, SectionID: plan.SectionID, SubjectID: plan.SubjectID,
		}); err != nil {
			return err
		}
		if err := txRepo.CreateLessonPlan(ctx, plan); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventLessonPlanCreated, schoolID, domain.LessonPlanChangedPayload{
			LessonPlanID: plan.ID, SchoolID: schoolID, TeacherID: plan.TeacherID, Status: string(plan.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetLessonPlan(ctx, schoolID, plan.ID)
}

// GetLessonPlan returns the plan if the caller may see it. Another teacher's plan is
// domain.ErrLessonPlanNotFound, so its existence is not revealed.
func (s *AcademicService) GetLessonPlan(ctx context.Context, schoolID string, caller Caller, id string) (*domain.LessonPlan, error) {
	return s.ownedLessonPlan(ctx, schoolID, caller, id)
}

// ownedLessonPlan loads the plan and checks the caller owns it (a school admin owns every plan).
func (s *AcademicService) ownedLessonPlan(ctx context.Context, schoolID string, caller Caller, id string) (*domain.LessonPlan, error) {
	acc, err := s.accessOf(ctx, schoolID, caller)
	if err != nil {
		return nil, err
	}
	if acc.kind == accessLearner {
		return nil, domain.ErrLessonPlanNotFound
	}
	plan, err := s.repo.GetLessonPlan(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	if !acc.owns(plan.TeacherID) {
		return nil, domain.ErrLessonPlanNotFound
	}
	return plan, nil
}

// ListLessonPlans lists the school's plans for a school admin and only their own for a teacher: a
// teacher's teacherID filter is replaced by their own staff ID.
func (s *AcademicService) ListLessonPlans(ctx context.Context, schoolID string, caller Caller, teacherID string, classID string, subjectID string, status string) ([]*domain.LessonPlan, error) {
	acc, err := s.accessOf(ctx, schoolID, caller)
	if err != nil {
		return nil, err
	}
	switch acc.kind {
	case accessAll:
	case accessOwn:
		if acc.staffID == "" {
			return []*domain.LessonPlan{}, nil
		}
		teacherID = acc.staffID
	default:
		return []*domain.LessonPlan{}, nil
	}
	return s.repo.ListLessonPlans(ctx, schoolID, teacherID, classID, subjectID, status)
}

func (s *AcademicService) UpdateLessonPlan(ctx context.Context, schoolID string, caller Caller, id string, dto UpdateLessonPlanDTO) (*domain.LessonPlan, error) {
	existing, err := s.ownedLessonPlan(ctx, schoolID, caller, id)
	if err != nil {
		return nil, err
	}

	if dto.Title != "" {
		existing.Title = dto.Title
	}
	if dto.UnitChapter != "" {
		existing.UnitChapter = dto.UnitChapter
	}
	if dto.Topic != "" {
		existing.Topic = dto.Topic
	}
	if dto.LearningObjectives != "" {
		existing.LearningObjectives = dto.LearningObjectives
	}
	if dto.PlannedActivities != "" {
		existing.PlannedActivities = dto.PlannedActivities
	}
	if dto.ResourcesNeeded != "" {
		existing.ResourcesNeeded = dto.ResourcesNeeded
	}
	if dto.DurationPeriods > 0 {
		existing.DurationPeriods = dto.DurationPeriods
	}
	if dto.TargetDate != nil {
		existing.TargetDate = dto.TargetDate
	}
	if dto.CompletedDate != nil {
		existing.CompletedDate = dto.CompletedDate
	}
	if dto.Status != "" {
		existing.Status = dto.Status
	}
	if dto.CompletionPercentage != nil {
		existing.CompletionPercentage = *dto.CompletionPercentage
		if existing.CompletionPercentage == 100 && existing.Status != domain.LessonPlanStatusCompleted {
			existing.Status = domain.LessonPlanStatusCompleted
			now := time.Now()
			existing.CompletedDate = &now
		}
	}
	existing.UpdatedAt = time.Now()

	if err := existing.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateLessonPlan(ctx, existing); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventLessonPlanUpdated, schoolID, domain.LessonPlanChangedPayload{
			LessonPlanID: existing.ID, SchoolID: schoolID, TeacherID: existing.TeacherID, Status: string(existing.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetLessonPlan(ctx, schoolID, id)
}

func (s *AcademicService) DeleteLessonPlan(ctx context.Context, schoolID string, caller Caller, id string) error {
	if _, err := s.ownedLessonPlan(ctx, schoolID, caller, id); err != nil {
		return err
	}
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteLessonPlan(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventLessonPlanDeleted, schoolID, domain.LessonPlanChangedPayload{
			LessonPlanID: id, SchoolID: schoolID,
		})
	})
}
