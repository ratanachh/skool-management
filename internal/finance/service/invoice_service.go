package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/memberclient"
)

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// GenerateBatchInvoicesDTO drives automated invoice generation for every enrolled student in a
// class/section against one or more fee structures for a single named billing period.
type GenerateBatchInvoicesDTO struct {
	AcademicYearID  string    `json:"academic_year_id"`
	ClassID         string    `json:"class_id"`
	SectionID       string    `json:"section_id,omitempty"`
	FeeStructureIDs []string  `json:"fee_structure_ids"`
	PeriodLabel     string    `json:"period_label"`
	IssueDate       time.Time `json:"issue_date"`
	DueDate         time.Time `json:"due_date"`
}

// BatchInvoiceResult summarizes the outcome of a batch invoice generation run.
type BatchInvoiceResult struct {
	Created      []*domain.Invoice `json:"created"`
	SkippedCount int               `json:"skipped_count"` // students who already had an invoice for this period
	SkippedIDs   []string          `json:"skipped_student_ids,omitempty"`
}

// CancelInvoiceDTO carries the reason an invoice is being voided.
type CancelInvoiceDTO struct {
	Reason string `json:"reason"`
}

// -------------------------------------------------------------
// InvoiceService
// -------------------------------------------------------------

type InvoiceService struct {
	repo         domain.FinanceRepository
	memberClient *memberclient.Client
	txs          TxRunner
	outbox       OutboxAppender
}

func NewInvoiceService(repo domain.FinanceRepository, memberClient *memberclient.Client, txs TxRunner, outboxStore OutboxAppender) *InvoiceService {
	return &InvoiceService{repo: repo, memberClient: memberClient, txs: txs, outbox: outboxStore}
}

