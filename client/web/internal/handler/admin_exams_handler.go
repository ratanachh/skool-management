package handler

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// Exam setup pages of the school admin (INC2-07, ui-spec S-AD-EXAMS). Only the admin group reaches
// these handlers: a teacher or parent opening the URL gets the not-found page from RequireRole (AC6).
// The backend accepts the writes from SCHOOL_ADMIN only (CTO F-5).

const (
	examNewForm      = "exam.new"
	examEditForm     = "exam.edit"
	examScheduleForm = "exam.schedule"
	examRemoveForm   = "exam.schedule.remove"
	examScaleForm    = "exam.scale"

	examsPath = "/admin/exams"
	// examCountConcurrency bounds the schedule-count calls of the exam list.
	examCountConcurrency = 4
	// examMaxMarksLimit is the largest max marks exam_schedules.max_marks (NUMERIC(5,2)) holds.
	examMaxMarksLimit = 999.99
)

// examNotices are the success messages a redirect may ask the detail page to show.
var examNotices = map[string]string{
	"created": "admin.exams.created",
	"saved":   "admin.exams.saved",
}

// standardGradeRules is the standard A-F scale the page offers when the school has none (AC3, flows
// INC2-07 C). The bands follow the A-F letters of Cambodian school reports.
var standardGradeRules = []domain.GradeRule{
	{MinScore: 90, MaxScore: 100, Grade: "A", GPAPoint: 4.0},
	{MinScore: 80, MaxScore: 89.99, Grade: "B", GPAPoint: 3.5},
	{MinScore: 70, MaxScore: 79.99, Grade: "C", GPAPoint: 3.0},
	{MinScore: 60, MaxScore: 69.99, Grade: "D", GPAPoint: 2.5},
	{MinScore: 50, MaxScore: 59.99, Grade: "E", GPAPoint: 2.0},
	{MinScore: 0, MaxScore: 49.99, Grade: "F", GPAPoint: 0},
}

// AdminExams renders the exam list.
// @Summary      Exam setup list
// @Description  Lists the school's exams with type, year and term, dates, subject count and status, filtered by academic year and term
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        academic_year_id query string false "Academic year ID"
// @Param        term_id          query string false "Term ID"
// @Success      200 {string} string "Exam list page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/exams [get]
func (h *PageHandler) AdminExams(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	data := admin.ExamsListData{
		FilterYear: strings.TrimSpace(c.Query("academic_year_id")),
		FilterTerm: strings.TrimSpace(c.Query("term_id")),
	}

	years, err := h.loadExamYears(ctx, req.token)
	if err != nil {
		logIfFailed("exam years", err)
		data.LoadError = true
		return Render(c, admin.ExamsList(req.page, data))
	}
	data.Years = years

	exams, err := h.client.ListExams(ctx, req.token, data.FilterYear, data.FilterTerm)
	if err != nil {
		logIfFailed("exams", err)
		data.LoadError = true
		return Render(c, admin.ExamsList(req.page, data))
	}
	data.Rows = h.examRows(ctx, req.token, exams, years)
	data.NewForm = admin.ExamFormValues{Type: domain.ExamTypes[0], YearID: currentYearID(years)}
	data.NewToken = formtoken.Issue(userTokenKey(c), examNewForm, "")
	return Render(c, admin.ExamsList(req.page, data))
}

// AdminCreateExam creates a SCHEDULED exam and opens its detail page.
// @Summary      Create exam
// @Description  Creates an exam (name, type, academic year and term, dates; no status field) and redirects to its detail page
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        name             formData string true  "Exam name"
// @Param        exam_type        formData string true  "MID_TERM, FINAL, QUIZ or UNIT_TEST"
// @Param        academic_year_id formData string true  "Academic year ID"
// @Param        term_id          formData string false "Term ID of that year"
// @Param        start_date       formData string true  "Start date (YYYY-MM-DD)"
// @Param        end_date         formData string true  "End date (YYYY-MM-DD)"
// @Param        form_token       formData string true  "One-time form token"
// @Success      200 {string} string "HX-Redirect to the exam, or the form error"
// @Success      303 {string} string "Redirect to the exam"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/exams [post]
func (h *PageHandler) AdminCreateExam(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)
	fail := func(message string) error {
		return Render(c, admin.ExamFormError("new", message, formtoken.Issue(userKey, examNewForm, "")))
	}

	if !formtoken.Consume(userKey, examNewForm, "", c.FormValue("form_token")) {
		return fail(i18n.T(lang, "admin.exams.formExpired"))
	}
	years, err := h.loadExamYears(ctx, token)
	if err != nil {
		log.Printf("[admin] create exam: load years: %v", err)
		return fail(i18n.T(lang, "admin.saveFailed"))
	}
	body, invalid := parseExamForm(c, lang, years)
	if invalid != "" {
		return fail(invalid)
	}

	exam, err := h.client.CreateExam(ctx, token, body)
	if err != nil {
		return fail(examSaveError(lang, "create exam", err))
	}
	if exam == nil || exam.ID == "" {
		return redirectAfterSave(c, examsPath)
	}
	return redirectAfterSave(c, examsPath+"/"+exam.ID+"?notice=created")
}

