package handler

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
	"github.com/ratanachh/skool-management/client/web/views/pages/notices"
)

// Noticeboard pages (ui-spec S-NOTICES). The admin posts, edits and deletes notices; parents,
// students and teachers read the ones the notification service lets them see. The notification
// service checks every role and audience itself; these pages never decide who may read what.

const (
	noticeNewForm    = "notice.new"
	noticeEditForm   = "notice.edit"
	noticeDeleteForm = "notice.delete"

	noticesPath = "/admin/notices"

	// noticeFallbackZone is the zone reader pages show dates in when the school's own zone cannot be
	// read or is not a valid IANA zone. Cambodian schools run on this zone.
	noticeFallbackZone = "Asia/Phnom_Penh"
)

// noticeToasts are the result messages a redirect may ask the admin list to show.
var noticeToasts = map[string]string{
	"posted":  "notices.posted",
	"saved":   "notices.saved",
	"deleted": "notices.deleted",
}

// AdminNotices renders the admin's noticeboard.
// @Summary      Admin noticeboard
// @Description  Lists the school's notices newest first with their audience and whether a notification was sent, with the new-notice form
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Noticeboard page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/notices [get]
func (h *PageHandler) AdminNotices(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	data := admin.NoticesData{Location: req.schoolLocation()}
	if notice := c.Query("notice"); notice == "failed" {
		data.Failure = i18n.T(req.page.Lang, "admin.saveFailed")
	} else if key, ok := noticeToasts[notice]; ok {
		data.Toast = i18n.T(req.page.Lang, key)
	}
	list, err := h.client.ListNotices(ctx, req.token)
	if err != nil {
		logIfFailed("notices", err)
		data.LoadError = true
		return Render(c, admin.AdminNotices(req.page, data))
	}
	userKey := userTokenKey(c)
	data.Notices = list
	data.NewToken = formtoken.Issue(userKey, noticeNewForm, "")
	data.DeleteTokens = make(map[string]string, len(list))
	for _, n := range list {
		data.DeleteTokens[n.ID] = formtoken.Issue(userKey, noticeDeleteForm, n.ID)
	}
	return Render(c, admin.AdminNotices(req.page, data))
}

// AdminCreateNotice posts a notice.
// @Summary      Post notice
// @Description  Posts a notice with title, plain-text message, audience (parents, students, teachers, any mix) and an optional notification, then returns to the noticeboard
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        title      formData string true  "Title"
// @Param        body       formData string true  "Message (plain text)"
// @Param        audience   formData []string true "PARENTS, STUDENTS and/or TEACHERS"
// @Param        notify     formData string false "on to send a notification"
// @Param        form_token formData string true  "One-time form token"
// @Success      200 {string} string "HX-Redirect to the noticeboard, or the form error"
// @Success      303 {string} string "Redirect to the noticeboard"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/notices [post]
func (h *PageHandler) AdminCreateNotice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)
	fail := func(message string) error {
		return Render(c, admin.NoticeFormError("new", message, formtoken.Issue(userKey, noticeNewForm, "")))
	}
	if !formtoken.Consume(userKey, noticeNewForm, "", c.FormValue("form_token")) {
		return fail(i18n.T(lang, "notices.formExpired"))
	}
	values, invalid := parseNoticeForm(c)
	if invalid != "" {
		return fail(i18n.T(lang, invalid))
	}
	if _, err := h.client.CreateNotice(ctx, token, domain.CreateNoticeRequest{
		Title: values.Title, Content: values.Body, Audiences: values.Audiences, Notify: values.Notify,
	}); err != nil {
		log.Printf("[admin] create notice: %v", err)
		return fail(i18n.T(lang, "admin.saveFailed"))
	}
	return redirectAfterSave(c, noticesPath+"?notice=posted")
}

// AdminNoticeEdit renders the edit form of one notice.
// @Summary      Edit notice form
// @Description  Shows a notice's title, message and audience for editing; there is no notification switch on edit
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id path string true "Notice ID"
// @Success      200 {string} string "Edit page"
// @Failure      404 {string} string "Not-found page"
// @Failure      502 {string} string "Notice unavailable"
// @Router       /admin/notices/{id} [get]
func (h *PageHandler) AdminNoticeEdit(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	notice, err := h.client.GetNotice(ctx, req.token, c.Params("id"))
	if err != nil {
		return h.adminDetailError(c, req, "notices", err)
	}
	return Render(c, admin.AdminNoticeEdit(req.page, admin.NoticeEditData{
		Notice: *notice,
		Values: admin.NoticeFormValues{Title: notice.Title, Body: notice.Content, Audiences: notice.Audiences},
		Token:  formtoken.Issue(userTokenKey(c), noticeEditForm, notice.ID),
	}))
}

