package handler

import (
	"context"
	"errors"
	"log"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/money"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

const (
	invoicePaymentForm = "invoice.payment"
	invoiceCancelForm  = "invoice.cancel"
	invoicesListPath   = "/admin/invoices"
)

// AdminInvoiceDetail renders one invoice's details, line items, payments, and actions.
// @Summary      School invoice detail
// @Description  Shows invoice billed-to details, amounts, line items, payment history, and offline payment / cancel actions
// @Tags         admin-invoices
// @Produce      html
// @Security     BearerAuth
// @Param        id path string true "Invoice ID"
// @Success      200 {string} string "HTML page"
// @Failure      403 {string} string "Forbidden"
// @Failure      404 {string} string "Not Found"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/invoices/{id} [get]
func (h *PageHandler) AdminInvoiceDetail(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	invoiceID := strings.TrimSpace(c.Params("id"))

	data, notFound := h.loadInvoiceDetailData(ctx, c, req, invoiceID)
	if notFound {
		c.Status(fiber.StatusNotFound)
		return Render(c, admin.RecordUnavailable(req.page, "invoices", i18n.T(req.page.Lang, "admin.record.notFound")))
	}
	if !data.CurrencyErr && data.Currency != "" {
		req.page.Currency = data.Currency
	}
	if !data.LoadErr && !data.CurrencyErr && data.Invoice != nil {
		issueInvoiceDetailTokens(getUserID(c), invoiceID, data.Invoice, &data)
	}
	return Render(c, admin.InvoiceDetail(req.page, data))
}

// AdminRecordInvoicePayment records a cash or bank-transfer payment against an invoice.
// @Summary      Record offline invoice payment
// @Description  Validates the amount against the remaining balance and records an offline payment once per form token
// @Tags         admin-invoices
// @Produce      html
// @Security     BearerAuth
// @Param        id path string true "Invoice ID"
// @Success      200 {string} string "Updated invoice detail panel, modal error with fresh token, or unconfirmed-payment notice with the re-fetched history"
// @Success      303 {string} string "Redirect to invoice detail"
// @Failure      403 {string} string "Forbidden"
// @Router       /admin/invoices/{id}/payments [post]
func (h *PageHandler) AdminRecordInvoicePayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	lang := req.page.Lang
	userID := getUserID(c)
	invoiceID := strings.TrimSpace(c.Params("id"))

	fail := func(message string, freshToken string) error {
		if c.Get("HX-Request") != "true" {
			data, notFound := h.loadInvoiceDetailData(ctx, c, req, invoiceID)
			if notFound {
				c.Status(fiber.StatusNotFound)
				return Render(c, admin.RecordUnavailable(req.page, "invoices", i18n.T(lang, "admin.record.notFound")))
			}
			data.PaymentFormError = message
			data.OpenPayment = true
			if freshToken != "" {
				data.PaymentFormToken = freshToken
			}
			if admin.CanCancelInvoice(data.Invoice) && !data.CurrencyErr {
				data.CancelFormToken = formtoken.Issue(userID, invoiceCancelForm, invoiceID)
			}
			return Render(c, admin.InvoiceDetail(req.page, data))
		}
		return Render(c, admin.InvoicePaymentFormError(message, freshToken))
	}

	if !formtoken.Consume(userID, invoicePaymentForm, invoiceID, c.FormValue("form_token")) {
		return h.renderInvoiceDetailAlreadySubmitted(ctx, c, req, invoiceID, "finance.invoiceDetail.payment.alreadyRecorded")
	}

	amount, err := parsePositivePaymentAmount(c.FormValue("amount"))
	if err != nil {
		return fail(i18n.T(lang, "finance.invoiceDetail.payment.amount.positive"), formtoken.Issue(userID, invoicePaymentForm, invoiceID))
	}
	mode := domain.PaymentMode(strings.ToUpper(strings.TrimSpace(c.FormValue("mode"))))
	if mode != domain.PaymentModeCash && mode != domain.PaymentModeBankTransfer {
		return fail(i18n.T(lang, "finance.invoiceDetail.payment.invalidMode"), formtoken.Issue(userID, invoicePaymentForm, invoiceID))
	}

	inv, err := h.client.GetInvoice(ctx, req.token, invoiceID)
	if err != nil {
		if client.IsNotFound(err) {
			return fail(i18n.T(lang, "admin.record.notFound"), "")
		}
		if msg, ok := client.ValidationMessage(err); ok {
			return fail(msg, formtoken.Issue(userID, invoicePaymentForm, invoiceID))
		}
		log.Printf("[admin] record payment get invoice %s: %v", invoiceID, err)
		return fail(i18n.T(lang, "finance.invoiceDetail.payment.failed"), formtoken.Issue(userID, invoicePaymentForm, invoiceID))
	}
	if !admin.CanRecordInvoicePayment(inv) {
		return fail(i18n.T(lang, "finance.invoiceDetail.payment.notPayable"), formtoken.Issue(userID, invoicePaymentForm, invoiceID))
	}

	currency, currErr := h.invoiceDetailCurrency(ctx, c, req.token)
	if currErr != nil {
		log.Printf("[admin] record payment currency %s: %v", invoiceID, currErr)
		return fail(i18n.T(lang, "finance.invoiceDetail.payment.failed"), formtoken.Issue(userID, invoicePaymentForm, invoiceID))
	}

	scale := currencyMinorScale(currency)
	if !hasCurrencyPrecision(amount, scale) {
		msgKey := "finance.invoiceDetail.payment.amount.precision"
		if scale == 1 {
			msgKey = "finance.invoiceDetail.payment.amount.wholeUnit"
		}
		return fail(i18n.T(lang, msgKey), formtoken.Issue(userID, invoicePaymentForm, invoiceID))
	}
	amtMinor := toMinorUnits(amount, scale)
	balMinor := toMinorUnits(inv.AmountDue, scale)
	if amtMinor <= 0 {
		return fail(i18n.T(lang, "finance.invoiceDetail.payment.amount.positive"), formtoken.Issue(userID, invoicePaymentForm, invoiceID))
	}
	if amtMinor > balMinor {
		msg := strings.ReplaceAll(
			i18n.T(lang, "finance.invoiceDetail.payment.amount.overBalance"),
			"{balance}",
			money.Format(inv.AmountDue, currency),
		)
		return fail(msg, formtoken.Issue(userID, invoicePaymentForm, invoiceID))
	}

	paymentReq := domain.OfflinePaymentRequest{
		Amount:         fromMinorUnits(amtMinor, scale),
		Mode:           mode,
		TransactionRef: strings.TrimSpace(c.FormValue("transaction_ref")),
		Notes:          strings.TrimSpace(c.FormValue("notes")),
	}
	if _, err := h.client.RecordOfflinePayment(ctx, req.token, invoiceID, paymentReq); err != nil {
		if msg, ok := client.ValidationMessage(err); ok {
			return fail(msg, formtoken.Issue(userID, invoicePaymentForm, invoiceID))
		}
		// W5CV-1: a timeout, 5xx or dropped connection can arrive after the backend saved
		// the payment, so the result is unknown. Do not say it failed or keep the draft;
		// re-fetch and show the real payment history instead.
		log.Printf("[admin] record offline payment %s: %v", invoiceID, err)
		return h.renderInvoicePaymentUnconfirmed(c, req, userID, invoiceID)
	}

	if c.Get("HX-Request") != "true" {
		return c.Redirect(invoiceDetailPath(invoiceID), fiber.StatusSeeOther)
	}

	data, _ := h.loadInvoiceDetailData(ctx, c, req, invoiceID)
	if !data.LoadErr && !data.CurrencyErr && data.Invoice != nil {
		issueInvoiceDetailTokens(userID, invoiceID, data.Invoice, &data)
	}
	data.Toast = i18n.T(lang, "finance.invoiceDetail.payment.recorded")
	data.ToastSuccess = true
	c.Set("HX-Retarget", "#invoice-detail-panel")
	c.Set("HX-Reswap", "outerHTML")
	return Render(c, admin.InvoiceDetailPanel(lang, data))
}

