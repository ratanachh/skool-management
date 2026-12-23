package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// GenerateBatchPayrollRunDTO drives automated DRAFT payslip generation for a school's staff.
type GenerateBatchPayrollRunDTO struct {
	PeriodLabel       string    `json:"period_label"`
	PeriodStart       time.Time `json:"period_start"`
	PeriodEnd         time.Time `json:"period_end"`
	StaffIDs          []string  `json:"staff_ids,omitempty"` // empty = every ACTIVE staff member
	GeneratedByUserID string    `json:"generated_by_user_id,omitempty"`
}

// BatchPayrollResult summarizes the outcome of a batch payroll run generation.
type BatchPayrollResult struct {
	Run             *domain.PayrollRun `json:"run"`
	PayslipsCreated int                `json:"payslips_created"`
	// SkippedStaffIDs lists active staff with no active salary structure on file — payroll cannot
	// be computed for them until an admin defines one.
	SkippedStaffIDs []string `json:"skipped_staff_ids,omitempty"`
}

// AddPayslipAdjustmentDTO adds a one-off bonus, overtime, or manual correction line to a payslip.
// Only permitted while the owning payroll run is still DRAFT.
type AddPayslipAdjustmentDTO struct {
	Category domain.PayslipLineItemCategory `json:"category"` // BONUS, OVERTIME, or ADJUSTMENT
	Name     string                         `json:"name"`
	Amount   float64                        `json:"amount"` // positive adds to net pay; ADJUSTMENT may be negative
}

// DisbursementEntry is one row of the bank batch-transfer export.
type DisbursementEntry struct {
	StaffID               string  `json:"staff_id"`
	StaffName             string  `json:"staff_name"`
	EmployeeCode          string  `json:"employee_code,omitempty"`
	BankAccountHolderName string  `json:"bank_account_holder_name,omitempty"`
	BankAccountNumber     string  `json:"bank_account_number,omitempty"`
	BankName              string  `json:"bank_name,omitempty"`
	NetAmount             float64 `json:"net_amount"`
	// DeductionShortfall is the part of this payslip's deductions that did not fit in its pay
	// (see Payslip.RecalculateTotals): not transferred, and still owed. Zero when all was deducted.
	DeductionShortfall float64 `json:"deduction_shortfall"`
	HasBankDetails     bool    `json:"has_bank_details"`
}

// -------------------------------------------------------------
// PayrollService
// -------------------------------------------------------------

// PayrollService drives the monthly payroll run lifecycle: batch DRAFT generation from active
// salary structures + approved unpaid leave, manual adjustments, the approval workflow, and the
// bank disbursement export. Staff names, codes, bank details and approved leave are read from
// member-service through the StaffDirectory.
type PayrollService struct {
	repo   domain.PayrollRepository
	staff  StaffDirectory
	txs    TxRunner
	outbox OutboxAppender
}

func NewPayrollService(repo domain.PayrollRepository, staff StaffDirectory, txs TxRunner, outboxStore OutboxAppender) *PayrollService {
	return &PayrollService{repo: repo, staff: staff, txs: txs, outbox: outboxStore}
}

