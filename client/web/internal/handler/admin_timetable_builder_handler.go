package handler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// Timetable builder of the school admin: the week grid of a class (or section) in a year and term over
// the academic service's /timetable/grid, and lesson bookings over /timetable/slots. A changed lesson
// is booked with replaces_slot_id, so the backend swaps it in one step and a refusal keeps the old
// one. The teacher picker offers only teachers mapped to the class and subject (owner decision Q8 (b));
// the page checks that again on save, and every other rule (double bookings, an archived subject) is
// the backend's, shown in the cell's dialog.

const (
	slotSaveForm   = "timetable.slot"
	slotDeleteForm = "timetable.slot.delete"
)

// timetableNotices are the success messages a redirect may ask the page to show.
var timetableNotices = map[string]string{
	"saved":   "admin.timetable.builder.saved",
	"deleted": "admin.timetable.builder.deleted",
}

// AdminTimetableBuilder renders the timetable builder.
// @Summary      Timetable builder
// @Description  Shows the week grid (periods by days) of a class or section in an academic year and term, each lesson cell opening its form. The current year and term are chosen when the page opens without a year.
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        year_id    query string false "Academic year; the current year when absent"
// @Param        term_id    query string false "Term of the year; empty for the whole year, the current term when absent"
// @Param        class_id   query string false "Class whose grid to show"
// @Param        section_id query string false "Section of the class; empty for the whole class"
// @Param        day        query string false "The day shown on a narrow screen (MONDAY to SATURDAY)"
// @Param        notice     query string false "saved or deleted: the success message to show"
// @Success      200 {string} string "Timetable builder page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/builder [get]
func (h *PageHandler) AdminTimetableBuilder(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	data := admin.TimetableBuilderData{Day: timetableDay(c.Query("day"))}
	if key, ok := timetableNotices[c.Query("notice")]; ok {
		data.Toast = i18n.T(req.page.Lang, key)
	}
	if err := h.loadTimetablePickers(ctx, c, req.token, &data); err != nil {
		logIfFailed("timetable builder pickers", err)
		data.LoadError = true
		return Render(c, admin.TimetableBuilder(req.page, data))
	}
	if data.Filter.ClassID == "" {
		return Render(c, admin.TimetableBuilder(req.page, data))
	}
	grid, err := h.client.GetTimetableGrid(ctx, req.token, data.Filter)
	if err != nil {
		logIfFailed("timetable grid", err)
		data.LoadError = true
		return Render(c, admin.TimetableBuilder(req.page, data))
	}
	teachers, err := h.client.ListTeachers(ctx, req.token)
	logIfFailed("timetable teachers", err)
	data.TeacherNames = make(map[string]string, len(teachers))
	for _, teacher := range teachers {
		data.TeacherNames[teacher.ID] = teacher.FullName()
	}
	data.ClassName = gridClassName(grid)
	data.Rows = admin.TimetableGridRows(grid)
	return Render(c, admin.TimetableBuilder(req.page, data))
}

