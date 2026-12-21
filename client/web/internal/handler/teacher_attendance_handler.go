package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/ui"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

const (
	attendanceSaveForm  = "attendance.save"
	attendanceModeDaily = "DAILY"
	attendanceModePrd   = "PERIOD"
)

// attendanceReasonKeys maps the API's refusal reasons to the page's own messages (en, km). A
// reason not listed shows the API's message.
var attendanceReasonKeys = map[string]string{
	"no_current_year":           "teacher.attendance.reason.noCurrentYear",
	"date_outside_terms":        "teacher.attendance.reason.dateOutsideTerms",
	"slot_other_term_or_year":   "teacher.attendance.reason.slotOtherTermOrYear",
	"period_undecided":          "teacher.attendance.reason.periodUndecided",
	"future_date":               "teacher.attendance.reason.futureDate",
	"older_than_window":         "teacher.attendance.reason.olderThanWindow",
	"outside_academic_year":     "teacher.attendance.reason.outsideAcademicYear",
	"no_current_academic_year":  "teacher.attendance.reason.noCurrentAcademicYear",
	"academic_year_unavailable": "teacher.scope.unavailable",
	"scope_unavailable":         "teacher.scope.unavailable",
	"out_of_scope":              "teacher.attendance.forbidden",
}

// attendanceStatuses are the statuses a saved form may carry: the page cycles present, absent and
// late; excused and half day are kept when an admin set them.
var attendanceStatuses = map[string]bool{"PRESENT": true, "ABSENT": true, "LATE": true, "EXCUSED": true, "HALF_DAY": true}

// attendanceSelection is the register the teacher picked.
type attendanceSelection struct {
	option    *domain.TeacherScopeClass
	date      string
	mode      string
	periodID  string
	subjectID string
}

// TeacherAttendance renders the attendance grid for one of the teacher's sections.
// @Summary      Teacher attendance grid
// @Description  Lists the teacher's own sections (one option per section), the date (default the school's today, only
// @Description  the allowed range), DAILY or PERIOD where allowed with that day's periods, and the section's register.
// @Description  A section that is not the teacher's answers the not-found page.
// @Tags         Teacher
// @Produce      text/html
// @Security     BearerAuth
// @Param        class_id   query string false "Class ID"
// @Param        section_id query string false "Section ID"
// @Param        target     query string false "class_id|section_id, from the picker"
// @Param        date       query string false "Date (YYYY-MM-DD)"
// @Param        mode       query string false "DAILY or PERIOD"
// @Param        period     query string false "period_id|subject_id, from the period picker"
// @Success      200 {string} string "HTML page"
// @Failure      404 {string} string "Section not the teacher's"
// @Router       /teacher/attendance [get]
func (h *PageHandler) TeacherAttendance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	props, notFound := h.loadAttendance(ctx, c, attendanceQuery{
		target:    c.Query("target"),
		classID:   c.Query("class_id"),
		sectionID: c.Query("section_id"),
		date:      strings.TrimSpace(c.Query("date")),
		mode:      c.Query("mode"),
		period:    c.Query("period"),
	}, nil)
	if notFound {
		return renderTeacherAttendanceNotFound(c, props.Lang, props.SchoolName)
	}
	return renderAttendance(c, props)
}

