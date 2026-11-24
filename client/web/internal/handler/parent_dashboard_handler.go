package handler

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

// invoiceStatusCancelled is the invoice status excluded from a child's outstanding balance.
const invoiceStatusCancelled = "CANCELLED"

// ParentOverview renders the parent dashboard: one card per linked child with an attendance
// summary and the outstanding fee balance, all from the portal endpoints (INC1-18).
// @Summary Parent dashboard
// @Description Renders the parent dashboard with real attendance and fee data per linked child
// @Tags parent
// @Produce html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Router /parent [get]
func (h *PageHandler) ParentOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	props := parent.DashboardProps{Lang: lang, UserName: userName, SchoolName: schoolName}
	token := c.Cookies("access_token")

	children, err := h.client.ListMyChildren(ctx, token)
	if err != nil {
		log.Printf("parent dashboard: list children: %v", err)
		props.Failed = true
		return Render(c, parent.Dashboard(props))
	}

	currency, err := h.schoolCurrency(c)
	if err != nil {
		// Never guess a currency (W9): the fee blocks show their error state instead.
		log.Printf("parent dashboard: school currency: %v", err)
	}
	props.Currency = currency
	props.Children = h.loadChildCards(ctx, token, children, currency != "")
	return Render(c, parent.Dashboard(props))
}

// loadChildCards builds one card per child, fetching attendance and invoices concurrently.
// A failed call only marks that child's block as failed; the other cards still render.
func (h *PageHandler) loadChildCards(ctx context.Context, token string, children []domain.PortalStudent, haveCurrency bool) []parent.ChildCard {
	cards := make([]parent.ChildCard, len(children))
	var wg sync.WaitGroup
	for i, child := range children {
		cards[i] = childCard(child)
		wg.Add(2)
		go func(card *parent.ChildCard, studentID string) {
			defer wg.Done()
			view, err := h.client.GetChildAttendance(ctx, token, studentID, domain.AttendanceRange{})
			if err != nil {
				log.Printf("parent dashboard: attendance for student %s: %v", studentID, err)
				card.Attendance = parent.ChildAttendance{Failed: true}
				return
			}
			card.Attendance = summarizeAttendance(view)
		}(&cards[i], child.ID)
		go func(card *parent.ChildCard, studentID string) {
			defer wg.Done()
			if !haveCurrency {
				card.Fees = parent.ChildFees{Failed: true}
				return
			}
			invoices, err := h.client.ListChildInvoices(ctx, token, studentID)
			if err != nil {
				log.Printf("parent dashboard: invoices for student %s: %v", studentID, err)
				card.Fees = parent.ChildFees{Failed: true}
				return
			}
			card.Fees = summarizeFees(invoices)
		}(&cards[i], child.ID)
	}
	wg.Wait()
	return cards
}

// childCard maps an allow-listed portal student to the fields the parent pages render.
func childCard(s domain.PortalStudent) parent.ChildCard {
	return parent.ChildCard{
		ID:          s.ID,
		Name:        s.FullName(),
		Initials:    initials(s.FirstName, s.LastName),
		PhotoURL:    s.PhotoURL,
		ClassName:   s.ClassName,
		SectionName: s.SectionName,
		StudentCode: s.AdmissionNumber,
	}
}

// summarizeAttendance turns the API attendance stats into the dashboard block.
func summarizeAttendance(view *domain.PortalAttendanceView) parent.ChildAttendance {
	if view == nil || view.Stats == nil {
		return parent.ChildAttendance{}
	}
	s := view.Stats
	if s.TotalDaysRecorded == 0 && len(view.Records) == 0 {
		return parent.ChildAttendance{}
	}
	return parent.ChildAttendance{
		HasRecords: true,
		Present:    strconv.Itoa(s.PresentDays),
		Absent:     strconv.Itoa(s.AbsentDays),
		Late:       strconv.Itoa(s.LateDays),
		Excused:    strconv.Itoa(s.ExcusedDays),
		Rate:       fmt.Sprintf("%.1f%%", s.AttendancePercentage),
	}
}

// summarizeFees sums the balance (amount_due) over the child's non-cancelled invoices.
func summarizeFees(invoices []domain.PortalInvoice) parent.ChildFees {
	fees := parent.ChildFees{}
	for _, inv := range invoices {
		if strings.EqualFold(strings.TrimSpace(inv.Status), invoiceStatusCancelled) {
			continue
		}
		fees.HasInvoices = true
		fees.Outstanding += inv.AmountDue
	}
	return fees
}

// initials returns up to two upper-case initials for an avatar placeholder.
func initials(firstName string, lastName string) string {
	var b strings.Builder
	for _, part := range []string{firstName, lastName} {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		r := []rune(part)
		b.WriteString(strings.ToUpper(string(r[0])))
	}
	return b.String()
}