// AdminExamDetail renders one exam with its details, grading scale and subjects.
// @Summary      Exam setup detail
// @Description  Shows an exam's details, grading scale and whole-class subjects; there is no publish button (results are published from the marksheet)
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id path string true "Exam ID"
// @Success      200 {string} string "Exam detail page"
// @Failure      404 {string} string "Not-found page"
// @Failure      502 {string} string "Exam unavailable"
// @Router       /admin/exams/{id} [get]
func (h *PageHandler) AdminExamDetail(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	data, err := h.loadExamDetail(ctx, c, req, c.Params("id"))
	if err != nil {
		return h.adminDetailError(c, req, "exams", err)
	}
	if key, ok := examNotices[c.Query("notice")]; ok {
		data.Toast = i18n.T(req.page.Lang, key)
	}
	return Render(c, admin.ExamDetail(req.page, data))
}

// AdminUpdateExam saves the edit form of a SCHEDULED exam.
// @Summary      Update exam
// @Description  Changes a scheduled exam's name, type, year and term, and dates; the status is never sent
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id               path     string true  "Exam ID"
// @Param        name             formData string true  "Exam name"
// @Param        exam_type        formData string true  "MID_TERM, FINAL, QUIZ or UNIT_TEST"
// @Param        academic_year_id formData string true  "Academic year ID"
// @Param        term_id          formData string false "Term ID of that year"
// @Param        start_date       formData string true  "Start date (YYYY-MM-DD)"
// @Param        end_date         formData string true  "End date (YYYY-MM-DD)"
// @Param        form_token       formData string true  "One-time form token"
// @Success      200 {string} string "HX-Redirect to the exam, or the form error"
// @Success      303 {string} string "Redirect to the exam"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/exams/{id} [post]
func (h *PageHandler) AdminUpdateExam(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)
	examID := c.Params("id")
	fail := func(message string) error {
		return Render(c, admin.ExamFormError("edit", message, formtoken.Issue(userKey, examEditForm, examID)))
	}

	if !formtoken.Consume(userKey, examEditForm, examID, c.FormValue("form_token")) {
		return fail(i18n.T(lang, "admin.exams.formExpired"))
	}
	exam, err := h.client.GetExam(ctx, token, examID)
	if err != nil {
		return fail(examSaveError(lang, "update exam: load", err))
	}
	if exam.Status != domain.ExamStatusScheduled {
		return fail(i18n.T(lang, "admin.exams.publishedReadOnly"))
	}
	years, err := h.loadExamYears(ctx, token)
	if err != nil {
		log.Printf("[admin] update exam: load years: %v", err)
		return fail(i18n.T(lang, "admin.saveFailed"))
	}
	body, invalid := parseExamForm(c, lang, years)
	if invalid != "" {
		return fail(invalid)
	}
	if _, err := h.client.UpdateExam(ctx, token, examID, body); err != nil {
		return fail(examSaveError(lang, "update exam", err))
	}
	return redirectAfterSave(c, examsPath+"/"+examID+"?notice=saved")
}