// AdminUpdateNotice saves the edit form. It never sends a notification.
// @Summary      Update notice
// @Description  Changes a notice's title, message and audience; editing sends no notification
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string   true "Notice ID"
// @Param        title      formData string   true "Title"
// @Param        body       formData string   true "Message (plain text)"
// @Param        audience   formData []string true "PARENTS, STUDENTS and/or TEACHERS"
// @Param        form_token formData string   true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the noticeboard, or the form error"
// @Success      303 {string} string "Redirect to the noticeboard"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/notices/{id} [post]
func (h *PageHandler) AdminUpdateNotice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)
	id := c.Params("id")
	fail := func(message string) error {
		return Render(c, admin.NoticeFormError("edit", message, formtoken.Issue(userKey, noticeEditForm, id)))
	}
	if !formtoken.Consume(userKey, noticeEditForm, id, c.FormValue("form_token")) {
		return fail(i18n.T(lang, "notices.formExpired"))
	}
	values, invalid := parseNoticeForm(c)
	if invalid != "" {
		return fail(i18n.T(lang, invalid))
	}
	if err := h.client.UpdateNotice(ctx, token, id, domain.UpdateNoticeRequest{
		Title: values.Title, Content: values.Body, Audiences: values.Audiences,
	}); err != nil {
		log.Printf("[admin] update notice: %v", err)
		return fail(i18n.T(lang, "admin.saveFailed"))
	}
	return redirectAfterSave(c, noticesPath+"?notice=saved")
}

// AdminDeleteNotice deletes a notice after the danger confirmation.
// @Summary      Delete notice
// @Description  Deletes a notice for every reader
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Notice ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the noticeboard"
// @Success      303 {string} string "Redirect to the noticeboard"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/notices/{id}/delete [post]
func (h *PageHandler) AdminDeleteNotice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	token, _ := c.Locals("token").(string)
	id := c.Params("id")
	if !formtoken.Consume(userTokenKey(c), noticeDeleteForm, id, c.FormValue("form_token")) {
		return redirectAfterSave(c, noticesPath+"?notice=failed")
	}
	if err := h.client.DeleteNotice(ctx, token, id); err != nil {
		log.Printf("[admin] delete notice: %v", err)
		return redirectAfterSave(c, noticesPath+"?notice=failed")
	}
	return redirectAfterSave(c, noticesPath+"?notice=deleted")
}

// noticeReader renders the read-only noticeboard of role (parent, student or teacher).
func (h *PageHandler) noticeReader(role string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		return h.NoticeReader(c, role)
	}
}

// NoticeReader renders the notices the signed-in parent, student or teacher may read.
// @Summary      Noticeboard
// @Description  Lists the notices of the caller's own audience and school, newest first; the message is shown as plain text
// @Tags         Portal
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Noticeboard page"
// @Failure      404 {string} string "Not-found page for other roles"
// @Router       /parent/notices [get]
// @Router       /student/notices [get]
// @Router       /teacher/notices [get]
func (h *PageHandler) NoticeReader(c *fiber.Ctx, role string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	props := notices.ReaderProps{Role: role, Lang: lang, UserName: userName, SchoolName: schoolName}
	var (
		list []domain.Notice
		err  error
		zone string
	)
	fetchAll(
		func() { list, err = h.client.ListNotices(ctx, token) },
		func() {
			var zoneErr error
			if zone, zoneErr = h.client.GetSchoolTimezone(ctx, token); zoneErr != nil {
				log.Printf("[%s] fetch school time zone: %v", role, zoneErr)
			}
		},
	)
	props.Location = noticeLocation(zone)
	if err != nil {
		log.Printf("[%s] fetch notices: %v", role, err)
		props.Failed = true
		return Render(c, notices.Reader(props))
	}
	props.Notices = list
	return Render(c, notices.Reader(props))
}

// noticeLocation is the school's zone, or Asia/Phnom_Penh when zone is empty, "Local" or not an
// IANA zone, so a reader's dates never depend on the server's own clock.
func noticeLocation(zone string) *time.Location {
	if zone != "" && zone != "Local" {
		if loc, err := time.LoadLocation(zone); err == nil {
			return loc
		}
	}
	if loc, err := time.LoadLocation(noticeFallbackZone); err == nil {
		return loc
	}
	return time.FixedZone(noticeFallbackZone, 7*60*60)
}

// parseNoticeForm reads and checks a notice form. invalid is the i18n key of the first problem.
func parseNoticeForm(c *fiber.Ctx) (admin.NoticeFormValues, string) {
	values := admin.NoticeFormValues{
		Title:  strings.TrimSpace(c.FormValue("title")),
		Body:   strings.TrimSpace(strings.ReplaceAll(c.FormValue("body"), "\r\n", "\n")),
		Notify: c.FormValue("notify") == "on",
	}
	chosen := formValues(c, "audience")
	for _, group := range domain.NoticeAudiences {
		if slices.Contains(chosen, group) {
			values.Audiences = append(values.Audiences, group)
		}
	}
	switch {
	case values.Title == "" || values.Body == "":
		return values, "notices.required"
	case utf8.RuneCountInString(values.Title) > domain.NoticeTitleMaxLength || utf8.RuneCountInString(values.Body) > domain.NoticeBodyMaxLength:
		return values, "notices.tooLong"
	case len(values.Audiences) == 0:
		return values, "notices.audience.required"
	}
	return values, ""
}
