package handler

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// guardianNotices are the saved-change notices the guardians page shows; any other value is ignored.
var guardianNotices = []string{"added", "linked", "saved", "primary", "unlinked"}

// guardianMessages maps member-service's fixed guardian refusals (pkg/apperr) to en/km keys.
var guardianMessages = map[string]string{
	"guardian first name and last name are required":             "admin.form.nameRequired",
	"guardian profile not found":                                 "admin.guardians.error.notFound",
	"student not found":                                          "admin.record.notFound",
	"this account is already linked to a guardian of the school": "admin.guardians.error.loginTaken",
}

// AdminStudentGuardians renders a student's guardians page.
// @Summary      Student guardians page
// @Description  Lists a student's guardians (name, relationship, phone, email, primary, has a login) and siblings, with dialogs to add, link, edit, make primary and unlink
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id     path  string true  "Student ID"
// @Param        notice query string false "Saved change to report: added, linked, saved, primary or unlinked"
// @Success      200 {string} string "The page"
// @Failure      404 {string} string "Student not of the school, or a role other than school admin"
// @Failure      502 {string} string "The gateway failed"
// @Router       /admin/students/{id}/guardians [get]
func (h *PageHandler) AdminStudentGuardians(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)
	studentID := c.Params("id")

	student, err := h.client.GetStudent(ctx, req.token, studentID)
	if err != nil {
		return h.adminDetailError(c, req, "students", err)
	}
	data := admin.GuardiansData{Student: *student}
	if notice := c.Query("notice"); slices.Contains(guardianNotices, notice) {
		data.Notice = notice
	}
	var all []domain.Guardian
	fetchAll(
		func() {
			var err error
			data.Guardians, err = h.client.ListStudentGuardians(ctx, req.token, student.ID)
			data.GuardiansUnavailable = err != nil
			logIfFailed("student guardians", err)
		},
		func() {
			var err error
			data.Siblings, err = h.client.ListStudentSiblings(ctx, req.token, student.ID)
			data.SiblingsUnavailable = err != nil
			logIfFailed("student siblings", err)
		},
		func() {
			var err error
			all, err = h.client.ListGuardians(ctx, req.token)
			data.LinkableUnavailable = err != nil
			logIfFailed("guardians", err)
		},
	)
	if data.GuardiansUnavailable {
		// Without the student's own list the page can't tell who is already linked.
		data.LinkableUnavailable = true
	} else {
		data.Linkable = unlinkedGuardians(all, data.Guardians)
	}
	return Render(c, admin.Guardians(req.page, data))
}

// AdminCreateStudentGuardian creates a guardian and links it to the student.
// @Summary      Add a guardian to a student
// @Description  Creates a guardian of the school and links it to the student, as primary when asked
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id                path     string true  "Student ID"
// @Param        first_name        formData string true  "First name"
// @Param        last_name         formData string true  "Last name"
// @Param        relationship      formData string false "Relationship"
// @Param        phone             formData string false "Phone"
// @Param        email             formData string false "Email the parent registers with"
// @Param        occupation        formData string false "Occupation"
// @Param        address           formData string false "Address"
// @Param        emergency_contact formData bool   false "Emergency contact"
// @Param        is_primary        formData bool   false "Primary guardian of the student"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/students/{id}/guardians [post]
func (h *PageHandler) AdminCreateStudentGuardian(c *fiber.Ctx) error {
	return h.guardianWrite(c, "added", func(ctx context.Context, token string, lang string, studentID string) string {
		details, invalid := parseGuardianDetails(c, lang)
		if invalid != "" {
			return invalid
		}
		guardian, err := h.client.CreateGuardian(ctx, token, details)
		if err != nil {
			return guardianSaveError(lang, "create guardian", err)
		}
		link := domain.LinkGuardianRequest{GuardianID: guardian.ID, Relationship: details.Relationship, IsPrimary: formChecked(c, "is_primary")}
		if err := h.client.LinkGuardian(ctx, token, studentID, link); err != nil {
			return guardianSaveError(lang, "link new guardian", err)
		}
		return ""
	})
}

