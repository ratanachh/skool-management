package handler

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

const (
	// invoiceGenerateForm names the one-time token of the batch generate form (architecture.md 4.5).
	invoiceGenerateForm = "invoice.generate"
	// invoiceListTarget is the element the filter bar and pagination swap through htmx.
	invoiceListTarget = "invoices-list"
	// invoiceStudentOptions caps the student filter options (the member API maximum page size).
	invoiceStudentOptions = 100
	maxInvoicePageSize    = 100
)

// invoiceStatuses are the statuses the invoice list API filters by; anything else is ignored.
var invoiceStatuses = map[string]bool{
	string(domain.InvoiceStatusPending):       true,
	string(domain.InvoiceStatusPartiallyPaid): true,
	string(domain.InvoiceStatusPaid):          true,
	string(domain.InvoiceStatusOverdue):       true,
	string(domain.InvoiceStatusCancelled):     true,
}

// AdminInvoices renders the invoice list with its filters and the batch generate form.
// @Summary      School invoice list
// @Description  Lists the school's invoices filtered by status, class and student (query parameters), paginated in the web client
// @Tags         admin-invoices
// @Produce      html
// @Security     BearerAuth
// @Param        status query string false "PENDING, PARTIALLY_PAID, PAID, OVERDUE or CANCELLED"
// @Param        class_id query string false "Class ID"
// @Param        student_id query string false "Student ID"
// @Param        page query int false "Page number"
// @Success      200 {string} string "HTML page, or the list partial for an htmx request"
// @Failure      403 {string} string "Forbidden"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/invoices [get]
func (h *PageHandler) AdminInvoices(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	filters := invoiceFiltersFromQuery(c)
	page, pageSize := invoicePageFromQuery(c)
	data := admin.InvoicesData{Filters: filters, PageSize: pageSize}

	currency, currencyErr := h.schoolCurrency(c)
	if currencyErr != nil {
		log.Printf("[admin] invoices: school currency: %v", currencyErr)
	}
	data.Currency = currency
	if currency != "" {
		req.page.Currency = currency
	}

	var invoices []domain.Invoice
	var listErr error
	fetchAll(
		func() {
			invoices, listErr = h.client.ListInvoices(ctx, req.token, domain.InvoiceFilter{
				Status:    filters.Status,
				ClassID:   filters.ClassID,
				StudentID: filters.StudentID,
			})
			logIfFailed("invoices", listErr)
		},
		func() {
			classes, err := h.client.ListClasses(ctx, req.token)
			logIfFailed("invoice classes", err)
			data.Classes = classes
		},
		func() {
			sections, err := h.client.ListSections(ctx, req.token)
			logIfFailed("invoice sections", err)
			data.Sections = sections
		},
		func() {
			students, err := h.client.ListStudents(ctx, req.token, domain.StudentFilter{
				ClassID:  filters.ClassID,
				Page:     1,
				PageSize: invoiceStudentOptions,
			})
			logIfFailed("invoice students", err)
			if students != nil {
				data.Students = students.Students
			}
		},
		func() {
			structures, err := h.client.ListFeeStructures(ctx, req.token, domain.FeeStructureFilter{ActiveOnly: true})
			logIfFailed("invoice fee structures", err)
			data.FeeStructures = structures
		},
	)

	// Amounts are never shown in a guessed currency (INC1-03 AC2).
	data.ListErr = listErr != nil || currencyErr != nil
	if !data.ListErr {
		data.Invoices, data.Page, data.TotalPages = paginateInvoices(invoices, page, pageSize)
		data.Total = len(invoices)
	}
	data.FormToken = formtoken.Issue(getUserID(c), invoiceGenerateForm, "")

	if c.Get("HX-Request") == "true" && c.Get("HX-Target") == invoiceListTarget {
		return Render(c, admin.InvoicesList(req.page.Lang, data))
	}
	return Render(c, admin.Invoices(req.page, data))
}

