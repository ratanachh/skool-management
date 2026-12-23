package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// TxRunner is satisfied by *infrastructure.PostgresBillingRepository.RunInTx. Declared here, not
// in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay framework-free.
// Shared by every billing service (Plan, Invoice, Payment, Subscription).
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append. Shared by every billing service.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

// publishBillingEvent builds an event and appends it to the outbox within tx. Shared by every
// billing service, published under the "billing-service" source (the bounded context name, even
// though it's hosted inside the tenant-service binary).
func publishBillingEvent(ctx context.Context, outboxStore OutboxAppender, tx pgx.Tx, eventType string, tenantID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, tenantID, "billing-service", payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return outboxStore.Append(ctx, tx, evt)
}

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// CreatePlanDTO defines a new purchasable subscription tier.
type CreatePlanDTO struct {
	Name            string              `json:"name"`
	Tier            domain.PlanTier     `json:"tier,omitempty"`
	Description     string              `json:"description,omitempty"`
	PricingModel    domain.PricingModel `json:"pricing_model"`
	PricePerStudent float64             `json:"price_per_student,omitempty"`
	FlatPrice       float64             `json:"flat_price,omitempty"`
	BillingCycle    domain.BillingCycle `json:"billing_cycle"`
	Features        []string            `json:"features,omitempty"`
	MaxStudents     int                 `json:"max_students,omitempty"`
	MaxTeachers     int                 `json:"max_teachers,omitempty"`
	MaxStorageMB    int64               `json:"max_storage_mb,omitempty"`
}

// UpdatePlanDTO carries the mutable fields of a subscription plan.
type UpdatePlanDTO struct {
	Name            string              `json:"name"`
	Tier            domain.PlanTier     `json:"tier,omitempty"`
	Description     string              `json:"description,omitempty"`
	PricingModel    domain.PricingModel `json:"pricing_model"`
	PricePerStudent float64             `json:"price_per_student,omitempty"`
	FlatPrice       float64             `json:"flat_price,omitempty"`
	BillingCycle    domain.BillingCycle `json:"billing_cycle"`
	Features        []string            `json:"features,omitempty"`
	MaxStudents     int                 `json:"max_students,omitempty"`
	MaxTeachers     int                 `json:"max_teachers,omitempty"`
	MaxStorageMB    int64               `json:"max_storage_mb,omitempty"`
	IsActive        *bool               `json:"is_active,omitempty"`
}

// CreateCouponDTO defines a new promotional code.
type CreateCouponDTO struct {
	Code           string            `json:"code"`
	Description    string            `json:"description,omitempty"`
	Type           domain.CouponType `json:"type"`
	Value          float64           `json:"value"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
	MaxRedemptions int               `json:"max_redemptions,omitempty"`
}

// UpdateCouponDTO carries the mutable fields of a coupon.
type UpdateCouponDTO struct {
	Description    string     `json:"description,omitempty"`
	Value          float64    `json:"value"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	MaxRedemptions int        `json:"max_redemptions,omitempty"`
	IsActive       *bool      `json:"is_active,omitempty"`
}

// -------------------------------------------------------------
// PlanService
// -------------------------------------------------------------

type PlanService struct {
	repo   domain.BillingRepository
	txs    TxRunner
	outbox OutboxAppender
}

func NewPlanService(repo domain.BillingRepository, txs TxRunner, outboxStore OutboxAppender) *PlanService {
	return &PlanService{repo: repo, txs: txs, outbox: outboxStore}
}