// GenerateBatchInvoices creates one combined invoice per enrolled student in the target class/
// section, itemizing every requested fee structure as a line item, applying each student's active
// discounts/scholarships and the fee structure's early-bird discount (if the issue date qualifies),
// and skipping any student who already has an invoice for the same academic year + period label.
func (s *InvoiceService) GenerateBatchInvoices(ctx context.Context, schoolID string, dto GenerateBatchInvoicesDTO) (*BatchInvoiceResult, error) {
	if dto.ClassID == "" || dto.PeriodLabel == "" || len(dto.FeeStructureIDs) == 0 {
		return nil, apperr.New("class_id, period_label, and at least one fee_structure_id are required")
	}

	feeStructures := make([]*domain.FeeStructure, 0, len(dto.FeeStructureIDs))
	for _, id := range dto.FeeStructureIDs {
		fs, err := s.repo.GetFeeStructure(ctx, schoolID, id)
		if err != nil {
			return nil, fmt.Errorf("fee structure %s: %w", id, err)
		}
		if !fs.AppliesToClass(dto.ClassID) {
			return nil, fmt.Errorf("fee structure %s for class %s: %w", id, dto.ClassID, domain.ErrFeeStructureClassMismatch)
		}
		feeStructures = append(feeStructures, fs)
	}

	students, err := s.memberClient.ListStudents(ctx, schoolID, dto.ClassID, dto.SectionID, "ENROLLED")
	if err != nil {
		return nil, fmt.Errorf("failed to fetch enrolled students for invoicing: %w", err)
	}

	issueDate := dto.IssueDate
	if issueDate.IsZero() {
		issueDate = time.Now()
	}
	dueDate := dto.DueDate

	result := &BatchInvoiceResult{}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		for _, student := range students {
			exists, err := txRepo.ExistsInvoiceForPeriod(ctx, schoolID, student.ID, dto.AcademicYearID, dto.PeriodLabel)
			if err != nil {
				return fmt.Errorf("failed to check existing invoice for student %s: %w", student.ID, err)
			}
			if exists {
				result.SkippedCount++
				result.SkippedIDs = append(result.SkippedIDs, student.ID)
				continue
			}

			discounts, err := txRepo.ListStudentDiscounts(ctx, schoolID, student.ID, true)
			if err != nil {
				return fmt.Errorf("failed to fetch discounts for student %s: %w", student.ID, err)
			}

			lineItems := make([]domain.InvoiceLineItem, 0, len(feeStructures))
			for _, fs := range feeStructures {
				lineItems = append(lineItems, buildLineItem(fs, discounts, issueDate, dto.AcademicYearID))
			}

			studentDueDate := dueDate
			if studentDueDate.IsZero() {
				studentDueDate = issueDate.AddDate(0, 0, maxDueDayOffset(feeStructures))
			}

			now := time.Now()
			inv := &domain.Invoice{
				ID:             uuid.New().String(),
				SchoolID:       schoolID,
				StudentID:      student.ID,
				StudentName:    student.FullName(),
				ClassID:        student.ClassID,
				ClassName:      student.ClassName,
				SectionID:      student.SectionID,
				SectionName:    student.SectionName,
				GuardianName:   student.GuardianName,
				GuardianPhone:  student.GuardianPhone,
				GuardianEmail:  student.GuardianEmail,
				AcademicYearID: dto.AcademicYearID,
				PeriodLabel:    dto.PeriodLabel,
				IssueDate:      issueDate,
				DueDate:        studentDueDate,
				LineItems:      lineItems,
				CreatedAt:      now,
				UpdatedAt:      now,
			}
			inv.RecalculateTotals()

			if err := inv.Validate(); err != nil {
				return fmt.Errorf("invalid invoice for student %s: %w", student.ID, err)
			}
			if err := txRepo.CreateInvoice(ctx, inv); err != nil {
				return fmt.Errorf("failed to create invoice for student %s: %w", student.ID, err)
			}
			result.Created = append(result.Created, inv)
		}

		invoiceIDs := make([]string, 0, len(result.Created))
		for _, inv := range result.Created {
			invoiceIDs = append(invoiceIDs, inv.ID)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventInvoicesBatchGenerated, schoolID, domain.InvoicesBatchGeneratedPayload{
			SchoolID: schoolID, ClassID: dto.ClassID, PeriodLabel: dto.PeriodLabel,
			CreatedCount: len(result.Created), SkippedCount: result.SkippedCount, InvoiceIDs: invoiceIDs,
		})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// buildLineItem computes one invoice line for a fee structure, applying (in order) the fee
// structure's own early-bird discount and every active, matching student discount/scholarship.
func buildLineItem(fs *domain.FeeStructure, discounts []*domain.StudentDiscount, issueDate time.Time, academicYearID string) domain.InvoiceLineItem {
	li := domain.InvoiceLineItem{
		FeeStructureID: fs.ID,
		FeeHeadType:    fs.FeeHeadType,
		Description:    fs.Name,
		Amount:         fs.Amount,
	}

	var discountAmount float64
	if fs.EarlyBirdDiscountPercentage > 0 && fs.EarlyBirdDiscountDeadlineDays > 0 {
		deadline := issueDate.AddDate(0, 0, fs.EarlyBirdDiscountDeadlineDays)
		if !issueDate.After(deadline) {
			discountAmount += fs.Amount * fs.EarlyBirdDiscountPercentage / 100.0
		}
	}

	remaining := fs.Amount - discountAmount
	for _, d := range discounts {
		if !d.AppliesTo(fs.FeeHeadType, academicYearID) {
			continue
		}
		if remaining <= 0 {
			break
		}
		amt := d.ComputeAmount(remaining)
		discountAmount += amt
		remaining -= amt
	}

	li.DiscountAmount = discountAmount
	li.NetAmount = fs.Amount - discountAmount
	return li
}

func maxDueDayOffset(feeStructures []*domain.FeeStructure) int {
	max := 14
	for i, fs := range feeStructures {
		if i == 0 || fs.DueDayOffset > max {
			max = fs.DueDayOffset
		}
	}
	return max
}

// GetInvoice returns a single invoice, auto-refreshing its OVERDUE status and any accrued late
// fines as of now before returning it (and persisting the refresh if anything changed).
// GetInvoice and ListInvoices's lazy status/late-fine refresh below is an incidental background
// write on a read path, not a deliberate user action — like member's SyncInitialStaffAndStudents,
// it intentionally does NOT go through RunInTx/outbox. RefreshOverdueInvoices (the deliberate,
// explicitly-triggered batch action) below does.
func (s *InvoiceService) GetInvoice(ctx context.Context, schoolID string, id string) (*domain.Invoice, error) {
	inv, err := s.repo.GetInvoice(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	if changed, err := refreshInvoice(ctx, s.repo, inv); err != nil {
		return nil, err
	} else if changed {
		return s.repo.GetInvoice(ctx, schoolID, id)
	}
	return inv, nil
}

func (s *InvoiceService) ListInvoices(ctx context.Context, schoolID string, studentID string, classID string, status string) ([]*domain.Invoice, error) {
	invoices, err := s.repo.ListInvoices(ctx, schoolID, studentID, classID, status)
	if err != nil {
		return nil, err
	}
	for _, inv := range invoices {
		// Best-effort refresh: a stale OVERDUE flag or missing late fine on a list view isn't
		// worth failing the whole request over; RefreshOverdueStatus below already persists the
		// simple status flip, and late-fine accrual is finalized on individual GetInvoice/payment.
		if _, err := refreshInvoice(ctx, s.repo, inv); err != nil {
			return nil, err
		}
	}
	return invoices, nil
}

// RefreshOverdueInvoices batch-recalculates overdue status and accrued late fines across every
// invoice that could plausibly be overdue for a school. GetInvoice/ListInvoices already refresh an
// invoice lazily whenever it is viewed, so this exists for administrators who want to force a
// full recalculation on demand (e.g. right after a fee structure's late-fine rule changes) and as
// the hook a future scheduled job (there is no cron/NATS wiring for this in the codebase yet) would
// call to keep the defaulters list and collection reports accurate even for invoices nobody has
// viewed recently. Returns how many invoices were actually changed.
func (s *InvoiceService) RefreshOverdueInvoices(ctx context.Context, schoolID string) (int, error) {
	candidates, err := s.repo.ListOverdueCandidates(ctx, schoolID, time.Now())
	if err != nil {
		return 0, fmt.Errorf("failed to list overdue candidates: %w", err)
	}

	var refreshed int
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		for _, inv := range candidates {
			changed, err := refreshInvoice(ctx, txRepo, inv)
			if err != nil {
				return err
			}
			if changed {
				refreshed++
			}
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventInvoicesOverdueRefreshed, schoolID, domain.InvoicesOverdueRefreshedPayload{
			SchoolID: schoolID, RefreshedCount: refreshed,
		})
	})
	if err != nil {
		return refreshed, err
	}
	return refreshed, nil
}