// loadTimetablePickers reads the years, the chosen year's terms, the classes and the sections, and
// keeps only a filter they hold: an unknown year falls back to the current one, and a term, class or
// section the school does not have is dropped.
func (h *PageHandler) loadTimetablePickers(ctx context.Context, c *fiber.Ctx, token string, data *admin.TimetableBuilderData) error {
	var err error
	if data.Years, err = h.client.ListAcademicYears(ctx, token); err != nil {
		return err
	}
	if data.Classes, err = h.client.ListClasses(ctx, token); err != nil {
		return err
	}
	if data.Sections, err = h.client.ListSections(ctx, token); err != nil {
		return err
	}
	filter := domain.TimetableGridFilter{YearID: strings.TrimSpace(c.Query("year_id"))}
	if !slices.ContainsFunc(data.Years, func(y domain.AcademicYear) bool { return y.ID == filter.YearID }) {
		filter.YearID = ""
		for _, year := range data.Years {
			if year.IsCurrent || filter.YearID == "" {
				filter.YearID = year.ID
			}
		}
	}
	if filter.YearID != "" {
		if data.Terms, err = h.client.ListAcademicTerms(ctx, token, filter.YearID); err != nil {
			return err
		}
	}
	if c.Request().URI().QueryArgs().Has("term_id") {
		filter.TermID = strings.TrimSpace(c.Query("term_id"))
		if !slices.ContainsFunc(data.Terms, func(t domain.AcademicTerm) bool { return t.ID == filter.TermID }) {
			filter.TermID = ""
		}
	} else {
		for _, term := range data.Terms {
			if term.IsCurrent {
				filter.TermID = term.ID
			}
		}
	}
	filter.ClassID = strings.TrimSpace(c.Query("class_id"))
	if !slices.ContainsFunc(data.Classes, func(class domain.GradeClass) bool { return class.ID == filter.ClassID }) {
		filter.ClassID = ""
	}
	filter.SectionID = strings.TrimSpace(c.Query("section_id"))
	if filter.ClassID == "" || !slices.ContainsFunc(data.Sections, func(s domain.Section) bool { return s.ID == filter.SectionID && s.ClassID == filter.ClassID }) {
		filter.SectionID = ""
	}
	data.Filter = filter
	return nil
}

// AdminTimetableCell renders the form of one grid cell for the cell dialog.
// @Summary      Timetable cell form
// @Description  The form of one cell of the grid: the lesson booked there (subject, mapped teacher, room) or an empty one, with Remove for a booked lesson. A lesson no longer in the grid shows a reload message.
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        year_id    query string true  "Academic year"
// @Param        term_id    query string false "Term; empty for the whole year"
// @Param        class_id   query string true  "Class"
// @Param        section_id query string false "Section; empty for the whole class"
// @Param        day        query string true  "Day (MONDAY to SATURDAY)"
// @Param        period_id  query string true  "Period"
// @Param        slot_id    query string false "The lesson booked in the cell"
// @Success      200 {string} string "Cell form"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/builder/cell [get]
func (h *PageHandler) AdminTimetableCell(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := h.academicLang(ctx, c)
	token, _ := c.Locals("token").(string)
	filter, day, periodID, slotID := cellQuery(c)
	data, failure := h.loadTimetableCell(ctx, token, lang, filter, day, periodID, slotID)
	if failure != "" {
		return Render(c, admin.TimetableCellForm(lang, admin.TimetableCellData{Error: failure}))
	}
	userKey := userTokenKey(c)
	if data.Slot != nil {
		data.DeleteToken = formtoken.Issue(userKey, slotDeleteForm, data.Slot.ID)
		data.SaveToken = formtoken.Issue(userKey, slotSaveForm, data.Slot.ID)
	} else {
		data.SaveToken = formtoken.Issue(userKey, slotSaveForm, "")
	}
	return Render(c, admin.TimetableCellForm(lang, data))
}

// AdminTimetableTeachers renders a cell's teacher picker for the chosen subject.
// @Summary      Timetable teacher picker
// @Description  The teachers mapped to the class (and section) and subject, or "map a teacher first" with a link to the teacher mapping page when there are none.
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        class_id   query string true  "Class"
// @Param        section_id query string false "The lesson's section; empty for the whole class"
// @Param        subject_id query string true  "Subject"
// @Param        teacher_id query string false "The teacher to keep chosen"
// @Success      200 {string} string "Teacher picker"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/builder/teachers [get]
func (h *PageHandler) AdminTimetableTeachers(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := h.academicLang(ctx, c)
	token, _ := c.Locals("token").(string)
	data := admin.TimetableCellData{
		Filter:    domain.TimetableGridFilter{ClassID: strings.TrimSpace(c.Query("class_id"))},
		SectionID: strings.TrimSpace(c.Query("section_id")),
		SubjectID: strings.TrimSpace(c.Query("subject_id")),
		TeacherID: strings.TrimSpace(c.Query("teacher_id")),
	}
	if data.Filter.ClassID != "" && data.SubjectID != "" {
		teachers, err := h.mappedTeachers(ctx, token, data.Filter.ClassID, data.SectionID, data.SubjectID)
		if err != nil {
			logIfFailed("timetable mapped teachers", err)
			return Render(c, admin.FormError(i18n.T(lang, "admin.saveFailed")))
		}
		data.Teachers = teachers
	}
	return Render(c, admin.TimetableTeacherField(lang, data))
}