// GenerateBatchPayrollRun creates a new DRAFT payroll run and one DRAFT payslip per targeted staff
// member who has an active salary structure, itemizing standard allowances/deductions plus any
// unpaid-leave deduction computed from approved UNPAID leave records overlapping the period. Staff
// with no active salary structure are skipped and reported, not failed.
//
// Unpaid leave is read once, when the run is generated. Leave approved later is not picked up
// automatically: while the run is DRAFT an admin adds a manual ADJUSTMENT to the payslip, or
// cancels the run and generates it again. There is deliberately no auto-recalculation.
func (s *PayrollService) GenerateBatchPayrollRun(ctx context.Context, schoolID string, dto GenerateBatchPayrollRunDTO) (*BatchPayrollResult, error) {
	run := &domain.PayrollRun{
		ID: uuid.New().String(), SchoolID: schoolID, PeriodLabel: dto.PeriodLabel,
		PeriodStart: dto.PeriodStart, PeriodEnd: dto.PeriodEnd, Status: domain.PayrollRunStatusDraft,
		GeneratedByUserID: dto.GeneratedByUserID, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := run.Validate(); err != nil {
		return nil, err
	}
	// Fast refusal before any work; the authoritative check repeats under the lock below.
	exists, err := s.repo.ExistsActivePayrollRunForPeriod(ctx, schoolID, dto.PeriodLabel, run.PeriodStart, run.PeriodEnd)
	if err != nil {
		return nil, fmt.Errorf("failed to check for an existing payroll run: %w", err)
	}
	if exists {
		return nil, domain.ErrPayrollRunAlreadyExists
	}

	staffList, err := s.resolveTargetStaff(ctx, schoolID, dto.StaffIDs)
	if err != nil {
		return nil, err
	}

	// Unpaid leave lives in member-service and is only read, never written here, so it is read
	// before the transaction. Inside RunInTx every read goes through txRepo: a pool read there
	// would wait for a second connection while this one holds the period lock, and with enough
	// parallel generate calls every pooled connection is held by a waiting transaction.
	unpaidDays, err := s.computeUnpaidLeaveDays(ctx, schoolID, staffList, run.PeriodStart, run.PeriodEnd)
	if err != nil {
		return nil, err
	}

	result := &BatchPayrollResult{Run: run}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		// One school's runs are created one at a time: lock, check for any active run with the
		// same label or an overlapping date range, then insert. A CANCELLED run blocks nothing.
		if err := txRepo.LockPayrollPeriods(ctx, schoolID); err != nil {
			return err
		}
		exists, err := txRepo.ExistsActivePayrollRunForPeriod(ctx, schoolID, run.PeriodLabel, run.PeriodStart, run.PeriodEnd)
		if err != nil {
			return fmt.Errorf("failed to check for an existing payroll run: %w", err)
		}
		if exists {
			return domain.ErrPayrollRunAlreadyExists
		}
		if err := txRepo.CreatePayrollRun(ctx, run); err != nil {
			if errors.Is(err, domain.ErrPayrollRunAlreadyExists) {
				return err
			}
			return fmt.Errorf("failed to create payroll run: %w", err)
		}

		var totalGross, totalDeductions, totalNet int64
		for _, staff := range staffList {
			salary, err := txRepo.GetActiveSalaryStructureByStaff(ctx, schoolID, staff.ID)
			if errors.Is(err, domain.ErrSalaryStructureNotFound) {
				result.SkippedStaffIDs = append(result.SkippedStaffIDs, staff.ID)
				continue
			}
			if err != nil {
				return fmt.Errorf("failed to load the salary structure of staff %s: %w", staff.ID, err)
			}

			payslip, err := buildDraftPayslip(schoolID, run, staff, salary, unpaidDays[staff.ID])
			if err != nil {
				return fmt.Errorf("failed to build payslip for staff %s: %w", staff.ID, err)
			}
			if err := txRepo.CreatePayslip(ctx, payslip); err != nil {
				return fmt.Errorf("failed to create payslip for staff %s: %w", staff.ID, err)
			}
			result.PayslipsCreated++
			totalGross += domain.ToCents(payslip.GrossAmount)
			totalDeductions += domain.ToCents(payslip.TotalDeductions)
			totalNet += domain.ToCents(payslip.NetAmount)
		}

		run.TotalGrossAmount = domain.FromCents(totalGross)
		run.TotalDeductions = domain.FromCents(totalDeductions)
		run.TotalNetAmount = domain.FromCents(totalNet)
		run.StaffCount = result.PayslipsCreated
		if err := txRepo.UpdatePayrollRun(ctx, run); err != nil {
			return fmt.Errorf("failed to persist payroll run totals: %w", err)
		}

		return publishPayrollEvent(ctx, s.outbox, tx, domain.EventPayrollRunGenerated, schoolID, domain.PayrollRunGeneratedPayload{
			RunID: run.ID, SchoolID: schoolID, PeriodLabel: run.PeriodLabel,
			PayslipsCreated: result.PayslipsCreated, TotalNetAmount: run.TotalNetAmount,
		})
	})
	if err != nil {
		return result, err
	}

	reloaded, err := s.repo.GetPayrollRun(ctx, schoolID, run.ID)
	if err != nil {
		return result, err
	}
	result.Run = reloaded
	return result, nil
}

