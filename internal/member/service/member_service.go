package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/config"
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
	cfg    *config.Config
	repo   domain.MemberRepository
	txs    TxRunner
	outbox OutboxAppender
	source string
}

func NewMemberService(cfg *config.Config, repo domain.MemberRepository, txs TxRunner, outboxStore OutboxAppender) *MemberService {
	return &MemberService{
		cfg:    cfg,
		repo:   repo,
		txs:    txs,
		outbox: outboxStore,
		source: "member-service",
	}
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
	Status          domain.LeaveStatus `json:"status"` // APPROVED or REJECTED
	ApprovedBy      string             `json:"approved_by,omitempty"`
	RejectionReason string             `json:"rejection_reason,omitempty"`
}

type CreateReviewDTO struct {
	ReviewDate   time.Time `json:"review_date"`
	Rating       int       `json:"rating"` // 1 - 5
	ReviewerID   string    `json:"reviewer_id,omitempty"`
	ReviewerName string    `json:"reviewer_name,omitempty"`
	Comments     string    `json:"comments,omitempty"`
	Goals        string    `json:"goals,omitempty"`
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
	ProcessedBy          string `json:"processed_by,omitempty"`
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
	ProcessedBy          string   `json:"processed_by,omitempty"`
}

type RetainStudentDTO struct {
	AcademicYearID string `json:"academic_year_id"`
	ClassID        string `json:"class_id"`
	SectionID      string `json:"section_id,omitempty"`
	Reason         string `json:"reason,omitempty"`
	ProcessedBy    string `json:"processed_by,omitempty"`
}

type WithdrawStudentDTO struct {
	TransferCertNumber string `json:"transfer_cert_number"`
	Reason             string `json:"reason"`
	ProcessedBy        string `json:"processed_by,omitempty"`
}

// -------------------------------------------------------------
// Staff Operations
// -------------------------------------------------------------

func (s *MemberService) CreateStaff(ctx context.Context, schoolID string, dto CreateStaffDTO) (*domain.StaffMember, error) {
	if dto.Role == "" {
		dto.Role = domain.StaffRoleTeacher
	}

	empCode := fmt.Sprintf("EMP-%d-%s", time.Now().Year(), uuid.New().String()[:4])

	staff := &domain.StaffMember{
		ID:                uuid.New().String(),
		SchoolID:          schoolID,
		EmployeeCode:      empCode,
		FirstName:         dto.FirstName,
		LastName:          dto.LastName,
		Email:             dto.Email,
		Phone:             dto.Phone,
		Gender:            dto.Gender,
		DateOfBirth:       dto.DateOfBirth,
		BloodGroup:        dto.BloodGroup,
		Department:        dto.Department,
		Designation:       dto.Designation,
		Role:              dto.Role,
		JoiningDate:       dto.JoiningDate,
		Qualification:     dto.Qualification,
		EmergencyContact:  dto.EmergencyContact,
		Status:            domain.StaffStatusActive,
		SubjectIDs:        dto.SubjectIDs,
		HomeroomSectionID: dto.HomeroomSectionID,
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}

	if err := staff.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateStaff(ctx, staff); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffCreated, schoolID, domain.StaffCreatedPayload{
			StaffID: staff.ID, SchoolID: schoolID, EmployeeCode: staff.EmployeeCode,
			FirstName: staff.FirstName, LastName: staff.LastName, Email: staff.Email,
			Role: string(staff.Role), Department: staff.Department,
		})
	})
	if err != nil {
		return nil, err
	}
	return staff, nil
}

func (s *MemberService) GetStaff(ctx context.Context, schoolID string, id string) (*domain.StaffMember, error) {
	return s.repo.GetStaff(ctx, schoolID, id)
}

func (s *MemberService) ListStaff(ctx context.Context, schoolID string, department string, designation string, role string, status string) ([]*domain.StaffMember, error) {
	return s.repo.ListStaff(ctx, schoolID, department, designation, role, status)
}

// SearchStaff returns one page of the staff directory and the total matching it.
func (s *MemberService) SearchStaff(ctx context.Context, schoolID string, filter domain.StaffFilter) ([]*domain.StaffMember, int64, error) {
	return s.repo.SearchStaff(ctx, schoolID, filter)
}

