package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// TxRunner is satisfied by *infrastructure.PostgresTenantRepository.RunInTx. Declared here, not
// in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay framework-free.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

// RegisterTenantDTO contains payload to register a new school
type RegisterTenantDTO struct {
	SchoolName     string `json:"school_name"`
	Subdomain      string `json:"subdomain"`
	CustomDomain   string `json:"custom_domain,omitempty"`
	RegistrationNo string `json:"registration_number,omitempty"`
	AdminEmail     string `json:"admin_email"`
	AdminName      string `json:"admin_name,omitempty"`
	AdminPassword  string `json:"admin_password,omitempty"`
	ContactPhone   string `json:"contact_phone,omitempty"`
	Address        string `json:"address,omitempty"`
	Country        string `json:"country,omitempty"`
	PlanTier       string `json:"plan_tier,omitempty"`
	PrimaryColor   string `json:"primary_color,omitempty"`
	MaxStudents    int    `json:"max_students,omitempty"`
	MaxTeachers    int    `json:"max_teachers,omitempty"`
}

// OnboardingProgressDTO contains step completion data
type OnboardingProgressDTO struct {
	Step        int            `json:"step"`
	PayloadData map[string]any `json:"payload_data,omitempty"`
}

// TenantService handles the multi-tenant SaaS lifecycle of educational institutions
type TenantService struct {
	repo   domain.TenantRepository
	txs    TxRunner
	outbox OutboxAppender
	source string
	// Set by UseNewSchoolDefaults.
	defaults NewSchoolDefaultsSource
	// Set by UsePlanLimits.
	plans PlanLimitsSource
}

func NewTenantService(repo domain.TenantRepository, txs TxRunner, outboxStore OutboxAppender) *TenantService {
	return &TenantService{
		repo:   repo,
		txs:    txs,
		outbox: outboxStore,
		source: "tenant-service",
	}
}

// publish builds an event and appends it to the outbox within tx.
func (s *TenantService) publish(ctx context.Context, tx pgx.Tx, eventType string, tenantID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, tenantID, s.source, payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return s.outbox.Append(ctx, tx, evt)
}

