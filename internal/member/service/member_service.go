package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// TxRunner is satisfied by *infrastructure.PostgresMemberRepository.RunInTx. Declared here, not
// in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay framework-free.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

type MemberService struct {
	repo   domain.MemberRepository
	txs    TxRunner
	outbox OutboxAppender
	source string
	scope  TeacherScopeSource
}

// NewMemberService builds the service. Without WithTeacherScope, teacher reads of student data
// fail closed (domain.ErrTeacherScopeUnavailable).
func NewMemberService(repo domain.MemberRepository, txs TxRunner, outboxStore OutboxAppender, opts ...Option) *MemberService {
	s := &MemberService{
		repo:   repo,
		txs:    txs,
		outbox: outboxStore,
		source: "member-service",
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// publish builds an event and appends it to the outbox within tx — the standard tail call for
// every mutating method below.
func (s *MemberService) publish(ctx context.Context, tx pgx.Tx, eventType string, schoolID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, schoolID, s.source, payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return s.outbox.Append(ctx, tx, evt)
}

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

type CreateStaffDTO struct {
	FirstName         string                   `json:"first_name"`
	LastName          string                   `json:"last_name"`
	Email             string                   `json:"email"`
	Phone             string                   `json:"phone,omitempty"`
	Gender            string                   `json:"gender,omitempty"`
	DateOfBirth       *time.Time               `json:"date_of_birth,omitempty"`
	BloodGroup        string                   `json:"blood_group,omitempty"`
	Department        string                   `json:"department,omitempty"`
	Designation       string                   `json:"designation,omitempty"`
	Role              domain.StaffRole         `json:"role,omitempty"`
	JoiningDate       *time.Time               `json:"joining_date,omitempty"`
	Qualification     string                   `json:"qualification,omitempty"`
	EmergencyContact  *domain.EmergencyContact `json:"emergency_contact,omitempty"`
	SubjectIDs        []string                 `json:"subject_ids,omitempty"`
	HomeroomSectionID string                   `json:"homeroom_section_id,omitempty"`
}

type UpdateStaffDTO struct {
	UserID            string                   `json:"user_id,omitempty"`
	FirstName         string                   `json:"first_name,omitempty"`
	LastName          string                   `json:"last_name,omitempty"`
	Email             string                   `json:"email,omitempty"`
	Phone             string                   `json:"phone,omitempty"`
	Gender            string                   `json:"gender,omitempty"`
	DateOfBirth       *time.Time               `json:"date_of_birth,omitempty"`
	BloodGroup        string                   `json:"blood_group,omitempty"`
	Department        string                   `json:"department,omitempty"`
	Designation       string                   `json:"designation,omitempty"`
	Role              domain.StaffRole         `json:"role,omitempty"`
	Qualification     string                   `json:"qualification,omitempty"`
	EmergencyContact  *domain.EmergencyContact `json:"emergency_contact,omitempty"`
	KYCDocuments      []domain.KYCDocument     `json:"kyc_documents,omitempty"`
	Status            domain.StaffStatus       `json:"status,omitempty"`
	SubjectIDs        []string                 `json:"subject_ids,omitempty"`
	HomeroomSectionID string                   `json:"homeroom_section_id,omitempty"`
}

type ApplyLeaveDTO struct {
	LeaveType domain.LeaveType `json:"leave_type"`
	StartDate time.Time        `json:"start_date"`
	EndDate   time.Time        `json:"end_date"`
	TotalDays int              `json:"total_days"`
	Reason    string           `json:"reason"`
}

type ReviewLeaveDTO struct {
	Status domain.LeaveStatus `json:"status"` // APPROVED or REJECTED
	// ApprovedBy is the caller (middleware.UserID), set by the handler; never read from the body.
	ApprovedBy      string `json:"-"`
	RejectionReason string `json:"rejection_reason,omitempty"`
}

type CreateReviewDTO struct {
	ReviewDate time.Time `json:"review_date"`
	Rating     int       `json:"rating"` // 1 - 5
	// ReviewerID is the caller (middleware.UserID), set by the handler; never read from the body.
	ReviewerID string `json:"-"`
	// ReviewerName is the caller's staff name, filled in by the service.
	ReviewerName string `json:"-"`
	Comments     string `json:"comments,omitempty"`
	Goals        string `json:"goals,omitempty"`
}

type CreateGuardianDTO struct {
	FirstName        string `json:"first_name"`
	LastName         string `json:"last_name"`
	Relationship     string `json:"relationship"` // FATHER, MOTHER, LEGAL_GUARDIAN
	Email            string `json:"email,omitempty"`
	Phone            string `json:"phone,omitempty"`
	Occupation       string `json:"occupation,omitempty"`
	Address          string `json:"address,omitempty"`
	IsPrimary        bool   `json:"is_primary"`
	EmergencyContact bool   `json:"emergency_contact"`
}

type LinkGuardianDTO struct {
	GuardianID   string `json:"guardian_id"`
	Relationship string `json:"relationship"`
	IsPrimary    bool   `json:"is_primary"`
}

type AdmitStudentDTO struct {
	AdmissionNumber  string               `json:"admission_number,omitempty"`
	AcademicYearID   string               `json:"academic_year_id,omitempty"`
	EnrollmentDate   *time.Time           `json:"enrollment_date,omitempty"`
	FirstName        string               `json:"first_name"`
	LastName         string               `json:"last_name"`
	Gender           string               `json:"gender"`
	DateOfBirth      *time.Time           `json:"date_of_birth,omitempty"`
	BloodGroup       string               `json:"blood_group,omitempty"`
	Nationality      string               `json:"nationality,omitempty"`
	NativeLanguage   string               `json:"native_language,omitempty"`
	PhotoURL         string               `json:"photo_url,omitempty"`
	ClassID          string               `json:"class_id,omitempty"`
	SectionID        string               `json:"section_id,omitempty"`
	RollNumber       int                  `json:"roll_number,omitempty"`
	Address          string               `json:"address,omitempty"`
	MedicalNotes     string               `json:"medical_notes,omitempty"`
	PreviousSchool   string               `json:"previous_school,omitempty"`
	KYCDocuments     []domain.KYCDocument `json:"kyc_documents,omitempty"`
	GuardianName     string               `json:"guardian_name,omitempty"`
	GuardianEmail    string               `json:"guardian_email,omitempty"`
	GuardianPhone    string               `json:"guardian_phone,omitempty"`
	GuardianRelation string               `json:"guardian_relation,omitempty"`
	Guardians        []CreateGuardianDTO  `json:"guardians,omitempty"`
}

type UpdateStudentDTO struct {
	AcademicYearID        string               `json:"academic_year_id,omitempty"`
	EnrollmentDate        *time.Time           `json:"enrollment_date,omitempty"`
	FirstName             string               `json:"first_name,omitempty"`
	LastName              string               `json:"last_name,omitempty"`
	Gender                string               `json:"gender,omitempty"`
	DateOfBirth           *time.Time           `json:"date_of_birth,omitempty"`
	BloodGroup            string               `json:"blood_group,omitempty"`
	Nationality           string               `json:"nationality,omitempty"`
	NativeLanguage        string               `json:"native_language,omitempty"`
	PhotoURL              string               `json:"photo_url,omitempty"`
	ClassID               string               `json:"class_id,omitempty"`
	SectionID             string               `json:"section_id,omitempty"`
	RollNumber            int                  `json:"roll_number,omitempty"`
	Address               string               `json:"address,omitempty"`
	MedicalNotes          string               `json:"medical_notes,omitempty"`
	PreviousSchool        string               `json:"previous_school,omitempty"`
	KYCDocuments          []domain.KYCDocument `json:"kyc_documents,omitempty"`
	GuardianName          string               `json:"guardian_name,omitempty"`
	GuardianEmail         string               `json:"guardian_email,omitempty"`
	GuardianPhone         string               `json:"guardian_phone,omitempty"`
	GuardianRelation      string               `json:"guardian_relation,omitempty"`
	TransferCertificateNo string               `json:"transfer_certificate_no,omitempty"`
	WithdrawalReason      string               `json:"withdrawal_reason,omitempty"`
	Status                domain.StudentStatus `json:"status,omitempty"`
}

type PromoteStudentDTO struct {
	TargetAcademicYearID string `json:"target_academic_year_id"`
	TargetClassID        string `json:"target_class_id"`
	TargetSectionID      string `json:"target_section_id,omitempty"`
	Notes                string `json:"notes,omitempty"`
	ProcessedBy          string `json:"-"` // the caller, set by the handler
}

type BatchPromoteDTO struct {
	SourceAcademicYearID string   `json:"source_academic_year_id,omitempty"`
	SourceClassID        string   `json:"source_class_id"`
	SourceSectionID      string   `json:"source_section_id,omitempty"`
	TargetAcademicYearID string   `json:"target_academic_year_id"`
	TargetClassID        string   `json:"target_class_id"`
	TargetSectionID      string   `json:"target_section_id,omitempty"`
	StudentIDs           []string `json:"student_ids,omitempty"` // Optional specific list or all students in source class/sec
	Notes                string   `json:"notes,omitempty"`
	ProcessedBy          string   `json:"-"` // the caller, set by the handler
}

type RetainStudentDTO struct {
	AcademicYearID string `json:"academic_year_id"`
	ClassID        string `json:"class_id"`
	SectionID      string `json:"section_id,omitempty"`
	Reason         string `json:"reason,omitempty"`
	ProcessedBy    string `json:"-"` // the caller, set by the handler
}

type WithdrawStudentDTO struct {
	TransferCertNumber string `json:"transfer_cert_number"`
	Reason             string `json:"reason"`
	ProcessedBy        string `json:"-"` // the caller, set by the handler
}

// -------------------------------------------------------------
// Seed Synchronization for Demo Tenants
// -------------------------------------------------------------

// SyncInitialStaffAndStudents is a demo-seed helper, not a user-triggered lifecycle action — it
// intentionally does not publish events (it would spam the bus with seed noise on every
// empty-tenant boot), and writes directly through s.repo rather than s.txs.
//
// userIDs maps the email of each demo login of schoolID to its user ID in the identity provider.
// A seeded staff member whose email matches one, ignoring case, is linked to that login, so the
// login resolves to the staff row; a staff member already linked keeps their user ID. Running it
// again changes nothing.
func (s *MemberService) SyncInitialStaffAndStudents(ctx context.Context, schoolID string, userIDs map[string]string) error {
	if schoolID == "" {
		schoolID = "tenant-greenwood-uuid-001"
	}

	existing, err := s.repo.ListStaff(ctx, schoolID, "", "", "", "")
	if err == nil && len(existing) > 0 {
		return s.linkSeededStaff(ctx, existing, userIDs)
	}

	joining := time.Date(2023, 8, 15, 0, 0, 0, 0, time.UTC)
	dob := time.Date(1985, 4, 12, 0, 0, 0, 0, time.UTC)

	_ = s.repo.CreateStaff(ctx, &domain.StaffMember{
		ID:            "staff-sarah",
		SchoolID:      schoolID,
		EmployeeCode:  "EMP-2023-001",
		FirstName:     "Sarah",
		LastName:      "Jenkins",
		Email:         "sarah.jenkins@greenwood.edu",
		Phone:         "+1-555-0101",
		Gender:        "FEMALE",
		DateOfBirth:   &dob,
		BloodGroup:    "O+",
		Department:    "Mathematics",
		Designation:   "Head of Mathematics",
		Role:          domain.StaffRoleTeacher,
		JoiningDate:   &joining,
		Qualification: "M.Sc. Pure Mathematics, Oxford",
		EmergencyContact: &domain.EmergencyContact{
			Name:         "Robert Jenkins",
			Relationship: "Spouse",
			Phone:        "+1-555-0999",
		},
		Status:     domain.StaffStatusActive,
		SubjectIDs: []string{"MATH-101", "MATH-102"},
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	})

	_ = s.repo.CreateStaff(ctx, &domain.StaffMember{
		ID:            "staff-marcus",
		SchoolID:      schoolID,
		EmployeeCode:  "EMP-2022-002",
		FirstName:     "Marcus",
		LastName:      "Vance",
		Email:         "marcus.vance@greenwood.edu",
		Phone:         "+1-555-0102",
		Gender:        "MALE",
		Department:    "Administration",
		Designation:   "Vice Principal",
		Role:          domain.StaffRoleAdmin,
		Status:        domain.StaffStatusActive,
		Qualification: "M.Ed. Educational Leadership, Harvard",
		CreatedAt:     time.Now(),
		UpdatedAt:     time.Now(),
	})

	stdDob1 := time.Date(2010, 5, 14, 0, 0, 0, 0, time.UTC)
	_ = s.repo.CreateStudent(ctx, &domain.Student{
		ID:              "std-alex",
		SchoolID:        schoolID,
		AdmissionNumber: "ADM-2026-001",
		FirstName:       "Alex",
		LastName:        "Morgan",
		Gender:          "MALE",
		DateOfBirth:     &stdDob1,
		ClassID:         "cls-g10",
		SectionID:       "sec-10a",
		RollNumber:      1,
		GuardianName:    "Robert Morgan",
		GuardianEmail:   "robert.morgan@gmail.com",
		GuardianPhone:   "+1-555-0192",
		Status:          domain.StudentStatusEnrolled,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	})

	seeded, err := s.repo.ListStaff(ctx, schoolID, "", "", "", "")
	if err != nil {
		return fmt.Errorf("list the seeded staff: %w", err)
	}
	return s.linkSeededStaff(ctx, seeded, userIDs)
}

// linkSeededStaff sets the user ID of each staff member without one whose email is a key of
// userIDs, compared without case or surrounding spaces. The caller passes one school's staff and
// that school's logins only.
func (s *MemberService) linkSeededStaff(ctx context.Context, staff []*domain.StaffMember, userIDs map[string]string) error {
	byEmail := make(map[string]string, len(userIDs))
	for email, userID := range userIDs {
		byEmail[strings.ToLower(strings.TrimSpace(email))] = userID
	}
	for _, member := range staff {
		userID := byEmail[strings.ToLower(strings.TrimSpace(member.Email))]
		if member.UserID != "" || userID == "" {
			continue
		}
		member.UserID = userID
		member.UpdatedAt = time.Now()
		if err := s.repo.UpdateStaff(ctx, member); err != nil {
			return fmt.Errorf("link staff %s to their login: %w", member.ID, err)
		}
	}
	return nil
}
