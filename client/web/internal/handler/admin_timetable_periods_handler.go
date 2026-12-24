package handler

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// Bell schedule page of the school admin (INC5-01): list, create, edit and delete of the school's
// timetable periods over the academic service's /academic/timetable/periods routes. The page checks
// only that fields parse; the time order, overlap and "period with lessons" rules are the backend's,
// and a refusal shows its message, mapped to an en/km key, at the top of the dialog.

const (
	periodCreateForm = "timetable.period"
	periodEditForm   = "timetable.period.edit"
	periodDeleteForm = "timetable.period.delete"

	timetablePeriodsPath = "/admin/timetable/periods"

	// maxPeriodNumber is the highest period number the form accepts.
	maxPeriodNumber = 99
)

// periodNotices are the success messages a redirect may ask the page to show.
var periodNotices = map[string]string{
	"created": "admin.timetable.periods.created",
	"saved":   "admin.timetable.periods.saved",
	"deleted": "admin.timetable.periods.deleted",
}

// AdminTimetablePeriods renders the bell schedule page.
// @Summary      Bell schedule
// @Description  Lists the school's timetable periods (number, name, start and end time, type, day) with New, Edit and Delete
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        notice query string false "created, saved or deleted: the success message to show"
// @Success      200 {string} string "Bell schedule page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/periods [get]
func (h *PageHandler) AdminTimetablePeriods(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	userKey := userTokenKey(c)
	var data admin.TimetablePeriodsData
	if key, ok := periodNotices[c.Query("notice")]; ok {
		data.Toast = i18n.T(req.page.Lang, key)
	}

	periods, err := h.client.ListTimetablePeriods(ctx, req.token)
	if err != nil {
		logIfFailed("timetable periods", err)
		data.LoadError = true
		return Render(c, admin.TimetablePeriods(req.page, data))
	}
	for _, period := range periods {
		data.Rows = append(data.Rows, admin.TimetablePeriodRow{
			Period:      period,
			EditToken:   formtoken.Issue(userKey, periodEditForm, period.ID),
			DeleteToken: formtoken.Issue(userKey, periodDeleteForm, period.ID),
		})
	}
	data.NewToken = formtoken.Issue(userKey, periodCreateForm, "")
	return Render(c, admin.TimetablePeriods(req.page, data))
}

// AdminCreateTimetablePeriod adds a period to the bell schedule.
// @Summary      Create timetable period
// @Description  Adds a period (number, name, start and end time, type, day); the backend refuses an end before the start and times that overlap another period
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        period_number formData int    true "Period number (1-99)"
// @Param        name          formData string true "Period name"
// @Param        start_time    formData string true "Start time (HH:MM)"
// @Param        end_time      formData string true "End time (HH:MM)"
// @Param        type          formData string true "LESSON, BREAK or ASSEMBLY"
// @Param        day_of_week   formData string true "ALL or a day (MONDAY ... SUNDAY)"
// @Param        form_token    formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/periods [post]
func (h *PageHandler) AdminCreateTimetablePeriod(c *fiber.Ctx) error {
	return h.periodWrite(c, periodCreateForm, "", timetablePeriodsPath+"?notice=created",
		func(ctx context.Context, token string, lang string) string {
			req, invalid := parsePeriodForm(c, lang)
			if invalid != "" {
				return invalid
			}
			if err := h.client.CreateTimetablePeriod(ctx, token, req); err != nil {
				return periodSaveError(lang, "create timetable period", err)
			}
			return ""
		})
}

// AdminUpdateTimetablePeriod changes a period of the bell schedule.
// @Summary      Update timetable period
// @Description  Changes a period's number, name, times, type and day; lessons booked in it move with it, and the backend refuses new times that clash with another period or a booking
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id            path     string true "Period ID"
// @Param        period_number formData int    true "Period number (1-99)"
// @Param        name          formData string true "Period name"
// @Param        start_time    formData string true "Start time (HH:MM)"
// @Param        end_time      formData string true "End time (HH:MM)"
// @Param        type          formData string true "LESSON, BREAK or ASSEMBLY"
// @Param        day_of_week   formData string true "ALL or a day (MONDAY ... SUNDAY)"
// @Param        form_token    formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/periods/{id} [post]
func (h *PageHandler) AdminUpdateTimetablePeriod(c *fiber.Ctx) error {
	periodID := strings.Clone(c.Params("id"))
	return h.periodWrite(c, periodEditForm, periodID, timetablePeriodsPath+"?notice=saved",
		func(ctx context.Context, token string, lang string) string {
			req, invalid := parsePeriodForm(c, lang)
			if invalid != "" {
				return invalid
			}
			if err := h.client.UpdateTimetablePeriod(ctx, token, periodID, req); err != nil {
				return periodSaveError(lang, "update timetable period", err)
			}
			return ""
		})
}

// AdminDeleteTimetablePeriod deletes a period of the bell schedule.
// @Summary      Delete timetable period
// @Description  Deletes a period after a confirm; the backend refuses a period that lessons are booked in, and its message shows in the dialog
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Period ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/periods/{id}/delete [post]
func (h *PageHandler) AdminDeleteTimetablePeriod(c *fiber.Ctx) error {
	periodID := strings.Clone(c.Params("id"))
	return h.periodWrite(c, periodDeleteForm, periodID, timetablePeriodsPath+"?notice=deleted",
		func(ctx context.Context, token string, lang string) string {
			if err := h.client.DeleteTimetablePeriod(ctx, token, periodID); err != nil {
				return periodSaveError(lang, "delete timetable period", err)
			}
			return ""
		})
}