// AdminGenerateInvoices creates a period's invoices for the whole school, one class or one section.
// @Summary      Batch generate invoices
// @Description  Generates invoices from one fee structure; "whole school" sends one batch-generate call per class. A one-time form token makes a double post a single batch.
// @Tags         admin-invoices
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Result panel with created and skipped counts, or the form error"
// @Failure      403 {string} string "Forbidden"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/invoices/generate [post]
func (h *PageHandler) AdminGenerateInvoices(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userID := getUserID(c)

	// A rejected form keeps the user's token valid for the retry (DR-6b).
	retry := func(message string) error {
		return Render(c, admin.InvoiceGenerateResult(lang, admin.InvoiceGenerateOutcome{
			Message:   message,
			IsError:   true,
			FormToken: formtoken.Issue(userID, invoiceGenerateForm, ""),
		}))
	}

	input, messageKey := parseGenerateInput(c)
	if messageKey != "" {
		return retry(i18n.T(lang, messageKey))
	}

	if !formtoken.Consume(userID, invoiceGenerateForm, "", c.FormValue("form_token")) {
		// The same intent was already sent: answer with no backend call (C1).
		return Render(c, admin.InvoiceGenerateResult(lang, admin.InvoiceGenerateOutcome{
			Message: i18n.T(lang, "finance.invoices.generate.alreadySubmitted"),
		}))
	}

	structure, err := h.client.GetFeeStructure(ctx, token, input.feeStructureID)
	if err != nil {
		return retry(generateFailureMessage(lang, "fee structure", err))
	}

	classIDs, sectionID, err := h.generateTargets(ctx, token, input, structure)
	if errors.Is(err, errFeeClassMismatch) {
		return retry(i18n.T(lang, "finance.invoices.validation.feeClassMismatch"))
	}
	if err != nil {
		return retry(generateFailureMessage(lang, "targets", err))
	}
	if len(classIDs) == 0 {
		if input.target == "section" {
			return retry(i18n.T(lang, "finance.invoices.validation.sectionRequired"))
		}
		return retry(i18n.T(lang, "finance.invoices.generate.noClasses"))
	}

	outcome := admin.InvoiceGenerateOutcome{}
	for _, classID := range classIDs {
		result, err := h.client.GenerateInvoices(ctx, token, domain.GenerateInvoicesRequest{
			AcademicYearID:  structure.AcademicYearID,
			ClassID:         classID,
			SectionID:       sectionID,
			FeeStructureIDs: []string{structure.ID},
			PeriodLabel:     input.periodLabel,
			IssueDate:       input.issueDate,
			DueDate:         input.dueDate,
		})
		if err != nil {
			outcome.IsError = true
			outcome.Message = generateFailureMessage(lang, "batch class "+classID, err)
			if outcome.Ran {
				outcome.Message += " " + i18n.T(lang, "finance.invoices.generate.partial")
			}
			// Generation is idempotent per student and period, so a retry is safe.
			outcome.FormToken = formtoken.Issue(userID, invoiceGenerateForm, "")
			return Render(c, admin.InvoiceGenerateResult(lang, outcome))
		}
		outcome.Ran = true
		outcome.Created += len(result.Created)
		outcome.Skipped += result.SkippedCount
	}
	return Render(c, admin.InvoiceGenerateResult(lang, outcome))
}

// generateInput is a validated batch generate form.
type generateInput struct {
	feeStructureID string
	target         string
	classID        string
	sectionID      string
	periodLabel    string
	issueDate      time.Time
	dueDate        time.Time
}

// parseGenerateInput validates the form; a non-empty key names the message to show.
func parseGenerateInput(c *fiber.Ctx) (generateInput, string) {
	input := generateInput{
		feeStructureID: strings.TrimSpace(c.FormValue("fee_structure_id")),
		target:         strings.TrimSpace(c.FormValue("target")),
		classID:        strings.TrimSpace(c.FormValue("class_id")),
		sectionID:      strings.TrimSpace(c.FormValue("section_id")),
		periodLabel:    strings.TrimSpace(c.FormValue("period_label")),
	}
	if input.feeStructureID == "" {
		return input, "finance.invoices.validation.feeStructureRequired"
	}
	switch input.target {
	case "class":
		if input.classID == "" {
			return input, "finance.invoices.validation.classRequired"
		}
	case "section":
		if input.sectionID == "" {
			return input, "finance.invoices.validation.sectionRequired"
		}
	default:
		input.target = "school"
	}
	if input.periodLabel == "" {
		return input, "finance.invoices.validation.periodRequired"
	}

	var ok bool
	if input.issueDate, ok = parseInvoiceDate(c.FormValue("issue_date")); !ok {
		return input, "finance.invoices.validation.invalidDate"
	}
	if input.dueDate, ok = parseInvoiceDate(c.FormValue("due_date")); !ok {
		return input, "finance.invoices.validation.invalidDate"
	}
	if !input.issueDate.IsZero() && !input.dueDate.IsZero() && input.dueDate.Before(input.issueDate) {
		return input, "finance.invoices.validation.dueBeforeIssue"
	}
	return input, ""
}