// TeacherSaveAttendance saves the register with one POST /api/v1/attendance/batch.
// @Summary      Save teacher attendance
// @Description  Saves every pupil's status of the register (no taker is sent; the backend takes it from the token),
// @Description  then shows the saved register. A refusal keeps the tapped statuses and shows why.
// @Tags         Teacher
// @Accept       x-www-form-urlencoded
// @Produce      text/html
// @Security     BearerAuth
// @Param        target     formData string true  "class_id|section_id"
// @Param        date       formData string true  "Date (YYYY-MM-DD)"
// @Param        mode       formData string true  "DAILY or PERIOD"
// @Param        period     formData string false "period_id|subject_id (PERIOD)"
// @Param        form_token formData string true  "One-time form token"
// @Success      200 {string} string "Updated grid HTML"
// @Failure      404 {string} string "Section not the teacher's"
// @Router       /teacher/attendance [post]
func (h *PageHandler) TeacherSaveAttendance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	posted := map[string]string{}
	for key, value := range c.Request().PostArgs().All() {
		if name := string(key); strings.HasPrefix(name, "status_") {
			posted[strings.TrimPrefix(name, "status_")] = strings.ToUpper(string(value))
		}
	}
	query := attendanceQuery{
		target: c.FormValue("target"),
		date:   strings.TrimSpace(c.FormValue("date")),
		mode:   c.FormValue("mode"),
		period: c.FormValue("period"),
	}
	props, notFound := h.loadAttendance(ctx, c, query, posted)
	if notFound {
		return renderTeacherAttendanceNotFound(c, props.Lang, props.SchoolName)
	}
	if !props.ShowGrid {
		// The register cannot be loaded (refused or unavailable): nothing to save; the page says why
		// and keeps the taps for the next grid of the register (a fixed date).
		props.PendingTaps = pendingTaps(props, posted)
		props.PendingRegister = postedRegister(query)
		return renderAttendance(c, props)
	}
	lang := props.Lang
	if !postedRegisterIsShown(props, query) {
		// The page fell back to another register than the one posted (a period, mode or date that is
		// not the teacher's any more): never save the taps there.
		props.Alert = teacher.AttendanceAlert{Tone: "danger", Message: i18n.T(lang, "teacher.attendance.forbidden")}
		return renderAttendance(c, props)
	}
	if !formtoken.Consume(userTokenKey(c), attendanceSaveForm, attendanceTokenResource(props), c.FormValue("form_token")) {
		props.Alert = teacher.AttendanceAlert{Tone: "danger", Message: i18n.T(lang, "teacher.attendance.formExpired")}
		return renderAttendance(c, props)
	}

	req := domain.AttendanceBatchRequest{
		ClassID: props.ClassID, SectionID: props.SectionID, Date: props.Date, AttendanceMode: props.Mode,
		PeriodID: props.PeriodID, SubjectID: props.SubjectID,
		Records: make([]domain.AttendanceBatchRecord, 0, len(props.Pupils)),
	}
	for _, pupil := range props.Pupils {
		req.Records = append(req.Records, domain.AttendanceBatchRecord{StudentID: pupil.StudentID, Status: pupil.Status})
	}
	token, _ := c.Locals("token").(string)
	if _, err := h.client.RecordAttendanceBatch(ctx, token, req); err != nil {
		if client.IsNotFound(err) {
			return renderTeacherAttendanceNotFound(c, lang, props.SchoolName)
		}
		log.Printf("[teacher attendance] save: %v", err)
		props.Alert = attendanceRefusalAlert(lang, err)
		props.SaveToken = formtoken.Issue(userTokenKey(c), attendanceSaveForm, attendanceTokenResource(props))
		return renderAttendance(c, props)
	}

	// Show the register as saved, from the server.
	fresh, notFound := h.loadAttendance(ctx, c, query, nil)
	if notFound {
		return renderTeacherAttendanceNotFound(c, lang, props.SchoolName)
	}
	fresh.Notice = i18n.T(lang, "teacher.attendance.saved")
	return renderAttendance(c, fresh)
}

// pendingTaps is the JSON of the posted statuses the page keeps when the posted register cannot be
// shown again; "" when there is no register (no section picked, or the page failed) or no valid tap.
func pendingTaps(props teacher.AttendanceProps, posted map[string]string) string {
	if props.ClassID == "" || props.Unavailable || props.Failed {
		return ""
	}
	kept := make(map[string]string, len(posted))
	for studentID, status := range posted {
		if attendanceStatuses[status] && studentID != "" {
			kept[studentID] = status
		}
	}
	if len(kept) == 0 {
		return ""
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return ""
	}
	return string(out)
}

// postedRegister names the register of a posted grid, from the form itself: the page may have fallen
// back to another period, and the taps must only go back on the register they were tapped on.
func postedRegister(q attendanceQuery) string {
	classID, sectionID, _ := strings.Cut(q.target, "|")
	periodID, subjectID, _ := strings.Cut(q.period, "|")
	return teacher.AttendanceRegister(classID, sectionID, strings.ToUpper(q.mode), periodID, subjectID)
}

// attendanceQuery is what the page was asked for, from the URL or the posted form.
type attendanceQuery struct {
	target    string // class_id|section_id
	classID   string
	sectionID string
	date      string
	mode      string
	period    string // period_id|subject_id
}