// GetStaffStats summarizes the school's staff directory.
func (s *MemberService) GetStaffStats(ctx context.Context, schoolID string) (*domain.StaffStats, error) {
	return s.repo.GetStaffStats(ctx, schoolID)
}

func (s *MemberService) UpdateStaff(ctx context.Context, schoolID string, id string, dto UpdateStaffDTO) (*domain.StaffMember, error) {
	existing, err := s.repo.GetStaff(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.FirstName != "" {
		existing.FirstName = dto.FirstName
	}
	if dto.LastName != "" {
		existing.LastName = dto.LastName
	}
	if dto.Email != "" {
		existing.Email = dto.Email
	}
	if dto.Phone != "" {
		existing.Phone = dto.Phone
	}
	if dto.Gender != "" {
		existing.Gender = dto.Gender
	}
	if dto.DateOfBirth != nil {
		existing.DateOfBirth = dto.DateOfBirth
	}
	if dto.BloodGroup != "" {
		existing.BloodGroup = dto.BloodGroup
	}
	if dto.Department != "" {
		existing.Department = dto.Department
	}
	if dto.Designation != "" {
		existing.Designation = dto.Designation
	}
	if dto.Role != "" {
		existing.Role = dto.Role
	}
	if dto.Qualification != "" {
		existing.Qualification = dto.Qualification
	}
	if dto.EmergencyContact != nil {
		existing.EmergencyContact = dto.EmergencyContact
	}
	if dto.KYCDocuments != nil {
		existing.KYCDocuments = dto.KYCDocuments
	}
	if dto.Status != "" {
		existing.Status = dto.Status
	}
	if dto.SubjectIDs != nil {
		existing.SubjectIDs = dto.SubjectIDs
	}
	if dto.HomeroomSectionID != "" {
		existing.HomeroomSectionID = dto.HomeroomSectionID
	}
	if dto.UserID != "" {
		existing.UserID = dto.UserID
	}
	existing.UpdatedAt = time.Now()

	if err := existing.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateStaff(ctx, existing); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffUpdated, schoolID, domain.StaffUpdatedPayload{
			StaffID: existing.ID, SchoolID: schoolID, Status: string(existing.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return existing, nil
}

func (s *MemberService) DeleteStaff(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteStaff(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffDeleted, schoolID, domain.StaffDeletedPayload{
			StaffID: id, SchoolID: schoolID,
		})
	})
}

func (s *MemberService) GetStaffWorkload(ctx context.Context, schoolID string, staffID string) (*domain.StaffWorkload, error) {
	staff, err := s.repo.GetStaff(ctx, schoolID, staffID)
	if err != nil {
		return nil, err
	}

	totalHours := float64(len(staff.SubjectIDs)) * 4.0

	return &domain.StaffWorkload{
		StaffID:      staff.ID,
		StaffName:    fmt.Sprintf("%s %s", staff.FirstName, staff.LastName),
		Department:   staff.Department,
		Designation:  staff.Designation,
		SubjectCount: len(staff.SubjectIDs),
		SubjectIDs:   staff.SubjectIDs,
		TotalHours:   totalHours,
	}, nil
}

// -------------------------------------------------------------
// Staff Leaves
// -------------------------------------------------------------

func (s *MemberService) ApplyLeave(ctx context.Context, schoolID string, staffID string, dto ApplyLeaveDTO) (*domain.StaffLeave, error) {
	staff, err := s.repo.GetStaff(ctx, schoolID, staffID)
	if err != nil {
		return nil, err
	}

	if dto.TotalDays <= 0 {
		days := int(dto.EndDate.Sub(dto.StartDate).Hours()/24) + 1
		if days > 0 {
			dto.TotalDays = days
		} else {
			dto.TotalDays = 1
		}
	}

	leave := &domain.StaffLeave{
		ID:        uuid.New().String(),
		SchoolID:  schoolID,
		StaffID:   staff.ID,
		StaffName: fmt.Sprintf("%s %s", staff.FirstName, staff.LastName),
		LeaveType: dto.LeaveType,
		StartDate: dto.StartDate,
		EndDate:   dto.EndDate,
		TotalDays: dto.TotalDays,
		Reason:    dto.Reason,
		Status:    domain.LeaveStatusPending,
		AppliedAt: time.Now(),
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if err := leave.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateLeave(ctx, leave); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffLeaveApplied, schoolID, domain.StaffLeaveAppliedPayload{
			LeaveID: leave.ID, StaffID: leave.StaffID, StaffName: leave.StaffName,
			LeaveType: string(leave.LeaveType), StartDate: leave.StartDate, EndDate: leave.EndDate,
			TotalDays: leave.TotalDays,
		})
	})
	if err != nil {
		return nil, err
	}
	return leave, nil
}

