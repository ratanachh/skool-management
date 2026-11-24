package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

// tuitionShortIDLen is how many characters of the invoice id the pages show as its number:
// invoices have no number of their own (api-contract 2.7).
const tuitionShortIDLen = 8

// ParentTuition renders the parent's tuition page: the invoices of every linked child (or of the
// child chosen with ?child=), with outstanding and paid totals, from the portal endpoints (INC1-21).
// @Summary Parent tuition
// @Description Renders the linked children's invoices with amounts paid and due; no online payment
// @Tags parent
// @Produce html
// @Security BearerAuth
// @Param child query string false "Linked child ID; all children when empty"
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Failure 404 {string} string "Child not linked to this parent, or role not allowed"
// @Router /parent/tuition [get]
func (h *PageHandler) ParentTuition(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	props, token := h.parentTuitionProps(c)
	children, err := h.client.ListMyChildren(ctx, token)
	if err != nil {
		log.Printf("parent tuition: list children: %v", err)
		props.Failed = true
		return Render(c, parent.Tuition(props))
	}
	props.Children = make([]parent.ChildCard, 0, len(children))
	for _, child := range children {
		props.Children = append(props.Children, childCard(child))
	}

	selected := props.Children
	if want := strings.TrimSpace(c.Query("child")); want != "" {
		selected = nil
		for _, card := range props.Children {
			if card.ID == want {
				selected = []parent.ChildCard{card}
				break
			}
		}
		// The child list comes from the gateway; an ID outside it is not this parent's child.
		if selected == nil {
			return renderTuitionNotFound(c, props.Lang, props.SchoolName)
		}
		props.SelectedChildID = want
	}
	if len(props.Children) == 0 {
		return Render(c, parent.Tuition(props))
	}

	currency, err := h.tuitionCurrency(c)
	if err != nil {
		// Never guess a currency (W9): the money blocks show their error state instead.
		log.Printf("parent tuition: %v", err)
		props.InvoicesFailed = true
		return Render(c, parent.Tuition(props))
	}
	props.Currency = currency

	rows, err := h.loadTuitionRows(ctx, token, selected)
	if err != nil {
		props.InvoicesFailed = true
		return Render(c, parent.Tuition(props))
	}
	props.Invoices = rows
	props.Outstanding, props.Paid = tuitionTotals(rows)
	return Render(c, parent.Tuition(props))
}

// ParentTuitionInvoice renders one invoice of a linked child: lines, totals, amount paid and
// amount due. There is no payments list (DR-5) and no online payment.
// @Summary Parent tuition invoice
// @Description Renders one invoice of a linked child with its lines, amount paid and amount due
// @Tags parent
// @Produce html
// @Security BearerAuth
// @Param studentId path string true "Linked child ID"
// @Param invoiceId path string true "Invoice ID"
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Failure 404 {string} string "Invoice not found or not a linked child's invoice"
// @Router /parent/tuition/{studentId}/invoices/{invoiceId} [get]
func (h *PageHandler) ParentTuitionInvoice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	props, token := h.parentTuitionProps(c)
	studentID := c.Params("studentId")
	invoiceID := c.Params("invoiceId")
	view := parent.TuitionInvoiceProps{
		Lang:       props.Lang,
		UserName:   props.UserName,
		SchoolName: props.SchoolName,
		BackHref:   tuitionListHref(studentID),
		RetryHref:  tuitionInvoiceHref(studentID, invoiceID),
	}

	inv, err := h.client.GetChildInvoice(ctx, token, studentID, invoiceID)
	if err != nil {
		// Another child's invoice is answered 403 or 404 by the gateway: both show not-found.
		if client.IsNotFound(err) || isForbidden(err) {
			return renderTuitionNotFound(c, props.Lang, props.SchoolName)
		}
		log.Printf("parent tuition: invoice %s of student %s: %v", invoiceID, studentID, err)
		view.Failed = true
		return Render(c, parent.TuitionInvoice(view))
	}

	currency, err := h.tuitionCurrency(c)
	if err != nil {
		log.Printf("parent tuition: %v", err)
		view.Failed = true
		return Render(c, parent.TuitionInvoice(view))
	}
	view.Currency = currency
	view.Invoice = tuitionInvoiceDetail(inv)
	return Render(c, parent.TuitionInvoice(view))
}

// tuitionCurrency returns the school currency and treats an empty one as an error, because
// money.Format would otherwise fall back to a default currency (W9).
func (h *PageHandler) tuitionCurrency(c *fiber.Ctx) (string, error) {
	currency, err := h.schoolCurrency(c)
	if err != nil {
		return "", fmt.Errorf("school currency: %w", err)
	}
	if strings.TrimSpace(currency) == "" {
		return "", errors.New("school currency: empty")
	}
	return currency, nil
}

// parentTuitionProps reads the page language, user and the refreshed session token (FU-W4-1).
func (h *PageHandler) parentTuitionProps(c *fiber.Ctx) (parent.TuitionProps, string) {
	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	return parent.TuitionProps{Lang: lang, UserName: userName, SchoolName: schoolName}, token
}