// AdminRemoveExamSchedule removes one (class, subject) paper from an exam.
// @Summary      Remove exam subject
// @Description  Removes one schedule of a scheduled exam and re-renders the subjects card; a paper that already has marks is kept and the card says why
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Exam ID"
// @Param        scheduleId path     string true "Exam schedule ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "Subjects card"
// @Success      303 {string} string "Redirect to the exam"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/exams/{id}/schedules/{scheduleId}/remove [post]
func (h *PageHandler) AdminRemoveExamSchedule(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	lang := req.page.Lang
	examID := c.Params("id")
	scheduleID := c.Params("scheduleId")
	data, err := h.loadExamDetail(ctx, c, req, examID)
	if err != nil {
		return h.adminDetailError(c, req, "exams", err)
	}

	switch {
	case !formtoken.Consume(userTokenKey(c), examRemoveForm, examID, c.FormValue("form_token")):
		data.ScheduleError = i18n.T(lang, "admin.exams.formExpired")
	case data.ReadOnly():
		// The card hides the remove buttons; a stale page still posting gets the read-only state back.
	default:
		if err := h.client.DeleteExamSchedule(ctx, req.token, examID, scheduleID); err != nil {
			var apiErr *client.APIError
			switch {
			case errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict:
				data.ScheduleError = i18n.T(lang, "admin.exams.schedule.hasMarks")
			case errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
				// Already gone (another tab): the fresh list below shows that.
			default:
				data.ScheduleError = examSaveError(lang, "remove exam schedule", err)
			}
			break
		}
		if c.Get("HX-Request") != "true" {
			return c.Redirect(examsPath+"/"+examID, fiber.StatusSeeOther)
		}
		data.ScheduleToast = i18n.T(lang, "admin.exams.schedule.removed")
	}
	if data.ScheduleError == "" {
		if schedules, err := h.client.ListExamSchedules(ctx, req.token, examID); err == nil {
			data.Schedules = schedules
		} else {
			logIfFailed("exam schedules", err)
			data.SchedulesError = true
		}
	}

	if c.Get("HX-Request") != "true" {
		return Render(c, admin.ExamDetail(req.page, data))
	}
	return Render(c, admin.ExamSubjectsCard(lang, data))
}

// AdminAddExamSchedule adds one whole-class (class, subject) paper to an exam.
// @Summary      Add exam subject
// @Description  Adds a whole-class schedule (class, subject, exam date, max marks; no section) and re-renders the subjects card; a duplicate class and subject shows a field error
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Exam ID"
// @Param        class_id   formData string true "Class ID"
// @Param        subject_id formData string true "Subject ID"
// @Param        exam_date  formData string true "Exam date (YYYY-MM-DD)"
// @Param        max_marks  formData number true "Max marks (at least 1)"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "Subjects card"
// @Success      303 {string} string "Redirect to the exam"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/exams/{id}/schedules [post]
func (h *PageHandler) AdminAddExamSchedule(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	lang := req.page.Lang
	examID := c.Params("id")
	data, err := h.loadExamDetail(ctx, c, req, examID)
	if err != nil {
		return h.adminDetailError(c, req, "exams", err)
	}

	form := admin.ExamScheduleForm{
		ClassID:   strings.TrimSpace(c.FormValue("class_id")),
		SubjectID: strings.TrimSpace(c.FormValue("subject_id")),
		ExamDate:  strings.TrimSpace(c.FormValue("exam_date")),
		MaxMarks:  strings.TrimSpace(c.FormValue("max_marks")),
	}
	data.ScheduleForm = form

	switch {
	case !formtoken.Consume(userTokenKey(c), examScheduleForm, examID, c.FormValue("form_token")):
		data.ScheduleError = i18n.T(lang, "admin.exams.formExpired")
	case data.ReadOnly():
		// The card hides the form; a stale page still posting gets the read-only state back.
	default:
		body, ok := parseScheduleForm(form, data)
		if !ok {
			data.ScheduleError = i18n.T(lang, "admin.exams.schedule.invalid")
			break
		}
		if _, err := h.client.CreateExamSchedule(ctx, req.token, examID, body); err != nil {
			var apiErr *client.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict {
				data.DuplicateError = true
			} else {
				data.ScheduleError = examSaveError(lang, "add exam schedule", err)
			}
			break
		}
		if c.Get("HX-Request") != "true" {
			return c.Redirect(examsPath+"/"+examID, fiber.StatusSeeOther)
		}
		data.ScheduleForm = admin.ExamScheduleForm{ExamDate: form.ExamDate, MaxMarks: form.MaxMarks}
		data.ScheduleToast = i18n.T(lang, "admin.exams.schedule.added")
		if schedules, err := h.client.ListExamSchedules(ctx, req.token, examID); err == nil {
			data.Schedules = schedules
		} else {
			logIfFailed("exam schedules", err)
			data.SchedulesError = true
		}
	}

	if c.Get("HX-Request") != "true" {
		return Render(c, admin.ExamDetail(req.page, data))
	}
	return Render(c, admin.ExamSubjectsCard(lang, data))
}