// AdminLinkStudentGuardian links one of the school's guardians to the student.
// @Summary      Link an existing guardian to a student
// @Description  Links a guardian of the school to the student with a relationship, as primary when asked
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id           path     string true  "Student ID"
// @Param        guardian_id  formData string true  "Guardian ID"
// @Param        relationship formData string false "Relationship"
// @Param        is_primary   formData bool   false "Primary guardian of the student"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/students/{id}/guardians/link [post]
func (h *PageHandler) AdminLinkStudentGuardian(c *fiber.Ctx) error {
	return h.guardianWrite(c, "linked", func(ctx context.Context, token string, lang string, studentID string) string {
		guardianID := strings.TrimSpace(c.FormValue("guardian_id"))
		if guardianID == "" {
			return i18n.T(lang, "admin.guardians.pickRequired")
		}
		link := domain.LinkGuardianRequest{GuardianID: guardianID, Relationship: strings.TrimSpace(c.FormValue("relationship")), IsPrimary: formChecked(c, "is_primary")}
		if err := h.client.LinkGuardian(ctx, token, studentID, link); err != nil {
			return guardianSaveError(lang, "link guardian", err)
		}
		return ""
	})
}

// AdminUpdateStudentGuardian edits a guardian of the student, and the relationship of its link.
// @Summary      Edit a student's guardian
// @Description  Saves a guardian's details and its relationship to the student; the primary flag and any parent login are kept
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id                path     string true  "Student ID"
// @Param        guardianId        path     string true  "Guardian ID"
// @Param        first_name        formData string true  "First name"
// @Param        last_name         formData string true  "Last name"
// @Param        relationship      formData string false "Relationship"
// @Param        phone             formData string false "Phone"
// @Param        email             formData string false "Email the parent registers with"
// @Param        occupation        formData string false "Occupation"
// @Param        address           formData string false "Address"
// @Param        emergency_contact formData bool   false "Emergency contact"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/students/{id}/guardians/{guardianId} [post]
func (h *PageHandler) AdminUpdateStudentGuardian(c *fiber.Ctx) error {
	return h.guardianWrite(c, "saved", func(ctx context.Context, token string, lang string, studentID string) string {
		details, invalid := parseGuardianDetails(c, lang)
		if invalid != "" {
			return invalid
		}
		current, failure := h.linkedGuardian(ctx, token, lang, studentID, c.Params("guardianId"))
		if failure != "" {
			return failure
		}
		if err := h.client.UpdateGuardian(ctx, token, current.ID, details); err != nil {
			return guardianSaveError(lang, "update guardian", err)
		}
		link := domain.LinkGuardianRequest{GuardianID: current.ID, Relationship: details.Relationship, IsPrimary: current.IsPrimary}
		if err := h.client.LinkGuardian(ctx, token, studentID, link); err != nil {
			return guardianSaveError(lang, "update guardian link", err)
		}
		return ""
	})
}

// AdminSetPrimaryStudentGuardian makes a linked guardian the student's primary guardian.
// @Summary      Make a guardian primary
// @Description  Makes a guardian linked to the student its only primary guardian, keeping the link's relationship
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path string true "Student ID"
// @Param        guardianId path string true "Guardian ID"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/students/{id}/guardians/{guardianId}/primary [post]
func (h *PageHandler) AdminSetPrimaryStudentGuardian(c *fiber.Ctx) error {
	return h.guardianWrite(c, "primary", func(ctx context.Context, token string, lang string, studentID string) string {
		current, failure := h.linkedGuardian(ctx, token, lang, studentID, c.Params("guardianId"))
		if failure != "" {
			return failure
		}
		link := domain.LinkGuardianRequest{GuardianID: current.ID, Relationship: current.Relationship, IsPrimary: true}
		if err := h.client.LinkGuardian(ctx, token, studentID, link); err != nil {
			return guardianSaveError(lang, "set primary guardian", err)
		}
		return ""
	})
}

