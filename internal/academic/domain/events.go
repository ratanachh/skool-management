package domain

// Event type names published by academic-service. Framework-free, no eventbus/pgx imports, per
// the domain-purity rule. Naming convention: "academic.<entity>.<action>.v1"; the NATS subject is
// the same string prefixed with "skool." (see pkg/eventbus.Event.Subject).
const (
	EventAcademicYearCreated    = "academic.academic_year.created.v1"
	EventAcademicYearActivated  = "academic.academic_year.activated.v1"
	EventAcademicTermCreated    = "academic.academic_term.created.v1"
	EventAcademicYearUpdated    = "academic.academic_year.updated.v1"
	EventAcademicTermUpdated    = "academic.academic_term.updated.v1"
	EventSubjectUpdated         = "academic.subject.updated.v1"
	EventSubjectArchived        = "academic.subject.archived.v1"
	EventSubjectRestored        = "academic.subject.restored.v1"
	EventClassCreated           = "academic.class.created.v1"
	EventSectionCreated         = "academic.section.created.v1"
	EventSubjectCreated         = "academic.subject.created.v1"
	EventClassSubjectAssigned   = "academic.class_subject.assigned.v1"
	EventClassSubjectUnassigned = "academic.class_subject.unassigned.v1"
	EventPeriodCreated          = "academic.period.created.v1"
	EventPeriodUpdated          = "academic.period.updated.v1"
	EventPeriodDeleted          = "academic.period.deleted.v1"
	EventSlotAssigned           = "academic.slot.assigned.v1"
	EventSlotDeleted            = "academic.slot.deleted.v1"
	EventLessonPlanCreated      = "academic.lesson_plan.created.v1"
	EventLessonPlanUpdated      = "academic.lesson_plan.updated.v1"
	EventLessonPlanDeleted      = "academic.lesson_plan.deleted.v1"
	EventStudyMaterialCreated   = "academic.study_material.created.v1"
	EventStudyMaterialUpdated   = "academic.study_material.updated.v1"
	EventStudyMaterialDeleted   = "academic.study_material.deleted.v1"
)

// ActorUserID, on every payload of an academic structure write (year, term, subject, class, section,
// mapping, period, slot), is the user ID from the verified token of the user who made the change. It is
// an ID only, never a name or email, and is left out for a write no user made (demo seeding). The field
// is additive: a consumer that ignores it keeps working.

// AcademicYearChangedPayload backs EventAcademicYearCreated/Activated.
type AcademicYearChangedPayload struct {
	AcademicYearID string `json:"academic_year_id"`
	SchoolID       string `json:"school_id"`
	Name           string `json:"name,omitempty"`
	IsCurrent      bool   `json:"is_current"`
	ActorUserID    string `json:"actor_user_id,omitempty"`
}

// AcademicTermCreatedPayload backs EventAcademicTermCreated.
type AcademicTermCreatedPayload struct {
	AcademicTermID string `json:"academic_term_id"`
	SchoolID       string `json:"school_id"`
	AcademicYearID string `json:"academic_year_id"`
	Name           string `json:"name"`
	ActorUserID    string `json:"actor_user_id,omitempty"`
}

// AcademicYearUpdatedPayload backs EventAcademicYearUpdated: IDs only.
type AcademicYearUpdatedPayload struct {
	AcademicYearID string `json:"academic_year_id"`
	SchoolID       string `json:"school_id"`
	ActorUserID    string `json:"actor_user_id,omitempty"`
}

// AcademicTermUpdatedPayload backs EventAcademicTermUpdated: IDs only.
type AcademicTermUpdatedPayload struct {
	AcademicTermID string `json:"academic_term_id"`
	SchoolID       string `json:"school_id"`
	AcademicYearID string `json:"academic_year_id"`
	ActorUserID    string `json:"actor_user_id,omitempty"`
}

// SubjectUpdatedPayload backs EventSubjectUpdated, EventSubjectArchived and EventSubjectRestored: IDs only.
type SubjectUpdatedPayload struct {
	SubjectID   string `json:"subject_id"`
	SchoolID    string `json:"school_id"`
	ActorUserID string `json:"actor_user_id,omitempty"`
}

// ClassChangedPayload backs EventClassCreated.
type ClassChangedPayload struct {
	ClassID     string `json:"class_id"`
	SchoolID    string `json:"school_id"`
	Name        string `json:"name"`
	Code        string `json:"code,omitempty"`
	ActorUserID string `json:"actor_user_id,omitempty"`
}

// SectionChangedPayload backs EventSectionCreated.
type SectionChangedPayload struct {
	SectionID   string `json:"section_id"`
	SchoolID    string `json:"school_id"`
	ClassID     string `json:"class_id"`
	Name        string `json:"name"`
	ActorUserID string `json:"actor_user_id,omitempty"`
}

// SubjectChangedPayload backs EventSubjectCreated.
type SubjectChangedPayload struct {
	SubjectID   string `json:"subject_id"`
	SchoolID    string `json:"school_id"`
	Code        string `json:"code,omitempty"`
	Name        string `json:"name"`
	ActorUserID string `json:"actor_user_id,omitempty"`
}

// ClassSubjectMappingPayload backs EventClassSubjectAssigned/Unassigned.
type ClassSubjectMappingPayload struct {
	MappingID   string `json:"mapping_id"`
	SchoolID    string `json:"school_id"`
	ClassID     string `json:"class_id"`
	SubjectID   string `json:"subject_id,omitempty"`
	ActorUserID string `json:"actor_user_id,omitempty"`
}

// PeriodChangedPayload backs EventPeriodCreated/Updated/Deleted.
type PeriodChangedPayload struct {
	PeriodID    string `json:"period_id"`
	SchoolID    string `json:"school_id"`
	Name        string `json:"name,omitempty"`
	ActorUserID string `json:"actor_user_id,omitempty"`
}

// SlotChangedPayload backs EventSlotAssigned/Deleted.
type SlotChangedPayload struct {
	SlotID      string `json:"slot_id"`
	SchoolID    string `json:"school_id"`
	ClassID     string `json:"class_id,omitempty"`
	SubjectID   string `json:"subject_id,omitempty"`
	TeacherID   string `json:"teacher_id,omitempty"`
	ActorUserID string `json:"actor_user_id,omitempty"`
}

// LessonPlanChangedPayload backs EventLessonPlanCreated/Updated/Deleted.
type LessonPlanChangedPayload struct {
	LessonPlanID string `json:"lesson_plan_id"`
	SchoolID     string `json:"school_id"`
	TeacherID    string `json:"teacher_id,omitempty"`
	Status       string `json:"status,omitempty"`
}

// StudyMaterialChangedPayload backs EventStudyMaterialCreated/Updated/Deleted.
type StudyMaterialChangedPayload struct {
	StudyMaterialID string `json:"study_material_id"`
	SchoolID        string `json:"school_id"`
	TeacherID       string `json:"teacher_id,omitempty"`
	Title           string `json:"title,omitempty"`
}
