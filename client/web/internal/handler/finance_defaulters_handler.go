package handler

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

const (
	// collectionsPath is the S-DEFAULTERS screen path (ui-spec, api-contract section 4).
	collectionsPath = "/admin/collections"
	// collectionsLongOverdueDays is the number of days overdue above which a row shows a danger badge.
	collectionsLongOverdueDays = 30
	// collectionsDateLayout is how period and due dates are shown on the page.
	collectionsDateLayout = "2006-01-02"
)

// AdminCollections renders the collection summary and the fee defaulters list.
// @Summary      Fee collections and defaulters
// @Description  Renders the month-to-date collection summary (billed, collected, outstanding) and the list of students with overdue invoices, with guardian contact from the finance report
// @Tags         admin-finance
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "HTML page"
// @Failure      403 {string} string "Forbidden"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/collections [get]
func (h *PageHandler) AdminCollections(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	if curr, err := h.schoolCurrency(c); err == nil && curr != "" {
		req.page.Currency = curr
	}

	now := time.Now().In(req.schoolLocation())
	periodStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).Format(collectionsDateLayout)
	periodEnd := now.Format(collectionsDateLayout)

	data := admin.DefaultersData{
		PeriodStart: periodStart,
		PeriodEnd:   periodEnd,
		RetryHref:   collectionsPath,
	}

	var summaryErr, defaultersErr error
	var defaulters []domain.DefaulterEntry
	fetchAll(
		func() {
			data.Summary, summaryErr = h.client.GetCollectionSummary(ctx, req.token, periodStart, periodEnd)
			logIfFailed("collection summary", summaryErr)
		},
		func() {
			defaulters, defaultersErr = h.client.ListDefaulters(ctx, req.token, "", 0)
			logIfFailed("defaulters", defaultersErr)
		},
	)

	data.SummaryErr = summaryErr != nil || data.Summary == nil
	data.DefaultersErr = defaultersErr != nil
	if !data.DefaultersErr {
		data.Rows = collectionsRows(defaulters)
	}

	return Render(c, admin.Defaulters(req.page, data))
}

// collectionsRows prepares the defaulters for display, keeping the order the API returns
// (most days overdue first).
func collectionsRows(entries []domain.DefaulterEntry) []admin.DefaulterRow {
	rows := make([]admin.DefaulterRow, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, admin.DefaulterRow{
			StudentName:   entry.StudentName,
			PeriodLabel:   entry.PeriodLabel,
			Class:         collectionsClass(entry.ClassName, entry.SectionName),
			GuardianName:  entry.GuardianName,
			GuardianPhone: entry.GuardianPhone,
			GuardianTel:   collectionsTelHref(entry.GuardianPhone),
			GuardianEmail: entry.GuardianEmail,
			AmountDue:     entry.AmountDue,
			DaysOverdue:   entry.DaysOverdue,
			LongOverdue:   entry.DaysOverdue > collectionsLongOverdueDays,
			DueDate:       collectionsDisplayDate(entry.DueDate),
			InvoicesHref:  collectionsInvoicesHref(entry.StudentID),
		})
	}
	return rows
}

// collectionsInvoicesHref links to the INC1-10 invoice list filtered to one student's
// overdue invoices (UX B3).
func collectionsInvoicesHref(studentID string) string {
	q := url.Values{}
	q.Set("student_id", studentID)
	q.Set("status", string(domain.InvoiceStatusOverdue))
	return "/admin/invoices?" + q.Encode()
}

// collectionsTelHref builds a tel: link keeping only digits and a leading plus, so the value cannot
// carry another URL scheme or markup.
func collectionsTelHref(phone string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(phone) {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && b.Len() == 0:
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 || b.String() == "+" {
		return ""
	}
	return "tel:" + b.String()
}

func collectionsClass(className string, sectionName string) string {
	switch {
	case className == "":
		return sectionName
	case sectionName == "":
		return className
	default:
		return className + " · " + sectionName
	}
}

// collectionsDisplayDate shows an API date (RFC 3339 or a plain date) as a calendar date.
func collectionsDisplayDate(value string) string {
	for _, layout := range []string{time.RFC3339, collectionsDateLayout} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.Format(collectionsDateLayout)
		}
	}
	return value
}
