package handler

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// Teacher mapping page of the school admin (INC5-14): list, add and remove the school's class-subject
// mappings (class, optional section, subject, teacher) over the academic service's
// /academic/curriculum/mappings routes. Mappings hold across academic years; the current year is a
// label only. The page checks only that the pickers were filled; every other rule is the backend's,
// and a refusal shows its message, mapped to an en/km key, at the top of the dialog.

const (
	mappingCreateForm = "timetable.mapping"
	mappingDeleteForm = "timetable.mapping.delete"

	timetableMappingsPath = "/admin/timetable/mappings"
)

// mappingNotices are the success messages a redirect may ask the page to show.
var mappingNotices = map[string]string{
	"created": "admin.timetable.mappings.created",
	"deleted": "admin.timetable.mappings.deleted",
}

// AdminTimetableMappings renders the teacher mapping page.
// @Summary      Teacher mapping
// @Description  Lists the school's class-subject mappings (class, section, subject, teacher), narrowed by class and section, with Map a teacher and Remove. Mappings hold across academic years.
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        class_id   query string false "Show only this class's mappings"
// @Param        section_id query string false "With class_id: show this section's mappings and the class's whole-class ones"
// @Param        notice     query string false "created or deleted: the success message to show"
// @Success      200 {string} string "Teacher mapping page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/mappings [get]
func (h *PageHandler) AdminTimetableMappings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	userKey := userTokenKey(c)
	data := admin.TimetableMappingsData{Filter: mappingFilter(c)}
	if key, ok := mappingNotices[c.Query("notice")]; ok {
		data.Toast = i18n.T(req.page.Lang, key)
	}
	if year, err := h.client.GetActiveAcademicYear(ctx, req.token); err == nil && year != nil {
		data.YearName = year.Name
	} else {
		logIfFailed("active academic year", err)
	}

	if err := h.loadMappingPickers(ctx, req.token, &data); err != nil {
		logIfFailed("teacher mapping pickers", err)
		data.LoadError = true
		return Render(c, admin.TimetableMappings(req.page, data))
	}
	mappings, err := h.client.ListClassSubjectMappings(ctx, req.token, data.Filter)
	if err != nil {
		logIfFailed("class subject mappings", err)
		data.LoadError = true
		return Render(c, admin.TimetableMappings(req.page, data))
	}

	names := make(map[string]string, len(data.Teachers))
	for _, teacher := range data.Teachers {
		names[teacher.ID] = teacher.FullName()
	}
	for _, mapping := range mappings {
		data.Rows = append(data.Rows, admin.TimetableMappingRow{
			Mapping:     mapping,
			TeacherName: admin.MappingTeacherName(req.page.Lang, mapping.TeacherID, names),
			DeleteToken: formtoken.Issue(userKey, mappingDeleteForm, mapping.ID),
		})
	}
	data.NewToken = formtoken.Issue(userKey, mappingCreateForm, "")
	return Render(c, admin.TimetableMappings(req.page, data))
}

// loadMappingPickers reads the classes, sections, subjects and active teachers the page needs to
// show the mappings' teachers and to offer new mappings.
func (h *PageHandler) loadMappingPickers(ctx context.Context, token string, data *admin.TimetableMappingsData) error {
	var err error
	if data.Classes, err = h.client.ListClasses(ctx, token); err != nil {
		return err
	}
	if data.Sections, err = h.client.ListSections(ctx, token); err != nil {
		return err
	}
	if data.Subjects, err = h.client.ListSubjects(ctx, token); err != nil {
		return err
	}
	data.Teachers, err = h.client.ListTeachers(ctx, token)
	return err
}

// mappingFilter reads the list's class and section filter. A section is kept only with its class:
// alone, the backend would add every class's whole-class mappings to it.
func mappingFilter(c *fiber.Ctx) domain.ClassSubjectMappingFilter {
	filter := domain.ClassSubjectMappingFilter{ClassID: strings.TrimSpace(c.Query("class_id"))}
	if filter.ClassID != "" {
		filter.SectionID = strings.TrimSpace(c.Query("section_id"))
	}
	return filter
}

// AdminCreateTimetableMapping maps a teacher to a subject of a class or section.
// @Summary      Create teacher mapping
// @Description  Maps a teacher to a subject of a class, or of one of its sections; the backend refuses a section of another class, an archived subject and an unknown teacher
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        class_id   formData string true  "Class ID"
// @Param        section_id formData string false "Section ID; empty maps the whole class"
// @Param        subject_id formData string true  "Subject ID"
// @Param        teacher_id formData string true  "Teacher's staff ID"
// @Param        form_token formData string true  "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/mappings [post]
func (h *PageHandler) AdminCreateTimetableMapping(c *fiber.Ctx) error {
	return h.mappingWrite(c, mappingCreateForm, "", timetableMappingsPath+"?notice=created",
		func(ctx context.Context, token string, lang string) string {
			req, invalid := parseMappingForm(c, lang)
			if invalid != "" {
				return invalid
			}
			if err := h.client.CreateClassSubjectMapping(ctx, token, req); err != nil {
				return mappingSaveError(lang, "create class subject mapping", err)
			}
			return ""
		})
}