func (s *MemberService) GetLeave(ctx context.Context, schoolID string, id string) (*domain.StaffLeave, error) {
	return s.repo.GetLeave(ctx, schoolID, id)
}

func (s *MemberService) ListLeaves(ctx context.Context, schoolID string, staffID string, status string) ([]*domain.StaffLeave, error) {
	return s.repo.ListLeaves(ctx, schoolID, staffID, status)
}

func (s *MemberService) ReviewLeave(ctx context.Context, schoolID string, id string, dto ReviewLeaveDTO) (*domain.StaffLeave, error) {
	if dto.Status != domain.LeaveStatusApproved && dto.Status != domain.LeaveStatusRejected {
		return nil, fmt.Errorf("invalid review status: must be APPROVED or REJECTED")
	}

	var updated *domain.StaffLeave
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateLeaveStatus(ctx, schoolID, id, dto.Status, dto.ApprovedBy, dto.RejectionReason); err != nil {
			return err
		}
		leave, err := txRepo.GetLeave(ctx, schoolID, id)
		if err != nil {
			return err
		}
		updated = leave

		eventType := domain.EventStaffLeaveRejected
		if dto.Status == domain.LeaveStatusApproved {
			eventType = domain.EventStaffLeaveApproved
		}
		return s.publish(ctx, tx, eventType, schoolID, domain.StaffLeaveReviewedPayload{
			LeaveID: leave.ID, StaffID: leave.StaffID, StaffName: leave.StaffName,
			LeaveType: string(leave.LeaveType), StartDate: leave.StartDate, EndDate: leave.EndDate,
			Status: string(leave.Status), ApprovedBy: dto.ApprovedBy, RejectionReason: dto.RejectionReason,
		})
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// -------------------------------------------------------------
// Performance Reviews
// -------------------------------------------------------------

func (s *MemberService) CreateReview(ctx context.Context, schoolID string, staffID string, dto CreateReviewDTO) (*domain.PerformanceReview, error) {
	_, err := s.repo.GetStaff(ctx, schoolID, staffID)
	if err != nil {
		return nil, err
	}

	if dto.ReviewDate.IsZero() {
		dto.ReviewDate = time.Now()
	}

	review := &domain.PerformanceReview{
		ID:           uuid.New().String(),
		SchoolID:     schoolID,
		StaffID:      staffID,
		ReviewDate:   dto.ReviewDate,
		Rating:       dto.Rating,
		ReviewerID:   dto.ReviewerID,
		ReviewerName: dto.ReviewerName,
		Comments:     dto.Comments,
		Goals:        dto.Goals,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}

	if err := review.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateReview(ctx, review); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffReviewCreated, schoolID, domain.StaffReviewCreatedPayload{
			ReviewID: review.ID, StaffID: staffID, Rating: review.Rating, ReviewerID: review.ReviewerID,
		})
	})
	if err != nil {
		return nil, err
	}
	return review, nil
}

func (s *MemberService) ListReviews(ctx context.Context, schoolID string, staffID string) ([]*domain.PerformanceReview, error) {
	return s.repo.ListReviews(ctx, schoolID, staffID)
}

// -------------------------------------------------------------
// Guardians & Sibling Operations
// -------------------------------------------------------------