// RegisterTenant initiates tenant onboarding with trial quotas
func (s *TenantService) RegisterTenant(ctx context.Context, dto RegisterTenantDTO) (*domain.SchoolTenant, error) {
	dto.SchoolName = strings.TrimSpace(dto.SchoolName)
	dto.AdminEmail = strings.TrimSpace(dto.AdminEmail)
	dto.Subdomain = strings.ToLower(strings.TrimSpace(dto.Subdomain))
	customDomain, err := domain.NormalizeCustomDomain(dto.CustomDomain)
	if err != nil {
		return nil, fmt.Errorf("validation failed: %w", err)
	}
	dto.CustomDomain = customDomain

	if err := s.checkNamesFree(ctx, dto.Subdomain, dto.CustomDomain); err != nil {
		return nil, err
	}

	primaryColor := dto.PrimaryColor
	if primaryColor == "" {
		primaryColor = "#2563EB"
	}

	defaults := s.newSchoolDefaults(ctx)

	// Registrations and platform settings may still name a legacy tier ("growth", "starter"); the
	// school must get the real plan ID it means, or it names no plan in subscription_plans.
	planID := domain.NormalizePlanID(dto.PlanTier)
	if planID == "" {
		planID = domain.NormalizePlanID(defaults.PlanID)
	}

	schoolID := uuid.New().String()
	quota, err := s.planQuota(ctx, schoolID, planID, defaults)
	if err != nil {
		return nil, err
	}
	// Limits written into the registration itself win over the plan's.
	if dto.MaxStudents > 0 {
		quota.MaxStudents = dto.MaxStudents
	}
	if dto.MaxTeachers > 0 {
		quota.MaxTeachers = dto.MaxTeachers
	}

	tenant := &domain.SchoolTenant{
		ID:             schoolID,
		Name:           dto.SchoolName,
		Subdomain:      dto.Subdomain,
		CustomDomain:   dto.CustomDomain,
		RegistrationNo: dto.RegistrationNo,
		Email:          dto.AdminEmail,
		Phone:          dto.ContactPhone,
		Address:        dto.Address,
		Status:         domain.StatusTrial,
		PlanID:         planID,
		Quota:          quota,
		Branding: domain.TenantBranding{
			PrimaryColor: primaryColor,
			AccentColor:  "#3B82F6",
		},
		Regional:       defaults.Regional,
		OnboardingStep: domain.StepBrandingAndInfo,
		TrialEndsAt:    time.Now().Add(time.Duration(defaults.TrialDays) * 24 * time.Hour),
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	// The same rules as a settings save: a school registered with a value it can't save again would
	// have every later settings save refused until someone fixed that value.
	if err := tenant.ValidateRegistration(); err != nil {
		return nil, fmt.Errorf("validation failed: %w", err)
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error {
		if err := txRepo.Save(ctx, tenant); err != nil {
			return fmt.Errorf("failed to save school tenant: %w", err)
		}
		return s.publish(ctx, tx, domain.EventTenantRegistered, tenant.ID, domain.TenantRegisteredPayload{
			TenantID: tenant.ID, Name: tenant.Name, Subdomain: tenant.Subdomain, PlanID: tenant.PlanID,
		})
	})
	if err != nil {
		return nil, err
	}

	logger.Info("School tenant registered successfully",
		zap.String("tenant_id", tenant.ID),
		zap.String("subdomain", tenant.Subdomain),
		zap.String("status", string(tenant.Status)),
	)

	return tenant, nil
}

// checkNamesFree refuses a subdomain or custom domain that any school already answers to, as either
// kind of name. The database enforces the same (unique subdomain, unique custom domain, and a dot
// only in custom domains), so a registration racing this check still cannot take a used name.
func (s *TenantService) checkNamesFree(ctx context.Context, subdomain string, customDomain string) error {
	taken, err := s.nameTaken(ctx, subdomain)
	if err != nil {
		return fmt.Errorf("failed to check subdomain availability: %w", err)
	}
	if taken {
		return domain.ErrSubdomainAlreadyTaken
	}
	if customDomain == "" {
		return nil
	}
	if taken, err = s.nameTaken(ctx, customDomain); err != nil {
		return fmt.Errorf("failed to check custom domain availability: %w", err)
	}
	if taken {
		return domain.ErrCustomDomainTaken
	}
	return nil
}

// nameTaken reports whether a school answers to name, as its subdomain or its custom domain.
func (s *TenantService) nameTaken(ctx context.Context, name string) (bool, error) {
	if taken, err := s.repo.ExistsBySubdomain(ctx, name); err != nil || taken {
		return taken, err
	}
	return s.repo.ExistsByCustomDomain(ctx, name)
}

// CompleteOnboardingStep records a completed onboarding wizard step. The tenant row is read and
// locked inside the transaction, so two concurrent requests cannot both pass the step-order check
// against a stale step or lower it. The event is published only when the step or status changes.
func (s *TenantService) CompleteOnboardingStep(ctx context.Context, tenantID string, step domain.OnboardingStep) (*domain.SchoolTenant, error) {
	if !step.IsValid() {
		return nil, domain.ErrInvalidOnboardingStep
	}

	var tenant *domain.SchoolTenant
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error {
		current, err := txRepo.FindByIDForUpdate(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("failed to find tenant %s: %w", tenantID, err)
		}
		if !current.Status.InService() {
			return domain.ErrSchoolSuspended
		}
		prevStep, prevStatus := current.OnboardingStep, current.Status
		if err := current.AdvanceOnboarding(step); err != nil {
			return err
		}
		tenant = current
		if current.OnboardingStep == prevStep && current.Status == prevStatus {
			return nil
		}
		if err := txRepo.Update(ctx, current); err != nil {
			return fmt.Errorf("failed to update onboarding step: %w", err)
		}
		return s.publish(ctx, tx, domain.EventTenantOnboardingSteps, current.ID, domain.TenantOnboardingStepPayload{
			TenantID: current.ID, Step: int(current.OnboardingStep), Status: string(current.Status),
		})
	})
	if err != nil {
		return nil, err
	}

	return tenant, nil
}

