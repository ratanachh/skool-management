package handler

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/session"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// Every form on the fees page carries the one token the page was rendered with. The handler's own
// checks run before the token is claimed, so a form they refuse keeps its token. When the finance
// service refuses the input, the token is released, because the modal stays open with the admin's
// input and sends the same token again. A success leaves it spent, and the page reloads with a fresh
// one (DR-6b).
const (
	feesForm         = "fees"
	feesFormResource = "admin"
)

func getUserID(c *fiber.Ctx) string {
	if sess, ok := c.Locals("userSession").(*session.UserSession); ok && sess != nil && sess.UserID != "" {
		return sess.UserID
	}
	if uid, ok := c.Locals("userID").(string); ok && uid != "" {
		return uid
	}
	return "admin"
}

// AdminFees renders the fee structures and discounts management page.
// @Summary      School fees and discounts management
// @Description  Renders the fee structures and student discounts tabs for school administrators
// @Tags         admin-fees
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "HTML page"
// @Failure      403 {string} string "Forbidden"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/fees [get]
func (h *PageHandler) AdminFees(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	curr, _ := h.schoolCurrency(c)
	if curr != "" {
		req.page.Currency = curr
	}

	tab := c.Query("tab")
	if tab != "discounts" {
		tab = "structures"
	}
	yearID := c.Query("year_id")

	var data admin.FeesData
	data.ActiveTab = tab
	data.SelectedYearID = yearID

	var structuresErr, discountsErr error

	fetchAll(
		func() {
			data.AcademicYears, _ = h.client.ListAcademicYears(ctx, req.token)
		},
		func() {
			data.Classes, _ = h.client.ListClasses(ctx, req.token)
		},
		func() {
			if tab == "discounts" {
				studentPage, _ := h.client.ListStudents(ctx, req.token, domain.StudentFilter{})
				if studentPage != nil {
					data.Students = studentPage.Students
				}
			}
		},
		func() {
			if tab == "discounts" {
				data.Discounts, discountsErr = h.client.ListDiscounts(ctx, req.token, "", false)
				logIfFailed("discounts", discountsErr)
			} else {
				data.Structures, structuresErr = h.client.ListFeeStructures(ctx, req.token, domain.FeeStructureFilter{
					AcademicYearID: yearID,
				})
				logIfFailed("fee structures", structuresErr)
			}
		},
	)

	data.StructuresErr = (tab == "structures" && structuresErr != nil)
	data.DiscountsErr = (tab == "discounts" && discountsErr != nil)
	data.FormToken = formtoken.Issue(getUserID(c), feesForm, feesFormResource)

	return Render(c, admin.Fees(req.page, data))
}

// AdminCreateFeeStructure creates a new fee structure.
// @Summary      Create a fee structure
// @Description  Creates a new class-wise or school-wide fee structure
// @Tags         admin-fees
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect or HTMX swap"
// @Failure      400 {string} string "Validation error"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/fees/structures [post]
func (h *PageHandler) AdminCreateFeeStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	name := strings.TrimSpace(c.FormValue("name"))
	if name == "" {
		return Render(c, admin.FormError(i18n.T(lang, "finance.validation.nameRequired")))
	}

	amount, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue("amount")), 64)
	if err != nil || amount <= 0 {
		return Render(c, admin.FormError(i18n.T(lang, "finance.validation.amountPositive")))
	}

	releaseToken, ok := formtoken.Claim(getUserID(c), feesForm, feesFormResource, c.FormValue("form_token"))
	if !ok {
		return Render(c, admin.FormError(i18n.T(lang, "common.error.generic")))
	}

	dueDays, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("due_day_offset")))
	lateFineVal, _ := strconv.ParseFloat(strings.TrimSpace(c.FormValue("late_fine_value")), 64)
	lateFineGraceDays, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("late_fine_grace_days")))
	earlyBirdPct, _ := strconv.ParseFloat(strings.TrimSpace(c.FormValue("early_bird_discount_percentage")), 64)
	earlyBirdDays, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("early_bird_discount_deadline_days")))

	req := domain.CreateFeeStructureRequest{
		Name:                          name,
		AcademicYearID:                strings.TrimSpace(c.FormValue("academic_year_id")),
		ClassID:                       strings.TrimSpace(c.FormValue("class_id")),
		FeeHeadType:                   domain.FeeHeadType(c.FormValue("fee_head_type")),
		Amount:                        amount,
		Cycle:                         domain.FeeCycle(c.FormValue("cycle")),
		DueDayOffset:                  dueDays,
		LateFineType:                  domain.LateFineType(c.FormValue("late_fine_type")),
		LateFineValue:                 lateFineVal,
		LateFineGraceDays:             lateFineGraceDays,
		EarlyBirdDiscountPercentage:   earlyBirdPct,
		EarlyBirdDiscountDeadlineDays: earlyBirdDays,
	}

	if req.FeeHeadType == "" {
		req.FeeHeadType = domain.FeeHeadTuition
	}
	if req.Cycle == "" {
		req.Cycle = domain.FeeCycleTermly
	}

	_, err = h.client.CreateFeeStructure(ctx, token, req)
	if err != nil {
		return feesFormFailure(c, lang, releaseToken, "create fee structure", err)
	}

	return redirectAfterSave(c, "/admin/fees?tab=structures")
}