func (s *MemberService) CreateGuardian(ctx context.Context, schoolID string, dto CreateGuardianDTO) (*domain.Guardian, error) {
	guardian := &domain.Guardian{
		ID:               uuid.New().String(),
		SchoolID:         schoolID,
		FirstName:        dto.FirstName,
		LastName:         dto.LastName,
		Relationship:     dto.Relationship,
		Email:            dto.Email,
		Phone:            dto.Phone,
		Occupation:       dto.Occupation,
		Address:          dto.Address,
		IsPrimary:        dto.IsPrimary,
		EmergencyContact: dto.EmergencyContact,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}

	if err := guardian.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateGuardian(ctx, guardian); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventGuardianCreated, schoolID, domain.GuardianCreatedPayload{
			GuardianID: guardian.ID, SchoolID: schoolID, FirstName: guardian.FirstName,
			LastName: guardian.LastName, Relationship: guardian.Relationship,
		})
	})
	if err != nil {
		return nil, err
	}
	return guardian, nil
}

func (s *MemberService) GetGuardian(ctx context.Context, schoolID string, id string) (*domain.Guardian, error) {
	return s.repo.GetGuardian(ctx, schoolID, id)
}

func (s *MemberService) ListGuardians(ctx context.Context, schoolID string, search string) ([]*domain.Guardian, error) {
	return s.repo.ListGuardians(ctx, schoolID, search)
}

func (s *MemberService) LinkGuardianToStudent(ctx context.Context, schoolID string, studentID string, dto LinkGuardianDTO) error {
	mapping := &domain.StudentGuardian{
		ID:           uuid.New().String(),
		SchoolID:     schoolID,
		StudentID:    studentID,
		GuardianID:   dto.GuardianID,
		Relationship: dto.Relationship,
		IsPrimary:    dto.IsPrimary,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.LinkStudentGuardian(ctx, mapping); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventGuardianLinked, schoolID, domain.GuardianLinkedPayload{
			GuardianID: dto.GuardianID, StudentID: studentID, Relationship: dto.Relationship, IsPrimary: dto.IsPrimary,
		})
	})
}

// VerifyGuardianClaim checks a would-be parent's details against the school's records: the admission
// number and date of birth must identify one student still at the school, and the email must already
// be on file as that student's guardian. It returns the student on a match.
func (s *MemberService) VerifyGuardianClaim(ctx context.Context, schoolID string, admissionNumber string, dateOfBirth string, email string) (string, bool, error) {
	birthDate, err := time.Parse("2006-01-02", dateOfBirth)
	if err != nil {
		return "", false, nil
	}
	candidates, _, err := s.repo.SearchStudents(ctx, schoolID, domain.StudentFilter{Query: admissionNumber, Limit: 5})
	if err != nil {
		return "", false, fmt.Errorf("failed to look up admission number: %w", err)
	}
	for _, student := range candidates {
		if !strings.EqualFold(student.AdmissionNumber, admissionNumber) || student.Status == domain.StudentStatusWithdrawn {
			continue
		}
		if student.DateOfBirth == nil || student.DateOfBirth.Format("2006-01-02") != birthDate.Format("2006-01-02") {
			return "", false, nil
		}
		if strings.EqualFold(student.GuardianEmail, email) {
			return student.ID, true, nil
		}
		guardians, err := s.repo.ListStudentGuardians(ctx, schoolID, student.ID)
		if err != nil {
			return "", false, fmt.Errorf("failed to read guardians of student %s: %w", student.ID, err)
		}
		for _, guardian := range guardians {
			if strings.EqualFold(guardian.Email, email) {
				return student.ID, true, nil
			}
		}
		return "", false, nil
	}
	return "", false, nil
}