func (s *PayrollService) resolveTargetStaff(ctx context.Context, schoolID string, staffIDs []string) ([]*domain.StaffProfile, error) {
	if len(staffIDs) > 0 {
		profiles, err := s.staff.PayrollProfiles(ctx, schoolID, staffIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to look up the named staff: %w", err)
		}
		byID := make(map[string]*domain.StaffProfile, len(profiles))
		for i := range profiles {
			byID[profiles[i].ID] = &profiles[i]
		}
		// In the order named; any unknown ID, or one of another school, refuses the whole run.
		staffList := make([]*domain.StaffProfile, 0, len(staffIDs))
		for _, id := range staffIDs {
			staff, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("staff %s: %w", id, domain.ErrStaffNotFound)
			}
			staffList = append(staffList, staff)
		}
		return staffList, nil
	}
	profiles, err := s.staff.PayrollProfiles(ctx, schoolID, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list active staff: %w", err)
	}
	staffList := make([]*domain.StaffProfile, len(profiles))
	for i := range profiles {
		staffList[i] = &profiles[i]
	}
	return staffList, nil
}

// buildDraftPayslip computes one staff member's baseline payslip: allowances/standard deductions
// from their salary structure, plus an unpaid-leave deduction prorated by calendar days in the
// period. Bonuses/overtime are added afterward via AddPayslipAdjustment, while the run is DRAFT.
// It makes no database call, so it is safe inside a transaction.
func buildDraftPayslip(schoolID string, run *domain.PayrollRun, staff *domain.StaffProfile, salary *domain.SalaryStructure, unpaidDays int) (*domain.Payslip, error) {
	gross := salary.ComputeGross()

	periodDays := int64(run.PeriodEnd.Sub(run.PeriodStart).Hours()/24) + 1
	var unpaidDeduction float64
	if periodDays > 0 && unpaidDays > 0 {
		// base / days * n, computed in cents and rounded once (half away from zero).
		baseCents := domain.ToCents(salary.BaseSalary)
		unpaidCents := min(divRoundHalfAwayFromZero(baseCents*int64(unpaidDays), periodDays), baseCents)
		unpaidDeduction = domain.FromCents(unpaidCents)
	}

	lineItems := make([]domain.PayslipLineItem, 0, len(salary.Allowances)+len(salary.Deductions)+1)
	for _, a := range salary.Allowances {
		name := a.Name
		if name == "" {
			name = string(a.Type) + " Allowance"
		}
		lineItems = append(lineItems, domain.PayslipLineItem{Category: domain.LineItemAllowance, Name: name, Amount: a.Amount})
	}
	for _, d := range salary.Deductions {
		name := d.Name
		if name == "" {
			name = string(d.Type) + " Deduction"
		}
		lineItems = append(lineItems, domain.PayslipLineItem{Category: domain.LineItemDeduction, Name: name, Amount: -d.ComputeAmount(gross)})
	}
	if unpaidDays > 0 {
		lineItems = append(lineItems, domain.PayslipLineItem{
			Category: domain.LineItemUnpaidLeave,
			Name:     fmt.Sprintf("Unpaid leave (%d day(s))", unpaidDays),
			Amount:   -unpaidDeduction,
		})
	}

	now := time.Now()
	payslip := &domain.Payslip{
		ID: uuid.New().String(), SchoolID: schoolID, PayrollRunID: run.ID, StaffID: staff.ID,
		StaffName: staff.FirstName + " " + staff.LastName, EmployeeCode: staff.EmployeeCode,
		Department: staff.Department, Designation: staff.Designation, PeriodLabel: run.PeriodLabel,
		BaseSalary: salary.BaseSalary, LineItems: lineItems, UnpaidLeaveDays: unpaidDays,
		Status:                domain.PayrollRunStatusDraft,
		BankAccountHolderName: staff.BankAccountHolderName, BankAccountNumber: staff.BankAccountNumber, BankName: staff.BankName,
		CreatedAt: now, UpdatedAt: now,
	}
	payslip.RecalculateTotals()
	if err := payslip.Validate(); err != nil {
		return nil, err
	}
	return payslip, nil
}