// AdminUpdateFeeStructure updates an existing fee structure.
// @Summary      Update a fee structure
// @Description  Updates an existing fee structure by ID
// @Tags         admin-fees
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect or HTMX swap"
// @Failure      400 {string} string "Validation error"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/fees/structures/:id [put]
func (h *PageHandler) AdminUpdateFeeStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	id := c.Params("id")

	name := strings.TrimSpace(c.FormValue("name"))
	if name == "" {
		return Render(c, admin.FormError(i18n.T(lang, "finance.validation.nameRequired")))
	}

	amount, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue("amount")), 64)
	if err != nil || amount <= 0 {
		return Render(c, admin.FormError(i18n.T(lang, "finance.validation.amountPositive")))
	}

	releaseToken, ok := formtoken.Claim(getUserID(c), feesForm, feesFormResource, c.FormValue("form_token"))
	if !ok {
		return Render(c, admin.FormError(i18n.T(lang, "common.error.generic")))
	}

	dueDays, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("due_day_offset")))
	lateFineVal, _ := strconv.ParseFloat(strings.TrimSpace(c.FormValue("late_fine_value")), 64)
	lateFineGraceDays, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("late_fine_grace_days")))
	earlyBirdPct, _ := strconv.ParseFloat(strings.TrimSpace(c.FormValue("early_bird_discount_percentage")), 64)
	earlyBirdDays, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("early_bird_discount_deadline_days")))

	req := domain.UpdateFeeStructureRequest{
		Name:                          name,
		FeeHeadType:                   domain.FeeHeadType(c.FormValue("fee_head_type")),
		Amount:                        amount,
		Cycle:                         domain.FeeCycle(c.FormValue("cycle")),
		DueDayOffset:                  dueDays,
		LateFineType:                  domain.LateFineType(c.FormValue("late_fine_type")),
		LateFineValue:                 lateFineVal,
		LateFineGraceDays:             lateFineGraceDays,
		EarlyBirdDiscountPercentage:   earlyBirdPct,
		EarlyBirdDiscountDeadlineDays: earlyBirdDays,
	}

	if req.FeeHeadType == "" {
		req.FeeHeadType = domain.FeeHeadTuition
	}
	if req.Cycle == "" {
		req.Cycle = domain.FeeCycleTermly
	}

	_, err = h.client.UpdateFeeStructure(ctx, token, id, req)
	if err != nil {
		return feesFormFailure(c, lang, releaseToken, "update fee structure", err)
	}

	return redirectAfterSave(c, "/admin/fees?tab=structures")
}

// AdminDeleteFeeStructure deletes a fee structure.
// @Summary      Delete a fee structure
// @Description  Deletes an existing fee structure by ID
// @Tags         admin-fees
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect or HTMX swap"
// @Failure      400 {string} string "Validation error"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/fees/structures/:id [delete]
func (h *PageHandler) AdminDeleteFeeStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	id := c.Params("id")

	releaseToken, ok := formtoken.Claim(getUserID(c), feesForm, feesFormResource, c.FormValue("form_token"))
	if !ok {
		return Render(c, admin.FormError(i18n.T(lang, "common.error.generic")))
	}

	err := h.client.DeleteFeeStructure(ctx, token, id)
	if err != nil {
		return feesFormFailure(c, lang, releaseToken, "delete fee structure", err)
	}

	return redirectAfterSave(c, "/admin/fees?tab=structures")
}

