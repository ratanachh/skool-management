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
		invoices := make([]domain.InvoiceStudentRef, 0, len(result.Created))
		for _, inv := range result.Created {
			invoiceIDs = append(invoiceIDs, inv.ID)
			invoices = append(invoices, domain.InvoiceStudentRef{
				InvoiceID: inv.ID,
				StudentID: inv.StudentID,
			})
		}
		return publishBatchGeneratedEvents(ctx, s.outbox, tx, domain.InvoicesBatchGeneratedPayload{
			SchoolID: schoolID, ClassID: dto.ClassID, PeriodLabel: dto.PeriodLabel,
			CreatedCount: len(result.Created), SkippedCount: result.SkippedCount,
			InvoiceIDs: invoiceIDs, Invoices: invoices,
		})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// buildLineItem computes one invoice line for a fee structure, applying (in order) the fee
// structure's own early-bird discount and every active, matching student discount/scholarship.
// All arithmetic is in whole cents: each percentage discount is rounded once, half away from zero,
// before the next one applies to what remains.
func buildLineItem(fs *domain.FeeStructure, discounts []*domain.StudentDiscount, issueDate time.Time, academicYearID string) domain.InvoiceLineItem {
	amount := domain.ToCents(fs.Amount)

	var discount int64
	if fs.EarlyBirdDiscountPercentage > 0 && fs.EarlyBirdDiscountDeadlineDays > 0 {
		deadline := issueDate.AddDate(0, 0, fs.EarlyBirdDiscountDeadlineDays)
		if !issueDate.After(deadline) {
			discount += domain.PercentOfCents(amount, fs.EarlyBirdDiscountPercentage)
		}
	}

	remaining := amount - discount
	for _, d := range discounts {
		if !d.AppliesTo(fs.FeeHeadType, academicYearID) {
			continue
		}
		if remaining <= 0 {
			break
		}
		amt := min(domain.ToCents(d.ComputeAmount(domain.FromCents(remaining))), remaining)
		discount += amt
		remaining -= amt
	}

	return domain.InvoiceLineItem{
		FeeStructureID: fs.ID,
		FeeHeadType:    fs.FeeHeadType,
		Description:    fs.Name,
		Amount:         domain.FromCents(amount),
		DiscountAmount: domain.FromCents(discount),
		NetAmount:      domain.FromCents(amount - discount),
	}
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
	if _, err := s.refreshInvoiceLocked(ctx, inv); err != nil {
		return nil, err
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
		if _, err := s.refreshInvoiceLocked(ctx, inv); err != nil {
			return nil, err
		}
	}
	return invoices, nil
}

// refreshInvoiceLocked is the read-path refresh. It first works out on a copy whether inv needs
// any change; only then does it re-read the invoice under a row lock and refresh and persist that
// fresh row, so the write can never carry a stale amount_paid over a payment committed since inv
// was read. On a change, inv is replaced with the persisted invoice.
func (s *InvoiceService) refreshInvoiceLocked(ctx context.Context, inv *domain.Invoice) (bool, error) {
	probe := *inv
	probe.LineItems = append([]domain.InvoiceLineItem(nil), inv.LineItems...)
	if !refreshInMemory(ctx, s.repo, &probe) {
		return false, nil
	}
	var refreshed *domain.Invoice
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		locked, err := txRepo.GetInvoiceForUpdate(ctx, inv.SchoolID, inv.ID)
		if err != nil {
			return err
		}
		if _, err := refreshInvoice(ctx, txRepo, locked); err != nil {
			return err
		}
		refreshed = locked
		return nil
	})
	if err != nil {
		return false, err
	}
	*inv = *refreshed
	return true, nil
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
	var overdueInvoices []domain.InvoiceStudentRef
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		refreshed = 0
		overdueInvoices = nil
		for _, candidate := range candidates {
			// Re-read under a row lock: candidates were listed before this transaction began and
			// may predate a payment, whose amount_paid the write below would otherwise undo.
			inv, err := txRepo.GetInvoiceForUpdate(ctx, schoolID, candidate.ID)
			if err != nil {
				return err
			}
			wasOverdue := inv.Status == domain.InvoiceStatusOverdue
			changed, err := refreshInvoice(ctx, txRepo, inv)
			if err != nil {
				return err
			}
			if changed {
				refreshed++
				// Only invoices that became overdue in this refresh: one already overdue whose
				// late fine changed must not notify the family again.
				if !wasOverdue && inv.Status == domain.InvoiceStatusOverdue {
					overdueInvoices = append(overdueInvoices, domain.InvoiceStudentRef{
						InvoiceID: inv.ID,
						StudentID: inv.StudentID,
					})
				}
			}
		}
		return publishOverdueRefreshedEvents(ctx, s.outbox, tx, domain.InvoicesOverdueRefreshedPayload{
			SchoolID:       schoolID,
			RefreshedCount: refreshed,
			Invoices:       overdueInvoices,
		})
	})
	if err != nil {
		return refreshed, err
	}
	return refreshed, nil
}