// AdminSetExamScale picks one of the school's grading scales for an exam.
// @Summary      Set exam grading scale
// @Description  Saves the exam's grading scale from the school's existing scales and re-renders the grading scale card
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id               path     string true "Exam ID"
// @Param        grading_scale_id formData string true "Grading scale ID"
// @Param        form_token       formData string true "One-time form token"
// @Success      200 {string} string "Grading scale card"
// @Success      303 {string} string "Redirect to the exam"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/exams/{id}/grading-scale [post]
func (h *PageHandler) AdminSetExamScale(c *fiber.Ctx) error {
	return h.examScaleAction(c, func(ctx context.Context, req adminRequest, data *admin.ExamDetailData) (string, string) {
		scaleID := strings.TrimSpace(c.FormValue("grading_scale_id"))
		if !slices.ContainsFunc(data.Scales, func(s domain.GradingScale) bool { return s.ID == scaleID }) {
			return "", i18n.T(req.page.Lang, "admin.exams.scale.invalid")
		}
		if _, err := h.client.UpdateExam(ctx, req.token, data.Exam.ID, domain.SaveExamRequest{GradingScaleID: scaleID}); err != nil {
			return "", examSaveError(req.page.Lang, "set exam grading scale", err)
		}
		data.Exam.GradingScaleID = scaleID
		return "admin.exams.scale.saved", ""
	})
}

// AdminCreateStandardScale creates the standard A-F scale inline, when the school has no scale yet,
// and picks it for the exam (AC3, flows INC2-07 C).
// @Summary      Create standard grading scale
// @Description  Creates the standard A-F grading scale when the school has none, picks it for this exam and re-renders the grading scale card
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Exam ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "Grading scale card"
// @Success      303 {string} string "Redirect to the exam"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/exams/{id}/grading-scale/standard [post]
func (h *PageHandler) AdminCreateStandardScale(c *fiber.Ctx) error {
	return h.examScaleAction(c, func(ctx context.Context, req adminRequest, data *admin.ExamDetailData) (string, string) {
		lang := req.page.Lang
		if len(data.Scales) > 0 {
			// A scale exists already (another tab made one): pick from the list instead.
			return "", i18n.T(lang, "admin.exams.scale.invalid")
		}
		scale, err := h.client.CreateGradingScale(ctx, req.token, domain.CreateGradingScaleRequest{
			Name:      i18n.T(lang, "admin.exams.scale.standardName"),
			ScaleType: "LETTER",
			Rules:     standardGradeRules,
			IsDefault: true,
		})
		if err != nil {
			return "", examSaveError(lang, "create grading scale", err)
		}
		data.Scales = append(data.Scales, *scale)
		if _, err := h.client.UpdateExam(ctx, req.token, data.Exam.ID, domain.SaveExamRequest{GradingScaleID: scale.ID}); err != nil {
			return "", examSaveError(lang, "set exam grading scale", err)
		}
		data.Exam.GradingScaleID = scale.ID
		return "admin.exams.scale.created", ""
	})
}

// examScaleCall changes the exam's grading scale and returns the success key or an error message.
type examScaleCall func(ctx context.Context, req adminRequest, data *admin.ExamDetailData) (successKey string, failure string)

// examScaleAction runs one grading scale change: the card's one-time token is consumed first, a
// published exam is never changed, and the card re-renders from the backend's state.
func (h *PageHandler) examScaleAction(c *fiber.Ctx, call examScaleCall) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	lang := req.page.Lang
	examID := c.Params("id")
	data, err := h.loadExamDetail(ctx, c, req, examID)
	if err != nil {
		return h.adminDetailError(c, req, "exams", err)
	}

	switch {
	case !formtoken.Consume(userTokenKey(c), examScaleForm, examID, c.FormValue("form_token")):
		data.ScaleError = i18n.T(lang, "admin.exams.formExpired")
	case data.ReadOnly() || data.ScalesError:
		// Nothing to change: the card shows the read-only or unavailable state.
	default:
		successKey, failure := call(ctx, req, &data)
		if failure != "" {
			data.ScaleError = failure
			break
		}
		if c.Get("HX-Request") != "true" {
			return c.Redirect(examsPath+"/"+examID, fiber.StatusSeeOther)
		}
		data.ScaleToast = i18n.T(lang, successKey)
	}

	if c.Get("HX-Request") != "true" {
		return Render(c, admin.ExamDetail(req.page, data))
	}
	return Render(c, admin.ExamScaleCard(lang, data))
}