// LinkGuardianUser connects a new parent account to their guardian record, creating and linking the
// record if the student only had guardian details on the student record itself.
func (s *MemberService) LinkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, firstName string, lastName string) error {
	student, err := s.repo.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		return fmt.Errorf("failed to find student %s: %w", studentID, err)
	}
	linked, err := s.repo.ListStudentGuardians(ctx, schoolID, studentID)
	if err != nil {
		return fmt.Errorf("failed to read guardians of student %s: %w", studentID, err)
	}
	for _, guardian := range linked {
		if strings.EqualFold(guardian.Email, email) {
			if guardian.UserID != "" && guardian.UserID != userID {
				return fmt.Errorf("guardian %s already has an account", guardian.ID)
			}
			guardian.UserID = userID
			guardian.UpdatedAt = time.Now()
			return s.repo.UpdateGuardian(ctx, guardian)
		}
	}

	relationship := student.GuardianRelation
	if relationship == "" {
		relationship = "LEGAL_GUARDIAN"
	}
	guardian, err := s.CreateGuardian(ctx, schoolID, CreateGuardianDTO{
		FirstName: firstName, LastName: lastName, Relationship: relationship, Email: email, Phone: student.GuardianPhone, IsPrimary: true,
	})
	if err != nil {
		return fmt.Errorf("failed to create guardian: %w", err)
	}
	guardian.UserID = userID
	if err := s.repo.UpdateGuardian(ctx, guardian); err != nil {
		return fmt.Errorf("failed to link guardian account: %w", err)
	}
	return s.LinkGuardianToStudent(ctx, schoolID, studentID, LinkGuardianDTO{GuardianID: guardian.ID, Relationship: relationship, IsPrimary: true})
}

func (s *MemberService) ListStudentGuardians(ctx context.Context, schoolID string, studentID string) ([]*domain.Guardian, error) {
	return s.repo.ListStudentGuardians(ctx, schoolID, studentID)
}