// AdminCreateDiscount creates a new student discount.
// @Summary      Create a student discount
// @Description  Grants a percentage or flat concession to a student
// @Tags         admin-fees
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect or HTMX swap"
// @Failure      400 {string} string "Validation error"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/fees/discounts [post]
func (h *PageHandler) AdminCreateDiscount(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	studentID := strings.TrimSpace(c.FormValue("student_id"))
	if studentID == "" {
		return Render(c, admin.FormError(i18n.T(lang, "finance.discounts.student")))
	}

	discountType := domain.DiscountType(c.FormValue("type"))
	if discountType == "" {
		discountType = domain.DiscountTypePercentage
	}

	val, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue("value")), 64)
	if err != nil || val <= 0 {
		return Render(c, admin.FormError(i18n.T(lang, "finance.validation.valuePositive")))
	}
	if discountType == domain.DiscountTypePercentage && val > 100 {
		return Render(c, admin.FormError(i18n.T(lang, "finance.validation.percentageLimit")))
	}

	releaseToken, ok := formtoken.Claim(getUserID(c), feesForm, feesFormResource, c.FormValue("form_token"))
	if !ok {
		return Render(c, admin.FormError(i18n.T(lang, "common.error.generic")))
	}

	reason := domain.DiscountReason(c.FormValue("reason"))
	if reason == "" {
		reason = domain.DiscountReasonMerit
	}

	name := strings.TrimSpace(c.FormValue("name"))
	if name == "" {
		name = string(reason) + " Discount"
	}

	req := domain.CreateDiscountRequest{
		StudentID:             studentID,
		Name:                  name,
		Type:                  discountType,
		Value:                 val,
		Reason:                reason,
		ApplicableFeeHeadType: domain.FeeHeadType(c.FormValue("applicable_fee_head_type")),
		AcademicYearID:        strings.TrimSpace(c.FormValue("academic_year_id")),
	}

	_, err = h.client.CreateDiscount(ctx, token, req)
	if err != nil {
		return feesFormFailure(c, lang, releaseToken, "create discount", err)
	}

	return redirectAfterSave(c, "/admin/fees?tab=discounts")
}

// AdminUpdateDiscount updates an existing student discount.
// @Summary      Update a student discount
// @Description  Updates an existing student discount by ID
// @Tags         admin-fees
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect or HTMX swap"
// @Failure      400 {string} string "Validation error"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/fees/discounts/:id [put]
func (h *PageHandler) AdminUpdateDiscount(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	id := c.Params("id")

	discountType := domain.DiscountType(c.FormValue("type"))
	if discountType == "" {
		discountType = domain.DiscountTypePercentage
	}

	val, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue("value")), 64)
	if err != nil || val <= 0 {
		return Render(c, admin.FormError(i18n.T(lang, "finance.validation.valuePositive")))
	}
	if discountType == domain.DiscountTypePercentage && val > 100 {
		return Render(c, admin.FormError(i18n.T(lang, "finance.validation.percentageLimit")))
	}

	releaseToken, ok := formtoken.Claim(getUserID(c), feesForm, feesFormResource, c.FormValue("form_token"))
	if !ok {
		return Render(c, admin.FormError(i18n.T(lang, "common.error.generic")))
	}

	reason := domain.DiscountReason(c.FormValue("reason"))
	if reason == "" {
		reason = domain.DiscountReasonMerit
	}

	name := strings.TrimSpace(c.FormValue("name"))
	if name == "" {
		name = string(reason) + " Discount"
	}

	req := domain.UpdateDiscountRequest{
		Name:                  name,
		Type:                  discountType,
		Value:                 val,
		Reason:                reason,
		ApplicableFeeHeadType: domain.FeeHeadType(c.FormValue("applicable_fee_head_type")),
		AcademicYearID:        strings.TrimSpace(c.FormValue("academic_year_id")),
	}

	_, err = h.client.UpdateDiscount(ctx, token, id, req)
	if err != nil {
		return feesFormFailure(c, lang, releaseToken, "update discount", err)
	}

	return redirectAfterSave(c, "/admin/fees?tab=discounts")
}

// AdminDeleteDiscount deletes a student discount.
// @Summary      Delete a student discount
// @Description  Deletes an existing student discount by ID
// @Tags         admin-fees
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect or HTMX swap"
// @Failure      400 {string} string "Validation error"
// @Failure      500 {string} string "Internal Server Error"
// @Router       /admin/fees/discounts/:id [delete]
func (h *PageHandler) AdminDeleteDiscount(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	id := c.Params("id")

	releaseToken, ok := formtoken.Claim(getUserID(c), feesForm, feesFormResource, c.FormValue("form_token"))
	if !ok {
		return Render(c, admin.FormError(i18n.T(lang, "common.error.generic")))
	}

	err := h.client.DeleteDiscount(ctx, token, id)
	if err != nil {
		return feesFormFailure(c, lang, releaseToken, "delete discount", err)
	}

	return redirectAfterSave(c, "/admin/fees?tab=discounts")
}

// feesFormFailure answers a fees form whose finance call failed. Only a refusal of the input (a 4xx
// with an apperr message, the test adminFormFailure uses) releases the token for the retry. After a
// 5xx, a timeout or a transport error finance may already have saved, so the token stays spent: a
// retry of the same form is refused, and the admin reloads the page for a fresh token.
func feesFormFailure(c *fiber.Ctx, lang string, releaseToken func(), action string, err error) error {
	if _, refused := client.ValidationMessage(err); refused {
		releaseToken()
	}
	return adminFormFailure(c, lang, action, err)
}
