package handler

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/marksheet"
	"github.com/ratanachh/skool-management/client/web/views/layouts"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

const (
	marksheetSaveForm    = "marksheet.save"
	marksheetPublishForm = "marksheet.publish"
)

var marksheetNotices = map[string]string{
	"saved":     "marksheet.saved",
	"published": "marksheet.publishSuccess",
}

type marksheetRouteConfig struct {
	isAdmin       bool
	basePath      string
	saveAction    string
	publishAction string
	backHref      string
	backLabelKey  string
}

func newMarksheetRouteConfig(isAdmin bool, examID string) marksheetRouteConfig {
	escapedID := url.PathEscape(examID)
	if isAdmin {
		base := "/admin/exams/" + escapedID + "/marks"
		return marksheetRouteConfig{
			isAdmin:       true,
			basePath:      base,
			saveAction:    base,
			publishAction: base + "/publish",
			backHref:      "/admin/exams/" + escapedID,
			backLabelKey:  "teacher.exams.backToExam",
		}
	}
	base := "/teacher/exams/" + escapedID
	return marksheetRouteConfig{
		isAdmin:       false,
		basePath:      base,
		saveAction:    base + "/marks",
		publishAction: base + "/publish",
		backHref:      "/teacher/exams",
		backLabelKey:  "teacher.exams.backToExams",
	}
}

// TeacherExams lists the exams with at least one schedule in the teacher's scope.
// @Summary      Teacher exams list
// @Description  Lists exams in the signed-in teacher's scope via GET /api/v1/exams/mine
// @Tags         Teacher
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Rendered exam list HTML"
// @Failure      404 {string} string "Not found (role not allowed)"
// @Router       /teacher/exams [get]
func (h *PageHandler) TeacherExams(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	exams, err := h.client.ListTeacherExams(ctx, token, "", "")
	if err != nil {
		log.Printf("[teacher exams] list exams: %v", err)
		return Render(c, teacher.ExamList(lang, userName, schoolName, nil, true))
	}
	return Render(c, teacher.ExamList(lang, userName, schoolName, exams, false))
}

// TeacherExamMarksheet renders the exam marksheet for a teacher.
// @Summary      Teacher exam marksheet
// @Description  Shows visible schedules, pupils, marks entry form, and publish availability for an exam in the teacher's scope
// @Tags         Teacher
// @Produce      text/html
// @Security     BearerAuth
// @Param        id          path  string true  "Exam ID"
// @Param        schedule_id query string false "Schedule ID"
// @Success      200 {string} string "Rendered marksheet HTML"
// @Failure      404 {string} string "Exam not found or outside scope"
// @Router       /teacher/exams/{id} [get]
func (h *PageHandler) TeacherExamMarksheet(c *fiber.Ctx) error {
	return h.handleGetMarksheet(c, false)
}

// TeacherSaveMarksheet saves marks for one exam schedule as a teacher.
// @Summary      Save teacher exam marks
// @Description  Records batch marks for the selected exam schedule via POST /api/v1/exams/{id}/marksheet
// @Tags         Teacher
// @Accept       x-www-form-urlencoded
// @Produce      text/html
// @Security     BearerAuth
// @Param        id               path     string true "Exam ID"
// @Param        exam_schedule_id formData string true "Exam schedule ID"
// @Param        form_token       formData string true "One-time form token"
// @Success      200 {string} string "Updated marksheet HTML"
// @Success      303 {string} string "Redirect to marksheet"
// @Failure      404 {string} string "Exam not found or outside scope"
// @Router       /teacher/exams/{id}/marks [post]
func (h *PageHandler) TeacherSaveMarksheet(c *fiber.Ctx) error {
	return h.handleSaveMarksheet(c, false)
}

// TeacherPublishExam publishes an exam as a whole-class owner teacher.
// @Summary      Publish exam (teacher)
// @Description  Publishes exam results via POST /api/v1/exams/{id}/publish
// @Tags         Teacher
// @Accept       x-www-form-urlencoded
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Exam ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "Updated marksheet HTML"
// @Success      303 {string} string "Redirect to marksheet"
// @Failure      404 {string} string "Exam not found or outside scope"
// @Router       /teacher/exams/{id}/publish [post]
func (h *PageHandler) TeacherPublishExam(c *fiber.Ctx) error {
	return h.handlePublishExam(c, false)
}