// parseInvoiceDate reads an optional YYYY-MM-DD date; empty is the zero time (the service defaults it).
func parseInvoiceDate(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, true
	}
	parsed, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// errFeeClassMismatch marks a class or section target outside a class-specific fee structure's
// class (FU-W4-8, SEC-INC1-10-01). The finance service rejects it too, for every client.
var errFeeClassMismatch = errors.New("fee structure applies to a different class")

// feeStructureAppliesTo reports whether the fee structure may bill classID: a school-wide structure
// bills any class, a class-specific one only its own.
func feeStructureAppliesTo(structure *domain.FeeStructure, classID string) bool {
	return structure.ClassID == "" || structure.ClassID == classID
}

// generateTargets resolves the classes to bill. The batch API needs a class_id, so "whole school" is
// one call per class; a fee structure tied to one class bills only that class, and a class or
// section target outside it is refused with errFeeClassMismatch.
func (h *PageHandler) generateTargets(ctx context.Context, token string, input generateInput, structure *domain.FeeStructure) ([]string, string, error) {
	switch input.target {
	case "class":
		if !feeStructureAppliesTo(structure, input.classID) {
			return nil, "", errFeeClassMismatch
		}
		return []string{input.classID}, "", nil
	case "section":
		sections, err := h.client.ListSections(ctx, token)
		if err != nil {
			return nil, "", err
		}
		for _, section := range sections {
			if section.ID == input.sectionID {
				if !feeStructureAppliesTo(structure, section.ClassID) {
					return nil, "", errFeeClassMismatch
				}
				return []string{section.ClassID}, section.ID, nil
			}
		}
		return nil, "", nil
	}
	if structure.ClassID != "" {
		return []string{structure.ClassID}, "", nil
	}
	classes, err := h.client.ListClasses(ctx, token)
	if err != nil {
		return nil, "", err
	}
	ids := make([]string, 0, len(classes))
	for _, class := range classes {
		ids = append(ids, class.ID)
	}
	return ids, "", nil
}

// generateFailureMessage shows an apperr message from the service; anything else is logged and
// answered with a generic message (W5, C-10).
func generateFailureMessage(lang string, action string, err error) string {
	if message, ok := client.ValidationMessage(err); ok {
		return message
	}
	log.Printf("[admin] generate invoices: %s: %v", action, err)
	return i18n.T(lang, "finance.invoices.generate.failed")
}

// invoiceFiltersFromQuery reads the list filters; an unknown status is ignored.
func invoiceFiltersFromQuery(c *fiber.Ctx) admin.InvoiceFilters {
	status := strings.ToUpper(strings.TrimSpace(c.Query("status")))
	if !invoiceStatuses[status] {
		status = ""
	}
	return admin.InvoiceFilters{
		Status:    status,
		ClassID:   strings.TrimSpace(c.Query("class_id")),
		StudentID: strings.TrimSpace(c.Query("student_id")),
	}
}

// invoicePageFromQuery reads page and page_size, falling back to the first page of the admin size.
func invoicePageFromQuery(c *fiber.Ctx) (int, int) {
	page, err := strconv.Atoi(c.Query("page"))
	if err != nil || page < 1 {
		page = 1
	}
	pageSize, err := strconv.Atoi(c.Query("page_size"))
	if err != nil || pageSize < 1 || pageSize > maxInvoicePageSize {
		pageSize = adminPageSize
	}
	return page, pageSize
}

// paginateInvoices returns one page of the list. The invoice API has no server pagination, so the
// web client slices the returned list; a page past the end shows the last page.
func paginateInvoices(invoices []domain.Invoice, page int, pageSize int) ([]domain.Invoice, int, int) {
	totalPages := (len(invoices) + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * pageSize
	end := start + pageSize
	if end > len(invoices) {
		end = len(invoices)
	}
	return invoices[start:end], page, totalPages
}