// computeUnpaidLeaveDays sums, per staff member, the days of every APPROVED, UNPAID-type leave that
// overlaps the payroll period (member-service's leave records: there is no separate staff
// attendance-tracking subsystem, so unpaid leave is the deduction signal used). One lookup covers
// every staff member; it asks one day wider on each side and clips to the period here, so a period
// given with a time zone offset counts exactly the days it covers.
func (s *PayrollService) computeUnpaidLeaveDays(ctx context.Context, schoolID string, staffList []*domain.StaffProfile, periodStart time.Time, periodEnd time.Time) (map[string]int, error) {
	days := make(map[string]int, len(staffList))
	if len(staffList) == 0 {
		return days, nil
	}
	ids := make([]string, len(staffList))
	for i, staff := range staffList {
		ids[i] = staff.ID
	}
	leaves, err := s.staff.ApprovedLeaves(ctx, schoolID, ids, periodStart.AddDate(0, 0, -1), periodEnd.AddDate(0, 0, 1), domain.LeaveTypeUnpaid)
	if err != nil {
		return nil, fmt.Errorf("failed to list approved unpaid leave: %w", err)
	}
	for _, leave := range leaves {
		if leave.LeaveType != domain.LeaveTypeUnpaid {
			continue
		}
		start := leave.StartDate
		if periodStart.After(start) {
			start = periodStart
		}
		end := leave.EndDate
		if periodEnd.Before(end) {
			end = periodEnd
		}
		if end.Before(start) {
			continue // no overlap with this payroll period
		}
		days[leave.StaffID] += int(end.Sub(start).Hours()/24) + 1
	}
	return days, nil
}

