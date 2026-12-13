package handler

import (
	"context"
	"errors"
	"net/http"
	"slices"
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

// Academic setup page of the school admin (ui-spec S-AD-ACADEMIC). Date order is checked by the
// backend and its message is shown as it is. The backend has no edit, delete or archive for years,
// terms and subjects and no overlap check, so the page offers none.

const (
	academicYearForm    = "academic.year"
	academicTermForm    = "academic.term"
	academicCurrentForm = "academic.current"
	academicSubjectForm = "academic.subject"

	academicPath         = "/admin/academic"
	academicSubjectsPath = "/admin/academic?tab=subjects"
)

// academicNotices are the success messages a redirect may ask the page to show.
var academicNotices = map[string]string{
	"year":    "admin.academic.yearCreated",
	"term":    "admin.academic.termCreated",
	"current": "admin.academic.currentChanged",
	"subject": "admin.academic.subjectCreated",
}

// AdminAcademic renders the academic setup page.
// @Summary      Academic setup
// @Description  Lists the school's academic years with their terms, or its subjects, depending on the tab
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        tab query string false "years (default) or subjects"
// @Success      200 {string} string "Academic setup page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic [get]
func (h *PageHandler) AdminAcademic(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	userKey := userTokenKey(c)
	data := admin.AcademicData{SubjectsTab: c.Query("tab") == "subjects"}
	if key, ok := academicNotices[c.Query("notice")]; ok {
		data.Toast = i18n.T(req.page.Lang, key)
	}

	if data.SubjectsTab {
		subjects, err := h.client.ListSubjects(ctx, req.token)
		if err != nil {
			logIfFailed("subjects", err)
			data.LoadError = true
		} else {
			data.Subjects = subjects
			data.NewToken = formtoken.Issue(userKey, academicSubjectForm, "")
		}
		return Render(c, admin.Academic(req.page, data))
	}

	years, err := h.client.ListAcademicYears(ctx, req.token)
	if err != nil {
		logIfFailed("academic years", err)
		data.LoadError = true
		return Render(c, admin.Academic(req.page, data))
	}
	slices.SortStableFunc(years, func(a domain.AcademicYear, b domain.AcademicYear) int {
		return b.StartDate.Compare(a.StartDate)
	})
	for _, year := range years {
		terms, err := h.client.ListAcademicTerms(ctx, req.token, year.ID)
		if err != nil {
			logIfFailed("academic terms", err)
			data.Years, data.LoadError = nil, true
			return Render(c, admin.Academic(req.page, data))
		}
		row := admin.AcademicYearRow{Year: year, Terms: terms, TermToken: formtoken.Issue(userKey, academicTermForm, year.ID)}
		if !year.IsCurrent {
			row.CurrentToken = formtoken.Issue(userKey, academicCurrentForm, year.ID)
		}
		data.Years = append(data.Years, row)
	}
	data.NewToken = formtoken.Issue(userKey, academicYearForm, "")
	return Render(c, admin.Academic(req.page, data))
}

// AdminCreateAcademicYear creates an academic year that is not current.
// @Summary      Create academic year
// @Description  Creates an academic year (name, start and end date); it never changes the current year
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        name       formData string true "Year name"
// @Param        start_date formData string true "Start date (YYYY-MM-DD)"
// @Param        end_date   formData string true "End date (YYYY-MM-DD)"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/years [post]
func (h *PageHandler) AdminCreateAcademicYear(c *fiber.Ctx) error {
	return h.academicWrite(c, academicYearForm, "", academicPath+"?notice=year",
		func(ctx context.Context, token string, lang string) string {
			name, start, end, invalid := parseAcademicPeriod(c, lang)
			if invalid != "" {
				return invalid
			}
			err := h.client.AddAcademicYear(ctx, token, domain.NewAcademicYear{Name: name, StartDate: start, EndDate: end})
			if err != nil {
				return examSaveError(lang, "create academic year", err)
			}
			return ""
		})
}

// AdminCreateAcademicTerm adds a term to one of the school's academic years.
// @Summary      Create academic term
// @Description  Adds a term (name, start and end date) to an academic year
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Academic year ID"
// @Param        name       formData string true "Term name"
// @Param        start_date formData string true "Start date (YYYY-MM-DD)"
// @Param        end_date   formData string true "End date (YYYY-MM-DD)"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/years/{id}/terms [post]
func (h *PageHandler) AdminCreateAcademicTerm(c *fiber.Ctx) error {
	yearID := strings.Clone(c.Params("id"))
	return h.academicWrite(c, academicTermForm, yearID, academicPath+"?notice=term",
		func(ctx context.Context, token string, lang string) string {
			name, start, end, invalid := parseAcademicPeriod(c, lang)
			if invalid != "" {
				return invalid
			}
			if invalid := h.unknownYear(ctx, token, lang, yearID); invalid != "" {
				return invalid
			}
			err := h.client.AddAcademicTerm(ctx, token, domain.NewAcademicTerm{
				AcademicYearID: yearID, Name: name, StartDate: start, EndDate: end,
			})
			if err != nil {
				return examSaveError(lang, "create academic term", err)
			}
			return ""
		})
}

// AdminSetCurrentYear makes a year the school's current year, after the page's confirm dialog.
// @Summary      Set current academic year
// @Description  Makes the year current; teachers' timetable-based access follows the current year at once
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Academic year ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/years/{id}/current [post]
func (h *PageHandler) AdminSetCurrentYear(c *fiber.Ctx) error {
	yearID := strings.Clone(c.Params("id"))
	return h.academicWrite(c, academicCurrentForm, yearID, academicPath+"?notice=current",
		func(ctx context.Context, token string, lang string) string {
			if invalid := h.unknownYear(ctx, token, lang, yearID); invalid != "" {
				return invalid
			}
			if err := h.client.SetActiveAcademicYear(ctx, token, yearID); err != nil {
				return examSaveError(lang, "set current academic year", err)
			}
			return ""
		})
}

// AdminCreateSubject creates a subject.
// @Summary      Create subject
// @Description  Creates a subject (code and name); a code the school already uses shows an error
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        code       formData string true "Subject code"
// @Param        name       formData string true "Subject name (English)"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/subjects [post]
func (h *PageHandler) AdminCreateSubject(c *fiber.Ctx) error {
	return h.academicWrite(c, academicSubjectForm, "", academicSubjectsPath+"&notice=subject",
		func(ctx context.Context, token string, lang string) string {
			code := strings.TrimSpace(c.FormValue("code"))
			name := strings.TrimSpace(c.FormValue("name"))
			if code == "" || utf8.RuneCountInString(code) > domain.SubjectCodeMaxLength {
				return i18n.T(lang, "admin.academic.invalid.code")
			}
			if name == "" || utf8.RuneCountInString(name) > domain.AcademicNameMaxLength {
				return i18n.T(lang, "admin.academic.invalid.name")
			}
			err := h.client.AddSubject(ctx, token, domain.NewSubject{Code: code, Name: name})
			var apiErr *client.APIError
			switch {
			case err == nil:
				return ""
			case errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict:
				return i18n.T(lang, "admin.academic.subject.duplicateCode")
			default:
				return examSaveError(lang, "create subject", err)
			}
		})
}

// academicWrite runs one write of the page: the form's one-time token is consumed first, a failure
// message fills the form's error slot (values kept) with a fresh token, and success reloads the page.
func (h *PageHandler) academicWrite(c *fiber.Ctx, form string, resourceID string, successPath string, save func(ctx context.Context, token string, lang string) string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)

	var failure string
	if formtoken.Consume(userKey, form, resourceID, c.FormValue("form_token")) {
		failure = save(ctx, token, lang)
	} else {
		failure = i18n.T(lang, "admin.academic.formExpired")
	}
	if failure != "" {
		return Render(c, admin.AcademicFormError(failure, formtoken.Issue(userKey, form, resourceID)))
	}
	return redirectAfterSave(c, successPath)
}

