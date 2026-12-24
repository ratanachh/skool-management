package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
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

// maxTxAttempts bounds how often runInTxRetrying runs a transaction the database aborted as a
// concurrent conflict (domain.ErrConcurrentRequest).
const maxTxAttempts = 3

// runInTxRetrying runs fn in a transaction and runs it again, up to maxTxAttempts in all, while
// the database aborts it as a concurrent conflict. fn must be safe to run more than once: each run
// starts from a rolled-back transaction. Once the attempts are spent the error still matches
// domain.ErrConcurrentRequest, whose message is the only one a client sees.
func (s *MemberService) runInTxRetrying(ctx context.Context, fn func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error) error {
	var err error
	for attempt := 1; attempt <= maxTxAttempts; attempt++ {
		err = s.txs.RunInTx(ctx, fn)
		if !errors.Is(err, domain.ErrConcurrentRequest) {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("transaction retry stopped: %w", ctxErr)
		}
	}
	return fmt.Errorf("transaction failed after %d attempts: %w", maxTxAttempts, err)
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

// UpdateGuardianDTO is the full set of a guardian's editable details; a parent account linked to
// the guardian is not one of them.
type UpdateGuardianDTO struct {
	FirstName        string `json:"first_name"`
	LastName         string `json:"last_name"`
	Relationship     string `json:"relationship"` // FATHER, MOTHER, LEGAL_GUARDIAN
	Email            string `json:"email,omitempty"`
	Phone            string `json:"phone,omitempty"`
	Occupation       string `json:"occupation,omitempty"`
	Address          string `json:"address,omitempty"`
	EmergencyContact bool   `json:"emergency_contact"`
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
// login resolves to the staff row; a staff member already linked keeps their user ID. The seeded
// student and their seeded guardian are linked to the demo student and parent logins the same way
// (see linkSeededFamily). placement is the academic seed's class and section the seeded student is
// enrolled in. Running it again changes nothing.
func (s *MemberService) SyncInitialStaffAndStudents(ctx context.Context, schoolID string, userIDs map[string]string, placement SeedPlacement) error {
	if schoolID == "" {
		schoolID = "tenant-greenwood-uuid-001"
	}

	existing, err := s.repo.ListStaff(ctx, schoolID, "", "", "", "")
	if err == nil && len(existing) > 0 {
		if err := s.linkSeededStaff(ctx, existing, userIDs); err != nil {
			return err
		}
		return s.linkSeededFamily(ctx, schoolID, userIDs, placement)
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
		ID:              seededStudentID,
		SchoolID:        schoolID,
		AdmissionNumber: "ADM-2026-001",
		FirstName:       "Alex",
		LastName:        "Morgan",
		Gender:          "MALE",
		DateOfBirth:     &stdDob1,
		ClassID:         placement.ClassID,
		SectionID:       placement.SectionID,
		RollNumber:      1,
		GuardianName:    "Mary Morgan",
		GuardianEmail:   seededGuardianEmail,
		GuardianPhone:   "+1-555-0192",
		Status:          domain.StudentStatusEnrolled,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	})

	seeded, err := s.repo.ListStaff(ctx, schoolID, "", "", "", "")
	if err != nil {
		return fmt.Errorf("list the seeded staff: %w", err)
	}
	if err := s.linkSeededStaff(ctx, seeded, userIDs); err != nil {
		return err
	}
	return s.linkSeededFamily(ctx, schoolID, userIDs, placement)
}

// SeedPlacement is the class and section, from the academic seed of the same school, that the
// seeded student is enrolled in. Empty IDs leave the student unplaced.
type SeedPlacement struct {
	ClassID   string
	SectionID string
}

const (
	seededStudentID     = "std-alex"
	seededGuardianID    = "gdn-mary"
	seededStudentEmail  = "alex.morgan@student.greenwood.edu"
	seededGuardianEmail = "mary.morgan@gmail.com"
	// seededFatherID is the seeded student's second guardian, who has no login, so the guardians
	// page shows both a guardian with a parent login and one without.
	seededFatherID = "gdn-david"
	// legacySeedClassID is the placeholder class ID older seeds gave the seeded student; it
	// matches no academic class, so a later run replaces it with placement.
	legacySeedClassID = "cls-g10"
)

// linkSeededFamily links the seeded student to the demo student login and gives them a guardian
// record, created once and linked to the demo parent login, so both portals resolve. A student
// still on the legacy placeholder class, or on none, is moved to placement. A student or guardian
// already linked keeps their user ID, and a login already linked to another record of the school is
// left alone. Nothing happens when the seeded student was removed.
func (s *MemberService) linkSeededFamily(ctx context.Context, schoolID string, userIDs map[string]string, placement SeedPlacement) error {
	logins := make(map[string]string, len(userIDs))
	for email, userID := range userIDs {
		logins[strings.ToLower(strings.TrimSpace(email))] = userID
	}
	studentLogin, err := s.freeLogin(ctx, schoolID, logins[seededStudentEmail])
	if err != nil {
		return err
	}
	parentLogin, err := s.freeLogin(ctx, schoolID, logins[seededGuardianEmail])
	if err != nil {
		return err
	}

	student, err := s.repo.GetStudent(ctx, schoolID, seededStudentID)
	if errors.Is(err, domain.ErrStudentNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load the seeded student: %w", err)
	}
	changed := false
	if placement.ClassID != "" && (student.ClassID == "" || student.ClassID == legacySeedClassID) {
		student.ClassID, student.SectionID = placement.ClassID, placement.SectionID
		changed = true
	}
	if student.UserID == "" && studentLogin != "" {
		student.UserID = studentLogin
		changed = true
	}
	if changed {
		student.UpdatedAt = time.Now()
		if err := s.repo.UpdateStudent(ctx, student); err != nil {
			return fmt.Errorf("update the seeded student: %w", err)
		}
	}

	guardian, err := s.repo.GetGuardian(ctx, schoolID, seededGuardianID)
	switch {
	case errors.Is(err, domain.ErrGuardianNotFound):
		now := time.Now()
		guardian = &domain.Guardian{
			ID: seededGuardianID, SchoolID: schoolID, UserID: parentLogin, FirstName: "Mary", LastName: "Morgan",
			Relationship: "MOTHER", Email: seededGuardianEmail, Phone: "+1-555-0192",
			IsPrimary: true, EmergencyContact: true, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.repo.CreateGuardian(ctx, guardian); err != nil {
			return fmt.Errorf("create the seeded guardian: %w", err)
		}
		if err := s.repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{
			ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID, GuardianID: guardian.ID,
			Relationship: guardian.Relationship, IsPrimary: true, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return fmt.Errorf("link the seeded guardian to the seeded student: %w", err)
		}
	case err != nil:
		return fmt.Errorf("load the seeded guardian: %w", err)
	case guardian.UserID == "" && parentLogin != "":
		guardian.UserID = parentLogin
		guardian.UpdatedAt = time.Now()
		if err := s.repo.UpdateGuardian(ctx, guardian); err != nil {
			return fmt.Errorf("link the seeded guardian to their login: %w", err)
		}
	}
	return s.seedSecondGuardian(ctx, schoolID, student.ID)
}

// seedSecondGuardian adds the seeded student's father, without a login, once: when his record is
// already there nothing is written, so an admin's later edit or unlink is never undone.
func (s *MemberService) seedSecondGuardian(ctx context.Context, schoolID string, studentID string) error {
	if _, err := s.repo.GetGuardian(ctx, schoolID, seededFatherID); !errors.Is(err, domain.ErrGuardianNotFound) {
		if err != nil {
			return fmt.Errorf("load the seeded second guardian: %w", err)
		}
		return nil
	}
	now := time.Now()
	father := &domain.Guardian{
		ID: seededFatherID, SchoolID: schoolID, FirstName: "David", LastName: "Morgan",
		Relationship: "FATHER", Phone: "+1-555-0193", CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.CreateGuardian(ctx, father); err != nil {
		return fmt.Errorf("create the seeded second guardian: %w", err)
	}
	if err := s.repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{
		ID: uuid.New().String(), SchoolID: schoolID, StudentID: studentID, GuardianID: father.ID,
		Relationship: father.Relationship, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		return fmt.Errorf("link the seeded second guardian to the seeded student: %w", err)
	}
	return nil
}

// freeLogin returns userID when no student or guardian of schoolID is linked to it yet, and ""
// otherwise or when userID is empty: a login links to one member record per school.
func (s *MemberService) freeLogin(ctx context.Context, schoolID string, userID string) (string, error) {
	if userID == "" {
		return "", nil
	}
	if _, err := s.repo.GetStudentByUserID(ctx, schoolID, userID); !errors.Is(err, domain.ErrStudentNotFound) {
		if err != nil {
			return "", fmt.Errorf("check the login of the seeded student: %w", err)
		}
		return "", nil
	}
	if _, err := s.repo.GetGuardianByUserID(ctx, schoolID, userID); !errors.Is(err, domain.ErrGuardianNotFound) {
		if err != nil {
			return "", fmt.Errorf("check the login of the seeded guardian: %w", err)
		}
		return "", nil
	}
	return userID, nil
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
