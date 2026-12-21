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

// Academic setup page of the school admin (ui-spec S-AD-ACADEMIC, ADR-006 3.1): list, create, edit,
// set-current, and archive and restore of a subject. The page checks only that fields parse; every
// date, overlap and name rule is the backend's, under its calendar lock, and a refusal shows the
// backend's fixed message, mapped to an en/km key, at the top of the dialog. No write sends
// is_current: the current year changes only through the confirmed "Set as current". A subject is
// archived, never deleted (ADR-006 2): there is no delete control.

const (
	academicYearForm    = "academic.year"
	academicTermForm    = "academic.term"
	academicCurrentForm = "academic.current"
	academicSubjectForm = "academic.subject"

	academicYearEditForm    = "academic.year.edit"
	academicTermEditForm    = "academic.term.edit"
	academicSubjectEditForm = "academic.subject.edit"

	academicSubjectArchiveForm = "academic.subject.archive"
	academicSubjectRestoreForm = "academic.subject.restore"

	academicPath         = "/admin/academic"
	academicSubjectsPath = "/admin/academic?tab=subjects"
)

// academicNotices are the success messages a redirect may ask the page to show.
var academicNotices = map[string]string{
	"year":    "admin.academic.yearCreated",
	"term":    "admin.academic.termCreated",
	"current": "admin.academic.currentChanged",
	"subject": "admin.academic.subjectCreated",

	"year-saved":    "admin.academic.yearSaved",
	"term-saved":    "admin.academic.termSaved",
	"subject-saved": "admin.academic.subjectSaved",

	"subject-archived": "admin.academic.subjectArchived",
	"subject-restored": "admin.academic.subjectRestored",
}

