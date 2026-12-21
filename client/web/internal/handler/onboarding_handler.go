package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/mail"
	"net/url"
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
	sessionUsersCookie = "onboarding_session_users"
)

// AdminOnboarding @Summary School onboarding wizard
// @Description Renders the 4-stage school setup wizard for new schools
// @Tags SchoolAdmin
// @Produce text/html
// @Security BearerAuth
// @Success 200 {string} string "Rendered onboarding wizard template"
// @Failure 500 {string} string "Server error"
// @Router /admin/onboarding [get]
func (h *PageHandler) AdminOnboarding(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	userID := getUserID(c)

	data := domain.OnboardingWizardData{
		Loaded:      true,
		FieldErrors: make(map[string]string),
		Values:      make(map[string]string),
	}

	if req.school == nil {
		data.Loaded = false
		return Render(c, admin.Onboarding(req.page, data))
	}

	data.School = req.school
	data.SchoolStep = int(req.school.OnboardingStep)
	data.IsActive = req.school.Status == "ACTIVE" || req.school.OnboardingStep >= domain.OnboardingStepFinished

	// Flow B & D: Determine active step to display
	stepQuery := strings.TrimSpace(c.Query("step"))
	if stepQuery != "" {
		if requested, err := strconv.Atoi(stepQuery); err == nil && requested >= 1 && requested <= 4 {
			// A step can be opened if it's already completed or the next open step
			if data.IsActive || requested <= data.SchoolStep+1 {
				data.CurrentStep = requested
			}
		}
	}

	if data.CurrentStep == 0 {
		if data.IsActive {
			data.CurrentStep = domain.OnboardingStepFinished
		} else {
			data.CurrentStep = data.SchoolStep + 1
			if data.CurrentStep > 4 {
				data.CurrentStep = 4
			}
		}
	}

	// When reopening the page via GET, session users start empty
	c.ClearCookie(sessionUsersCookie)

	// Pre-load data needed for the current step
	if err := h.loadStepData(ctx, req.token, &data); err != nil {
		log.Printf("[admin] onboarding step data load: %v", err)
		data.Loaded = false
		return Render(c, admin.Onboarding(req.page, data))
	}

	tenantID := req.tenantID
	if tenantID == "" && req.school != nil {
		tenantID = req.school.ID
	}

	// Issue one-time form token for the current step
	formName := fmt.Sprintf("onboarding.step.%d", data.CurrentStep)
	data.FormToken = formtoken.Issue(userID, formName, tenantID)

	return Render(c, admin.Onboarding(req.page, data))
}

// AdminOnboardingSubmit handles form submits to /admin/onboarding.
// @Summary Submit onboarding wizard step
// @Description Validates and advances school onboarding step
// @Tags SchoolAdmin
// @Produce text/html
// @Security BearerAuth
// @Success 200 {string} string "Rendered template"
// @Failure 400 {string} string "Bad request"
// @Failure 500 {string} string "Server error"
// @Router /admin/onboarding [post]
func (h *PageHandler) AdminOnboardingSubmit(c *fiber.Ctx) error {
	return h.handleOnboardingStepSubmit(c, 0)
}

// AdminOnboardingStep handles form submits to /admin/onboarding/step/:step.
// @Summary Submit specific onboarding wizard step
// @Description Validates and advances school onboarding step
// @Tags SchoolAdmin
// @Produce text/html
// @Security BearerAuth
// @Param step path int true "Step number (1-4)"
// @Success 200 {string} string "Rendered template"
// @Failure 400 {string} string "Bad request"
// @Failure 500 {string} string "Server error"
// @Router /admin/onboarding/step/{step} [post]
func (h *PageHandler) AdminOnboardingStep(c *fiber.Ctx) error {
	step, _ := strconv.Atoi(c.Params("step"))
	return h.handleOnboardingStepSubmit(c, step)
}