// refreshInvoice recalculates overdue status/late fine as of now and persists changes if any were
// made. repo must be a txRepo and inv must have been read from it with GetInvoiceForUpdate: the
// write covers the whole row, amount_paid included. Returns whether the invoice was mutated.
func refreshInvoice(ctx context.Context, repo domain.FinanceRepository, inv *domain.Invoice) (bool, error) {
	if !refreshInMemory(ctx, repo, inv) {
		return false, nil
	}
	if err := repo.UpdateInvoice(ctx, inv); err != nil {
		return false, fmt.Errorf("failed to persist invoice status refresh: %w", err)
	}
	return true, nil
}

// refreshInMemory recalculates inv's overdue status and late fine as of now without persisting
// anything. Returns whether inv changed.
func refreshInMemory(ctx context.Context, repo domain.FinanceRepository, inv *domain.Invoice) bool {
	if inv.Status == domain.InvoiceStatusCancelled || inv.Status == domain.InvoiceStatusPaid {
		return false
	}

	now := time.Now()
	changed := inv.RefreshOverdueStatus(now)

	if inv.Status == domain.InvoiceStatusOverdue {
		newLateFine := computeAccruedLateFine(ctx, repo, inv, now)
		if domain.ToCents(newLateFine) != domain.ToCents(inv.LateFineTotal) {
			inv.LateFineTotal = newLateFine
			inv.RecalculateTotals()
			inv.RefreshOverdueStatus(now)
			changed = true
		}
	}
	return changed
}

// computeAccruedLateFine re-derives the late fine total from each line item's originating fee
// structure rule. Line items with no resolvable fee structure (e.g. deleted since) are skipped.
func computeAccruedLateFine(ctx context.Context, repo domain.FinanceRepository, inv *domain.Invoice, asOf time.Time) float64 {
	daysOverdue := inv.DaysOverdue(asOf)
	if daysOverdue <= 0 {
		return 0
	}

	var total int64
	for _, li := range inv.LineItems {
		if li.FeeStructureID == "" {
			continue
		}
		fs, err := repo.GetFeeStructure(ctx, inv.SchoolID, li.FeeStructureID)
		if err != nil {
			continue
		}
		total += domain.ToCents(fs.ComputeLateFine(li.NetAmount, daysOverdue))
	}
	return domain.FromCents(total)
}

// CancelInvoice voids an invoice that has not yet received any payments. The check and the write
// happen on the row-locked invoice inside one transaction, so a payment confirmed at the same
// moment either lands first (and the cancel is refused) or waits and is then refused itself.
func (s *InvoiceService) CancelInvoice(ctx context.Context, schoolID string, id string, dto CancelInvoiceDTO) (*domain.Invoice, error) {
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		inv, err := txRepo.GetInvoiceForUpdate(ctx, schoolID, id)
		if err != nil {
			return err
		}
		if inv.Status == domain.InvoiceStatusCancelled {
			return domain.ErrInvoiceAlreadyCancelled
		}
		if domain.ToCents(inv.AmountPaid) > 0 {
			return domain.ErrInvalidInvoiceCancel
		}

		now := time.Now()
		inv.Status = domain.InvoiceStatusCancelled
		inv.CancelledReason = dto.Reason
		inv.CancelledAt = &now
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

const maxEventBatchIDs = 2000

func publishBatchGeneratedEvents(ctx context.Context, outboxStore OutboxAppender, tx pgx.Tx, base domain.InvoicesBatchGeneratedPayload) error {
	if len(base.Invoices) <= maxEventBatchIDs {
		return publishFinanceEvent(ctx, outboxStore, tx, domain.EventInvoicesBatchGenerated, base.SchoolID, base)
	}
	for start := 0; start < len(base.Invoices); start += maxEventBatchIDs {
		end := min(start+maxEventBatchIDs, len(base.Invoices))
		chunk := base
		chunk.Invoices = base.Invoices[start:end]
		if len(base.InvoiceIDs) >= end {
			chunk.InvoiceIDs = base.InvoiceIDs[start:end]
		}
		if err := publishFinanceEvent(ctx, outboxStore, tx, domain.EventInvoicesBatchGenerated, base.SchoolID, chunk); err != nil {
			return err
		}
	}
	return nil
}

func publishOverdueRefreshedEvents(ctx context.Context, outboxStore OutboxAppender, tx pgx.Tx, base domain.InvoicesOverdueRefreshedPayload) error {
	if len(base.Invoices) <= maxEventBatchIDs {
		return publishFinanceEvent(ctx, outboxStore, tx, domain.EventInvoicesOverdueRefreshed, base.SchoolID, base)
	}
	for start := 0; start < len(base.Invoices); start += maxEventBatchIDs {
		end := min(start+maxEventBatchIDs, len(base.Invoices))
		chunk := base
		chunk.Invoices = base.Invoices[start:end]
		if err := publishFinanceEvent(ctx, outboxStore, tx, domain.EventInvoicesOverdueRefreshed, base.SchoolID, chunk); err != nil {
			return err
		}
	}
	return nil
}