// AdminAcademic renders the academic setup page.
// @Summary      Academic setup
// @Description  Lists the school's academic years with their terms, or its subjects (active, then archived), depending on the tab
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
		subjects, err := h.client.ListSubjectsWithArchived(ctx, req.token)
		if err != nil {
			logIfFailed("subjects", err)
			data.LoadError = true
		} else {
			for _, subject := range subjects {
				if subject.ArchivedAt != nil {
					data.ArchivedSubjects = append(data.ArchivedSubjects, admin.AcademicSubjectRow{
						Subject: subject, RestoreToken: formtoken.Issue(userKey, academicSubjectRestoreForm, subject.ID),
					})
					continue
				}
				data.Subjects = append(data.Subjects, admin.AcademicSubjectRow{
					Subject:      subject,
					EditToken:    formtoken.Issue(userKey, academicSubjectEditForm, subject.ID),
					ArchiveToken: formtoken.Issue(userKey, academicSubjectArchiveForm, subject.ID),
				})
			}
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
		slices.SortStableFunc(terms, func(a domain.AcademicTerm, b domain.AcademicTerm) int {
			return a.StartDate.Compare(b.StartDate)
		})
		row := admin.AcademicYearRow{
			Year: year, Terms: terms,
			TermToken: formtoken.Issue(userKey, academicTermForm, year.ID),
			EditToken: formtoken.Issue(userKey, academicYearEditForm, year.ID),
		}
		for _, term := range terms {
			row.TermEditTokens = append(row.TermEditTokens, formtoken.Issue(userKey, academicTermEditForm, term.ID))
		}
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
			_, err := h.client.CreateAcademicYear(ctx, token, domain.CreateAcademicYearRequest{Name: name, StartDate: start, EndDate: end})
			if err != nil {
				return academicSaveError(lang, "create academic year", err)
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
			_, err := h.client.CreateAcademicTerm(ctx, token, domain.CreateAcademicTermRequest{
				AcademicYearID: yearID, Name: name, StartDate: start, EndDate: end,
			})
			if err != nil {
				return academicSaveError(lang, "create academic term", err)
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
				return academicSaveError(lang, "set current academic year", err)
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
// @Param        name_km    formData string false "Subject name (Khmer), optional; empty clears it on edit"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/subjects [post]
func (h *PageHandler) AdminCreateSubject(c *fiber.Ctx) error {
	return h.academicWrite(c, academicSubjectForm, "", academicSubjectsPath+"&notice=subject",
		func(ctx context.Context, token string, lang string) string {
			code, name, nameKm, invalid := parseSubjectFields(c, lang)
			if invalid != "" {
				return invalid
			}
			if err := h.client.CreateSubject(ctx, token, domain.CreateSubjectRequest{Code: code, Name: name, NameKm: nameKm}); err != nil {
				return academicSaveError(lang, "create subject", err)
			}
			return ""
		})
}

// AdminUpdateAcademicYear changes a year's name and dates together with the name and dates of its
// listed terms, in one request (ADR-006 rule 8(a)).
// @Summary      Edit academic year
// @Description  Changes an academic year's name and dates and those of its terms; it never changes the current year
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id              path     string   true  "Academic year ID"
// @Param        name            formData string   true  "Year name"
// @Param        start_date      formData string   true  "Start date (YYYY-MM-DD)"
// @Param        end_date        formData string   true  "End date (YYYY-MM-DD)"
// @Param        term_id         formData []string false "IDs of the year's terms, one per term row"
// @Param        term_name       formData []string false "Term names, in the order of term_id"
// @Param        term_start_date formData []string false "Term start dates (YYYY-MM-DD), in the order of term_id"
// @Param        term_end_date   formData []string false "Term end dates (YYYY-MM-DD), in the order of term_id"
// @Param        form_token      formData string   true  "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/years/{id} [post]
func (h *PageHandler) AdminUpdateAcademicYear(c *fiber.Ctx) error {
	yearID := strings.Clone(c.Params("id"))
	return h.academicWrite(c, academicYearEditForm, yearID, academicPath+"?notice=year-saved",
		func(ctx context.Context, token string, lang string) string {
			name, start, end, invalid := parseAcademicPeriod(c, lang)
			if invalid != "" {
				return invalid
			}
			terms, invalid := parseAcademicYearTerms(c, lang)
			if invalid != "" {
				return invalid
			}
			_, err := h.client.UpdateAcademicYear(ctx, token, yearID, domain.UpdateAcademicYearRequest{
				Name: name, StartDate: start, EndDate: end, Terms: terms,
			})
			if err != nil {
				return academicSaveError(lang, "update academic year", err)
			}
			return ""
		})
}

// AdminUpdateAcademicTerm changes a term's name and dates; its exam dates are kept.
// @Summary      Edit academic term
// @Description  Changes a term's name and dates; it never changes the current term or the term's year
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Academic term ID"
// @Param        name       formData string true "Term name"
// @Param        start_date formData string true "Start date (YYYY-MM-DD)"
// @Param        end_date   formData string true "End date (YYYY-MM-DD)"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/terms/{id} [post]
func (h *PageHandler) AdminUpdateAcademicTerm(c *fiber.Ctx) error {
	termID := strings.Clone(c.Params("id"))
	return h.academicWrite(c, academicTermEditForm, termID, academicPath+"?notice=term-saved",
		func(ctx context.Context, token string, lang string) string {
			name, start, end, invalid := parseAcademicPeriod(c, lang)
			if invalid != "" {
				return invalid
			}
			err := h.client.UpdateAcademicTerm(ctx, token, termID, domain.UpdateAcademicTermRequest{Name: name, StartDate: start, EndDate: end})
			if err != nil {
				return academicSaveError(lang, "update academic term", err)
			}
			return ""
		})
}

// AdminUpdateSubject changes a subject's code and name.
// @Summary      Edit subject
// @Description  Changes a subject's code and name; a code the school already uses shows an error
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Subject ID"
// @Param        code       formData string true "Subject code"
// @Param        name       formData string true "Subject name (English)"
// @Param        name_km    formData string false "Subject name (Khmer), optional; empty clears it on edit"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/subjects/{id} [post]
func (h *PageHandler) AdminUpdateSubject(c *fiber.Ctx) error {
	subjectID := strings.Clone(c.Params("id"))
	return h.academicWrite(c, academicSubjectEditForm, subjectID, academicSubjectsPath+"&notice=subject-saved",
		func(ctx context.Context, token string, lang string) string {
			code, name, nameKm, invalid := parseSubjectFields(c, lang)
			if invalid != "" {
				return invalid
			}
			if err := h.client.UpdateSubject(ctx, token, subjectID, domain.UpdateSubjectRequest{Code: code, Name: name, NameKm: nameKm}); err != nil {
				return academicSaveError(lang, "update subject", err)
			}
			return ""
		})
}

// AdminArchiveSubject archives a subject, after the page's confirm dialog. Nothing is removed: the
// subject leaves every picker, new academic uses of it are refused, and its marks and history stay.
// @Summary      Archive subject
// @Description  Archives a subject (ADR-006 2): hidden from pickers and refused for new classes and timetables until restored
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Subject ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/subjects/{id}/archive [post]
func (h *PageHandler) AdminArchiveSubject(c *fiber.Ctx) error {
	subjectID := strings.Clone(c.Params("id"))
	return h.academicWrite(c, academicSubjectArchiveForm, subjectID, academicSubjectsPath+"&notice=subject-archived",
		func(ctx context.Context, token string, lang string) string {
			if err := h.client.ArchiveSubject(ctx, token, subjectID); err != nil {
				return academicSaveError(lang, "archive subject", err)
			}
			return ""
		})
}

// AdminRestoreSubject makes an archived subject active again.
// @Summary      Restore subject
// @Description  Restores an archived subject: it is shown in pickers and may be used again
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Subject ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/academic/subjects/{id}/restore [post]
func (h *PageHandler) AdminRestoreSubject(c *fiber.Ctx) error {
	subjectID := strings.Clone(c.Params("id"))
	return h.academicWrite(c, academicSubjectRestoreForm, subjectID, academicSubjectsPath+"&notice=subject-restored",
		func(ctx context.Context, token string, lang string) string {
			if err := h.client.RestoreSubject(ctx, token, subjectID); err != nil {
				return academicSaveError(lang, "restore subject", err)
			}
			return ""
		})
}

// academicWrite runs one write of the page: the form's one-time token is consumed first, a failure
// message fills the form's error slot (values kept) with a fresh token, and success reloads the page.
func (h *PageHandler) academicWrite(c *fiber.Ctx, form string, resourceID string, successPath string, save func(ctx context.Context, token string, lang string) string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := h.academicLang(ctx, c)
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

// academicMessages maps the academic service's fixed refusal texts (pkg/apperr, ADR-006 1.3) to
// en/km keys.
var academicMessages = map[string]string{
	"academic year dates must contain its terms":                                "admin.academic.error.yearExcludesTerms",
	"each term may be listed once":                                              "admin.academic.error.termListed",
	"too many terms":                                                            "admin.academic.error.tooManyTerms",
	"academic term not found":                                                   "admin.academic.error.termNotFound",
	"subject not found":                                                         "admin.academic.error.subjectNotFound",
	"start and end dates are required":                                          "admin.academic.invalid.dates",
	"invalid date range: end date must be after start date":                     "admin.academic.error.dateOrder",
	"academic year with this name already exists for the school":                "admin.academic.error.duplicateYear",
	"academic year dates overlap another academic year":                         "admin.academic.error.yearOverlap",
	"term dates must lie within the academic year":                              "admin.academic.error.termOutsideYear",
	"term dates overlap another term of this academic year":                     "admin.academic.error.termOverlap",
	"another current academic year or term was set at the same time; try again": "admin.academic.error.currentConflict",
	"academic year not found":                                                   "admin.academic.invalid.year",
	"academic year name is required":                                            "admin.academic.invalid.name",
	"term name is required":                                                     "admin.academic.invalid.name",
	"subject code already exists for this school":                               "admin.academic.subject.duplicateCode",
	"subject code and name are required":                                        "admin.academic.invalid.code",
	"subject is archived":                                                       "admin.academic.error.subjectArchived",
}

// academicSaveError is the message of a failed write: the mapped key of a known refusal, a duplicate
// subject code for any 409 of a subject create or edit (the backend answered it with a generic text before), the backend's
// own message for another refusal (apperr) and the generic message otherwise.
func academicSaveError(lang string, action string, err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Status >= http.StatusBadRequest && apiErr.Status < http.StatusInternalServerError {
		if key, ok := academicMessages[apiErr.Message]; ok {
			return i18n.T(lang, key)
		}
		if apiErr.Status == http.StatusConflict && (action == "create subject" || action == "update subject") {
			return i18n.T(lang, "admin.academic.subject.duplicateCode")
		}
	}
	return examSaveError(lang, action, err)
}

// academicLang is the language the page was shown in, so a form's message matches it: the user's
// pick, else the school's default language (as loadAdmin decides).
func (h *PageHandler) academicLang(ctx context.Context, c *fiber.Ctx) string {
	if c.Cookies("skool_lang") != "" {
		lang, _, _ := h.getLangAndUser(c)
		return lang
	}
	return h.loadAdmin(ctx, c).page.Lang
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

// maxYearTerms is the most terms a year edit may list (the backend's limit, api-contract I3-C2).
const maxYearTerms = 20

// parseAcademicYearTerms reads the term rows of a year edit form: one term_id, term_name,
// term_start_date and term_end_date per row, in the same order. Which IDs belong to the year, and
// every date rule, is the backend's.
func parseAcademicYearTerms(c *fiber.Ctx, lang string) ([]domain.UpdateYearTermRequest, string) {
	args := c.Request().PostArgs()
	ids := args.PeekMulti("term_id")
	names := args.PeekMulti("term_name")
	starts := args.PeekMulti("term_start_date")
	ends := args.PeekMulti("term_end_date")
	if len(ids) > maxYearTerms || len(names) != len(ids) || len(starts) != len(ids) || len(ends) != len(ids) {
		return nil, i18n.T(lang, "admin.academic.invalid.terms")
	}
	terms := make([]domain.UpdateYearTermRequest, 0, len(ids))
	for i := range ids {
		name := strings.TrimSpace(string(names[i]))
		if name == "" || utf8.RuneCountInString(name) > domain.AcademicNameMaxLength {
			return nil, i18n.T(lang, "admin.academic.invalid.name")
		}
		start, startErr := time.Parse(time.DateOnly, strings.TrimSpace(string(starts[i])))
		end, endErr := time.Parse(time.DateOnly, strings.TrimSpace(string(ends[i])))
		if startErr != nil || endErr != nil {
			return nil, i18n.T(lang, "admin.academic.invalid.dates")
		}
		terms = append(terms, domain.UpdateYearTermRequest{ID: strings.TrimSpace(string(ids[i])), Name: name, StartDate: start, EndDate: end})
	}
	return terms, ""
}

// parseSubjectFields reads the code and name of a subject form, or returns the localized message of
// the first unreadable field.
func parseSubjectFields(c *fiber.Ctx, lang string) (code string, name string, nameKm string, invalid string) {
	code = strings.TrimSpace(c.FormValue("code"))
	name = strings.TrimSpace(c.FormValue("name"))
	nameKm = strings.TrimSpace(c.FormValue("name_km"))
	if code == "" || utf8.RuneCountInString(code) > domain.SubjectCodeMaxLength {
		return "", "", "", i18n.T(lang, "admin.academic.invalid.code")
	}
	if name == "" || utf8.RuneCountInString(name) > domain.AcademicNameMaxLength {
		return "", "", "", i18n.T(lang, "admin.academic.invalid.name")
	}
	if utf8.RuneCountInString(nameKm) > domain.AcademicNameMaxLength {
		return "", "", "", i18n.T(lang, "admin.academic.invalid.nameKm")
	}
	return code, name, nameKm, ""
}