// AddPayslipAdjustment appends a bonus, overtime, or manual-correction line item to a payslip and
// recalculates both its totals and the owning run's aggregate totals. Only allowed while the run
// is still DRAFT — once submitted for approval, payslips are frozen.
//
// The run and then the payslip are locked (SELECT ... FOR UPDATE) inside the transaction, and the
// DRAFT checks are made on those locked rows, so a parallel adjustment cannot be lost and an
// adjustment racing a submit or an approval cannot change a payslip that is no longer DRAFT.
// The lock order (run, then payslip) is the same as a run transition's, so they cannot deadlock.
func (s *PayrollService) AddPayslipAdjustment(ctx context.Context, schoolID string, payslipID string, dto AddPayslipAdjustmentDTO) (*domain.Payslip, error) {
	if err := validateAdjustment(dto); err != nil {
		return nil, err
	}

	// Fast refusal outside the transaction (unknown payslip, run no longer DRAFT); repeated below
	// on locked rows, where it counts.
	current, err := s.repo.GetPayslip(ctx, schoolID, payslipID)
	if err != nil {
		return nil, err
	}
	run, err := s.repo.GetPayrollRun(ctx, schoolID, current.PayrollRunID)
	if err != nil {
		return nil, err
	}
	if !run.IsEditable() {
		return nil, domain.ErrPayrollRunNotEditable
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		lockedRun, err := txRepo.GetPayrollRunForUpdate(ctx, schoolID, current.PayrollRunID)
		if err != nil {
			return err
		}
		if !lockedRun.IsEditable() {
			return domain.ErrPayrollRunNotEditable
		}
		payslip, err := txRepo.GetPayslipForUpdate(ctx, schoolID, payslipID)
		if err != nil {
			return err
		}
		if payslip.PayrollRunID != lockedRun.ID || payslip.Status != domain.PayrollRunStatusDraft {
			return domain.ErrPayrollRunNotEditable
		}

		payslip.LineItems = append(payslip.LineItems, domain.PayslipLineItem{Category: dto.Category, Name: dto.Name, Amount: dto.Amount})
		payslip.RecalculateTotals()
		if !payslip.FitsMoneyColumns() {
			return domain.ErrInvalidAdjustment
		}
		if err := txRepo.UpdatePayslip(ctx, payslip); err != nil {
			return fmt.Errorf("failed to save payslip adjustment: %w", err)
		}
		if err := refreshRunTotals(ctx, txRepo, lockedRun); err != nil {
			return err
		}
		return publishPayrollEvent(ctx, s.outbox, tx, domain.EventPayslipAdjusted, schoolID, domain.PayslipAdjustedPayload{
			PayslipID: payslipID, SchoolID: schoolID, RunID: lockedRun.ID, Category: string(dto.Category), Amount: dto.Amount,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPayslip(ctx, schoolID, payslipID)
}

// validateAdjustment refuses an adjustment without a name, of a category other than BONUS,
// OVERTIME or ADJUSTMENT, with a zero or sub-cent amount, an amount a NUMERIC(12,2) column
// cannot hold, or a negative BONUS or OVERTIME (only ADJUSTMENT may lower pay).
func validateAdjustment(dto AddPayslipAdjustmentDTO) error {
	if dto.Name == "" || dto.Amount == 0 {
		return domain.ErrInvalidAdjustment
	}
	switch dto.Category {
	case domain.LineItemBonus, domain.LineItemOvertime:
		if dto.Amount < 0 {
			return domain.ErrInvalidAdjustment
		}
	case domain.LineItemAdjustment:
	default:
		return domain.ErrInvalidLineItemCategory
	}
	if !domain.IsStorableAmount(math.Abs(dto.Amount)) {
		return domain.ErrInvalidAdjustment
	}
	return nil
}

// refreshRunTotals recomputes a payroll run's aggregate gross/deductions/net totals from its
// current payslips, in whole cents, so the run total always equals the sum of its payslips.
// repo must be a transaction-bound repository and run must be locked (GetPayrollRunForUpdate)
// in that transaction, so two refreshes of one run cannot interleave.
func refreshRunTotals(ctx context.Context, repo domain.PayrollRepository, run *domain.PayrollRun) error {
	payslips, err := repo.ListPayslipsByRun(ctx, run.SchoolID, run.ID)
	if err != nil {
		return err
	}
	var gross, deductions, net int64
	for _, p := range payslips {
		gross += domain.ToCents(p.GrossAmount)
		deductions += domain.ToCents(p.TotalDeductions)
		net += domain.ToCents(p.NetAmount)
	}
	run.TotalGrossAmount = domain.FromCents(gross)
	run.TotalDeductions = domain.FromCents(deductions)
	run.TotalNetAmount = domain.FromCents(net)
	run.StaffCount = len(payslips)
	if err := repo.UpdatePayrollRun(ctx, run); err != nil {
		return fmt.Errorf("failed to refresh payroll run totals: %w", err)
	}
	return nil
}

// divRoundHalfAwayFromZero divides n by d (d > 0) and rounds the quotient half away from zero.
func divRoundHalfAwayFromZero(n int64, d int64) int64 {
	q, r := n/d, n%d
	if r < 0 {
		r = -r
	}
	if 2*r >= d {
		if n < 0 {
			q--
		} else {
			q++
		}
	}
	return q
}

// -------------------------------------------------------------
// Approval Workflow
// -------------------------------------------------------------

// transitionRunAndPublish validates and applies a PayrollRun status transition, syncs every
// payslip in the run to the new status, and publishes eventType — all inside one transaction.
// The run row is locked (SELECT ... FOR UPDATE) before its status is checked, so of two parallel
// transitions only the first commits; the second sees the new status, is refused, and publishes
// nothing. The event goes to the outbox in the same transaction, so it exists only if it commits.
func (s *PayrollService) transitionRunAndPublish(ctx context.Context, schoolID string, runID string, next domain.PayrollRunStatus, eventType string, mutate func(*domain.PayrollRun), disbursedAt *time.Time) (*domain.PayrollRun, error) {
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		run, err := txRepo.GetPayrollRunForUpdate(ctx, schoolID, runID)
		if err != nil {
			return err
		}
		if !run.CanTransitionTo(next) {
			return domain.ErrInvalidRunStatusChange
		}
		run.Status = next
		if mutate != nil {
			mutate(run)
		}
		if err := txRepo.UpdatePayrollRun(ctx, run); err != nil {
			return fmt.Errorf("failed to update payroll run status: %w", err)
		}

		payslips, err := txRepo.ListPayslipsByRun(ctx, schoolID, runID)
		if err != nil {
			return err
		}
		for _, p := range payslips {
			p.Status = next
			if disbursedAt != nil {
				p.DisbursedAt = disbursedAt
			}
			if err := txRepo.UpdatePayslip(ctx, p); err != nil {
				return fmt.Errorf("failed to sync payslip %s status: %w", p.ID, err)
			}
		}

		return publishPayrollEvent(ctx, s.outbox, tx, eventType, schoolID, domain.PayrollRunStatusChangedPayload{
			RunID: runID, SchoolID: schoolID, Status: string(next),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPayrollRun(ctx, schoolID, runID)
}

// SubmitForApproval moves a DRAFT run to PENDING_APPROVAL, freezing its payslips against further
// adjustment (see PayrollRun.IsEditable).
func (s *PayrollService) SubmitForApproval(ctx context.Context, schoolID string, runID string) (*domain.PayrollRun, error) {
	return s.transitionRunAndPublish(ctx, schoolID, runID, domain.PayrollRunStatusPendingApproval, domain.EventPayrollRunSubmitted, nil, nil)
}

// ApprovePayrollRun moves a PENDING_APPROVAL run to APPROVED.
func (s *PayrollService) ApprovePayrollRun(ctx context.Context, schoolID string, runID string, approvedByUserID string) (*domain.PayrollRun, error) {
	return s.transitionRunAndPublish(ctx, schoolID, runID, domain.PayrollRunStatusApproved, domain.EventPayrollRunApproved, func(r *domain.PayrollRun) {
		now := time.Now()
		r.ApprovedByUserID = approvedByUserID
		r.ApprovedAt = &now
	}, nil)
}

// MarkPayrollRunPaid moves an APPROVED run to PAID once bank disbursement has completed, stamping
// every payslip's DisbursedAt.
func (s *PayrollService) MarkPayrollRunPaid(ctx context.Context, schoolID string, runID string) (*domain.PayrollRun, error) {
	now := time.Now()
	return s.transitionRunAndPublish(ctx, schoolID, runID, domain.PayrollRunStatusPaid, domain.EventPayrollRunPaid, func(r *domain.PayrollRun) {
		r.PaidAt = &now
	}, &now)
}

// CancelPayrollRun voids a DRAFT or PENDING_APPROVAL run.
func (s *PayrollService) CancelPayrollRun(ctx context.Context, schoolID string, runID string) (*domain.PayrollRun, error) {
	return s.transitionRunAndPublish(ctx, schoolID, runID, domain.PayrollRunStatusCancelled, domain.EventPayrollRunCancelled, nil, nil)
}

// -------------------------------------------------------------
// Reads
// -------------------------------------------------------------

func (s *PayrollService) GetPayrollRun(ctx context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	return s.repo.GetPayrollRun(ctx, schoolID, id)
}

func (s *PayrollService) ListPayrollRuns(ctx context.Context, schoolID string, status string) ([]*domain.PayrollRun, error) {
	return s.repo.ListPayrollRuns(ctx, schoolID, status)
}

func (s *PayrollService) GetPayslip(ctx context.Context, schoolID string, id string) (*domain.Payslip, error) {
	return s.repo.GetPayslip(ctx, schoolID, id)
}

func (s *PayrollService) ListPayslipsByRun(ctx context.Context, schoolID string, runID string) ([]*domain.Payslip, error) {
	return s.repo.ListPayslipsByRun(ctx, schoolID, runID)
}

func (s *PayrollService) ListPayslipsByStaff(ctx context.Context, schoolID string, staffID string) ([]*domain.Payslip, error) {
	return s.repo.ListPayslipsByStaff(ctx, schoolID, staffID)
}

// -------------------------------------------------------------
// Bank Disbursement Export
// -------------------------------------------------------------

// GenerateBankDisbursementReport exports a batch bank-transfer file's rows for an APPROVED or PAID
// payroll run. Staff missing bank account details are still listed (HasBankDetails=false) so the
// gap is visible rather than silently dropped.
func (s *PayrollService) GenerateBankDisbursementReport(ctx context.Context, schoolID string, runID string) ([]DisbursementEntry, error) {
	run, err := s.repo.GetPayrollRun(ctx, schoolID, runID)
	if err != nil {
		return nil, err
	}
	if run.Status != domain.PayrollRunStatusApproved && run.Status != domain.PayrollRunStatusPaid {
		return nil, apperr.Newf("a bank disbursement report is only available for an APPROVED or PAID payroll run (current status: %s)", run.Status)
	}

	payslips, err := s.repo.ListPayslipsByRun(ctx, schoolID, runID)
	if err != nil {
		return nil, err
	}
	entries := make([]DisbursementEntry, 0, len(payslips))
	for _, p := range payslips {
		entries = append(entries, DisbursementEntry{
			StaffID: p.StaffID, StaffName: p.StaffName, EmployeeCode: p.EmployeeCode,
			BankAccountHolderName: p.BankAccountHolderName, BankAccountNumber: p.BankAccountNumber, BankName: p.BankName,
			NetAmount: p.NetAmount, DeductionShortfall: p.DeductionShortfall(), HasBankDetails: p.BankAccountNumber != "",
		})
	}
	return entries, nil
}

// -------------------------------------------------------------
// Staff Self-Service (Teacher/Staff Portal)
// -------------------------------------------------------------

// GetMyPayslips resolves the caller's own StaffID from their platform user ID and lists their
// payslip history.
func (s *PayrollService) GetMyPayslips(ctx context.Context, schoolID string, userID string) ([]*domain.Payslip, error) {
	staffID, err := staffIDOfUser(ctx, s.staff, schoolID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListPayslipsByStaff(ctx, schoolID, staffID)
}

// GetMyPayslip returns a single payslip after verifying it belongs to the caller and that its run
// is final (APPROVED or PAID). A colleague's payslip and a payslip of a DRAFT, PENDING_APPROVAL or
// CANCELLED run answer the same domain.ErrPayslipNotFound, so a caller cannot probe either.
func (s *PayrollService) GetMyPayslip(ctx context.Context, schoolID string, userID string, payslipID string) (*domain.Payslip, error) {
	staffID, err := staffIDOfUser(ctx, s.staff, schoolID, userID)
	if err != nil {
		return nil, err
	}
	payslip, err := s.repo.GetPayslip(ctx, schoolID, payslipID)
	if err != nil {
		return nil, err
	}
	if payslip.StaffID != staffID {
		return nil, domain.ErrPayslipNotFound
	}
	run, err := s.repo.GetPayrollRun(ctx, schoolID, payslip.PayrollRunID)
	if err != nil {
		if errors.Is(err, domain.ErrPayrollRunNotFound) {
			return nil, domain.ErrPayslipNotFound
		}
		return nil, fmt.Errorf("failed to load payroll run of payslip: %w", err)
	}
	if !isFinalRunStatus(run.Status) {
		return nil, domain.ErrPayslipNotFound
	}
	return payslip, nil
}

// isFinalRunStatus reports whether staff may see payslips of a run in this status: only APPROVED
// and PAID figures are final.
func isFinalRunStatus(status domain.PayrollRunStatus) bool {
	return status == domain.PayrollRunStatusApproved || status == domain.PayrollRunStatusPaid
}