// AdminSaveTimetableSlot books a lesson in a cell, or changes the cell's lesson.
// @Summary      Save timetable lesson
// @Description  Books a lesson (subject, mapped teacher, room) in a period of a day. With replaces_slot_id the old lesson is replaced in one step, so a refusal keeps it. A teacher not mapped to the class and subject is refused before the backend; a double booking shows the backend's message.
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        year_id          formData string true  "Academic year"
// @Param        term_id          formData string false "Term; empty for the whole year"
// @Param        class_id         formData string true  "Class"
// @Param        section_id       formData string false "The lesson's section; empty for the whole class"
// @Param        grid_section_id  formData string false "The grid's section, to reload the same grid"
// @Param        day              formData string true  "Day (MONDAY to SATURDAY)"
// @Param        period_id        formData string true  "Period"
// @Param        subject_id       formData string true  "Subject"
// @Param        teacher_id       formData string true  "A teacher mapped to the class and subject"
// @Param        room_number      formData string false "Room"
// @Param        replaces_slot_id formData string false "The lesson this one replaces"
// @Param        form_token       formData string true  "One-time form token"
// @Success      200 {string} string "HX-Redirect to the grid, or the form error"
// @Success      303 {string} string "Redirect to the grid"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/builder/slots [post]
func (h *PageHandler) AdminSaveTimetableSlot(c *fiber.Ctx) error {
	replaces := strings.TrimSpace(c.FormValue("replaces_slot_id"))
	return h.slotWrite(c, slotSaveForm, replaces, "saved", func(ctx context.Context, token string, lang string) string {
		req, invalid := parseSlotForm(c, lang)
		if invalid != "" {
			return invalid
		}
		teachers, err := h.mappedTeachers(ctx, token, req.ClassID, req.SectionID, req.SubjectID)
		if err != nil {
			return slotSaveError(lang, "timetable mapped teachers", err)
		}
		if !slices.ContainsFunc(teachers, func(t domain.StaffMember) bool { return t.ID == req.TeacherID }) {
			return i18n.T(lang, "admin.timetable.builder.error.notMapped")
		}
		if err := h.client.AssignTimetableSlot(ctx, token, req); err != nil {
			return slotSaveError(lang, "assign timetable slot", err)
		}
		return ""
	})
}

// AdminDeleteTimetableSlot removes a cell's lesson.
// @Summary      Remove timetable lesson
// @Description  Removes a lesson from the grid. Its teacher keeps the class only while another lesson, mapping or section grants it.
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Lesson (slot) ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the grid, or the form error"
// @Success      303 {string} string "Redirect to the grid"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/builder/slots/{id}/delete [post]
func (h *PageHandler) AdminDeleteTimetableSlot(c *fiber.Ctx) error {
	slotID := strings.Clone(c.Params("id"))
	return h.slotWrite(c, slotDeleteForm, slotID, "deleted", func(ctx context.Context, token string, lang string) string {
		if err := h.client.DeleteTimetableSlot(ctx, token, slotID); err != nil {
			return slotSaveError(lang, "delete timetable slot", err)
		}
		return ""
	})
}

