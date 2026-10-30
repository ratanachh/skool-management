package service

import (
	"context"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/pkg/config"
)

// ReportService serves the real-time financial reporting requirements: collection summaries and
// the outstanding fee defaulters list.
type ReportService struct {
	cfg  *config.Config
	repo domain.FinanceRepository
}

func NewReportService(cfg *config.Config, repo domain.FinanceRepository) *ReportService {
	return &ReportService{cfg: cfg, repo: repo}
}

// GetCollectionSummary aggregates invoiced/collected/outstanding totals for a school within a
// date range (leave both blank for all-time). Suitable for daily, monthly, or termly dashboards
// depending on the range the caller passes.
func (s *ReportService) GetCollectionSummary(ctx context.Context, schoolID string, startDate string, endDate string) (*domain.CollectionSummary, error) {
	return s.repo.GetCollectionSummary(ctx, schoolID, startDate, endDate)
}

// ListDefaulters returns overdue, unpaid (or partially paid) invoices at least minDaysOverdue days
// past their due date, optionally filtered to one class, ready for one-click reminders.
func (s *ReportService) ListDefaulters(ctx context.Context, schoolID string, classID string, minDaysOverdue int) ([]*domain.DefaulterEntry, error) {
	if minDaysOverdue < 0 {
		minDaysOverdue = 0
	}
	return s.repo.ListDefaulters(ctx, schoolID, classID, minDaysOverdue, time.Now())
}