// AdminExamMarksheet renders the shared exam marksheet for a school admin.
// @Summary      School admin exam marksheet
// @Description  Shows schedules, pupils, marks entry form, and publish button for a school admin
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id          path  string true  "Exam ID"
// @Param        schedule_id query string false "Schedule ID"
// @Success      200 {string} string "Rendered marksheet HTML"
// @Failure      404 {string} string "Exam not found or role not allowed"
// @Router       /admin/exams/{id}/marks [get]
func (h *PageHandler) AdminExamMarksheet(c *fiber.Ctx) error {
	return h.handleGetMarksheet(c, true)
}

// AdminSaveMarksheet saves marks for one exam schedule as a school admin.
// @Summary      Save admin exam marks
// @Description  Records batch marks for the selected exam schedule via POST /api/v1/exams/{id}/marksheet
// @Tags         SchoolAdmin
// @Accept       x-www-form-urlencoded
// @Produce      text/html
// @Security     BearerAuth
// @Param        id               path     string true "Exam ID"
// @Param        exam_schedule_id formData string true "Exam schedule ID"
// @Param        form_token       formData string true "One-time form token"
// @Success      200 {string} string "Updated marksheet HTML"
// @Success      303 {string} string "Redirect to marksheet"
// @Failure      404 {string} string "Exam not found or role not allowed"
// @Router       /admin/exams/{id}/marks [post]
func (h *PageHandler) AdminSaveMarksheet(c *fiber.Ctx) error {
	return h.handleSaveMarksheet(c, true)
}

// AdminPublishExam publishes an exam as a school admin.
// @Summary      Publish exam (school admin)
// @Description  Publishes exam results via POST /api/v1/exams/{id}/publish
// @Tags         SchoolAdmin
// @Accept       x-www-form-urlencoded
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Exam ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "Updated marksheet HTML"
// @Success      303 {string} string "Redirect to marksheet"
// @Failure      404 {string} string "Exam not found or role not allowed"
// @Router       /admin/exams/{id}/marks/publish [post]
func (h *PageHandler) AdminPublishExam(c *fiber.Ctx) error {
	return h.handlePublishExam(c, true)
}

func (h *PageHandler) handleGetMarksheet(c *fiber.Ctx, isAdmin bool) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	examID := c.Params("id")
	scheduleID := strings.TrimSpace(c.Query("schedule_id"))
	cfg := newMarksheetRouteConfig(isAdmin, examID)

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	view, err := h.client.GetExamMarksheet(ctx, token, examID, scheduleID)
	if err != nil {
		if client.IsNotFound(err) {
			return renderMarksheetNotFound(c, lang, schoolName)
		}
		log.Printf("[marksheet] load exam %s: %v", examID, err)
		data := emptyMarksheetData(lang, examID, cfg)
		data.Error = marksheetErrorMessage(lang, err)
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}

	data := buildMarksheetData(lang, examID, cfg, view, userTokenKey(c))
	if key, ok := marksheetNotices[c.Query("notice")]; ok {
		data.Notice = i18n.T(lang, key)
	}
	return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
}