func (s *MemberService) GetStudentSiblings(ctx context.Context, schoolID string, studentID string) ([]*domain.Student, error) {
	guardians, err := s.repo.ListStudentGuardians(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	seen[studentID] = true
	var siblings []*domain.Student

	for _, g := range guardians {
		children, err := s.repo.ListGuardianStudents(ctx, schoolID, g.ID)
		if err != nil {
			continue
		}
		for _, child := range children {
			if !seen[child.ID] {
				seen[child.ID] = true
				siblings = append(siblings, child)
			}
		}
	}
	return siblings, nil
}

// -------------------------------------------------------------
// Student Admissions & Lifecycle
// -------------------------------------------------------------

// AdmitStudent creates the student and any supplied guardians (and links them) in one
// transaction, publishing a single member.student.enrolled.v1 event carrying the linked
// guardian IDs — guardian creation here is intentionally inlined against txRepo rather than
// calling s.CreateGuardian/s.LinkGuardianToStudent, since those run their own separate
// transactions and would break atomicity with the student insert.
func (s *MemberService) AdmitStudent(ctx context.Context, schoolID string, dto AdmitStudentDTO) (*domain.Student, error) {
	if dto.AdmissionNumber == "" {
		dto.AdmissionNumber = fmt.Sprintf("ADM-%d-%s", time.Now().Year(), uuid.New().String()[:5])
	}

	now := time.Now()
	if dto.EnrollmentDate == nil {
		dto.EnrollmentDate = &now
	}

	student := &domain.Student{
		ID:               uuid.New().String(),
		SchoolID:         schoolID,
		AdmissionNumber:  dto.AdmissionNumber,
		AcademicYearID:   dto.AcademicYearID,
		EnrollmentDate:   dto.EnrollmentDate,
		FirstName:        dto.FirstName,
		LastName:         dto.LastName,
		Gender:           dto.Gender,
		DateOfBirth:      dto.DateOfBirth,
		BloodGroup:       dto.BloodGroup,
		Nationality:      dto.Nationality,
		NativeLanguage:   dto.NativeLanguage,
		PhotoURL:         dto.PhotoURL,
		ClassID:          dto.ClassID,
		SectionID:        dto.SectionID,
		RollNumber:       dto.RollNumber,
		Address:          dto.Address,
		MedicalNotes:     dto.MedicalNotes,
		PreviousSchool:   dto.PreviousSchool,
		KYCDocuments:     dto.KYCDocuments,
		GuardianName:     dto.GuardianName,
		GuardianEmail:    dto.GuardianEmail,
		GuardianPhone:    dto.GuardianPhone,
		GuardianRelation: dto.GuardianRelation,
		Status:           domain.StudentStatusEnrolled,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}

	if err := student.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateStudent(ctx, student); err != nil {
			return err
		}

		var linkedGuardianIDs []string
		for i, gDTO := range dto.Guardians {
			guardian := &domain.Guardian{
				ID: uuid.New().String(), SchoolID: schoolID, FirstName: gDTO.FirstName, LastName: gDTO.LastName,
				Relationship: gDTO.Relationship, Email: gDTO.Email, Phone: gDTO.Phone, Occupation: gDTO.Occupation,
				Address: gDTO.Address, IsPrimary: gDTO.IsPrimary, EmergencyContact: gDTO.EmergencyContact,
				CreatedAt: time.Now(), UpdatedAt: time.Now(),
			}
			if err := guardian.Validate(); err != nil {
				continue
			}
			if err := txRepo.CreateGuardian(ctx, guardian); err != nil {
				continue
			}
			isPrimary := gDTO.IsPrimary || i == 0
			if err := txRepo.LinkStudentGuardian(ctx, &domain.StudentGuardian{
				ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID, GuardianID: guardian.ID,
				Relationship: gDTO.Relationship, IsPrimary: isPrimary, CreatedAt: time.Now(), UpdatedAt: time.Now(),
			}); err != nil {
				continue
			}
			student.Guardians = append(student.Guardians, guardian)
			linkedGuardianIDs = append(linkedGuardianIDs, guardian.ID)
		}

		return s.publish(ctx, tx, domain.EventStudentEnrolled, schoolID, domain.StudentEnrolledPayload{
			StudentID: student.ID, SchoolID: schoolID, AdmissionNumber: student.AdmissionNumber,
			FirstName: student.FirstName, LastName: student.LastName, ClassID: student.ClassID,
			SectionID: student.SectionID, GuardianEmail: student.GuardianEmail, LinkedGuardianIDs: linkedGuardianIDs,
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

func (s *MemberService) GetStudent(ctx context.Context, schoolID string, id string) (*domain.Student, error) {
	return s.repo.GetStudent(ctx, schoolID, id)
}

func (s *MemberService) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]*domain.Student, error) {
	return s.repo.ListStudents(ctx, schoolID, classID, sectionID, status)
}

// SearchStudents returns one page of the student directory and the total matching it.
func (s *MemberService) SearchStudents(ctx context.Context, schoolID string, filter domain.StudentFilter) ([]*domain.Student, int64, error) {
	return s.repo.SearchStudents(ctx, schoolID, filter)
}

// GetStudentStats summarizes the school's student directory.
func (s *MemberService) GetStudentStats(ctx context.Context, schoolID string) (*domain.StudentStats, error) {
	return s.repo.GetStudentStats(ctx, schoolID)
}

func (s *MemberService) UpdateStudent(ctx context.Context, schoolID string, id string, dto UpdateStudentDTO) (*domain.Student, error) {
	student, err := s.repo.GetStudent(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.AcademicYearID != "" {
		student.AcademicYearID = dto.AcademicYearID
	}
	if dto.EnrollmentDate != nil {
		student.EnrollmentDate = dto.EnrollmentDate
	}
	if dto.FirstName != "" {
		student.FirstName = dto.FirstName
	}
	if dto.LastName != "" {
		student.LastName = dto.LastName
	}
	if dto.Gender != "" {
		student.Gender = dto.Gender
	}
	if dto.DateOfBirth != nil {
		student.DateOfBirth = dto.DateOfBirth
	}
	if dto.BloodGroup != "" {
		student.BloodGroup = dto.BloodGroup
	}
	if dto.Nationality != "" {
		student.Nationality = dto.Nationality
	}
	if dto.NativeLanguage != "" {
		student.NativeLanguage = dto.NativeLanguage
	}
	if dto.PhotoURL != "" {
		student.PhotoURL = dto.PhotoURL
	}
	if dto.ClassID != "" {
		student.ClassID = dto.ClassID
	}
	if dto.SectionID != "" {
		student.SectionID = dto.SectionID
	}
	if dto.RollNumber > 0 {
		student.RollNumber = dto.RollNumber
	}
	if dto.Address != "" {
		student.Address = dto.Address
	}
	if dto.MedicalNotes != "" {
		student.MedicalNotes = dto.MedicalNotes
	}
	if dto.PreviousSchool != "" {
		student.PreviousSchool = dto.PreviousSchool
	}
	if dto.KYCDocuments != nil {
		student.KYCDocuments = dto.KYCDocuments
	}
	if dto.GuardianName != "" {
		student.GuardianName = dto.GuardianName
	}
	if dto.GuardianEmail != "" {
		student.GuardianEmail = dto.GuardianEmail
	}
	if dto.GuardianPhone != "" {
		student.GuardianPhone = dto.GuardianPhone
	}
	if dto.GuardianRelation != "" {
		student.GuardianRelation = dto.GuardianRelation
	}
	if dto.TransferCertificateNo != "" {
		student.TransferCertificateNo = dto.TransferCertificateNo
	}
	if dto.WithdrawalReason != "" {
		student.WithdrawalReason = dto.WithdrawalReason
	}
	if dto.Status != "" {
		student.Status = dto.Status
	}
	student.UpdatedAt = time.Now()

	if err := student.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateStudent(ctx, student); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStudentUpdated, schoolID, domain.StudentUpdatedPayload{
			StudentID: student.ID, SchoolID: schoolID, Status: string(student.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

// -------------------------------------------------------------
// Student Progression & Promotions
// -------------------------------------------------------------

func (s *MemberService) PromoteStudent(ctx context.Context, schoolID string, studentID string, dto PromoteStudentDTO) (*domain.Student, error) {
	student, err := s.repo.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}

	fromClassID, fromAcademicYearID := student.ClassID, student.AcademicYearID

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		progression := &domain.StudentProgression{
			ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID,
			StudentName:        fmt.Sprintf("%s %s", student.FirstName, student.LastName),
			FromAcademicYearID: fromAcademicYearID, ToAcademicYearID: dto.TargetAcademicYearID,
			FromClassID: fromClassID, ToClassID: dto.TargetClassID,
			FromSectionID: student.SectionID, ToSectionID: dto.TargetSectionID,
			Action: domain.ProgressionActionPromoted, Notes: dto.Notes, ProcessedBy: dto.ProcessedBy,
			CreatedAt: time.Now(),
		}
		if err := txRepo.RecordProgression(ctx, progression); err != nil {
			return err
		}

		student.AcademicYearID = dto.TargetAcademicYearID
		student.ClassID = dto.TargetClassID
		student.SectionID = dto.TargetSectionID
		student.Status = domain.StudentStatusPromoted
		student.UpdatedAt = time.Now()
		if err := txRepo.UpdateStudent(ctx, student); err != nil {
			return err
		}

		return s.publish(ctx, tx, domain.EventStudentPromoted, schoolID, domain.StudentPromotedPayload{
			StudentID: student.ID, SchoolID: schoolID, FromClassID: fromClassID, ToClassID: dto.TargetClassID,
			FromAcademicYearID: fromAcademicYearID, ToAcademicYearID: dto.TargetAcademicYearID,
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

func (s *MemberService) BatchPromoteStudents(ctx context.Context, schoolID string, dto BatchPromoteDTO) (int, error) {
	var studentIDs []string
	if len(dto.StudentIDs) > 0 {
		studentIDs = dto.StudentIDs
	} else {
		students, err := s.repo.ListStudents(ctx, schoolID, dto.SourceClassID, dto.SourceSectionID, "ENROLLED")
		if err != nil {
			return 0, err
		}
		for _, std := range students {
			studentIDs = append(studentIDs, std.ID)
		}
	}

	if len(studentIDs) == 0 {
		return 0, nil
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		for _, id := range studentIDs {
			if err := txRepo.RecordProgression(ctx, &domain.StudentProgression{
				ID: uuid.New().String(), SchoolID: schoolID, StudentID: id,
				FromAcademicYearID: dto.SourceAcademicYearID, ToAcademicYearID: dto.TargetAcademicYearID,
				FromClassID: dto.SourceClassID, ToClassID: dto.TargetClassID,
				FromSectionID: dto.SourceSectionID, ToSectionID: dto.TargetSectionID,
				Action: domain.ProgressionActionPromoted, Notes: dto.Notes, ProcessedBy: dto.ProcessedBy,
				CreatedAt: time.Now(),
			}); err != nil {
				return err
			}
		}

		if err := txRepo.BatchUpdateClassSection(ctx, schoolID, studentIDs, dto.TargetAcademicYearID, dto.TargetClassID, dto.TargetSectionID, domain.StudentStatusPromoted); err != nil {
			return err
		}

		return s.publish(ctx, tx, domain.EventStudentBatchPromote, schoolID, domain.StudentBatchPromotedPayload{
			SchoolID: schoolID, StudentIDs: studentIDs, TargetClassID: dto.TargetClassID,
			TargetAcademicYearID: dto.TargetAcademicYearID, Count: len(studentIDs),
		})
	})
	if err != nil {
		return 0, err
	}
	return len(studentIDs), nil
}

func (s *MemberService) RetainStudent(ctx context.Context, schoolID string, studentID string, dto RetainStudentDTO) (*domain.Student, error) {
	student, err := s.repo.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		progression := &domain.StudentProgression{
			ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID,
			StudentName:        fmt.Sprintf("%s %s", student.FirstName, student.LastName),
			FromAcademicYearID: student.AcademicYearID, ToAcademicYearID: dto.AcademicYearID,
			FromClassID: student.ClassID, ToClassID: dto.ClassID,
			FromSectionID: student.SectionID, ToSectionID: dto.SectionID,
			Action: domain.ProgressionActionRetained, Notes: dto.Reason, ProcessedBy: dto.ProcessedBy,
			CreatedAt: time.Now(),
		}
		if err := txRepo.RecordProgression(ctx, progression); err != nil {
			return err
		}

		student.AcademicYearID = dto.AcademicYearID
		student.ClassID = dto.ClassID
		student.SectionID = dto.SectionID
		student.Status = domain.StudentStatusRetained
		student.UpdatedAt = time.Now()
		if err := txRepo.UpdateStudent(ctx, student); err != nil {
			return err
		}

		return s.publish(ctx, tx, domain.EventStudentRetained, schoolID, domain.StudentRetainedPayload{
			StudentID: student.ID, SchoolID: schoolID, AcademicYearID: dto.AcademicYearID,
			ClassID: dto.ClassID, Reason: dto.Reason,
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

func (s *MemberService) WithdrawStudent(ctx context.Context, schoolID string, studentID string, dto WithdrawStudentDTO) (*domain.Student, error) {
	student, err := s.repo.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	student.TransferCertificateNo = dto.TransferCertNumber
	student.WithdrawalReason = dto.Reason
	student.WithdrawnAt = &now
	student.Status = domain.StudentStatusWithdrawn
	student.UpdatedAt = now

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		progression := &domain.StudentProgression{
			ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID,
			StudentName:        fmt.Sprintf("%s %s", student.FirstName, student.LastName),
			FromAcademicYearID: student.AcademicYearID, FromClassID: student.ClassID, FromSectionID: student.SectionID,
			Action: domain.ProgressionActionTransferred, Notes: fmt.Sprintf("TC #%s - %s", dto.TransferCertNumber, dto.Reason),
			ProcessedBy: dto.ProcessedBy, CreatedAt: now,
		}
		if err := txRepo.RecordProgression(ctx, progression); err != nil {
			return err
		}
		if err := txRepo.UpdateStudent(ctx, student); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStudentWithdrawn, schoolID, domain.StudentWithdrawnPayload{
			StudentID: student.ID, SchoolID: schoolID, TransferCertNumber: dto.TransferCertNumber, Reason: dto.Reason,
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

func (s *MemberService) ListStudentProgressions(ctx context.Context, schoolID string, studentID string) ([]*domain.StudentProgression, error) {
	return s.repo.ListStudentProgressions(ctx, schoolID, studentID)
}

// -------------------------------------------------------------
// Seed Synchronization for Demo Tenants
// -------------------------------------------------------------

// SyncInitialStaffAndStudents is a demo-seed helper, not a user-triggered lifecycle action — it
// intentionally does not publish events (it would spam the bus with seed noise on every
// empty-tenant boot), and writes directly through s.repo rather than s.txs.
func (s *MemberService) SyncInitialStaffAndStudents(ctx context.Context, schoolID string) error {
	if schoolID == "" {
		schoolID = "tenant-greenwood-uuid-001"
	}

	existing, err := s.repo.ListStaff(ctx, schoolID, "", "", "", "")
	if err == nil && len(existing) > 0 {
		return nil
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

	return nil
}