// slotWrite runs one write of a cell: the form's one-time token is consumed first, a failure message
// fills the form's error slot (choices kept) with a fresh token, and success reloads the same grid.
func (h *PageHandler) slotWrite(c *fiber.Ctx, form string, resourceID string, notice string, save func(ctx context.Context, token string, lang string) string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := h.academicLang(ctx, c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)

	var failure string
	if formtoken.Consume(userKey, form, resourceID, c.FormValue("form_token")) {
		failure = save(ctx, token, lang)
	} else {
		failure = i18n.T(lang, "admin.timetable.builder.formExpired")
	}
	if failure != "" {
		return Render(c, admin.AcademicFormError(failure, formtoken.Issue(userKey, form, resourceID)))
	}
	grid := domain.TimetableGridFilter{
		YearID:    strings.TrimSpace(c.FormValue("year_id")),
		TermID:    strings.TrimSpace(c.FormValue("term_id")),
		ClassID:   strings.TrimSpace(c.FormValue("class_id")),
		SectionID: strings.TrimSpace(c.FormValue("grid_section_id")),
	}
	return redirectAfterSave(c, admin.TimetableBuilderURL(grid, timetableDay(c.FormValue("day")), notice))
}

// cellQuery reads a cell's grid, day, period and lesson from the query.
func cellQuery(c *fiber.Ctx) (filter domain.TimetableGridFilter, day string, periodID string, slotID string) {
	filter = domain.TimetableGridFilter{
		YearID:    strings.TrimSpace(c.Query("year_id")),
		TermID:    strings.TrimSpace(c.Query("term_id")),
		ClassID:   strings.TrimSpace(c.Query("class_id")),
		SectionID: strings.TrimSpace(c.Query("section_id")),
	}
	return filter, strings.ToUpper(strings.TrimSpace(c.Query("day"))), strings.TrimSpace(c.Query("period_id")), strings.TrimSpace(c.Query("slot_id"))
}

// loadTimetableCell reads the cell's grid again, so the period and the lesson are the backend's and
// not the request's, then the subjects and the teachers mapped to the lesson's subject. A cell the
// grid no longer holds returns a message to reload.
func (h *PageHandler) loadTimetableCell(ctx context.Context, token string, lang string, filter domain.TimetableGridFilter, day string, periodID string, slotID string) (admin.TimetableCellData, string) {
	data := admin.TimetableCellData{Filter: filter, SectionID: filter.SectionID, Day: day}
	if filter.ClassID == "" || filter.YearID == "" || !slices.Contains(domain.TimetableGridDays, day) || periodID == "" {
		return data, i18n.T(lang, "admin.timetable.builder.error.stale")
	}
	grid, err := h.client.GetTimetableGrid(ctx, token, filter)
	if err != nil {
		logIfFailed("timetable cell grid", err)
		return data, i18n.T(lang, "admin.saveFailed")
	}
	data.ClassName = gridClassName(grid)
	found := false
	for _, period := range grid.Periods {
		if period.ID == periodID {
			data.Period, found = period, true
		}
	}
	if !found {
		return data, i18n.T(lang, "admin.timetable.builder.error.stale")
	}
	if slotID != "" {
		for i := range grid.Schedule[day] {
			if slot := grid.Schedule[day][i]; slot.ID == slotID && slot.PeriodID == periodID {
				data.Slot = &slot
			}
		}
		if data.Slot == nil {
			return data, i18n.T(lang, "admin.timetable.builder.error.stale")
		}
		data.SectionID, data.SubjectID, data.TeacherID, data.Room = data.Slot.SectionID, data.Slot.SubjectID, data.Slot.TeacherID, data.Slot.RoomNumber
	}
	if data.Subjects, err = h.client.ListSubjects(ctx, token); err != nil {
		logIfFailed("timetable cell subjects", err)
		return data, i18n.T(lang, "admin.saveFailed")
	}
	if data.SubjectID != "" {
		if data.Teachers, err = h.mappedTeachers(ctx, token, filter.ClassID, data.SectionID, data.SubjectID); err != nil {
			logIfFailed("timetable cell teachers", err)
			return data, i18n.T(lang, "admin.saveFailed")
		}
	}
	return data, ""
}