func (h *PageHandler) handleOnboardingStepSubmit(c *fiber.Ctx, explicitStep int) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	lang, _, _ := h.getLangAndUser(c)
	userID := getUserID(c)

	data := domain.OnboardingWizardData{
		Loaded:      true,
		FieldErrors: make(map[string]string),
		Values:      make(map[string]string),
	}

	if req.school == nil {
		data.Loaded = false
		return Render(c, admin.Onboarding(req.page, data))
	}

	data.School = req.school
	data.SchoolStep = int(req.school.OnboardingStep)

	// Determine step number from explicit argument, form value, or default to 1
	step := explicitStep
	if step == 0 {
		step, _ = strconv.Atoi(strings.TrimSpace(c.FormValue("step")))
	}
	if step < 1 || step > 4 {
		step = data.SchoolStep + 1
		if step > 4 {
			step = 4
		}
	}
	data.CurrentStep = step

	// Parse form values from body
	bodyValues, _ := url.ParseQuery(string(c.Body()))
	for k, v := range bodyValues {
		if len(v) > 0 {
			data.Values[k] = strings.TrimSpace(v[0])
		}
	}

	tenantID := req.tenantID
	if tenantID == "" && req.school != nil {
		tenantID = req.school.ID
	}

	// Double-post check using formtoken
	submittedToken := strings.TrimSpace(c.FormValue("form_token"))
	formName := fmt.Sprintf("onboarding.step.%d", step)
	if !formtoken.Consume(userID, formName, tenantID, submittedToken) {
		// Duplicate submission detected: do not call backend; answer idempotently
		if c.Get("HX-Request") == "true" {
			return c.SendStatus(fiber.StatusOK)
		}
		// Render current step state without making backend calls
		_ = h.loadStepData(ctx, req.token, &data)
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// Dispatch by step
	switch step {
	case domain.OnboardingStepInfo:
		return h.submitStep1(ctx, c, req, tenantID, lang, userID, formName, bodyValues, data)
	case domain.OnboardingStepCalendar:
		return h.submitStep2(ctx, c, req, tenantID, lang, userID, formName, bodyValues, data)
	case domain.OnboardingStepClasses:
		return h.submitStep3(ctx, c, req, tenantID, lang, userID, formName, bodyValues, data)
	case domain.OnboardingStepUsers:
		return h.submitStep4(ctx, c, req, tenantID, lang, userID, formName, bodyValues, data)
	default:
		return redirectAfterSave(c, "/admin/onboarding")
	}
}