// loadAttendance builds the page: the teacher's sections, the chosen register and its pupils. posted
// statuses, when given, replace the loaded ones (a refused save keeps what was tapped). notFound means
// the URL names a section that is not the teacher's (AC2), or the backend answered 404.
func (h *PageHandler) loadAttendance(ctx context.Context, c *fiber.Ctx, q attendanceQuery, posted map[string]string) (teacher.AttendanceProps, bool) {
	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	props := teacher.AttendanceProps{Lang: lang, UserName: userName, SchoolName: schoolName, Mode: attendanceModeDaily}

	scope, err := h.client.GetMyTeacherScope(ctx, token)
	if err != nil {
		log.Printf("[teacher attendance] scope: %v", err)
		if attendanceUnavailable(err) {
			props.Unavailable = true
		} else {
			props.Failed = true
		}
		return props, false
	}
	if scope == nil || len(scope.Classes) == 0 {
		props.NoClasses = true
		return props, false
	}

	classID, sectionID, picked := q.classID, q.sectionID, q.classID != ""
	if q.target != "" {
		classID, sectionID, _ = strings.Cut(q.target, "|")
		picked = true
	}
	var sel attendanceSelection
	for i := range scope.Classes {
		option := &scope.Classes[i]
		if !option.CanTakeDaily && !option.CanTakePeriod {
			continue
		}
		props.Options = append(props.Options, teacher.AttendanceOption{
			Value: option.ClassID + "|" + option.SectionID,
			Label: classSectionLabel(option.ClassName, option.SectionName),
		})
		if sel.option == nil && (!picked || (option.ClassID == classID && option.SectionID == sectionID)) {
			sel.option = option
			props.Options[len(props.Options)-1].Selected = true
		}
	}
	if len(props.Options) == 0 {
		props.NoClasses = true
		return props, false
	}
	if sel.option == nil {
		// A section in the URL that is not the teacher's: the not-found page (AC2, ADR-004 §6).
		return props, true
	}
	props.ClassID, props.SectionID = sel.option.ClassID, sel.option.SectionID
	props.Title = props.Options[selectedIndex(props.Options)].Label

	// Mode: only those the teacher may take here (AC1).
	props.ShowModeSwitch = sel.option.CanTakeDaily && sel.option.CanTakePeriod
	sel.mode = strings.ToUpper(q.mode)
	switch {
	case sel.mode == attendanceModePrd && sel.option.CanTakePeriod, !sel.option.CanTakeDaily:
		sel.mode = attendanceModePrd
	default:
		sel.mode = attendanceModeDaily
	}
	props.Mode = sel.mode
	sel.date = q.date

	// The school's today and the caller's window come from the backend (school time zone). PERIOD needs
	// the date before it can list the day's lessons, so ask with no date first when none was picked.
	if sel.date == "" && sel.mode == attendanceModePrd {
		probe, err := h.client.GetAttendanceRoster(ctx, token, domain.AttendanceRosterQuery{
			ClassID: sel.option.ClassID, SectionID: sel.option.SectionID, Mode: attendanceModePrd, SubjectID: firstSubject(sel.option),
		})
		if err != nil {
			return h.attendanceLoadFailed(ctx, token, props, sel, err)
		}
		sel.date = probe.Date
		props.MinDate, props.MaxDate = probe.MinDate, probe.MaxDate
	}

	if sel.mode == attendanceModePrd {
		props.Date = sel.date
		schedule, err := h.client.GetMyTeacherSchedule(ctx, token, sel.date)
		if err != nil {
			log.Printf("[teacher attendance] schedule: %v", err)
			if attendanceUnavailable(err) {
				props.Unavailable = true
			} else {
				props.Failed = true
			}
			return props, false
		}
		periodID, subjectID, _ := strings.Cut(q.period, "|")
		props.Periods = attendancePeriodOptions(lang, sel.option, schedule)
		chosen := 0
		for i := range props.Periods {
			if props.Periods[i].Value == periodID+"|"+subjectID {
				chosen = i
			}
		}
		if len(props.Periods) > 0 {
			props.Periods[chosen].Selected = true
			sel.periodID, sel.subjectID = props.Periods[chosen].PeriodID, props.Periods[chosen].SubjectID
		}
		props.PeriodID, props.SubjectID = sel.periodID, sel.subjectID
		if len(props.Periods) == 0 {
			// The day's list is empty both when nothing is taught and when the timetable cannot place
			// the date (no current year, a date outside every term, a slot of another term): ask the
			// backend about the weekday's slot so those show their own reason, never "no lessons".
			if err := h.undecidedLessonReason(ctx, token, lang, sel); err != nil {
				return h.attendanceLoadFailed(ctx, token, props, sel, err)
			}
			props.NoLessons = true
			if props.MinDate == "" {
				h.fillWindow(ctx, token, &props, sel)
			}
			return props, false
		}
	}

	roster, err := h.client.GetAttendanceRoster(ctx, token, domain.AttendanceRosterQuery{
		ClassID: sel.option.ClassID, SectionID: sel.option.SectionID, Date: sel.date,
		Mode: sel.mode, PeriodID: sel.periodID, SubjectID: sel.subjectID,
	})
	if err != nil {
		return h.attendanceLoadFailed(ctx, token, props, sel, err)
	}
	props.Date, props.MinDate, props.MaxDate = roster.Date, roster.MinDate, roster.MaxDate
	props.AlreadySaved = roster.AlreadySaved
	props.ShowGrid = true
	props.Pupils = make([]teacher.AttendancePupil, 0, len(roster.Students))
	for _, st := range roster.Students {
		status := st.Status
		if value, ok := posted[st.StudentID]; ok && attendanceStatuses[value] {
			status = value
		}
		props.Pupils = append(props.Pupils, teacher.AttendancePupil{StudentID: st.StudentID, Name: st.DisplayName, Roll: st.RollNumber, Status: status})
	}
	props.SaveToken = formtoken.Issue(userTokenKey(c), attendanceSaveForm, attendanceTokenResource(props))
	return props, false
}