// mappedTeachers are the active teachers mapped to the class (and section) and subject.
func (h *PageHandler) mappedTeachers(ctx context.Context, token string, classID string, sectionID string, subjectID string) ([]domain.StaffMember, error) {
	mappings, err := h.client.ListClassSubjectMappings(ctx, token, domain.ClassSubjectMappingFilter{ClassID: classID, SectionID: sectionID})
	if err != nil {
		return nil, err
	}
	teachers, err := h.client.ListTeachers(ctx, token)
	if err != nil {
		return nil, err
	}
	return admin.MappedTeachers(mappings, classID, sectionID, subjectID, teachers), nil
}

// parseSlotForm reads a cell's form, or returns the localized message of the first empty field.
func parseSlotForm(c *fiber.Ctx, lang string) (domain.TimetableSlotRequest, string) {
	req := domain.TimetableSlotRequest{
		AcademicYearID: strings.TrimSpace(c.FormValue("year_id")),
		AcademicTermID: strings.TrimSpace(c.FormValue("term_id")),
		ClassID:        strings.TrimSpace(c.FormValue("class_id")),
		SectionID:      strings.TrimSpace(c.FormValue("section_id")),
		SubjectID:      strings.TrimSpace(c.FormValue("subject_id")),
		TeacherID:      strings.TrimSpace(c.FormValue("teacher_id")),
		PeriodID:       strings.TrimSpace(c.FormValue("period_id")),
		DayOfWeek:      strings.ToUpper(strings.TrimSpace(c.FormValue("day"))),
		RoomNumber:     strings.TrimSpace(c.FormValue("room_number")),
		ReplacesSlotID: strings.TrimSpace(c.FormValue("replaces_slot_id")),
	}
	switch {
	case req.AcademicYearID == "" || req.ClassID == "" || req.PeriodID == "" || !slices.Contains(domain.TimetableGridDays, req.DayOfWeek):
		return req, i18n.T(lang, "admin.timetable.builder.error.stale")
	case req.SubjectID == "":
		return req, i18n.T(lang, "admin.timetable.builder.invalid.subject")
	case req.TeacherID == "":
		return req, i18n.T(lang, "admin.timetable.builder.invalid.teacher")
	}
	return req, ""
}

// slotMessages maps the academic service's fixed lesson refusals (pkg/apperr) to en/km keys. A double
// booking keeps the backend's message after the key's text, since it names what clashes.
var slotMessages = map[string]string{
	"timetable slot not found": "admin.timetable.builder.error.stale",
	"subject is archived":      "admin.timetable.builder.error.subjectArchived",
	"staff member not found":   "admin.timetable.builder.error.notMapped",
	"teacher is already assigned to another class in this period":     "admin.timetable.builder.error.conflict",
	"room is already occupied by another class in this period":        "admin.timetable.builder.error.conflict",
	"class or section already has a scheduled subject in this period": "admin.timetable.builder.error.conflict",
}

// slotSaveError is the message of a failed write: the en/km text of a known refusal, followed by the
// backend's message for a double booking; the backend's message for another refusal (apperr, 4xx);
// the generic message otherwise.
func slotSaveError(lang string, action string, err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		base, _, _ := strings.Cut(apiErr.Message, ": ")
		if key, known := slotMessages[base]; known {
			if key == "admin.timetable.builder.error.conflict" {
				return i18n.T(lang, key) + " " + apiErr.Message
			}
			return i18n.T(lang, key)
		}
	}
	return examSaveError(lang, action, err)
}

// timetableDay is day when it is a grid day, else Monday.
func timetableDay(day string) string {
	day = strings.ToUpper(strings.TrimSpace(day))
	if slices.Contains(domain.TimetableGridDays, day) {
		return day
	}
	return domain.TimetableGridDays[0]
}

// gridClassName is the grid's class and section, as the page names it.
func gridClassName(grid *domain.TimetableGrid) string {
	if grid.SectionName != "" {
		return grid.ClassName + " " + grid.SectionName
	}
	return grid.ClassName
}