// loadExamDetail reads the exam and everything its cards show. Only the exam itself is required: a
// failed card read marks that card unavailable and the rest of the page still renders.
func (h *PageHandler) loadExamDetail(ctx context.Context, c *fiber.Ctx, req adminRequest, examID string) (admin.ExamDetailData, error) {
	exam, err := h.client.GetExam(ctx, req.token, examID)
	if err != nil {
		return admin.ExamDetailData{}, err
	}
	data := admin.ExamDetailData{Exam: *exam}
	userKey := userTokenKey(c)

	if years, err := h.loadExamYears(ctx, req.token); err == nil {
		data.Years = years
		data.YearName, data.TermName = examYearTermNames(years, exam.AcademicYearID, exam.TermID)
	} else {
		logIfFailed("exam years", err)
	}
	if data.Exam.Status == domain.ExamStatusScheduled && len(data.Years) > 0 {
		data.EditForm = admin.ExamFormValues{
			Name: exam.Name, Type: exam.ExamType, YearID: exam.AcademicYearID, TermID: exam.TermID,
			StartDate: dateOnly(exam.StartDate), EndDate: dateOnly(exam.EndDate),
		}
		data.EditToken = formtoken.Issue(userKey, examEditForm, examID)
	}

	if scales, err := h.client.ListGradingScales(ctx, req.token); err == nil {
		data.Scales = scales
	} else {
		logIfFailed("grading scales", err)
		data.ScalesError = true
	}
	if schedules, err := h.client.ListExamSchedules(ctx, req.token, examID); err == nil {
		data.Schedules = schedules
	} else {
		logIfFailed("exam schedules", err)
		data.SchedulesError = true
	}
	classes, classErr := h.client.ListClasses(ctx, req.token)
	subjects, subjectErr := h.client.ListSubjects(ctx, req.token)
	if classErr != nil || subjectErr != nil {
		logIfFailed("exam classes", classErr)
		logIfFailed("exam subjects", subjectErr)
		data.ListsError = true
	}
	data.Classes, data.Subjects = classes, subjects

	if !data.ReadOnly() {
		data.ScheduleToken = formtoken.Issue(userKey, examScheduleForm, examID)
		data.RemoveToken = formtoken.Issue(userKey, examRemoveForm, examID)
		data.ScaleToken = formtoken.Issue(userKey, examScaleForm, examID)
	}
	return data, nil
}

// loadExamYears returns the school's academic years with their terms, current year first.
func (h *PageHandler) loadExamYears(ctx context.Context, token string) ([]admin.ExamYearOption, error) {
	years, err := h.client.ListAcademicYears(ctx, token)
	if err != nil {
		return nil, err
	}
	options := make([]admin.ExamYearOption, 0, len(years))
	for _, year := range years {
		terms, err := h.client.ListAcademicTerms(ctx, token, year.ID)
		if err != nil {
			return nil, err
		}
		option := admin.ExamYearOption{ID: year.ID, Name: year.Name, IsCurrent: year.IsCurrent}
		for _, term := range terms {
			option.Terms = append(option.Terms, admin.ExamTermOption{ID: term.ID, Name: term.Name})
		}
		options = append(options, option)
	}
	slices.SortStableFunc(options, func(a admin.ExamYearOption, b admin.ExamYearOption) int {
		switch {
		case a.IsCurrent == b.IsCurrent:
			return 0
		case a.IsCurrent:
			return -1
		default:
			return 1
		}
	})
	return options, nil
}

// examRows resolves each exam's year and term names and counts its subjects. A failed count shows
// as unknown ("—") rather than 0.
func (h *PageHandler) examRows(ctx context.Context, token string, exams []domain.Exam, years []admin.ExamYearOption) []admin.ExamListRow {
	rows := make([]admin.ExamListRow, len(exams))
	var wg sync.WaitGroup
	slots := make(chan struct{}, examCountConcurrency)
	for i, exam := range exams {
		rows[i].Exam = exam
		rows[i].YearName, rows[i].TermName = examYearTermNames(years, exam.AcademicYearID, exam.TermID)
		wg.Add(1)
		go func(i int, examID string) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			schedules, err := h.client.ListExamSchedules(ctx, token, examID)
			if err != nil {
				logIfFailed("exam schedule count", err)
				return
			}
			rows[i].ScheduleCount = len(schedules)
			rows[i].CountKnown = true
		}(i, exam.ID)
	}
	wg.Wait()
	return rows
}