// ActivateSchool sets the school ACTIVE because its subscription started or a suspended one was
// paid again (billing's SchoolStatusSync). Since billing runs in billing-service, tenant-service
// follows its events instead (HandleBillingEvent); nothing in tenant-service's binary calls this.
func (s *TenantService) ActivateSchool(ctx context.Context, tenantID string) error {
	_, err := s.setStatus(ctx, tenantID, domain.StatusActive, false)
	return err
}

// SuspendSchool sets the school SUSPENDED because dunning gave up on its subscription (billing's
// SchoolStatusSync, as ActivateSchool).
func (s *TenantService) SuspendSchool(ctx context.Context, tenantID string) error {
	_, err := s.setStatus(ctx, tenantID, domain.StatusSuspended, false)
	return err
}

// UpdateTenantStatus transitions tenant lifecycle (ACTIVE, SUSPENDED, DEACTIVATED). The row is read
// and locked inside the transaction and only the status is written, so a concurrent rename or
// onboarding step is neither undone nor checked against a stale status.
//
// This is a platform (super admin) decision, so it also records now as the school's billing status
// time: a billing event dated before it, delivered late, can't undo it (HandleBillingEvent), while
// a later billing event still applies.
func (s *TenantService) UpdateTenantStatus(ctx context.Context, tenantID string, newStatus domain.TenantStatus) (*domain.SchoolTenant, error) {
	return s.setStatus(ctx, tenantID, newStatus, true)
}

// setStatus moves the school to newStatus in one transaction. manual marks a platform decision,
// which also records its time as the school's billing status time (see UpdateTenantStatus).
func (s *TenantService) setStatus(ctx context.Context, tenantID string, newStatus domain.TenantStatus, manual bool) (*domain.SchoolTenant, error) {
	if !newStatus.IsKnown() {
		return nil, domain.ErrUnknownStatus
	}

	var tenant *domain.SchoolTenant
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error {
		current, err := txRepo.FindByIDForUpdate(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("failed to find tenant %s: %w", tenantID, err)
		}
		if !current.CanTransitionTo(newStatus) {
			return fmt.Errorf("%w from %s to %s", domain.ErrInvalidStatusChange, current.Status, newStatus)
		}
		if err := txRepo.UpdateStatus(ctx, current.ID, newStatus); err != nil {
			return fmt.Errorf("failed to persist status transition: %w", err)
		}
		if manual {
			if _, err := txRepo.MarkBillingStatusAt(ctx, current.ID, time.Now()); err != nil {
				return fmt.Errorf("failed to record manual status time: %w", err)
			}
		}
		current.Status = newStatus
		tenant = current
		return s.publish(ctx, tx, domain.EventTenantStatusChanged, current.ID, domain.TenantStatusChangedPayload{
			TenantID: current.ID, Subdomain: current.Subdomain, NewStatus: string(newStatus),
		})
	})
	if err != nil {
		return nil, err
	}

	logger.Info("Tenant status transitioned",
		zap.String("tenant_id", tenant.ID),
		zap.String("new_status", string(newStatus)),
	)

	return tenant, nil
}

