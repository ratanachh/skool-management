package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// TxRunner is satisfied by *infrastructure.PostgresFinanceRepository.RunInTx. Declared here, not
// in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay framework-free.
// Shared by FeeService, InvoiceService, and PaymentService.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append. Shared by FeeService, InvoiceService, and
// PaymentService.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

// publishFinanceEvent builds an event and appends it to the outbox within tx. Shared by every
// finance service.
func publishFinanceEvent(ctx context.Context, outboxStore OutboxAppender, tx pgx.Tx, eventType string, schoolID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, schoolID, "finance-service", payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return outboxStore.Append(ctx, tx, evt)
}

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// CreateFeeStructureDTO defines a class-wise, recurring (or one-time) fee head, including optional
// automatic late-fine and early-bird-discount rules applied at invoice generation time.
type CreateFeeStructureDTO struct {
	AcademicYearID string             `json:"academic_year_id"`
	ClassID        string             `json:"class_id,omitempty"`
	Name           string             `json:"name"`
	FeeHeadType    domain.FeeHeadType `json:"fee_head_type"`
	Amount         float64            `json:"amount"`
	Cycle          domain.FeeCycle    `json:"cycle"`
	DueDayOffset   int                `json:"due_day_offset,omitempty"`

	LateFineType      domain.LateFineType `json:"late_fine_type,omitempty"`
	LateFineValue     float64             `json:"late_fine_value,omitempty"`
	LateFineGraceDays int                 `json:"late_fine_grace_days,omitempty"`

	EarlyBirdDiscountPercentage   float64 `json:"early_bird_discount_percentage,omitempty"`
	EarlyBirdDiscountDeadlineDays int     `json:"early_bird_discount_deadline_days,omitempty"`
}

// UpdateFeeStructureDTO carries the same mutable fields as CreateFeeStructureDTO, plus IsActive.
type UpdateFeeStructureDTO struct {
	Name         string             `json:"name"`
	FeeHeadType  domain.FeeHeadType `json:"fee_head_type"`
	Amount       float64            `json:"amount"`
	Cycle        domain.FeeCycle    `json:"cycle"`
	DueDayOffset int                `json:"due_day_offset"`

	LateFineType      domain.LateFineType `json:"late_fine_type,omitempty"`
	LateFineValue     float64             `json:"late_fine_value,omitempty"`
	LateFineGraceDays int                 `json:"late_fine_grace_days,omitempty"`

	EarlyBirdDiscountPercentage   float64 `json:"early_bird_discount_percentage,omitempty"`
	EarlyBirdDiscountDeadlineDays int     `json:"early_bird_discount_deadline_days,omitempty"`

	IsActive *bool `json:"is_active,omitempty"`
}

// CreateStudentDiscountDTO grants a scholarship/fee concession to a student.
type CreateStudentDiscountDTO struct {
	StudentID             string                `json:"student_id"`
	Name                  string                `json:"name,omitempty"`
	Type                  domain.DiscountType   `json:"type"`
	Value                 float64               `json:"value"`
	Reason                domain.DiscountReason `json:"reason,omitempty"`
	ApplicableFeeHeadType domain.FeeHeadType    `json:"applicable_fee_head_type,omitempty"`
	AcademicYearID        string                `json:"academic_year_id,omitempty"`
}

// UpdateStudentDiscountDTO carries the mutable fields of a student discount.
type UpdateStudentDiscountDTO struct {
	Name                  string                `json:"name"`
	Type                  domain.DiscountType   `json:"type"`
	Value                 float64               `json:"value"`
	Reason                domain.DiscountReason `json:"reason"`
	ApplicableFeeHeadType domain.FeeHeadType    `json:"applicable_fee_head_type,omitempty"`
	AcademicYearID        string                `json:"academic_year_id,omitempty"`
	IsActive              *bool                 `json:"is_active,omitempty"`
}

// -------------------------------------------------------------
// FeeService
// -------------------------------------------------------------

type FeeService struct {
	repo   domain.FinanceRepository
	txs    TxRunner
	outbox OutboxAppender
}

func NewFeeService(repo domain.FinanceRepository, txs TxRunner, outboxStore OutboxAppender) *FeeService {
	return &FeeService{repo: repo, txs: txs, outbox: outboxStore}
}