// AdminCancelInvoice voids an unpaid invoice after confirmation.
// @Summary      Cancel invoice
// @Description  Cancels an unpaid invoice once per form token and re-renders the detail panel from the backend
// @Tags         admin-invoices
// @Produce      html
// @Security     BearerAuth
// @Param        id path string true "Invoice ID"
// @Success      200 {string} string "Updated invoice detail panel, or modal error with fresh token"
// @Success      303 {string} string "Redirect to invoice detail"
// @Failure      403 {string} string "Forbidden"
// @Router       /admin/invoices/{id}/cancel [post]
func (h *PageHandler) AdminCancelInvoice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	lang := req.page.Lang
	userID := getUserID(c)
	invoiceID := strings.TrimSpace(c.Params("id"))

	fail := func(message string, freshToken string) error {
		if c.Get("HX-Request") != "true" {
			return c.Redirect(invoiceDetailPath(invoiceID), fiber.StatusSeeOther)
		}
		return Render(c, admin.InvoiceCancelFormError(message, freshToken))
	}

	if !formtoken.Consume(userID, invoiceCancelForm, invoiceID, c.FormValue("form_token")) {
		return h.renderInvoiceDetailAlreadySubmitted(ctx, c, req, invoiceID, "finance.invoiceDetail.cancel.alreadySubmitted")
	}

	reason := strings.TrimSpace(c.FormValue("reason"))
	if err := h.client.CancelInvoice(ctx, req.token, invoiceID, reason); err != nil {
		if msg, ok := client.ValidationMessage(err); ok {
			return fail(msg, formtoken.Issue(userID, invoiceCancelForm, invoiceID))
		}
		log.Printf("[admin] cancel invoice %s: %v", invoiceID, err)
		return fail(i18n.T(lang, "finance.invoiceDetail.cancel.failed"), formtoken.Issue(userID, invoiceCancelForm, invoiceID))
	}

	if c.Get("HX-Request") != "true" {
		return c.Redirect(invoiceDetailPath(invoiceID), fiber.StatusSeeOther)
	}

	data, _ := h.loadInvoiceDetailData(ctx, c, req, invoiceID)
	data.Toast = i18n.T(lang, "finance.invoiceDetail.cancel.done")
	data.ToastSuccess = true
	c.Set("HX-Retarget", "#invoice-detail-panel")
	c.Set("HX-Reswap", "outerHTML")
	return Render(c, admin.InvoiceDetailPanel(lang, data))
}