// UpdateSettings applies a school admin's partial settings change to their own tenant. The row is
// locked for the read-merge-write so two concurrent saves can't lose each other's fields.
func (s *TenantService) UpdateSettings(ctx context.Context, tenantID string, update domain.TenantSettingsUpdate) (*domain.SchoolTenant, error) {
	var tenant *domain.SchoolTenant
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error {
		current, err := txRepo.FindByIDForUpdate(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("failed to find tenant %s: %w", tenantID, err)
		}
		if !current.Status.InService() {
			return domain.ErrSchoolSuspended
		}
		if err := current.ApplySettings(update); err != nil {
			return err
		}
		if err := txRepo.UpdateSettings(ctx, current); err != nil {
			return fmt.Errorf("failed to persist tenant settings: %w", err)
		}
		tenant = current
		return s.publish(ctx, tx, domain.EventTenantSettingsUpdated, current.ID, domain.TenantSettingsUpdatedPayload{
			TenantID: current.ID, Name: current.Name, Subdomain: current.Subdomain,
		})
	})
	if err != nil {
		return nil, err
	}
	return tenant, nil
}

// GetTenantBySubdomain resolves public branding and tenant metadata. A suspended or deactivated
// school is not found: nobody can reach it by name until the platform reactivates it.
func (s *TenantService) GetTenantBySubdomain(ctx context.Context, subdomain string) (*domain.SchoolTenant, error) {
	tenant, err := s.repo.FindBySubdomain(ctx, subdomain)
	if err != nil {
		return nil, err
	}
	if !tenant.Status.InService() {
		return nil, domain.ErrTenantNotFound
	}
	return tenant, nil
}

// GetTenantByID retrieves tenant by UUID
func (s *TenantService) GetTenantByID(ctx context.Context, id string) (*domain.SchoolTenant, error) {
	return s.repo.FindByID(ctx, id)
}

// ListPaging returns the page and page size a tenant list really uses: page 1 for a page below 1,
// and 20 for a page size outside 1-100.
func ListPaging(page int, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	return page, pageSize
}

// ListTenants retrieves paginated tenants with optional status filter
func (s *TenantService) ListTenants(ctx context.Context, status domain.TenantStatus, page int, pageSize int) ([]*domain.SchoolTenant, int64, error) {
	page, pageSize = ListPaging(page, pageSize)
	offset := (page - 1) * pageSize
	return s.repo.List(ctx, status, offset, pageSize)
}

// SyncInitialTenants synchronizes declarative seed tenants from provided JSON bytes
func (s *TenantService) SyncInitialTenants(ctx context.Context, seedJSON ...[]byte) error {
	var raw []byte
	if len(seedJSON) > 0 && len(seedJSON[0]) > 0 {
		raw = seedJSON[0]
	}
	if len(raw) == 0 {
		return nil
	}

	var seedTenants []domain.SchoolTenant
	if err := json.Unmarshal(raw, &seedTenants); err != nil {
		logger.Error("Failed to decode seed tenants JSON", zap.Error(err))
		return fmt.Errorf("failed to decode seed tenants: %w", err)
	}

	for _, t := range seedTenants {
		exists, err := s.repo.ExistsBySubdomain(ctx, t.Subdomain)
		if err != nil {
			logger.Warn("Failed to check tenant existence during seeding", zap.String("subdomain", t.Subdomain), zap.Error(err))
			continue
		}
		if !exists {
			if t.TrialEndsAt.IsZero() {
				t.TrialEndsAt = time.Now().Add(time.Duration(s.newSchoolDefaults(ctx).TrialDays) * 24 * time.Hour)
			}
			if t.CreatedAt.IsZero() {
				t.CreatedAt = time.Now()
			}
			if t.UpdatedAt.IsZero() {
				t.UpdatedAt = time.Now()
			}
			err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, _ pgx.Tx) error {
				return txRepo.Save(ctx, &t)
			})
			if err != nil {
				logger.Error("Failed to save seed tenant", zap.String("subdomain", t.Subdomain), zap.Error(err))
			} else {
				logger.Info("Seeded school tenant successfully", zap.String("subdomain", t.Subdomain), zap.String("name", t.Name))
			}
		}
	}
	return nil
}