func (h *PageHandler) handleSaveMarksheet(c *fiber.Ctx, isAdmin bool) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	examID := c.Params("id")
	scheduleID := strings.TrimSpace(c.FormValue("exam_schedule_id"))
	cfg := newMarksheetRouteConfig(isAdmin, examID)
	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)

	view, err := h.client.GetExamMarksheet(ctx, token, examID, scheduleID)
	if err != nil {
		if client.IsNotFound(err) {
			return renderMarksheetNotFound(c, lang, schoolName)
		}
		log.Printf("[marksheet] load before save %s: %v", examID, err)
		data := emptyMarksheetData(lang, examID, cfg)
		data.Error = marksheetErrorMessage(lang, err)
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}

	data := buildMarksheetData(lang, examID, cfg, view, userKey)

	if !formtoken.Consume(userKey, marksheetSaveForm, examID, c.FormValue("form_token")) {
		data.Error = i18n.T(lang, "marksheet.error.formExpired")
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}

	entries, errMsg := parseMarksheetForm(c, lang, data.SelectedSchedule, &data.Pupils)
	if errMsg != "" {
		data.Error = errMsg
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}

	targetScheduleID := scheduleID
	if targetScheduleID == "" && data.SelectedSchedule != nil {
		targetScheduleID = data.SelectedSchedule.ID
	}

	if _, err := h.client.RecordBatchMarksheet(ctx, token, examID, domain.BatchMarksheetRequest{
		ExamScheduleID: targetScheduleID,
		Entries:        entries,
	}); err != nil {
		if client.IsNotFound(err) {
			return renderMarksheetNotFound(c, lang, schoolName)
		}
		log.Printf("[marksheet] save marks %s: %v", examID, err)
		data.Error = marksheetErrorMessage(lang, err)
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}

	if c.Get("HX-Request") != "true" {
		target := cfg.basePath
		if targetScheduleID != "" {
			target += "?schedule_id=" + url.QueryEscape(targetScheduleID) + "&notice=saved"
		} else {
			target += "?notice=saved"
		}
		return c.Redirect(target, fiber.StatusSeeOther)
	}

	updated, err := h.client.GetExamMarksheet(ctx, token, examID, targetScheduleID)
	if err != nil {
		log.Printf("[marksheet] reload after save %s: %v", examID, err)
		data.Notice = i18n.T(lang, "marksheet.saved")
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}
	fresh := buildMarksheetData(lang, examID, cfg, updated, userKey)
	fresh.Notice = i18n.T(lang, "marksheet.saved")
	return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, fresh)
}

func (h *PageHandler) handlePublishExam(c *fiber.Ctx, isAdmin bool) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	examID := c.Params("id")
	cfg := newMarksheetRouteConfig(isAdmin, examID)
	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)

	if !formtoken.Consume(userKey, marksheetPublishForm, examID, c.FormValue("form_token")) {
		view, err := h.client.GetExamMarksheet(ctx, token, examID, "")
		if err != nil {
			if client.IsNotFound(err) {
				return renderMarksheetNotFound(c, lang, schoolName)
			}
			data := emptyMarksheetData(lang, examID, cfg)
			data.Error = i18n.T(lang, "marksheet.error.formExpired")
			return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
		}
		data := buildMarksheetData(lang, examID, cfg, view, userKey)
		data.Error = i18n.T(lang, "marksheet.error.formExpired")
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}

	if _, err := h.client.PublishExam(ctx, token, examID); err != nil {
		if client.IsNotFound(err) {
			return renderMarksheetNotFound(c, lang, schoolName)
		}
		log.Printf("[marksheet] publish exam %s: %v", examID, err)
		errMsg := marksheetErrorMessage(lang, err)
		view, loadErr := h.client.GetExamMarksheet(ctx, token, examID, "")
		if loadErr != nil {
			data := emptyMarksheetData(lang, examID, cfg)
			data.Error = errMsg
			return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
		}
		data := buildMarksheetData(lang, examID, cfg, view, userKey)
		data.Error = errMsg
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}

	if c.Get("HX-Request") != "true" {
		return c.Redirect(cfg.basePath+"?notice=published", fiber.StatusSeeOther)
	}

	updated, err := h.client.GetExamMarksheet(ctx, token, examID, "")
	if err != nil {
		log.Printf("[marksheet] reload after publish %s: %v", examID, err)
		data := emptyMarksheetData(lang, examID, cfg)
		data.ExamStatus = domain.ExamStatusPublished
		data.PublishBlockedReason = domain.PublishBlockedAlreadyPublished
		data.Notice = i18n.T(lang, "marksheet.publishSuccess")
		return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, data)
	}
	fresh := buildMarksheetData(lang, examID, cfg, updated, userKey)
	fresh.Notice = i18n.T(lang, "marksheet.publishSuccess")
	return h.renderMarksheetPage(ctx, c, isAdmin, lang, userName, schoolName, fresh)
}

func (h *PageHandler) renderMarksheetPage(ctx context.Context, c *fiber.Ctx, isAdmin bool, lang string, userName string, schoolName string, data marksheet.MarksheetData) error {
	if c.Get("HX-Request") == "true" {
		return Render(c, marksheet.Marksheet(data))
	}
	if isAdmin {
		req := h.loadAdmin(ctx, c)
		return Render(c, admin.ExamMarks(req.page, data))
	}
	return Render(c, teacher.ExamMarks(lang, userName, schoolName, data))
}

func renderMarksheetNotFound(c *fiber.Ctx, lang string, schoolName string) error {
	c.Status(fiber.StatusNotFound)
	return Render(c, errorPages.NotFound(lang, schoolName))
}