// refreshInvoice recalculates overdue status/late fine as of now and persists changes if any were
// made, using repo (either the plain repo for a lazy read-path refresh or a txRepo for the
// RefreshOverdueInvoices batch action). Returns whether the invoice was mutated.
func refreshInvoice(ctx context.Context, repo domain.FinanceRepository, inv *domain.Invoice) (bool, error) {
	if inv.Status == domain.InvoiceStatusCancelled || inv.Status == domain.InvoiceStatusPaid {
		return false, nil
	}

	now := time.Now()
	changed := inv.RefreshOverdueStatus(now)

	if inv.Status == domain.InvoiceStatusOverdue {
		newLateFine := computeAccruedLateFine(ctx, repo, inv, now)
		if newLateFine != inv.LateFineTotal {
			inv.LateFineTotal = newLateFine
			inv.RecalculateTotals()
			inv.RefreshOverdueStatus(now)
			changed = true
		}
	}

	if !changed {
		return false, nil
	}
	if err := repo.UpdateInvoice(ctx, inv); err != nil {
		return false, fmt.Errorf("failed to persist invoice status refresh: %w", err)
	}
	return true, nil
}

// computeAccruedLateFine re-derives the late fine total from each line item's originating fee
// structure rule. Line items with no resolvable fee structure (e.g. deleted since) are skipped.
func computeAccruedLateFine(ctx context.Context, repo domain.FinanceRepository, inv *domain.Invoice, asOf time.Time) float64 {
	daysOverdue := inv.DaysOverdue(asOf)
	if daysOverdue <= 0 {
		return 0
	}

	var total float64
	for _, li := range inv.LineItems {
		if li.FeeStructureID == "" {
			continue
		}
		fs, err := repo.GetFeeStructure(ctx, inv.SchoolID, li.FeeStructureID)
		if err != nil {
			continue
		}
		total += fs.ComputeLateFine(li.NetAmount, daysOverdue)
	}
	return total
}

// CancelInvoice voids an invoice that has not yet received any payments.
func (s *InvoiceService) CancelInvoice(ctx context.Context, schoolID string, id string, dto CancelInvoiceDTO) (*domain.Invoice, error) {
	inv, err := s.repo.GetInvoice(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	if inv.Status == domain.InvoiceStatusCancelled {
		return nil, domain.ErrInvoiceAlreadyCancelled
	}
	if inv.AmountPaid > 0 {
		return nil, domain.ErrInvalidInvoiceCancel
	}

	now := time.Now()
	inv.Status = domain.InvoiceStatusCancelled
	inv.CancelledReason = dto.Reason
	inv.CancelledAt = &now

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateInvoice(ctx, inv); err != nil {
			return fmt.Errorf("failed to cancel invoice: %w", err)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventInvoiceCancelled, schoolID, domain.InvoiceCancelledPayload{
			InvoiceID: id, SchoolID: schoolID, Reason: dto.Reason,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetInvoice(ctx, schoolID, id)
}