// AdminUnlinkStudentGuardian unlinks a guardian from the student; a parent login of the guardian
// loses access to the student.
// @Summary      Unlink a guardian from a student
// @Description  Removes the guardian from the student; the guardian's record stays and a parent login loses access to the student
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path string true "Student ID"
// @Param        guardianId path string true "Guardian ID"
// @Success      200 {string} string "HX-Redirect to the page, or the form error"
// @Success      303 {string} string "Redirect to the page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/students/{id}/guardians/{guardianId}/unlink [post]
func (h *PageHandler) AdminUnlinkStudentGuardian(c *fiber.Ctx) error {
	return h.guardianWrite(c, "unlinked", func(ctx context.Context, token string, lang string, studentID string) string {
		if err := h.client.UnlinkGuardian(ctx, token, studentID, c.Params("guardianId")); err != nil {
			return guardianSaveError(lang, "unlink guardian", err)
		}
		return ""
	})
}

// guardianWrite runs one write of the guardians page: a failure message fills the dialog's error
// slot (its values kept), and success reloads the page with the notice.
func (h *PageHandler) guardianWrite(c *fiber.Ctx, notice string, save func(ctx context.Context, token string, lang string, studentID string) string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	studentID := c.Params("id")

	if failure := save(ctx, token, lang, studentID); failure != "" {
		return Render(c, admin.FormError(failure))
	}
	return redirectAfterSave(c, admin.GuardiansPath(studentID)+"?notice="+notice)
}

// linkedGuardian is guardianID as linked to the student, read from the student's own guardian list
// so the link's relationship and primary flag are the saved ones, not values from the form.
func (h *PageHandler) linkedGuardian(ctx context.Context, token string, lang string, studentID string, guardianID string) (domain.Guardian, string) {
	guardians, err := h.client.ListStudentGuardians(ctx, token, studentID)
	if err != nil {
		return domain.Guardian{}, guardianSaveError(lang, "read student guardians", err)
	}
	for _, guardian := range guardians {
		if guardian.ID == guardianID {
			return guardian, ""
		}
	}
	return domain.Guardian{}, i18n.T(lang, "admin.guardians.error.notFound")
}

// guardianSaveError is the message of a failed write: the mapped key of a known refusal, the
// backend's own message for another refusal and the generic message otherwise (details logged).
func guardianSaveError(lang string, action string, err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Status >= http.StatusBadRequest && apiErr.Status < http.StatusInternalServerError {
		if key, ok := guardianMessages[apiErr.Message]; ok {
			return i18n.T(lang, key)
		}
	}
	return examSaveError(lang, action, err)
}

// parseGuardianDetails reads the guardian fields of a form; first and last name are required.
func parseGuardianDetails(c *fiber.Ctx, lang string) (domain.GuardianDetails, string) {
	details := domain.GuardianDetails{
		FirstName:        strings.TrimSpace(c.FormValue("first_name")),
		LastName:         strings.TrimSpace(c.FormValue("last_name")),
		Relationship:     strings.TrimSpace(c.FormValue("relationship")),
		Email:            strings.TrimSpace(c.FormValue("email")),
		Phone:            strings.TrimSpace(c.FormValue("phone")),
		Occupation:       strings.TrimSpace(c.FormValue("occupation")),
		Address:          strings.TrimSpace(c.FormValue("address")),
		EmergencyContact: formChecked(c, "emergency_contact"),
	}
	if details.FirstName == "" || details.LastName == "" {
		return details, i18n.T(lang, "admin.form.nameRequired")
	}
	return details, ""
}

// formChecked says a checkbox of the form was ticked.
func formChecked(c *fiber.Ctx, name string) bool {
	return c.FormValue(name) == "true"
}

// unlinkedGuardians are the school's guardians not yet linked to the student, for the link dialog.
func unlinkedGuardians(all []domain.Guardian, linked []domain.Guardian) []domain.Guardian {
	out := make([]domain.Guardian, 0, len(all))
	for _, guardian := range all {
		if !slices.ContainsFunc(linked, func(own domain.Guardian) bool { return own.ID == guardian.ID }) {
			out = append(out, guardian)
		}
	}
	return out
}