func emptyMarksheetData(lang string, examID string, cfg marksheetRouteConfig) marksheet.MarksheetData {
	return marksheet.MarksheetData{
		Lang:          lang,
		ExamID:        examID,
		ExamName:      i18n.T(lang, "teacher.exams.title"),
		BasePath:      cfg.basePath,
		SaveAction:    cfg.saveAction,
		PublishAction: cfg.publishAction,
		BackHref:      cfg.backHref,
		BackLabel:     i18n.T(lang, cfg.backLabelKey),
	}
}

func buildMarksheetData(lang string, examID string, cfg marksheetRouteConfig, view *domain.ExamMarksheetView, userKey string) marksheet.MarksheetData {
	data := emptyMarksheetData(lang, examID, cfg)
	if view == nil {
		return data
	}
	if view.Exam != nil {
		if view.Exam.Name != "" {
			data.ExamName = view.Exam.Name
		}
		data.ExamType = view.Exam.ExamType
		data.ExamStatus = view.Exam.Status
		data.StartDate = dateOnly(view.Exam.StartDate)
		data.EndDate = dateOnly(view.Exam.EndDate)
	}
	data.Schedules = view.Schedules
	data.Pupils = view.Pupils
	data.EnteredCount = view.EnteredCount
	data.TotalCount = view.TotalCount
	data.CanPublish = view.CanPublish
	data.PublishBlockedReason = view.PublishBlockedReason

	for i := range view.Schedules {
		if view.SelectedScheduleID == "" || view.Schedules[i].ID == view.SelectedScheduleID {
			sched := view.Schedules[i]
			data.SelectedSchedule = &sched
			break
		}
	}

	if !data.IsPublished() {
		data.SaveToken = formtoken.Issue(userKey, marksheetSaveForm, examID)
	}
	if data.CanPublish {
		data.PublishToken = formtoken.Issue(userKey, marksheetPublishForm, examID)
	}
	return data
}

func parseMarksheetForm(c *fiber.Ctx, lang string, schedule *domain.TeacherExamSchedule, pupils *[]domain.MarksheetPupilRow) ([]domain.StudentMarkEntryRequest, string) {
	if schedule == nil || pupils == nil {
		return nil, i18n.T(lang, "marksheet.noSchedules")
	}
	entries := make([]domain.StudentMarkEntryRequest, 0, len(*pupils))
	for i := range *pupils {
		pupil := &(*pupils)[i]
		absent := strings.TrimSpace(c.FormValue("absent_"+pupil.StudentID)) != ""
		marksRaw := strings.TrimSpace(c.FormValue("marks_" + pupil.StudentID))
		remarks := strings.TrimSpace(c.FormValue("remarks_" + pupil.StudentID))
		pupil.IsAbsent = absent
		pupil.Remarks = remarks

		if absent {
			zero := 0.0
			pupil.MarksObtained = &zero
			entries = append(entries, domain.StudentMarkEntryRequest{
				StudentID:     pupil.StudentID,
				MarksObtained: 0,
				IsAbsent:      true,
				Remarks:       remarks,
			})
			continue
		}
		if marksRaw == "" {
			pupil.MarksObtained = nil
			continue
		}
		val, err := strconv.ParseFloat(marksRaw, 64)
		if err != nil || val < 0 || val > schedule.MaxMarks {
			return nil, fmt.Sprintf(i18n.T(lang, "marksheet.error.invalidMarks"), schedule.MaxMarks)
		}
		pupil.MarksObtained = &val
		entries = append(entries, domain.StudentMarkEntryRequest{
			StudentID:     pupil.StudentID,
			MarksObtained: val,
			IsAbsent:      false,
			Remarks:       remarks,
		})
	}
	return entries, ""
}

// marksheetErrorMessage maps 403, 409, and 5xx gateway errors to localized messages without
// exposing raw Go error strings (W5).
func marksheetErrorMessage(lang string, err error) string {
	switch {
	case client.IsForbidden(err):
		return i18n.T(lang, "marksheet.error.forbidden")
	case client.IsConflict(err):
		return i18n.T(lang, "marksheet.error.conflict")
	default:
		return i18n.T(lang, "marksheet.error.server")
	}
}

// adminMarksLayout compiles alongside layouts.AdminContext without unused imports.
var _ = layouts.AdminContext{}
