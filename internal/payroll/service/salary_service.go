package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	memberDomain "github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// CreateSalaryStructureDTO defines a staff member's recurring pay configuration.
type CreateSalaryStructureDTO struct {
	StaffID       string                 `json:"staff_id"`
	BaseSalary    float64                `json:"base_salary"`
	Allowances    []domain.AllowanceItem `json:"allowances,omitempty"`
	Deductions    []domain.DeductionItem `json:"deductions,omitempty"`
	EffectiveFrom time.Time              `json:"effective_from"`
}

// UpdateSalaryStructureDTO carries the mutable fields of a salary structure.
type UpdateSalaryStructureDTO struct {
	BaseSalary    float64                `json:"base_salary"`
	Allowances    []domain.AllowanceItem `json:"allowances,omitempty"`
	Deductions    []domain.DeductionItem `json:"deductions,omitempty"`
	EffectiveFrom time.Time              `json:"effective_from"`
	IsActive      *bool                  `json:"is_active,omitempty"`
}

// -------------------------------------------------------------
// SalaryService
// -------------------------------------------------------------

// TxRunner is satisfied by *infrastructure.PostgresPayrollRepository.RunInTx. Declared here, not
// in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay framework-free.
// Shared by SalaryService and PayrollService.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append. Shared by SalaryService and
// PayrollService.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

// publishPayrollEvent builds an event and appends it to the outbox within tx. Shared by
// SalaryService and PayrollService (both publish under the "payroll-service" source — the
// bounded context name, even though it's hosted inside the member-service binary).
func publishPayrollEvent(ctx context.Context, outboxStore OutboxAppender, tx pgx.Tx, eventType string, schoolID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, schoolID, "payroll-service", payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return outboxStore.Append(ctx, tx, evt)
}

// SalaryService manages staff salary structures. It depends directly on member-service's own
// repository interface (same process, same database, no HTTP hop) purely to resolve staff
// existence and display name — mirroring how billing depends on tenant/service.TenantService.
type SalaryService struct {
	repo       domain.PayrollRepository
	memberRepo memberDomain.MemberRepository
	txs        TxRunner
	outbox     OutboxAppender
}

func NewSalaryService(repo domain.PayrollRepository, memberRepo memberDomain.MemberRepository, txs TxRunner, outboxStore OutboxAppender) *SalaryService {
	return &SalaryService{repo: repo, memberRepo: memberRepo, txs: txs, outbox: outboxStore}
}

func (s *SalaryService) CreateSalaryStructure(ctx context.Context, schoolID string, dto CreateSalaryStructureDTO) (*domain.SalaryStructure, error) {
	staff, err := s.memberRepo.GetStaff(ctx, schoolID, dto.StaffID)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	ss := &domain.SalaryStructure{
		ID: uuid.New().String(), SchoolID: schoolID, StaffID: staff.ID,
		BaseSalary: dto.BaseSalary, Allowances: dto.Allowances, Deductions: dto.Deductions,
		EffectiveFrom: dto.EffectiveFrom, IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := ss.Validate(); err != nil {
		return nil, err
	}
	// Only one salary structure may be active per staff member at a time; superseding one
	// deactivates the previous so historical structures remain queryable for past payroll runs.
	// Deactivating the old one and inserting the new one share one transaction, after
	// validation, so any failure leaves the old structure active.
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		existing, err := txRepo.GetActiveSalaryStructureByStaff(ctx, schoolID, staff.ID)
		switch {
		case err == nil:
			existing.IsActive = false
			if err := txRepo.UpdateSalaryStructure(ctx, existing); err != nil {
				return fmt.Errorf("failed to deactivate the previous salary structure: %w", err)
			}
		case !errors.Is(err, domain.ErrSalaryStructureNotFound):
			return fmt.Errorf("failed to load the active salary structure: %w", err)
		}
		if err := txRepo.CreateSalaryStructure(ctx, ss); err != nil {
			return fmt.Errorf("failed to create salary structure: %w", err)
		}
		return publishPayrollEvent(ctx, s.outbox, tx, domain.EventSalaryStructureCreated, schoolID, domain.SalaryStructureChangedPayload{
			SalaryStructureID: ss.ID, SchoolID: schoolID, StaffID: ss.StaffID, BaseSalary: ss.BaseSalary,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetSalaryStructure(ctx, schoolID, ss.ID)
}

func (s *SalaryService) GetSalaryStructure(ctx context.Context, schoolID string, id string) (*domain.SalaryStructure, error) {
	return s.repo.GetSalaryStructure(ctx, schoolID, id)
}

func (s *SalaryService) ListSalaryStructures(ctx context.Context, schoolID string, staffID string, activeOnly bool) ([]*domain.SalaryStructure, error) {
	return s.repo.ListSalaryStructures(ctx, schoolID, staffID, activeOnly)
}

func (s *SalaryService) UpdateSalaryStructure(ctx context.Context, schoolID string, id string, dto UpdateSalaryStructureDTO) (*domain.SalaryStructure, error) {
	existing, err := s.repo.GetSalaryStructure(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	existing.BaseSalary = dto.BaseSalary
	existing.Allowances = dto.Allowances
	existing.Deductions = dto.Deductions
	if !dto.EffectiveFrom.IsZero() {
		existing.EffectiveFrom = dto.EffectiveFrom
	}
	if dto.IsActive != nil {
		existing.IsActive = *dto.IsActive
	}
	if err := existing.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateSalaryStructure(ctx, existing); err != nil {
			return fmt.Errorf("failed to update salary structure: %w", err)
		}
		return publishPayrollEvent(ctx, s.outbox, tx, domain.EventSalaryStructureUpdated, schoolID, domain.SalaryStructureChangedPayload{
			SalaryStructureID: existing.ID, SchoolID: schoolID, StaffID: existing.StaffID, BaseSalary: existing.BaseSalary,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetSalaryStructure(ctx, schoolID, id)
}

func (s *SalaryService) DeleteSalaryStructure(ctx context.Context, schoolID string, id string) error {
	existing, err := s.repo.GetSalaryStructure(ctx, schoolID, id)
	if err != nil {
		return err
	}
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteSalaryStructure(ctx, schoolID, id); err != nil {
			return err
		}
		return publishPayrollEvent(ctx, s.outbox, tx, domain.EventSalaryStructureDeleted, schoolID, domain.SalaryStructureChangedPayload{
			SalaryStructureID: id, SchoolID: schoolID, StaffID: existing.StaffID,
		})
	})
}