// loadTuitionRows fetches each child's invoices concurrently. Any failure fails the whole list,
// so the totals are never computed from part of the data.
func (h *PageHandler) loadTuitionRows(ctx context.Context, token string, children []parent.ChildCard) ([]parent.TuitionInvoiceRow, error) {
	results := make([][]parent.TuitionInvoiceRow, len(children))
	errs := make([]error, len(children))
	var wg sync.WaitGroup
	for i, child := range children {
		wg.Add(1)
		go func(i int, child parent.ChildCard) {
			defer wg.Done()
			invoices, err := h.client.ListChildInvoices(ctx, token, child.ID)
			if err != nil {
				log.Printf("parent tuition: invoices for student %s: %v", child.ID, err)
				errs[i] = err
				return
			}
			rows := make([]parent.TuitionInvoiceRow, 0, len(invoices))
			for _, inv := range invoices {
				rows = append(rows, tuitionRow(child, inv))
			}
			results[i] = rows
		}(i, child)
	}
	wg.Wait()

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	rows := make([]parent.TuitionInvoiceRow, 0)
	for _, r := range results {
		rows = append(rows, r...)
	}
	// Newest due date first; the ISO dates sort as strings.
	sort.SliceStable(rows, func(i int, j int) bool { return rows[i].DueDateISO > rows[j].DueDateISO })
	return rows, nil
}

// tuitionRow maps an allow-listed portal invoice to a list row. Only C-14 fields are used.
func tuitionRow(child parent.ChildCard, inv domain.PortalInvoice) parent.TuitionInvoiceRow {
	statusKey, variant := tuitionStatus(inv.Status)
	return parent.TuitionInvoiceRow{
		ID:            inv.ID,
		Number:        tuitionShortID(inv.ID),
		PeriodLabel:   inv.PeriodLabel,
		ChildName:     child.Name,
		DueDate:       tuitionDisplayDate(inv.DueDate),
		DueDateISO:    inv.DueDate,
		Total:         inv.TotalAmount,
		AmountPaid:    inv.AmountPaid,
		AmountDue:     inv.AmountDue,
		StatusKey:     statusKey,
		StatusVariant: variant,
		Cancelled:     isCancelledInvoice(inv.Status),
		Href:          tuitionInvoiceHref(child.ID, inv.ID),
	}
}

// tuitionTotals sums the balance and the amount paid over the non-cancelled invoices.
func tuitionTotals(rows []parent.TuitionInvoiceRow) (float64, float64) {
	var outstanding, paid float64
	for _, row := range rows {
		if row.Cancelled {
			continue
		}
		outstanding += row.AmountDue
		paid += row.AmountPaid
	}
	return outstanding, paid
}

// tuitionInvoiceDetail maps an allow-listed portal invoice to the invoice view. No guardian
// fields exist on the DTO (C-14) and no payments are fetched (DR-5).
func tuitionInvoiceDetail(inv *domain.PortalInvoice) *parent.TuitionInvoiceDetail {
	statusKey, variant := tuitionStatus(inv.Status)
	lines := make([]parent.TuitionInvoiceLine, 0, len(inv.LineItems))
	for _, line := range inv.LineItems {
		lines = append(lines, parent.TuitionInvoiceLine{
			Description:    line.Description,
			FeeHeadType:    line.FeeHeadType,
			Amount:         line.Amount,
			DiscountAmount: line.DiscountAmount,
			NetAmount:      line.NetAmount,
		})
	}
	return &parent.TuitionInvoiceDetail{
		Number:        tuitionShortID(inv.ID),
		PeriodLabel:   inv.PeriodLabel,
		IssueDate:     tuitionDisplayDate(inv.IssueDate),
		DueDate:       tuitionDisplayDate(inv.DueDate),
		Lines:         lines,
		SubTotal:      inv.SubTotal,
		DiscountTotal: inv.DiscountTotal,
		LateFineTotal: inv.LateFineTotal,
		Total:         inv.TotalAmount,
		AmountPaid:    inv.AmountPaid,
		AmountDue:     inv.AmountDue,
		StatusKey:     statusKey,
		StatusVariant: variant,
	}
}

// tuitionStatus returns the locale key and badge variant for an invoice status.
func tuitionStatus(status string) (string, string) {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "PAID":
		return "parent.tuition.status.paid", "success"
	case "PARTIALLY_PAID":
		return "parent.tuition.status.partiallyPaid", "info"
	case "OVERDUE":
		return "parent.tuition.status.overdue", "danger"
	case invoiceStatusCancelled:
		return "parent.tuition.status.cancelled", "neutral"
	default:
		return "parent.tuition.status.pending", "warning"
	}
}

func isCancelledInvoice(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), invoiceStatusCancelled)
}

func isForbidden(err error) bool {
	var apiErr *client.APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden
}

// tuitionShortID is the invoice "number" the pages show: the first characters of its id.
func tuitionShortID(id string) string {
	r := []rune(id)
	if len(r) > tuitionShortIDLen {
		r = r[:tuitionShortIDLen]
	}
	return strings.ToUpper(string(r))
}

// tuitionDisplayDate formats an API date (YYYY-MM-DD or RFC 3339) the way the platform is set to.
func tuitionDisplayDate(value string) string {
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return platforminfo.FormatDate(parsed)
		}
	}
	return value
}

func tuitionListHref(studentID string) string {
	if studentID == "" {
		return "/parent/tuition"
	}
	return "/parent/tuition?child=" + url.QueryEscape(studentID)
}

func tuitionInvoiceHref(studentID string, invoiceID string) string {
	return "/parent/tuition/" + url.PathEscape(studentID) + "/invoices/" + url.PathEscape(invoiceID)
}

func renderTuitionNotFound(c *fiber.Ctx, lang string, schoolName string) error {
	c.Status(fiber.StatusNotFound)
	return Render(c, errorPages.NotFound(lang, schoolName))
}
