package handler

import (
	"context"
	"net/http"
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
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

const (
	marksheetSaveForm    = "exam.marksheet.save"
	marksheetPublishForm = "exam.marksheet.publish"
)

type marksheetPortal int

const (
	marksheetPortalTeacher marksheetPortal = iota
	marksheetPortalAdmin
)

// TeacherExams renders the list of exams with at least one schedule in the teacher's G1 scope.
func (h *PageHandler) TeacherExams(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	exams, err := h.client.ListTeacherExams(ctx, token, c.Query("status"), c.Query("academic_year_id"))
	errMsg := ""
	if err != nil {
		errMsg = examErrorMessage(lang, err)
		c.Status(examErrorStatus(err))
	}
	return Render(c, teacher.Exams(lang, exams, errMsg, userName, schoolName))
}

// TeacherExamMarks renders the marksheet for one exam in the teacher portal.
func (h *PageHandler) TeacherExamMarks(c *fiber.Ctx) error {
	return h.handleMarksheetGet(c, marksheetPortalTeacher)
}

// TeacherSaveExamMarks saves marks for one schedule in the teacher portal.
func (h *PageHandler) TeacherSaveExamMarks(c *fiber.Ctx) error {
	return h.handleMarksheetSave(c, marksheetPortalTeacher)
}

// TeacherPublishExam publishes an exam's results from the teacher portal when can_publish is true.
func (h *PageHandler) TeacherPublishExam(c *fiber.Ctx) error {
	return h.handleMarksheetPublish(c, marksheetPortalTeacher)
}

// AdminExamMarks renders the shared marksheet & publish page in the school admin portal.
func (h *PageHandler) AdminExamMarks(c *fiber.Ctx) error {
	return h.handleMarksheetGet(c, marksheetPortalAdmin)
}

// AdminSaveExamMarks saves marks for one schedule from the school admin portal.
func (h *PageHandler) AdminSaveExamMarks(c *fiber.Ctx) error {
	return h.handleMarksheetSave(c, marksheetPortalAdmin)
}

// AdminPublishExam publishes an exam's results from the school admin portal.
func (h *PageHandler) AdminPublishExam(c *fiber.Ctx) error {
	return h.handleMarksheetPublish(c, marksheetPortalAdmin)
}

func (h *PageHandler) handleMarksheetGet(c *fiber.Ctx, portal marksheetPortal) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	examID := strings.TrimSpace(c.Params("id"))
	scheduleID := strings.TrimSpace(c.Query("schedule_id"))

	view, err := h.client.GetExamMarksheet(ctx, token, examID, scheduleID)
	if err != nil {
		if client.IsNotFound(err) {
			c.Status(fiber.StatusNotFound)
			return Render(c, errorPages.NotFound(lang, schoolName))
		}
		c.Status(examErrorStatus(err))
		props := marksheetProps(c, portal, lang, examID, domain.ExamMarksheetView{}, "", examErrorMessage(lang, err))
		return renderMarksheetPage(c, portal, lang, userName, schoolName, props)
	}

	toast := ""
	switch {
	case c.Query("saved") == "1":
		toast = i18n.T(lang, "teacher.exams.saved")
	case c.Query("published") == "1":
		toast = i18n.T(lang, "teacher.exams.published")
	}

	props := marksheetProps(c, portal, lang, examID, *view, toast, "")
	return renderMarksheetPage(c, portal, lang, userName, schoolName, props)
}

func (h *PageHandler) handleMarksheetSave(c *fiber.Ctx, portal marksheetPortal) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	examID := strings.TrimSpace(c.Params("id"))
	scheduleID := strings.TrimSpace(c.FormValue("schedule_id"))
	if scheduleID == "" {
		scheduleID = strings.TrimSpace(c.Query("schedule_id"))
	}

	view, err := h.client.GetExamMarksheet(ctx, token, examID, scheduleID)
	if err != nil {
		if client.IsNotFound(err) {
			c.Status(fiber.StatusNotFound)
			return Render(c, errorPages.NotFound(lang, schoolName))
		}
		c.Status(examErrorStatus(err))
		props := marksheetProps(c, portal, lang, examID, domain.ExamMarksheetView{}, "", examErrorMessage(lang, err))
		return renderMarksheetPage(c, portal, lang, userName, schoolName, props)
	}

	if !formtoken.Consume(userTokenKey(c), marksheetSaveForm, examID, c.FormValue("form_token")) {
		c.Status(fiber.StatusBadRequest)
		props := marksheetProps(c, portal, lang, examID, *view, "", i18n.T(lang, "teacher.exams.error.invalidForm"))
		return renderMarksheetPage(c, portal, lang, userName, schoolName, props)
	}

	entries, ok := parseMarksheetEntries(c, view)
	if !ok {
		c.Status(fiber.StatusBadRequest)
		props := marksheetProps(c, portal, lang, examID, *view, "", i18n.T(lang, "teacher.exams.error.validation"))
		return renderMarksheetPage(c, portal, lang, userName, schoolName, props)
	}

	targetScheduleID := view.SelectedScheduleID
	if targetScheduleID == "" {
		targetScheduleID = scheduleID
	}

	if err := h.client.SaveExamMarksheet(ctx, token, examID, domain.SaveMarksheetRequest{
		ExamScheduleID: targetScheduleID,
		Entries:        entries,
	}); err != nil {
		if client.IsNotFound(err) {
			c.Status(fiber.StatusNotFound)
			return Render(c, errorPages.NotFound(lang, schoolName))
		}
		c.Status(examErrorStatus(err))
		props := marksheetProps(c, portal, lang, examID, *view, "", examErrorMessage(lang, err))
		return renderMarksheetPage(c, portal, lang, userName, schoolName, props)
	}

	basePath := marksheetBasePath(portal, examID)
	redirectURL := basePath + "?saved=1"
	if targetScheduleID != "" {
		redirectURL += "&schedule_id=" + url.QueryEscape(targetScheduleID)
	}
	return c.Redirect(redirectURL, fiber.StatusSeeOther)
}