// renderInvoicePaymentUnconfirmed re-fetches the invoice and its payments after a payment call
// whose result is unknown and renders them with a neutral notice, a closed payment modal and an
// empty form (W5CV-1). It uses a fresh timeout because the request context may have expired.
func (h *PageHandler) renderInvoicePaymentUnconfirmed(c *fiber.Ctx, req adminRequest, userID string, invoiceID string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := req.page.Lang
	data, notFound := h.loadInvoiceDetailData(ctx, c, req, invoiceID)
	if notFound {
		c.Status(fiber.StatusNotFound)
		return Render(c, admin.RecordUnavailable(req.page, "invoices", i18n.T(lang, "admin.record.notFound")))
	}
	if !data.LoadErr && !data.CurrencyErr && data.Invoice != nil {
		issueInvoiceDetailTokens(userID, invoiceID, data.Invoice, &data)
	}
	data.PaymentNotice = i18n.T(lang, "finance.invoiceDetail.payment.unconfirmed")
	if c.Get("HX-Request") != "true" {
		if !data.CurrencyErr && data.Currency != "" {
			req.page.Currency = data.Currency
		}
		return Render(c, admin.InvoiceDetail(req.page, data))
	}
	c.Set("HX-Retarget", "#invoice-detail-panel")
	c.Set("HX-Reswap", "outerHTML")
	return Render(c, admin.InvoiceDetailPanel(lang, data))
}

func (h *PageHandler) renderInvoiceDetailAlreadySubmitted(ctx context.Context, c *fiber.Ctx, req adminRequest, invoiceID string, toastKey string) error {
	if c.Get("HX-Request") != "true" {
		return c.Redirect(invoiceDetailPath(invoiceID), fiber.StatusSeeOther)
	}
	data, notFound := h.loadInvoiceDetailData(ctx, c, req, invoiceID)
	if notFound {
		c.Status(fiber.StatusNotFound)
		return Render(c, admin.RecordUnavailable(req.page, "invoices", i18n.T(req.page.Lang, "admin.record.notFound")))
	}
	if !data.LoadErr && !data.CurrencyErr && data.Invoice != nil {
		issueInvoiceDetailTokens(getUserID(c), invoiceID, data.Invoice, &data)
	}
	data.Toast = i18n.T(req.page.Lang, toastKey)
	data.ToastInfo = true
	c.Set("HX-Retarget", "#invoice-detail-panel")
	c.Set("HX-Reswap", "outerHTML")
	return Render(c, admin.InvoiceDetailPanel(req.page.Lang, data))
}

func (h *PageHandler) loadInvoiceDetailData(ctx context.Context, c *fiber.Ctx, req adminRequest, invoiceID string) (admin.InvoiceDetailData, bool) {
	data := admin.InvoiceDetailData{
		BackHref:           invoiceDetailBackHref(c),
		RetryHref:          invoiceDetailPath(invoiceID),
		PaymentDefaultDate: time.Now().In(req.schoolLocation()).Format("2006-01-02"),
	}

	var inv *domain.Invoice
	var invErr error
	var payments []domain.Payment
	var paymentsErr error
	var currency string
	var currencyErr error

	fetchAll(
		func() {
			inv, invErr = h.client.GetInvoice(ctx, req.token, invoiceID)
		},
		func() {
			payments, paymentsErr = h.client.ListInvoicePayments(ctx, req.token, invoiceID)
			logIfFailed("invoice payments", paymentsErr)
		},
		func() {
			currency, currencyErr = h.invoiceDetailCurrency(ctx, c, req.token)
			logIfFailed("invoice currency", currencyErr)
		},
	)

	if invErr != nil {
		if client.IsNotFound(invErr) {
			return data, true
		}
		log.Printf("[admin] fetch invoice %s: %v", invoiceID, invErr)
		data.LoadErr = true
		return data, false
	}

	data.Invoice = inv
	data.Payments = payments
	data.PaymentsErr = paymentsErr != nil

	if currencyErr != nil {
		data.CurrencyErr = true
		return data, false
	}
	data.Currency = currency

	scale := currencyMinorScale(currency)
	data.LineSubTotal, data.LineDiscountTotal, data.LineNetTotal = sumInvoiceLinesMinor(inv.LineItems, scale)
	return data, false
}