func (s *FeeService) CreateFeeStructure(ctx context.Context, schoolID string, dto CreateFeeStructureDTO) (*domain.FeeStructure, error) {
	now := time.Now()
	fs := &domain.FeeStructure{
		ID:                            uuid.New().String(),
		SchoolID:                      schoolID,
		AcademicYearID:                dto.AcademicYearID,
		ClassID:                       dto.ClassID,
		Name:                          dto.Name,
		FeeHeadType:                   dto.FeeHeadType,
		Amount:                        dto.Amount,
		Cycle:                         dto.Cycle,
		DueDayOffset:                  dto.DueDayOffset,
		LateFineType:                  dto.LateFineType,
		LateFineValue:                 dto.LateFineValue,
		LateFineGraceDays:             dto.LateFineGraceDays,
		EarlyBirdDiscountPercentage:   dto.EarlyBirdDiscountPercentage,
		EarlyBirdDiscountDeadlineDays: dto.EarlyBirdDiscountDeadlineDays,
		IsActive:                      true,
		CreatedAt:                     now,
		UpdatedAt:                     now,
	}
	if fs.DueDayOffset == 0 {
		fs.DueDayOffset = 14
	}
	if err := fs.Validate(); err != nil {
		return nil, err
	}
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		if err := txRepo.CreateFeeStructure(ctx, fs); err != nil {
			return fmt.Errorf("failed to create fee structure: %w", err)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventFeeStructureCreated, schoolID, domain.FeeStructureChangedPayload{
			FeeStructureID: fs.ID, SchoolID: schoolID, Name: fs.Name, Amount: fs.Amount,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetFeeStructure(ctx, schoolID, fs.ID)
}

func (s *FeeService) GetFeeStructure(ctx context.Context, schoolID string, id string) (*domain.FeeStructure, error) {
	return s.repo.GetFeeStructure(ctx, schoolID, id)
}

func (s *FeeService) ListFeeStructures(ctx context.Context, schoolID string, academicYearID string, classID string, activeOnly bool) ([]*domain.FeeStructure, error) {
	return s.repo.ListFeeStructures(ctx, schoolID, academicYearID, classID, activeOnly)
}

// UpdateFeeStructure replaces a fee structure's mutable fields. The read, validation and write
// happen on the row-locked fee structure inside one transaction, so two updates at once queue and
// the second builds on the first instead of writing back fields (is_active) it read before.
func (s *FeeService) UpdateFeeStructure(ctx context.Context, schoolID string, id string, dto UpdateFeeStructureDTO) (*domain.FeeStructure, error) {
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		existing, err := txRepo.GetFeeStructureForUpdate(ctx, schoolID, id)
		if err != nil {
			return err
		}

		existing.Name = dto.Name
		existing.FeeHeadType = dto.FeeHeadType
		existing.Amount = dto.Amount
		existing.Cycle = dto.Cycle
		existing.DueDayOffset = dto.DueDayOffset
		existing.LateFineType = dto.LateFineType
		existing.LateFineValue = dto.LateFineValue
		existing.LateFineGraceDays = dto.LateFineGraceDays
		existing.EarlyBirdDiscountPercentage = dto.EarlyBirdDiscountPercentage
		existing.EarlyBirdDiscountDeadlineDays = dto.EarlyBirdDiscountDeadlineDays
		if dto.IsActive != nil {
			existing.IsActive = *dto.IsActive
		}
		if err := existing.Validate(); err != nil {
			return err
		}

		if err := txRepo.UpdateFeeStructure(ctx, existing); err != nil {
			return fmt.Errorf("failed to update fee structure: %w", err)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventFeeStructureUpdated, schoolID, domain.FeeStructureChangedPayload{
			FeeStructureID: existing.ID, SchoolID: schoolID, Name: existing.Name, Amount: existing.Amount,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetFeeStructure(ctx, schoolID, id)
}

func (s *FeeService) DeleteFeeStructure(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteFeeStructure(ctx, schoolID, id); err != nil {
			return err
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventFeeStructureDeleted, schoolID, domain.FeeStructureChangedPayload{
			FeeStructureID: id, SchoolID: schoolID,
		})
	})
}

// -------------------------------------------------------------
// Student Discounts & Scholarships
// -------------------------------------------------------------

func (s *FeeService) CreateStudentDiscount(ctx context.Context, schoolID string, dto CreateStudentDiscountDTO) (*domain.StudentDiscount, error) {
	now := time.Now()
	d := &domain.StudentDiscount{
		ID:                    uuid.New().String(),
		SchoolID:              schoolID,
		StudentID:             dto.StudentID,
		Name:                  dto.Name,
		Type:                  dto.Type,
		Value:                 dto.Value,
		Reason:                dto.Reason,
		ApplicableFeeHeadType: dto.ApplicableFeeHeadType,
		AcademicYearID:        dto.AcademicYearID,
		IsActive:              true,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		if err := txRepo.CreateStudentDiscount(ctx, d); err != nil {
			return fmt.Errorf("failed to create student discount: %w", err)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventStudentDiscountCreated, schoolID, domain.StudentDiscountChangedPayload{
			StudentDiscountID: d.ID, SchoolID: schoolID, StudentID: d.StudentID, Value: d.Value,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetStudentDiscount(ctx, schoolID, d.ID)
}

func (s *FeeService) ListStudentDiscounts(ctx context.Context, schoolID string, studentID string, activeOnly bool) ([]*domain.StudentDiscount, error) {
	return s.repo.ListStudentDiscounts(ctx, schoolID, studentID, activeOnly)
}

// UpdateStudentDiscount replaces a student discount's mutable fields. Like UpdateFeeStructure, the
// read, validation and write happen on the row-locked discount inside one transaction.
func (s *FeeService) UpdateStudentDiscount(ctx context.Context, schoolID string, id string, dto UpdateStudentDiscountDTO) (*domain.StudentDiscount, error) {
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		existing, err := txRepo.GetStudentDiscountForUpdate(ctx, schoolID, id)
		if err != nil {
			return err
		}

		existing.Name = dto.Name
		existing.Type = dto.Type
		existing.Value = dto.Value
		existing.Reason = dto.Reason
		existing.ApplicableFeeHeadType = dto.ApplicableFeeHeadType
		existing.AcademicYearID = dto.AcademicYearID
		if dto.IsActive != nil {
			existing.IsActive = *dto.IsActive
		}
		if err := existing.Validate(); err != nil {
			return err
		}

		if err := txRepo.UpdateStudentDiscount(ctx, existing); err != nil {
			return fmt.Errorf("failed to update student discount: %w", err)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventStudentDiscountUpdated, schoolID, domain.StudentDiscountChangedPayload{
			StudentDiscountID: existing.ID, SchoolID: schoolID, StudentID: existing.StudentID, Value: existing.Value,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetStudentDiscount(ctx, schoolID, id)
}

func (s *FeeService) DeleteStudentDiscount(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteStudentDiscount(ctx, schoolID, id); err != nil {
			return err
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventStudentDiscountDeleted, schoolID, domain.StudentDiscountChangedPayload{
			StudentDiscountID: id, SchoolID: schoolID,
		})
	})
}