// unknownYear is the message for a year that is not in the school's own list (a stale page). It is a
// usability check only; the backend decides what a caller may write.
func (h *PageHandler) unknownYear(ctx context.Context, token string, lang string, yearID string) string {
	years, err := h.client.ListAcademicYears(ctx, token)
	if err != nil {
		logIfFailed("academic years", err)
		return i18n.T(lang, "admin.saveFailed")
	}
	if !slices.ContainsFunc(years, func(y domain.AcademicYear) bool { return y.ID == yearID }) {
		return i18n.T(lang, "admin.academic.invalid.year")
	}
	return ""
}

// parseAcademicPeriod reads the name and dates of a year or term form, or returns the localized
// message of the first unreadable field. The order of the dates is left to the backend.
func parseAcademicPeriod(c *fiber.Ctx, lang string) (name string, start time.Time, end time.Time, invalid string) {
	name = strings.TrimSpace(c.FormValue("name"))
	if name == "" || utf8.RuneCountInString(name) > domain.AcademicNameMaxLength {
		return "", start, end, i18n.T(lang, "admin.academic.invalid.name")
	}
	start, startErr := time.Parse(time.DateOnly, strings.TrimSpace(c.FormValue("start_date")))
	end, endErr := time.Parse(time.DateOnly, strings.TrimSpace(c.FormValue("end_date")))
	if startErr != nil || endErr != nil {
		return "", start, end, i18n.T(lang, "admin.academic.invalid.dates")
	}
	return name, start, end, ""
}