func (s *PlanService) CreatePlan(ctx context.Context, dto CreatePlanDTO) (*domain.SubscriptionPlan, error) {
	now := time.Now()
	plan := &domain.SubscriptionPlan{
		ID: uuid.New().String(), Name: dto.Name, Tier: dto.Tier, Description: dto.Description,
		PricingModel: dto.PricingModel, PricePerStudent: dto.PricePerStudent, FlatPrice: dto.FlatPrice,
		BillingCycle: dto.BillingCycle, Features: dto.Features, MaxStudents: dto.MaxStudents,
		MaxTeachers: dto.MaxTeachers, MaxStorageMB: dto.MaxStorageMB, IsActive: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.CreatePlan(ctx, plan); err != nil {
			return fmt.Errorf("failed to create subscription plan: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventPlanCreated, "", domain.PlanChangedPayload{
			PlanID: plan.ID, Name: plan.Name, Tier: string(plan.Tier),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPlan(ctx, plan.ID)
}

func (s *PlanService) GetPlan(ctx context.Context, id string) (*domain.SubscriptionPlan, error) {
	return s.repo.GetPlan(ctx, id)
}

// PlanLimits gives the quotas of a plan a school can join. A missing plan and one no longer offered
// (inactive) are both domain.ErrPlanNotFound.
func (s *PlanService) PlanLimits(ctx context.Context, id string) (*domain.PlanLimits, error) {
	plan, err := s.repo.GetPlan(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to read plan %s: %w", id, err)
	}
	if !plan.IsActive {
		return nil, domain.ErrPlanNotFound
	}
	return &domain.PlanLimits{MaxStudents: plan.MaxStudents, MaxTeachers: plan.MaxTeachers, MaxStorageMB: plan.MaxStorageMB}, nil
}

func (s *PlanService) ListPlans(ctx context.Context, activeOnly bool) ([]*domain.SubscriptionPlan, error) {
	return s.repo.ListPlans(ctx, activeOnly)
}

func (s *PlanService) UpdatePlan(ctx context.Context, id string, dto UpdatePlanDTO) (*domain.SubscriptionPlan, error) {
	existing, err := s.repo.GetPlan(ctx, id)
	if err != nil {
		return nil, err
	}
	existing.Name = dto.Name
	existing.Tier = dto.Tier
	existing.Description = dto.Description
	existing.PricingModel = dto.PricingModel
	existing.PricePerStudent = dto.PricePerStudent
	existing.FlatPrice = dto.FlatPrice
	existing.BillingCycle = dto.BillingCycle
	existing.Features = dto.Features
	existing.MaxStudents = dto.MaxStudents
	existing.MaxTeachers = dto.MaxTeachers
	existing.MaxStorageMB = dto.MaxStorageMB
	if dto.IsActive != nil {
		existing.IsActive = *dto.IsActive
	}
	if err := existing.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdatePlan(ctx, existing); err != nil {
			return fmt.Errorf("failed to update subscription plan: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventPlanUpdated, "", domain.PlanChangedPayload{
			PlanID: existing.ID, Name: existing.Name, Tier: string(existing.Tier),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPlan(ctx, id)
}

func (s *PlanService) DeletePlan(ctx context.Context, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.DeletePlan(ctx, id); err != nil {
			return err
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventPlanDeleted, "", domain.PlanChangedPayload{PlanID: id})
	})
}

// -------------------------------------------------------------
// Coupons
// -------------------------------------------------------------

func (s *PlanService) CreateCoupon(ctx context.Context, dto CreateCouponDTO) (*domain.Coupon, error) {
	now := time.Now()
	coupon := &domain.Coupon{
		ID: uuid.New().String(), Code: dto.Code, Description: dto.Description, Type: dto.Type,
		Value: dto.Value, ExpiresAt: dto.ExpiresAt, MaxRedemptions: dto.MaxRedemptions,
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := coupon.Validate(); err != nil {
		return nil, err
	}
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.CreateCoupon(ctx, coupon); err != nil {
			return fmt.Errorf("failed to create coupon: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventCouponCreated, "", domain.CouponChangedPayload{
			CouponID: coupon.ID, Code: coupon.Code,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetCoupon(ctx, coupon.ID)
}

func (s *PlanService) GetCouponByCode(ctx context.Context, code string) (*domain.Coupon, error) {
	return s.repo.GetCouponByCode(ctx, code)
}

func (s *PlanService) ListCoupons(ctx context.Context, activeOnly bool) ([]*domain.Coupon, error) {
	return s.repo.ListCoupons(ctx, activeOnly)
}

func (s *PlanService) UpdateCoupon(ctx context.Context, id string, dto UpdateCouponDTO) (*domain.Coupon, error) {
	existing, err := s.repo.GetCoupon(ctx, id)
	if err != nil {
		return nil, err
	}
	existing.Description = dto.Description
	existing.Value = dto.Value
	existing.ExpiresAt = dto.ExpiresAt
	existing.MaxRedemptions = dto.MaxRedemptions
	if dto.IsActive != nil {
		existing.IsActive = *dto.IsActive
	}
	if err := existing.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateCoupon(ctx, existing); err != nil {
			return fmt.Errorf("failed to update coupon: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventCouponUpdated, "", domain.CouponChangedPayload{
			CouponID: existing.ID, Code: existing.Code,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetCoupon(ctx, id)
}

func (s *PlanService) DeleteCoupon(ctx context.Context, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteCoupon(ctx, id); err != nil {
			return err
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventCouponDeleted, "", domain.CouponChangedPayload{CouponID: id})
	})
}