func (h *PageHandler) handleMarksheetPublish(c *fiber.Ctx, portal marksheetPortal) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	examID := strings.TrimSpace(c.Params("id"))

	if !formtoken.Consume(userTokenKey(c), marksheetPublishForm, examID, c.FormValue("form_token")) {
		view, _ := h.client.GetExamMarksheet(ctx, token, examID, "")
		var v domain.ExamMarksheetView
		if view != nil {
			v = *view
		}
		c.Status(fiber.StatusBadRequest)
		props := marksheetProps(c, portal, lang, examID, v, "", i18n.T(lang, "teacher.exams.error.invalidForm"))
		return renderMarksheetPage(c, portal, lang, userName, schoolName, props)
	}

	if _, err := h.client.PublishExam(ctx, token, examID); err != nil {
		if client.IsNotFound(err) {
			c.Status(fiber.StatusNotFound)
			return Render(c, errorPages.NotFound(lang, schoolName))
		}
		view, _ := h.client.GetExamMarksheet(ctx, token, examID, "")
		var v domain.ExamMarksheetView
		if view != nil {
			v = *view
		}
		c.Status(examErrorStatus(err))
		props := marksheetProps(c, portal, lang, examID, v, "", examErrorMessage(lang, err))
		return renderMarksheetPage(c, portal, lang, userName, schoolName, props)
	}

	return c.Redirect(marksheetBasePath(portal, examID)+"?published=1", fiber.StatusSeeOther)
}

func parseMarksheetEntries(c *fiber.Ctx, view *domain.ExamMarksheetView) ([]domain.MarksheetEntryRequest, bool) {
	maxMarks := 100.0
	for _, s := range view.Schedules {
		if s.ID == view.SelectedScheduleID || (view.SelectedScheduleID == "" && len(view.Schedules) > 0) {
			if s.MaxMarks > 0 {
				maxMarks = s.MaxMarks
			}
			break
		}
	}

	entries := make([]domain.MarksheetEntryRequest, 0, len(view.Pupils))
	for _, p := range view.Pupils {
		isAbsent := c.FormValue("absent_"+p.StudentID) == "1"
		rawMarks := strings.TrimSpace(c.FormValue("marks_" + p.StudentID))
		remarks := strings.TrimSpace(c.FormValue("remarks_" + p.StudentID))

		if !isAbsent && rawMarks == "" {
			continue
		}

		var marks float64
		if !isAbsent {
			val, err := strconv.ParseFloat(rawMarks, 64)
			if err != nil || val < 0 || val > maxMarks {
				return nil, false
			}
			marks = val
		}

		entries = append(entries, domain.MarksheetEntryRequest{
			StudentID:     p.StudentID,
			MarksObtained: marks,
			IsAbsent:      isAbsent,
			Remarks:       remarks,
		})
	}
	return entries, true
}

func marksheetBasePath(portal marksheetPortal, examID string) string {
	escaped := url.PathEscape(examID)
	if portal == marksheetPortalAdmin {
		return "/admin/exams/" + escaped + "/marks"
	}
	return "/teacher/exams/" + escaped
}

func marksheetProps(c *fiber.Ctx, portal marksheetPortal, lang string, examID string, view domain.ExamMarksheetView, toast string, errMsg string) marksheet.MarksheetProps {
	basePath := marksheetBasePath(portal, examID)
	backURL := "/teacher/exams"
	backLabel := i18n.T(lang, "teacher.exams.backToExams")
	if portal == marksheetPortalAdmin {
		backURL = "/admin/exams/" + url.PathEscape(examID)
		backLabel = i18n.T(lang, "teacher.exams.backToExamSetup")
	}
	userKey := userTokenKey(c)
	return marksheet.MarksheetProps{
		Lang:          lang,
		BasePath:      basePath,
		BackURL:       backURL,
		BackLabel:     backLabel,
		SaveAction:    basePath + "/save",
		PublishAction: basePath + "/publish",
		SaveToken:     formtoken.Issue(userKey, marksheetSaveForm, examID),
		PublishToken:  formtoken.Issue(userKey, marksheetPublishForm, examID),
		Toast:         toast,
		ErrorMsg:      errMsg,
		View:          view,
	}
}

func renderMarksheetPage(c *fiber.Ctx, portal marksheetPortal, lang string, userName string, schoolName string, props marksheet.MarksheetProps) error {
	if portal == marksheetPortalAdmin {
		page := layouts.AdminContext{Lang: lang, UserName: userName, SchoolName: schoolName, Currency: "USD"}
		return Render(c, admin.ExamMarks(page, props))
	}
	return Render(c, teacher.ExamMarks(lang, props, userName, schoolName))
}

func examErrorMessage(lang string, err error) string {
	switch {
	case client.IsForbidden(err):
		return i18n.T(lang, "teacher.exams.error.forbidden")
	case client.IsConflict(err):
		return i18n.T(lang, "teacher.exams.error.conflict")
	case client.IsValidationError(err):
		return i18n.T(lang, "teacher.exams.error.validation")
	default:
		return i18n.T(lang, "teacher.exams.error.server")
	}
}

func examErrorStatus(err error) int {
	switch {
	case client.IsForbidden(err):
		return http.StatusForbidden
	case client.IsConflict(err):
		return http.StatusConflict
	case client.IsValidationError(err):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}
