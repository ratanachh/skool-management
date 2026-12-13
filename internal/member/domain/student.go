package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrGuardianNotFound         = apperr.New("guardian profile not found")
	ErrInvalidGuardianName      = apperr.New("guardian first name and last name are required")
	ErrInvalidProgressionAction = apperr.New("invalid student progression action")
	ErrTargetPlacementRequired  = apperr.New("target academic year and class are required")
	ErrStudentNotActive         = apperr.New("this student has left the school and cannot be promoted, retained or withdrawn")
	ErrAlreadyPromoted          = apperr.New("this student has already been promoted for that academic year")
)

type StudentStatus string

const (
	StudentStatusEnrolled  StudentStatus = "ENROLLED"
	StudentStatusPromoted  StudentStatus = "PROMOTED"
	StudentStatusRetained  StudentStatus = "RETAINED"
	StudentStatusGraduated StudentStatus = "GRADUATED"
	StudentStatusSuspended StudentStatus = "SUSPENDED"
	StudentStatusWithdrawn StudentStatus = "WITHDRAWN"
)

// HasLeft reports whether the student has left the school (withdrawn or graduated): such a
// student is no longer promoted, retained or withdrawn.
func (s StudentStatus) HasLeft() bool {
	return s == StudentStatusWithdrawn || s == StudentStatusGraduated
}

type ProgressionAction string

const (
	ProgressionActionPromoted    ProgressionAction = "PROMOTED"
	ProgressionActionRetained    ProgressionAction = "RETAINED"
	ProgressionActionTransferred ProgressionAction = "TRANSFERRED"
	ProgressionActionGraduated   ProgressionAction = "GRADUATED"
)

// Student represents an enrolled pupil/student in the school
type Student struct {
	ID                    string        `json:"id"`
	SchoolID              string        `json:"school_id"`
	UserID                string        `json:"user_id,omitempty"`
	AdmissionNumber       string        `json:"admission_number"`
	AcademicYearID        string        `json:"academic_year_id,omitempty"`
	EnrollmentDate        *time.Time    `json:"enrollment_date,omitempty"`
	FirstName             string        `json:"first_name"`
	LastName              string        `json:"last_name"`
	Gender                string        `json:"gender"`
	DateOfBirth           *time.Time    `json:"date_of_birth,omitempty"`
	BloodGroup            string        `json:"blood_group,omitempty"`
	Nationality           string        `json:"nationality,omitempty"`
	NativeLanguage        string        `json:"native_language,omitempty"`
	PhotoURL              string        `json:"photo_url,omitempty"`
	ClassID               string        `json:"class_id,omitempty"`
	ClassName             string        `json:"class_name,omitempty"`
	SectionID             string        `json:"section_id,omitempty"`
	SectionName           string        `json:"section_name,omitempty"`
	RollNumber            int           `json:"roll_number,omitempty"`
	Address               string        `json:"address,omitempty"`
	MedicalNotes          string        `json:"medical_notes,omitempty"`
	PreviousSchool        string        `json:"previous_school,omitempty"`
	KYCDocuments          []KYCDocument `json:"kyc_documents,omitempty"`
	GuardianName          string        `json:"guardian_name,omitempty"`
	GuardianEmail         string        `json:"guardian_email,omitempty"`
	GuardianPhone         string        `json:"guardian_phone,omitempty"`
	GuardianRelation      string        `json:"guardian_relation,omitempty"`
	Guardians             []*Guardian   `json:"guardians,omitempty"`
	TransferCertificateNo string        `json:"transfer_certificate_no,omitempty"`
	WithdrawalReason      string        `json:"withdrawal_reason,omitempty"`
	WithdrawnAt           *time.Time    `json:"withdrawn_at,omitempty"`
	Status                StudentStatus `json:"status"`
	CreatedAt             time.Time     `json:"created_at"`
	UpdatedAt             time.Time     `json:"updated_at"`
}

func (s *Student) Validate() error {
	if strings.TrimSpace(s.FirstName) == "" || strings.TrimSpace(s.LastName) == "" || strings.TrimSpace(s.AdmissionNumber) == "" {
		return ErrInvalidStudentName
	}
	if s.Status == "" {
		s.Status = StudentStatusEnrolled
	}
	return nil
}

// Guardian represents a parent or legal guardian
type Guardian struct {
	ID               string    `json:"id"`
	SchoolID         string    `json:"school_id"`
	UserID           string    `json:"user_id,omitempty"`
	FirstName        string    `json:"first_name"`
	LastName         string    `json:"last_name"`
	Relationship     string    `json:"relationship"` // FATHER, MOTHER, LEGAL_GUARDIAN
	Email            string    `json:"email,omitempty"`
	Phone            string    `json:"phone,omitempty"`
	Occupation       string    `json:"occupation,omitempty"`
	Address          string    `json:"address,omitempty"`
	IsPrimary        bool      `json:"is_primary"`
	EmergencyContact bool      `json:"emergency_contact"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (g *Guardian) Validate() error {
	if strings.TrimSpace(g.FirstName) == "" || strings.TrimSpace(g.LastName) == "" {
		return ErrInvalidGuardianName
	}
	if g.Relationship == "" {
		g.Relationship = "LEGAL_GUARDIAN"
	}
	return nil
}

// StudentGuardian represents the junction mapping between student and guardian
type StudentGuardian struct {
	ID           string    `json:"id"`
	SchoolID     string    `json:"school_id"`
	StudentID    string    `json:"student_id"`
	GuardianID   string    `json:"guardian_id"`
	Relationship string    `json:"relationship"`
	IsPrimary    bool      `json:"is_primary"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// StudentProgression logs annual class promotion, grade retention, and academic transitions
type StudentProgression struct {
	ID                 string            `json:"id"`
	SchoolID           string            `json:"school_id"`
	StudentID          string            `json:"student_id"`
	StudentName        string            `json:"student_name,omitempty"`
	FromAcademicYearID string            `json:"from_academic_year_id,omitempty"`
	ToAcademicYearID   string            `json:"to_academic_year_id,omitempty"`
	FromClassID        string            `json:"from_class_id,omitempty"`
	FromClassName      string            `json:"from_class_name,omitempty"`
	ToClassID          string            `json:"to_class_id,omitempty"`
	ToClassName        string            `json:"to_class_name,omitempty"`
	FromSectionID      string            `json:"from_section_id,omitempty"`
	FromSectionName    string            `json:"from_section_name,omitempty"`
	ToSectionID        string            `json:"to_section_id,omitempty"`
	ToSectionName      string            `json:"to_section_name,omitempty"`
	Action             ProgressionAction `json:"action"`
	Notes              string            `json:"notes,omitempty"`
	ProcessedBy        string            `json:"processed_by,omitempty"`
	CreatedAt          time.Time         `json:"created_at"`
}