// AdminDeleteTimetableMapping removes a teacher mapping.
// @Summary      Delete teacher mapping
// @Description  Removes a class-subject mapping after a confirm; a refusal shows in the dialog
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Mapping ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/timetable/mappings/{id}/delete [post]
func (h *PageHandler) AdminDeleteTimetableMapping(c *fiber.Ctx) error {
	mappingID := strings.Clone(c.Params("id"))
	return h.mappingWrite(c, mappingDeleteForm, mappingID, timetableMappingsPath+"?notice=deleted",
		func(ctx context.Context, token string, lang string) string {
			if err := h.client.DeleteClassSubjectMapping(ctx, token, mappingID); err != nil {
				return mappingSaveError(lang, "delete class subject mapping", err)
			}
			return ""
		})
}

// mappingWrite runs one write of the page: the form's one-time token is consumed first, a failure
// message fills the form's error slot (choices kept) with a fresh token, and success reloads the page.
func (h *PageHandler) mappingWrite(c *fiber.Ctx, form string, resourceID string, successPath string, save func(ctx context.Context, token string, lang string) string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := h.academicLang(ctx, c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)

	var failure string
	if formtoken.Consume(userKey, form, resourceID, c.FormValue("form_token")) {
		failure = save(ctx, token, lang)
	} else {
		failure = i18n.T(lang, "admin.timetable.mappings.formExpired")
	}
	if failure != "" {
		return Render(c, admin.AcademicFormError(failure, formtoken.Issue(userKey, form, resourceID)))
	}
	return redirectAfterSave(c, successPath)
}

// mappingMessages maps the academic service's fixed mapping refusals (pkg/apperr) to en/km keys. The
// texts are the page's own, so a known message is shown whatever its status (the staff lookup answers
// 503).
var mappingMessages = map[string]string{
	"class_id and subject_id are required":            "admin.timetable.mappings.error.required",
	"class not found":                                 "admin.timetable.mappings.error.classNotFound",
	"section not found":                               "admin.timetable.mappings.error.sectionNotFound",
	"section does not belong to this class":           "admin.timetable.mappings.error.sectionNotInClass",
	"class is required when a section is given":       "admin.timetable.mappings.invalid.class",
	"subject not found":                               "admin.timetable.mappings.error.subjectNotFound",
	"subject is archived":                             "admin.timetable.mappings.error.subjectArchived",
	"staff member not found":                          "admin.timetable.mappings.error.teacherNotFound",
	"teacher must be an active teacher of the school": "admin.timetable.mappings.error.teacherNotActive",
	"this teacher is already mapped to that subject of the class or section": "admin.timetable.mappings.error.duplicate",
	"staff records are temporarily unavailable":                              "admin.timetable.mappings.error.staffUnavailable",
	"curriculum mapping not found":                                           "admin.timetable.mappings.error.notFound",
}

// mappingSaveError is the message of a failed write: the en/km text of a known refusal, the backend's
// own message for another refusal (apperr, 4xx), and the generic message otherwise.
func mappingSaveError(lang string, action string, err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		if key, known := mappingMessages[apiErr.Message]; known {
			return i18n.T(lang, key)
		}
	}
	return examSaveError(lang, action, err)
}

// parseMappingForm reads the new mapping form, or returns the localized message of the first empty
// picker. Whether the IDs exist, and the section belongs to the class, is the backend's rule.
func parseMappingForm(c *fiber.Ctx, lang string) (domain.ClassSubjectMappingRequest, string) {
	req := domain.ClassSubjectMappingRequest{
		ClassID:   strings.TrimSpace(c.FormValue("class_id")),
		SubjectID: strings.TrimSpace(c.FormValue("subject_id")),
		TeacherID: strings.TrimSpace(c.FormValue("teacher_id")),
	}
	switch {
	case req.ClassID == "":
		return req, i18n.T(lang, "admin.timetable.mappings.invalid.class")
	case req.SubjectID == "":
		return req, i18n.T(lang, "admin.timetable.mappings.invalid.subject")
	case req.TeacherID == "":
		return req, i18n.T(lang, "admin.timetable.mappings.invalid.teacher")
	}
	if section := strings.TrimSpace(c.FormValue("section_id")); section != "" {
		req.SectionID = &section
	}
	return req, ""
}