// attendanceLoadFailed explains a register that could not be loaded. A refusal of the date keeps the
// pickers usable with the caller's window; a 404 is the not-found page.
func (h *PageHandler) attendanceLoadFailed(ctx context.Context, token string, props teacher.AttendanceProps, sel attendanceSelection, err error) (teacher.AttendanceProps, bool) {
	if client.IsNotFound(err) {
		return props, true
	}
	log.Printf("[teacher attendance] roster: %v", err)
	props.Date = sel.date
	props.PeriodID, props.SubjectID = sel.periodID, sel.subjectID
	if status := apiStatus(err); status == http.StatusBadRequest || status == http.StatusForbidden || attendanceUnavailable(err) {
		props.Alert = attendanceRefusalAlert(props.Lang, err)
		if props.MinDate == "" {
			h.fillWindow(ctx, token, &props, sel)
		}
		return props, false
	}
	props.Failed = true
	return props, false
}

// fillWindow asks for today's register only to learn the caller's date window for the date picker.
func (h *PageHandler) fillWindow(ctx context.Context, token string, props *teacher.AttendanceProps, sel attendanceSelection) {
	probe, err := h.client.GetAttendanceRoster(ctx, token, domain.AttendanceRosterQuery{
		ClassID: sel.option.ClassID, SectionID: sel.option.SectionID, Mode: attendanceModeDaily,
	})
	if err != nil && sel.option.CanTakePeriod {
		probe, err = h.client.GetAttendanceRoster(ctx, token, domain.AttendanceRosterQuery{
			ClassID: sel.option.ClassID, SectionID: sel.option.SectionID, Mode: attendanceModePrd, SubjectID: firstSubject(sel.option),
		})
	}
	if err != nil {
		return
	}
	props.MinDate, props.MaxDate = probe.MinDate, probe.MaxDate
	if props.Date == "" {
		props.Date = probe.Date
	}
}

// attendanceRefusalAlert is the message of a refused or failed load or save: the page's own text for
// a known reason, else the API's message for a 4xx, else the generic or unavailable text (W5).
func attendanceRefusalAlert(lang string, err error) teacher.AttendanceAlert {
	status := apiStatus(err)
	tone := "warning"
	if status == http.StatusForbidden {
		tone = "danger"
	}
	if key, ok := attendanceReasonKeys[client.RefusalReason(err)]; ok {
		return teacher.AttendanceAlert{Tone: tone, Message: i18n.T(lang, key)}
	}
	switch {
	case status == http.StatusForbidden:
		return teacher.AttendanceAlert{Tone: "danger", Message: i18n.T(lang, "teacher.attendance.forbidden")}
	case attendanceUnavailable(err):
		return teacher.AttendanceAlert{Tone: "warning", Message: i18n.T(lang, "teacher.scope.unavailable")}
	}
	if message, ok := client.ValidationMessage(err); ok {
		return teacher.AttendanceAlert{Tone: "warning", Message: message}
	}
	return teacher.AttendanceAlert{Tone: "danger", Message: i18n.T(lang, "common.error.generic")}
}