// submitStep1 validates and saves school branding and info, then calls CompleteOnboardingStep(1).
func (h *PageHandler) submitStep1(
	ctx context.Context,
	c *fiber.Ctx,
	req adminRequest,
	tenantID string,
	lang string,
	userID string,
	formName string,
	values url.Values,
	data domain.OnboardingWizardData,
) error {
	name := strings.TrimSpace(values.Get("name"))
	email := strings.TrimSpace(values.Get("email"))
	phone := strings.TrimSpace(values.Get("phone"))
	address := strings.TrimSpace(values.Get("address"))
	primaryColor := strings.TrimSpace(values.Get("primary_color"))
	accentColor := strings.TrimSpace(values.Get("accent_color"))
	currency := strings.TrimSpace(values.Get("currency"))
	defaultLanguage := strings.TrimSpace(values.Get("default_language"))
	timezone := strings.TrimSpace(values.Get("timezone"))

	// Field validation before any call
	if name == "" {
		data.FieldErrors["name"] = i18n.T(lang, "onboarding.form.nameRequired")
	}
	if email == "" {
		data.FieldErrors["email"] = i18n.T(lang, "onboarding.form.emailRequired")
	} else if _, err := mail.ParseAddress(email); err != nil {
		data.FieldErrors["email"] = i18n.T(lang, "onboarding.form.emailInvalid")
	}
	if phone == "" {
		data.FieldErrors["phone"] = i18n.T(lang, "onboarding.form.phoneRequired")
	}
	if currency == "" {
		data.FieldErrors["currency"] = i18n.T(lang, "onboarding.form.currencyRequired")
	}
	if defaultLanguage == "" {
		data.FieldErrors["default_language"] = i18n.T(lang, "onboarding.form.languageRequired")
	}
	if timezone == "" {
		data.FieldErrors["timezone"] = i18n.T(lang, "onboarding.form.timezoneRequired")
	}

	if len(data.FieldErrors) > 0 {
		// Validation failed: stay on step 1, values kept, no backend call
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// 1. Save step data: PATCH /tenants/me
	update := domain.TenantSettingsUpdate{
		Name:            &name,
		Email:           &email,
		Phone:           &phone,
		Address:         &address,
		PrimaryColor:    &primaryColor,
		AccentColor:     &accentColor,
		Currency:        &currency,
		DefaultLanguage: &defaultLanguage,
		Timezone:        &timezone,
	}

	updatedSchool, err := h.client.UpdateMySchool(ctx, req.token, tenantID, update)
	if err != nil {
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		data.Error = formatFormError(lang, err)
		return Render(c, admin.Onboarding(req.page, data))
	}
	data.School = updatedSchool

	// 2. Advance onboarding step: POST /tenants/:id/onboarding (step 1)
	if _, err := h.client.CompleteOnboardingStep(ctx, req.token, tenantID, 1); err != nil {
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		data.Error = formatFormError(lang, err)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// Advance to Step 2
	return redirectAfterSave(c, "/admin/onboarding?step=2")
}

// submitStep2 validates and saves academic year and terms, then calls CompleteOnboardingStep(2).
func (h *PageHandler) submitStep2(
	ctx context.Context,
	c *fiber.Ctx,
	req adminRequest,
	tenantID string,
	lang string,
	userID string,
	formName string,
	values url.Values,
	data domain.OnboardingWizardData,
) error {
	yearName := strings.TrimSpace(values.Get("year_name"))
	startDateStr := strings.TrimSpace(values.Get("start_date"))
	endDateStr := strings.TrimSpace(values.Get("end_date"))

	if yearName == "" {
		data.FieldErrors["year_name"] = i18n.T(lang, "onboarding.form.yearNameRequired")
	}
	if startDateStr == "" {
		data.FieldErrors["start_date"] = i18n.T(lang, "onboarding.form.startDateRequired")
	}
	if endDateStr == "" {
		data.FieldErrors["end_date"] = i18n.T(lang, "onboarding.form.endDateRequired")
	}

	startDate, startErr := time.Parse("2006-01-02", startDateStr)
	endDate, endErr := time.Parse("2006-01-02", endDateStr)
	if startErr == nil && endErr == nil && !endDate.After(startDate) {
		data.FieldErrors["dates"] = i18n.T(lang, "onboarding.form.datesInvalid")
	}

	// Parse terms from term_name[] or term_name
	termNames := values["term_name[]"]
	if len(termNames) == 0 {
		termNames = values["term_name"]
	}
	termStarts := values["term_start_date[]"]
	if len(termStarts) == 0 {
		termStarts = values["term_start_date"]
	}
	termEnds := values["term_end_date[]"]
	if len(termEnds) == 0 {
		termEnds = values["term_end_date"]
	}

	var terms []onboardingTerm
	for i := range termNames {
		tName := strings.TrimSpace(termNames[i])
		if tName == "" {
			continue
		}
		var tStartStr, tEndStr string
		if i < len(termStarts) {
			tStartStr = strings.TrimSpace(termStarts[i])
		}
		if i < len(termEnds) {
			tEndStr = strings.TrimSpace(termEnds[i])
		}
		tStart, err1 := time.Parse("2006-01-02", tStartStr)
		tEnd, err2 := time.Parse("2006-01-02", tEndStr)
		if err1 != nil || err2 != nil || !tEnd.After(tStart) {
			data.FieldErrors["terms"] = i18n.T(lang, "onboarding.form.termDatesInvalid")
			break
		}
		terms = append(terms, onboardingTerm{name: tName, start: tStart, end: tEnd})
	}

	if len(terms) == 0 && len(data.FieldErrors) == 0 {
		data.FieldErrors["terms"] = i18n.T(lang, "onboarding.form.termRequired")
	}

	data.TermDrafts = populateTermDrafts(termNames, termStarts, termEnds)

	if len(data.FieldErrors) > 0 {
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// 1. Save the year and its terms, reusing what an earlier try of this step saved.
	if err := h.saveOnboardingCalendar(ctx, req.token, yearName, startDate, endDate, terms); err != nil {
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		data.Error = formatFormError(lang, err)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// 2. Advance step: CompleteOnboardingStep(2)
	if _, err := h.client.CompleteOnboardingStep(ctx, req.token, tenantID, 2); err != nil {
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		data.Error = formatFormError(lang, err)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// Advance to Step 3
	return redirectAfterSave(c, "/admin/onboarding?step=3")
}

// onboardingTerm is one term typed in step 2.
type onboardingTerm struct {
	name  string
	start time.Time
	end   time.Time
}

// saveOnboardingCalendar saves the step 2 calendar so that the same submit, sent again after any
// failure, continues from what was saved. A saved year of the same name (trimmed, case-insensitive)
// is reused: its dates are edited to the typed ones if they differ, only the typed terms whose name is
// missing are added and set-active is called only if the year is not current. Otherwise one create saves the year as current with its terms, the first
// one current; create-as-current already replaces the school's current year.
func (h *PageHandler) saveOnboardingCalendar(
	ctx context.Context,
	token string,
	yearName string,
	startDate time.Time,
	endDate time.Time,
	terms []onboardingTerm,
) error {
	years, err := h.client.ListAcademicYears(ctx, token)
	if err != nil {
		return fmt.Errorf("list academic years: %w", err)
	}
	for _, year := range years {
		if strings.EqualFold(strings.TrimSpace(year.Name), yearName) {
			return h.reuseOnboardingYear(ctx, token, year, startDate, endDate, terms)
		}
	}

	req := domain.CreateAcademicYearRequest{Name: yearName, StartDate: startDate, EndDate: endDate, IsCurrent: true}
	for i, t := range terms {
		req.Terms = append(req.Terms, domain.CreateYearTermRequest{Name: t.name, StartDate: t.start, EndDate: t.end, IsCurrent: i == 0})
	}
	if _, err := h.client.CreateAcademicYear(ctx, token, req); err != nil {
		return fmt.Errorf("create academic year: %w", err)
	}
	return nil
}

// reuseOnboardingYear completes a year an earlier try of step 2 saved.
func (h *PageHandler) reuseOnboardingYear(
	ctx context.Context,
	token string,
	year domain.AcademicYear,
	startDate time.Time,
	endDate time.Time,
	terms []onboardingTerm,
) error {
	// The edit keeps the saved name and never changes which year or term is current. A date that
	// would leave out a saved term is refused by the backend with its own message; typing the dates
	// back continues.
	if !sameDay(year.StartDate, startDate) || !sameDay(year.EndDate, endDate) {
		if _, err := h.client.UpdateAcademicYear(ctx, token, year.ID, domain.UpdateAcademicYearRequest{
			Name: year.Name, StartDate: startDate, EndDate: endDate,
		}); err != nil {
			return fmt.Errorf("update academic year: %w", err)
		}
	}
	saved, err := h.client.ListAcademicTerms(ctx, token, year.ID)
	if err != nil {
		return fmt.Errorf("list academic terms: %w", err)
	}
	hasCurrent := false
	names := make(map[string]bool, len(saved))
	for _, t := range saved {
		names[strings.ToLower(strings.TrimSpace(t.Name))] = true
		hasCurrent = hasCurrent || t.IsCurrent
	}
	for _, t := range terms {
		if names[strings.ToLower(t.name)] {
			continue
		}
		if _, err := h.client.CreateAcademicTerm(ctx, token, domain.CreateAcademicTermRequest{
			AcademicYearID: year.ID, Name: t.name, StartDate: t.start, EndDate: t.end, IsCurrent: !hasCurrent,
		}); err != nil {
			return fmt.Errorf("create academic term: %w", err)
		}
		names[strings.ToLower(t.name)] = true
		hasCurrent = true
	}
	if !year.IsCurrent {
		if err := h.client.SetActiveAcademicYear(ctx, token, year.ID); err != nil {
			return fmt.Errorf("set the active academic year: %w", err)
		}
	}
	return nil
}

// sameDay reports whether the two times fall on the same calendar date in UTC.
func sameDay(a time.Time, b time.Time) bool {
	return a.UTC().Format(time.DateOnly) == b.UTC().Format(time.DateOnly)
}

// submitStep3 validates and creates classes and sections, then calls CompleteOnboardingStep(3).
func (h *PageHandler) submitStep3(
	ctx context.Context,
	c *fiber.Ctx,
	req adminRequest,
	tenantID string,
	lang string,
	userID string,
	formName string,
	values url.Values,
	data domain.OnboardingWizardData,
) error {
	className := strings.TrimSpace(values.Get("class_name"))
	gradeLevelStr := strings.TrimSpace(values.Get("grade_level"))

	// Check if school already has classes
	existingClasses, _ := h.client.ListClasses(ctx, req.token)
	data.Classes = existingClasses

	if className == "" && len(existingClasses) == 0 {
		data.FieldErrors["class_name"] = i18n.T(lang, "onboarding.form.classNameRequired")
	}

	var gradeLevel int
	if className != "" {
		var err error
		gradeLevel, err = strconv.Atoi(gradeLevelStr)
		if err != nil {
			data.FieldErrors["grade_level"] = i18n.T(lang, "onboarding.form.gradeLevelRequired")
		}
	}

	secNames := values["section_name[]"]
	if len(secNames) == 0 {
		secNames = values["section_name"]
	}
	secCapacities := values["section_capacity[]"]
	if len(secCapacities) == 0 {
		secCapacities = values["section_capacity"]
	}
	data.SectionDrafts = populateSectionDrafts(secNames, secCapacities)

	if len(data.FieldErrors) > 0 {
		_ = h.loadStepData(ctx, req.token, &data)
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// If a new class was specified, create it and its sections
	if className != "" {
		createClassReq := domain.CreateClassRequest{
			Name:       className,
			GradeLevel: gradeLevel,
			Code:       strings.ToUpper(strings.ReplaceAll(className, " ", "-")),
		}
		if err := h.client.CreateClass(ctx, req.token, createClassReq); err != nil {
			_ = h.loadStepData(ctx, req.token, &data)
			data.FormToken = formtoken.Issue(userID, formName, tenantID)
			data.Error = formatFormError(lang, err)
			return Render(c, admin.Onboarding(req.page, data))
		}

		// Re-read classes to find the newly created class ID
		updatedClasses, err := h.client.ListClasses(ctx, req.token)
		if err == nil {
			var createdClassID string
			for _, cls := range updatedClasses {
				if cls.Name == className {
					createdClassID = cls.ID
					break
				}
			}
			if createdClassID != "" {
				secNames := values["section_name[]"]
				if len(secNames) == 0 {
					secNames = values["section_name"]
				}
				secCapacities := values["section_capacity[]"]
				if len(secCapacities) == 0 {
					secCapacities = values["section_capacity"]
				}
				for i, sName := range secNames {
					sName = strings.TrimSpace(sName)
					if sName == "" {
						continue
					}
					capVal := 30
					if i < len(secCapacities) {
						if parsed, err := strconv.Atoi(strings.TrimSpace(secCapacities[i])); err == nil && parsed > 0 {
							capVal = parsed
						}
					}
					_ = h.client.CreateSection(ctx, req.token, domain.CreateSectionRequest{
						ClassID:  createdClassID,
						Name:     sName,
						Capacity: capVal,
					})
				}
			}
		}
	}

	// Advance step: CompleteOnboardingStep(3)
	if _, err := h.client.CompleteOnboardingStep(ctx, req.token, tenantID, 3); err != nil {
		_ = h.loadStepData(ctx, req.token, &data)
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		data.Error = formatFormError(lang, err)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// Advance to Step 4
	return redirectAfterSave(c, "/admin/onboarding?step=4")
}

// submitStep4 handles adding an admin user in this session or finishing setup.
func (h *PageHandler) submitStep4(
	ctx context.Context,
	c *fiber.Ctx,
	req adminRequest,
	tenantID string,
	lang string,
	userID string,
	formName string,
	values url.Values,
	data domain.OnboardingWizardData,
) error {
	action := strings.TrimSpace(values.Get("action"))
	if action == "" {
		action = "finish"
	}

	// Restore current session users from cookie
	sessionUsers := decodeSessionUsers(c.Cookies(sessionUsersCookie))
	data.SessionUsers = sessionUsers

	if action == "add_user" {
		firstName := strings.TrimSpace(values.Get("first_name"))
		lastName := strings.TrimSpace(values.Get("last_name"))
		userEmail := strings.TrimSpace(values.Get("user_email"))
		userRole := strings.TrimSpace(values.Get("user_role"))
		if userRole == "" {
			userRole = "TEACHER"
		}

		if firstName == "" {
			data.FieldErrors["first_name"] = i18n.T(lang, "onboarding.form.userFirstNameRequired")
		}
		if lastName == "" {
			data.FieldErrors["last_name"] = i18n.T(lang, "onboarding.form.userLastNameRequired")
		}
		if userEmail == "" {
			data.FieldErrors["user_email"] = i18n.T(lang, "onboarding.form.userEmailRequired")
		} else if _, err := mail.ParseAddress(userEmail); err != nil {
			data.FieldErrors["user_email"] = i18n.T(lang, "onboarding.form.emailInvalid")
		}

		if len(data.FieldErrors) > 0 {
			data.FormToken = formtoken.Issue(userID, formName, tenantID)
			return Render(c, admin.Onboarding(req.page, data))
		}

		// Call ProvisionUser
		provisionReq := domain.ProvisionUserRequest{
			Username:  userEmail,
			Email:     userEmail,
			FirstName: firstName,
			LastName:  lastName,
			Role:      userRole,
		}
		if _, err := h.client.ProvisionUser(ctx, req.token, provisionReq); err != nil {
			data.FormToken = formtoken.Issue(userID, formName, tenantID)
			data.Error = formatFormError(lang, err)
			return Render(c, admin.Onboarding(req.page, data))
		}

		// User created: append to session users
		newUser := domain.WizardSessionUser{
			Name:  strings.TrimSpace(firstName + " " + lastName),
			Email: userEmail,
			Role:  userRole,
		}
		sessionUsers = append(sessionUsers, newUser)
		data.SessionUsers = sessionUsers
		encodeSessionUsers(c, sessionUsers)

		// Reset user input fields
		data.Values["first_name"] = ""
		data.Values["last_name"] = ""
		data.Values["user_email"] = ""

		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// Action is finish: send step 4 first, then step 5 (domain.OnboardingStepFinished).
	// This satisfies the backend state machine (internal/tenant/domain/tenant.go AdvanceOnboarding)
	// where step 5 is only reachable from step 4 (StepAdminCredentials).
	// Earlier users are NOT re-sent, preventing duplicate creation.
	if _, err := h.client.CompleteOnboardingStep(ctx, req.token, tenantID, domain.OnboardingStepUsers); err != nil {
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		data.Error = formatFormError(lang, err)
		return Render(c, admin.Onboarding(req.page, data))
	}

	updatedSchool, err := h.client.CompleteOnboardingStep(ctx, req.token, tenantID, domain.OnboardingStepFinished)
	if err != nil {
		data.FormToken = formtoken.Issue(userID, formName, tenantID)
		data.Error = formatFormError(lang, err)
		return Render(c, admin.Onboarding(req.page, data))
	}

	// Step 5 completed: school is now ACTIVE
	c.ClearCookie(sessionUsersCookie)
	data.School = updatedSchool
	data.IsActive = true
	data.CurrentStep = domain.OnboardingStepFinished

	return Render(c, admin.Onboarding(req.page, data))
}

// loadStepData loads required entity data for steps 2 and 3.
func (h *PageHandler) loadStepData(ctx context.Context, token string, data *domain.OnboardingWizardData) error {
	switch data.CurrentStep {
	case domain.OnboardingStepCalendar:
		year, err := h.client.GetActiveAcademicYear(ctx, token)
		if err == nil && year != nil {
			data.AcademicYear = year
			terms, err := h.client.ListAcademicTerms(ctx, token, year.ID)
			if err == nil {
				data.Terms = terms
				for _, t := range terms {
					data.TermDrafts = append(data.TermDrafts, domain.OnboardingTermDraft{
						Name:      t.Name,
						StartDate: t.StartDate.Format("2006-01-02"),
						EndDate:   t.EndDate.Format("2006-01-02"),
					})
				}
			}
		}
	case domain.OnboardingStepClasses:
		classes, err := h.client.ListClasses(ctx, token)
		if err != nil {
			return err
		}
		data.Classes = classes
		sections, err := h.client.ListSections(ctx, token)
		if err != nil {
			return err
		}
		data.Sections = sections
	}
	return nil
}

func formatFormError(lang string, err error) string {
	if msg, ok := client.ValidationMessage(err); ok {
		return msg
	}
	log.Printf("[admin] onboarding action error: %v", err)
	return i18n.T(lang, "admin.saveFailed")
}

func decodeSessionUsers(raw string) []domain.WizardSessionUser {
	if raw == "" {
		return nil
	}
	var users []domain.WizardSessionUser
	_ = json.Unmarshal([]byte(raw), &users)
	return users
}

func encodeSessionUsers(c *fiber.Ctx, users []domain.WizardSessionUser) {
	bytes, err := json.Marshal(users)
	if err != nil {
		return
	}
	c.Cookie(&fiber.Cookie{
		Name:     sessionUsersCookie,
		Value:    string(bytes),
		HTTPOnly: true,
		SameSite: "Lax",
		Path:     "/admin/onboarding",
	})
}

func populateTermDrafts(termNames, termStarts, termEnds []string) []domain.OnboardingTermDraft {
	var drafts []domain.OnboardingTermDraft
	for i := range termNames {
		var sStart, sEnd string
		if i < len(termStarts) {
			sStart = termStarts[i]
		}
		if i < len(termEnds) {
			sEnd = termEnds[i]
		}
		drafts = append(drafts, domain.OnboardingTermDraft{
			Name:      termNames[i],
			StartDate: sStart,
			EndDate:   sEnd,
		})
	}
	return drafts
}

func populateSectionDrafts(secNames, secCaps []string) []domain.OnboardingSectionDraft {
	var drafts []domain.OnboardingSectionDraft
	for i := range secNames {
		capVal := 0
		if i < len(secCaps) {
			capVal, _ = strconv.Atoi(secCaps[i])
		}
		drafts = append(drafts, domain.OnboardingSectionDraft{
			Name:     secNames[i],
			Capacity: capVal,
		})
	}
	return drafts
}