// parseExamForm validates the exam form against the school's years and terms. It returns the
// request body, or the localized message of the first invalid field.
func parseExamForm(c *fiber.Ctx, lang string, years []admin.ExamYearOption) (domain.SaveExamRequest, string) {
	body := domain.SaveExamRequest{
		Name:           strings.TrimSpace(c.FormValue("name")),
		ExamType:       strings.TrimSpace(c.FormValue("exam_type")),
		AcademicYearID: strings.TrimSpace(c.FormValue("academic_year_id")),
		TermID:         strings.TrimSpace(c.FormValue("term_id")),
		StartDate:      strings.TrimSpace(c.FormValue("start_date")),
		EndDate:        strings.TrimSpace(c.FormValue("end_date")),
	}
	if body.Name == "" || len([]rune(body.Name)) > domain.ExamNameMaxLength {
		return body, i18n.T(lang, "admin.exams.invalid.name")
	}
	if !slices.Contains(domain.ExamTypes, body.ExamType) {
		return body, i18n.T(lang, "admin.exams.invalid.type")
	}
	yearIndex := slices.IndexFunc(years, func(y admin.ExamYearOption) bool { return y.ID == body.AcademicYearID })
	if yearIndex < 0 {
		return body, i18n.T(lang, "admin.exams.invalid.year")
	}
	if body.TermID != "" && !slices.ContainsFunc(years[yearIndex].Terms, func(t admin.ExamTermOption) bool { return t.ID == body.TermID }) {
		return body, i18n.T(lang, "admin.exams.invalid.term")
	}
	start, startErr := time.Parse("2006-01-02", body.StartDate)
	end, endErr := time.Parse("2006-01-02", body.EndDate)
	if startErr != nil || endErr != nil || end.Before(start) {
		return body, i18n.T(lang, "admin.exams.invalid.dates")
	}
	return body, ""
}

// parseScheduleForm checks the add-subject form against the real class and subject lists.
func parseScheduleForm(form admin.ExamScheduleForm, data admin.ExamDetailData) (domain.CreateExamScheduleRequest, bool) {
	if data.ListsError ||
		!slices.ContainsFunc(data.Classes, func(c domain.GradeClass) bool { return c.ID == form.ClassID }) ||
		!slices.ContainsFunc(data.Subjects, func(s domain.Subject) bool { return s.ID == form.SubjectID }) {
		return domain.CreateExamScheduleRequest{}, false
	}
	if _, err := time.Parse("2006-01-02", form.ExamDate); err != nil {
		return domain.CreateExamScheduleRequest{}, false
	}
	maxMarks, err := strconv.ParseFloat(form.MaxMarks, 64)
	if err != nil || maxMarks < 1 || maxMarks > examMaxMarksLimit {
		return domain.CreateExamScheduleRequest{}, false
	}
	return domain.CreateExamScheduleRequest{
		ClassID: form.ClassID, SubjectID: form.SubjectID, ExamDate: form.ExamDate, MaxMarks: maxMarks,
	}, true
}

// examSaveError is the message of a failed write: the backend's own message for a rejected request
// (apperr, AC5), the generic message otherwise.
func examSaveError(lang string, action string, err error) string {
	if message, ok := client.ValidationMessage(err); ok {
		return message
	}
	log.Printf("[admin] %s: %v", action, err)
	return i18n.T(lang, "admin.saveFailed")
}

func examYearTermNames(years []admin.ExamYearOption, yearID string, termID string) (string, string) {
	for _, year := range years {
		if year.ID != yearID {
			continue
		}
		for _, term := range year.Terms {
			if term.ID == termID {
				return year.Name, term.Name
			}
		}
		return year.Name, ""
	}
	return "", ""
}

func currentYearID(years []admin.ExamYearOption) string {
	for _, year := range years {
		if year.IsCurrent {
			return year.ID
		}
	}
	if len(years) > 0 {
		return years[0].ID
	}
	return ""
}

// dateOnly cuts a backend date or timestamp to YYYY-MM-DD for a date input.
func dateOnly(value string) string {
	if len(value) >= 10 {
		return value[:10]
	}
	return value
}