// attendancePeriodOptions lists the day's lessons of the teacher in the section, for subjects they
// teach there, in time order ("08:00-08:50 · Mathematics").
func attendancePeriodOptions(lang string, option *domain.TeacherScopeClass, schedule *domain.TeacherSchedule) []teacher.AttendancePeriodOption {
	if schedule == nil {
		return nil
	}
	subjects := map[string]string{}
	for _, sub := range option.Subjects {
		subjects[sub.SubjectID] = ui.SubjectNameIn(lang, sub.Name, sub.NameKm)
	}
	slots := make([]domain.TimetableSlot, 0, len(schedule.Slots))
	for _, slot := range schedule.Slots {
		if slot.ClassID != option.ClassID || (slot.SectionID != "" && slot.SectionID != option.SectionID) {
			continue
		}
		if _, ok := subjects[slot.SubjectID]; !ok {
			continue
		}
		slots = append(slots, slot)
	}
	sort.SliceStable(slots, func(i int, j int) bool {
		if slots[i].StartTime != slots[j].StartTime {
			return slots[i].StartTime < slots[j].StartTime
		}
		return slots[i].PeriodNumber < slots[j].PeriodNumber
	})
	out := make([]teacher.AttendancePeriodOption, 0, len(slots))
	seen := map[string]bool{}
	for _, slot := range slots {
		value := slot.PeriodID + "|" + slot.SubjectID
		if seen[value] {
			continue
		}
		seen[value] = true
		label := subjects[slot.SubjectID]
		if slot.StartTime != "" {
			label = slot.StartTime + "-" + slot.EndTime + " · " + label
		} else if slot.PeriodName != "" {
			label = slot.PeriodName + " · " + label
		}
		out = append(out, teacher.AttendancePeriodOption{Value: value, PeriodID: slot.PeriodID, SubjectID: slot.SubjectID, Label: label})
	}
	return out
}

func firstSubject(option *domain.TeacherScopeClass) string {
	if len(option.Subjects) == 0 {
		return ""
	}
	return option.Subjects[0].SubjectID
}

func selectedIndex(options []teacher.AttendanceOption) int {
	for i, option := range options {
		if option.Selected {
			return i
		}
	}
	return 0
}

// attendanceTokenResource ties a save token to one register.
func attendanceTokenResource(props teacher.AttendanceProps) string {
	return strings.Join([]string{props.ClassID, props.SectionID, props.Date, props.Mode, props.PeriodID}, "|")
}

// attendanceUnavailable reports a service that could not answer: the fail-closed 503, the gateway's
// 502 or 504 for a service it cannot reach (academic-service down), or no answer from the gateway at
// all. The page says "try again" for each, never the generic error.
func attendanceUnavailable(err error) bool {
	switch apiStatus(err) {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	case 0:
		var transport *url.Error
		return errors.As(err, &transport)
	default:
		return false
	}
}

// apiStatus is the gateway's status of err, 0 when it is not an API answer.
func apiStatus(err error) int {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status
	}
	return 0
}

func renderAttendance(c *fiber.Ctx, props teacher.AttendanceProps) error {
	if c.Get("HX-Request") == "true" {
		return Render(c, teacher.AttendanceContent(props))
	}
	return Render(c, teacher.Attendance(props))
}

func renderTeacherAttendanceNotFound(c *fiber.Ctx, lang string, schoolName string) error {
	c.Status(fiber.StatusNotFound)
	return Render(c, errorPages.NotFound(lang, schoolName))
}

// undecidedLessonReason returns the backend's refusal when the section has a lesson of the teacher on
// sel.date's weekday that the timetable cannot place on that date (client.RefusalReason one of the
// period reasons), else nil.
func (h *PageHandler) undecidedLessonReason(ctx context.Context, token string, lang string, sel attendanceSelection) error {
	day, err := time.Parse("2006-01-02", sel.date)
	if err != nil {
		return nil
	}
	weekly, err := h.client.GetMyTeacherSchedule(ctx, token, "")
	if err != nil || weekly == nil {
		return nil
	}
	weekday := strings.ToUpper(day.Weekday().String())
	sameDay := &domain.TeacherSchedule{}
	for _, slot := range weekly.Slots {
		if d := strings.ToUpper(slot.DayOfWeek); d == weekday || d == "ALL" {
			sameDay.Slots = append(sameDay.Slots, slot)
		}
	}
	lessons := attendancePeriodOptions(lang, sel.option, sameDay)
	if len(lessons) == 0 {
		return nil
	}
	_, err = h.client.GetAttendanceRoster(ctx, token, domain.AttendanceRosterQuery{
		ClassID: sel.option.ClassID, SectionID: sel.option.SectionID, Date: sel.date,
		Mode: attendanceModePrd, PeriodID: lessons[0].PeriodID, SubjectID: lessons[0].SubjectID,
	})
	switch client.RefusalReason(err) {
	case "no_current_year", "date_outside_terms", "slot_other_term_or_year", "period_undecided":
		return err
	}
	return nil
}

// postedRegisterIsShown reports whether the register the page loaded is exactly the posted one: same
// mode, date and, for PERIOD, period and subject.
func postedRegisterIsShown(props teacher.AttendanceProps, q attendanceQuery) bool {
	if strings.ToUpper(q.mode) != props.Mode || q.date != props.Date {
		return false
	}
	return props.Mode != attendanceModePrd || q.period == props.PeriodID+"|"+props.SubjectID
}