// invoiceDetailCurrency reads the school's currency using the refreshed token in c.Locals("token")
// (FU-W4-1) and fails if empty so no guessed default currency can reach money blocks (W9).
func (h *PageHandler) invoiceDetailCurrency(ctx context.Context, c *fiber.Ctx, token string) (string, error) {
	if val, ok := c.Locals("schoolCurrency").(string); ok && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val), nil
	}
	currency, err := h.client.GetSchoolCurrency(ctx, token)
	if err != nil {
		return "", err
	}
	currency = strings.TrimSpace(currency)
	if currency == "" {
		return "", errors.New("school currency is empty")
	}
	c.Locals("schoolCurrency", currency)
	return currency, nil
}

func issueInvoiceDetailTokens(userID string, invoiceID string, inv *domain.Invoice, data *admin.InvoiceDetailData) {
	if admin.CanRecordInvoicePayment(inv) {
		data.PaymentFormToken = formtoken.Issue(userID, invoicePaymentForm, invoiceID)
	}
	if admin.CanCancelInvoice(inv) {
		data.CancelFormToken = formtoken.Issue(userID, invoiceCancelForm, invoiceID)
	}
}

func parsePositivePaymentAmount(raw string) (float64, error) {
	amt, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(amt) || math.IsInf(amt, 0) || amt <= 0 {
		return 0, errors.New("invalid positive amount")
	}
	return amt, nil
}

// currencyMinorScale returns the integer minor-unit multiplier for currency (TD-02).
func currencyMinorScale(currency string) int64 {
	if strings.EqualFold(strings.TrimSpace(currency), "KHR") {
		return 1
	}
	return 100
}

func toMinorUnits(amount float64, scale int64) int64 {
	return int64(math.Round(amount * float64(scale)))
}

func fromMinorUnits(minor int64, scale int64) float64 {
	return float64(minor) / float64(scale)
}

func hasCurrencyPrecision(amount float64, scale int64) bool {
	scaled := amount * float64(scale)
	return math.Abs(scaled-math.Round(scaled)) < 1e-6
}

// sumInvoiceLinesMinor sums invoice line items in integer minor units (TD-02).
func sumInvoiceLinesMinor(lines []domain.InvoiceLineItem, scale int64) (float64, float64, float64) {
	var subMinor, discMinor, netMinor int64
	for _, li := range lines {
		subMinor += toMinorUnits(li.Amount, scale)
		discMinor += toMinorUnits(li.DiscountAmount, scale)
		netMinor += toMinorUnits(li.NetAmount, scale)
	}
	return fromMinorUnits(subMinor, scale), fromMinorUnits(discMinor, scale), fromMinorUnits(netMinor, scale)
}

func invoiceDetailPath(invoiceID string) string {
	return "/admin/invoices/" + url.PathEscape(invoiceID)
}

// invoiceDetailBackHref keeps list filters from the Referer (when same-path /admin/invoices)
// or explicit filter query parameters without allowing open redirects.
func invoiceDetailBackHref(c *fiber.Ctx) string {
	q := url.Values{}
	for _, key := range []string{"status", "class_id", "student_id", "page", "page_size"} {
		if val := strings.TrimSpace(c.Query(key)); val != "" {
			q.Set(key, val)
		}
	}
	if len(q) == 0 {
		if ref := strings.TrimSpace(c.Get("Referer")); ref != "" {
			if parsed, err := url.Parse(ref); err == nil && parsed.Path == invoicesListPath {
				rq := parsed.Query()
				for _, key := range []string{"status", "class_id", "student_id", "page", "page_size"} {
					if val := strings.TrimSpace(rq.Get(key)); val != "" {
						q.Set(key, val)
					}
				}
			}
		}
	}
	if len(q) > 0 {
		return invoicesListPath + "?" + q.Encode()
	}
	return invoicesListPath
}
