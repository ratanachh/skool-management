package domain

import (
	"context"
	"time"
)

// AcademicRepository defines data persistence operations for academic structures
type AcademicRepository interface {
	// LockParents checks that every record named in refs belongs to schoolID and that they agree with
	// each other, and keeps them unchanged until the transaction ends. Call it inside RunInTx, before
	// the insert. An unknown, malformed or other school's ID is that record's not-found error. A
	// subject names a new use of it, so an archived subject is ErrSubjectArchived.
	LockParents(ctx context.Context, schoolID string, refs ParentRefs) error
	// LockSchoolKey serializes the transactions of a school that lock the same key until each
	// commits or rolls back. Call it inside RunInTx, before a check and the write it guards.
	LockSchoolKey(ctx context.Context, schoolID string, key string) error

	// Academic Years
	CreateAcademicYear(ctx context.Context, year *AcademicYear) error
	GetAcademicYear(ctx context.Context, schoolID string, id string) (*AcademicYear, error)
	GetActiveAcademicYear(ctx context.Context, schoolID string) (*AcademicYear, error)
	ListAcademicYears(ctx context.Context, schoolID string) ([]*AcademicYear, error)
	// SetActiveAcademicYear makes yearID the school's only current year. An unknown or other school's
	// ID is ErrAcademicYearNotFound and changes nothing. Call it under the calendar lock.
	SetActiveAcademicYear(ctx context.Context, schoolID string, yearID string) error
	// ClearCurrentAcademicYear unsets the school's current year, if any, without touching its
	// updated_at. Call it under the calendar lock, before inserting a current year.
	ClearCurrentAcademicYear(ctx context.Context, schoolID string) error
	// UpdateAcademicYearDates sets the name and dates of one year of the school, and nothing else
	// (never is_current, the school or updated_at). An unknown or other school's ID is
	// ErrAcademicYearNotFound. Call it under the calendar lock.
	UpdateAcademicYearDates(ctx context.Context, schoolID string, id string, name string, start time.Time, end time.Time) error

	// Academic Terms
	CreateAcademicTerm(ctx context.Context, term *AcademicTerm) error
	GetAcademicTerm(ctx context.Context, schoolID string, id string) (*AcademicTerm, error)
	ListAcademicTerms(ctx context.Context, schoolID string, academicYearID string) ([]*AcademicTerm, error)
	// ListAcademicTermsByIDs returns the school's terms among ids; unknown ids and other schools'
	// terms are left out.
	ListAcademicTermsByIDs(ctx context.Context, schoolID string, ids []string) ([]*AcademicTerm, error)
	// ClearCurrentAcademicTerm unsets the current term of one year of the school, if any, without
	// touching its updated_at. Call it under the calendar lock, before inserting a current term.
	ClearCurrentAcademicTerm(ctx context.Context, schoolID string, academicYearID string) error
	// UpdateAcademicTermDates sets the name and dates of one term of the school, and nothing else
	// (never is_current, the school, its year, exam dates or updated_at). An unknown or other
	// school's ID is ErrAcademicTermNotFound. Call it under the calendar lock.
	UpdateAcademicTermDates(ctx context.Context, schoolID string, id string, name string, start time.Time, end time.Time) error

	// Classes
	CreateClass(ctx context.Context, class *GradeClass) error
	GetClass(ctx context.Context, schoolID string, id string) (*GradeClass, error)
	ListClasses(ctx context.Context, schoolID string) ([]*GradeClass, error)
	UpdateClass(ctx context.Context, class *GradeClass) error

	// Sections
	CreateSection(ctx context.Context, section *Section) error
	GetSection(ctx context.Context, schoolID string, id string) (*Section, error)
	ListSections(ctx context.Context, schoolID string, classID string) ([]*Section, error)
	UpdateSection(ctx context.Context, section *Section) error

	// Subjects Catalog
	CreateSubject(ctx context.Context, subject *Subject) error
	GetSubject(ctx context.Context, schoolID string, id string) (*Subject, error)
	// ListSubjects returns the school's subjects by code; archived ones only when includeArchived.
	ListSubjects(ctx context.Context, schoolID string, includeArchived bool) ([]*Subject, error)
	// ListSubjectsByIDs returns the school's subjects among ids; unknown ids and other schools'
	// subjects are left out.
	ListSubjectsByIDs(ctx context.Context, schoolID string, ids []string) ([]*Subject, error)
	// UpdateSubjectNames sets the code, name and Khmer name of one subject of the school and stamps
	// its updated_at, and nothing else. An unknown or other school's ID is ErrSubjectNotFound; a code
	// another subject of the school has is ErrDuplicateSubjectCode.
	UpdateSubjectNames(ctx context.Context, schoolID string, id string, code string, name string, nameKm string) error
	// SetSubjectArchived archives (archived) or restores one subject of the school and reports whether
	// its state changed: archiving an archived subject or restoring an active one changes nothing. An
	// unknown or other school's ID is ErrSubjectNotFound.
	SetSubjectArchived(ctx context.Context, schoolID string, id string, archived bool) (changed bool, err error)

	// Curriculum / Class-Subject Mappings
	CreateClassSubjectMapping(ctx context.Context, mapping *ClassSubjectMapping) error
	ListClassSubjectMappings(ctx context.Context, schoolID string, classID string, sectionID string) ([]*ClassSubjectMapping, error)
	DeleteMapping(ctx context.Context, schoolID string, id string) error

	// Timetable & Scheduling Periods
	CreatePeriod(ctx context.Context, period *TimetablePeriod) error
	GetPeriod(ctx context.Context, schoolID string, id string) (*TimetablePeriod, error)
	ListPeriods(ctx context.Context, schoolID string, dayOfWeek string) ([]*TimetablePeriod, error)
	UpdatePeriod(ctx context.Context, period *TimetablePeriod) error
	DeletePeriod(ctx context.Context, schoolID string, id string) error

	// Timetable Slots & Conflict Resolution
	CreateSlot(ctx context.Context, slot *TimetableSlot) error
	GetSlot(ctx context.Context, schoolID string, id string) (*TimetableSlot, error)
	ListSlots(ctx context.Context, schoolID string, classID string, sectionID string, teacherID string, dayOfWeek string) ([]*TimetableSlot, error)
	// ListSlotsByPeriod lists the slots of the school booked in one period.
	ListSlotsByPeriod(ctx context.Context, schoolID string, periodID string) ([]*TimetableSlot, error)
	DeleteSlot(ctx context.Context, schoolID string, id string) error
	CheckSlotConflict(ctx context.Context, schoolID string, academicYearID string, academicTermID string, dayOfWeek string, periodID string, teacherID string, roomNumber string, classID string, sectionID string, excludeSlotID string) (*SlotConflict, error)

	// Lesson Plans & Curriculum Tracking
	CreateLessonPlan(ctx context.Context, plan *LessonPlan) error
	GetLessonPlan(ctx context.Context, schoolID string, id string) (*LessonPlan, error)
	ListLessonPlans(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*LessonPlan, error)
	UpdateLessonPlan(ctx context.Context, plan *LessonPlan) error
	DeleteLessonPlan(ctx context.Context, schoolID string, id string) error

	// Study Materials & Digital Content
	CreateStudyMaterial(ctx context.Context, material *StudyMaterial) error
	GetStudyMaterial(ctx context.Context, schoolID string, id string) (*StudyMaterial, error)
	ListStudyMaterials(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*StudyMaterial, error)
	// GetVisibleStudyMaterial and ListVisibleStudyMaterials return only what students and parents may
	// see (StudyMaterial.VisibleToLearners at the database's current time) in the given classes (see
	// LearnerClass), filtered in SQL.
	GetVisibleStudyMaterial(ctx context.Context, schoolID string, id string, classes []LearnerClass) (*StudyMaterial, error)
	ListVisibleStudyMaterials(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, classes []LearnerClass) ([]*StudyMaterial, error)
	UpdateStudyMaterial(ctx context.Context, material *StudyMaterial) error
	DeleteStudyMaterial(ctx context.Context, schoolID string, id string) error
	IncrementMaterialDownloadCount(ctx context.Context, schoolID string, id string) error
}