// periodWrite runs one write of the page: the form's one-time token is consumed first, a failure
// message fills the form's error slot (values kept) with a fresh token, and success reloads the page.
func (h *PageHandler) periodWrite(c *fiber.Ctx, form string, resourceID string, successPath string, save func(ctx context.Context, token string, lang string) string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := h.academicLang(ctx, c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)

	var failure string
	if formtoken.Consume(userKey, form, resourceID, c.FormValue("form_token")) {
		failure = save(ctx, token, lang)
	} else {
		failure = i18n.T(lang, "admin.timetable.periods.formExpired")
	}
	if failure != "" {
		return Render(c, admin.AcademicFormError(failure, formtoken.Issue(userKey, form, resourceID)))
	}
	return redirectAfterSave(c, successPath)
}

// periodMessages maps the academic service's fixed period refusals (pkg/apperr) to en/km keys.
var periodMessages = map[string]string{
	"period end time must be after start time": "admin.timetable.periods.error.timeOrder",
	"period name is required":                  "admin.timetable.periods.invalid.name",
	"invalid period type":                      "admin.timetable.periods.invalid.type",
	"invalid day of week specified":            "admin.timetable.periods.invalid.day",
	"timetable period not found":               "admin.timetable.periods.error.notFound",
}

// periodConflicts maps the refusals of an edit whose new times clash with a booking of the period.
// The backend adds the clash's detail after ": "; the page shows its own sentence.
var periodConflicts = map[string]string{
	"teacher is already assigned to another class in this period":     "admin.timetable.periods.error.teacherConflict",
	"room is already occupied by another class in this period":        "admin.timetable.periods.error.roomConflict",
	"class or section already has a scheduled subject in this period": "admin.timetable.periods.error.classConflict",
}

// Refusals that carry a value after ": ": the other period's name, and the count of booked lessons
// ("1 lesson", "3 lessons").
const (
	periodOverlapPrefix = "period times overlap another period: "
	periodInUsePrefix   = "period has lessons in the timetable: "
)

// periodSaveError is the message of a failed write: the en/km text of a known refusal, the backend's
// own message for another refusal (apperr), and the generic message otherwise.
func periodSaveError(lang string, action string, err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Status >= http.StatusBadRequest && apiErr.Status < http.StatusInternalServerError {
		message := apiErr.Message
		if key, ok := periodMessages[message]; ok {
			return i18n.T(lang, key)
		}
		if name, ok := strings.CutPrefix(message, periodOverlapPrefix); ok {
			return strings.ReplaceAll(i18n.T(lang, "admin.timetable.periods.error.overlap"), "{name}", name)
		}
		if count, ok := strings.CutPrefix(message, periodInUsePrefix); ok {
			count, _, _ = strings.Cut(count, " ")
			return strings.ReplaceAll(i18n.T(lang, "admin.timetable.periods.error.inUse"), "{count}", count)
		}
		base, _, _ := strings.Cut(message, ": ")
		if key, ok := periodConflicts[base]; ok {
			return i18n.T(lang, key)
		}
	}
	return examSaveError(lang, action, err)
}

// parsePeriodForm reads a period form, or returns the localized message of the first unreadable
// field. The order of the times, and any overlap, are left to the backend.
func parsePeriodForm(c *fiber.Ctx, lang string) (domain.TimetablePeriodRequest, string) {
	var req domain.TimetablePeriodRequest
	number, err := strconv.Atoi(strings.TrimSpace(c.FormValue("period_number")))
	if err != nil || number < 1 || number > maxPeriodNumber {
		return req, i18n.T(lang, "admin.timetable.periods.invalid.number")
	}
	name := strings.TrimSpace(c.FormValue("name"))
	if name == "" || utf8.RuneCountInString(name) > domain.TimetablePeriodNameMaxLength {
		return req, i18n.T(lang, "admin.timetable.periods.invalid.name")
	}
	start, startOK := parseClock(c.FormValue("start_time"))
	end, endOK := parseClock(c.FormValue("end_time"))
	if !startOK || !endOK {
		return req, i18n.T(lang, "admin.timetable.periods.invalid.times")
	}
	periodType := strings.ToUpper(strings.TrimSpace(c.FormValue("type")))
	if !slices.Contains(domain.PeriodTypes, periodType) {
		return req, i18n.T(lang, "admin.timetable.periods.invalid.type")
	}
	day := strings.ToUpper(strings.TrimSpace(c.FormValue("day_of_week")))
	if !slices.Contains(domain.PeriodDays, day) {
		return req, i18n.T(lang, "admin.timetable.periods.invalid.day")
	}
	return domain.TimetablePeriodRequest{
		Name: name, PeriodNumber: number, StartTime: start, EndTime: end, Type: periodType, DayOfWeek: day,
	}, ""
}

// parseClock reads a time input's value ("08:00", or "08:00:00" when the browser sends seconds) as
// HH:MM.
func parseClock(value string) (string, bool) {
	value = strings.TrimSpace(value)
	for _, layout := range []string{"15:04", "15:04:05"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.Format("15:04"), true
		}
	}
	return "", false
}
