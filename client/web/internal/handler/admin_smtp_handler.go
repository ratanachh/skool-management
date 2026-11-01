package handler

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// loadSchoolSMTP reads the mail settings for the settings page. If they can't be read the card says so
// instead of showing an empty form that could overwrite them.
func (h *PageHandler) loadSchoolSMTP(ctx context.Context, token string) *domain.SchoolSMTP {
	smtp, err := h.client.GetSchoolSMTP(ctx, token)
	if err != nil {
		log.Printf("[admin] school mail settings: %v", err)
		return nil
	}
	return smtp
}

// AdminUpdateSMTP @Description Saves the school's own mail server
// @Router /admin/settings/smtp [put]
func (h *PageHandler) AdminUpdateSMTP(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	port, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("smtp_port")))
	smtp, err := h.client.UpdateSchoolSMTP(ctx, superAdminToken(c), domain.SMTPConfig{
		Provider:   "CUSTOM_SMTP",
		Host:       strings.TrimSpace(c.FormValue("smtp_host")),
		Port:       port,
		Username:   strings.TrimSpace(c.FormValue("smtp_username")),
		Password:   c.FormValue("smtp_password"),
		FromEmail:  strings.TrimSpace(c.FormValue("smtp_from_email")),
		FromName:   strings.TrimSpace(c.FormValue("smtp_from_name")),
		Encryption: c.FormValue("smtp_encryption"),
		IsEnabled:  c.FormValue("smtp_enabled") == "true",
	})
	return h.renderSchoolSMTPResult(c, lang, smtp, err, "admin.settings.smtp.saved")
}

// AdminResetSMTP @Description Puts the school back on the global mail settings
// @Router /admin/settings/smtp [delete]
func (h *PageHandler) AdminResetSMTP(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	smtp, err := h.client.ResetSchoolSMTP(ctx, superAdminToken(c))
	return h.renderSchoolSMTPResult(c, lang, smtp, err, "admin.settings.smtp.resetDone")
}

// renderSchoolSMTPResult answers an HTMX save. Success replaces the card, so its status updates. A
// failure only shows a toast, leaving what the admin typed in the form.
func (h *PageHandler) renderSchoolSMTPResult(c *fiber.Ctx, lang string, smtp *domain.SchoolSMTP, err error, successKey string) error {
	if err != nil {
		c.Set("HX-Retarget", "#settings-result")
		c.Set("HX-Reswap", "innerHTML")
		if message, ok := client.ValidationMessage(err); ok {
			return Render(c, admin.SettingsToast(false, message))
		}
		log.Printf("[admin] save school mail settings: %v", err)
		return Render(c, admin.SettingsToast(false, i18n.T(lang, "admin.saveFailed")))
	}
	return Render(c, admin.SchoolSMTPSaved(lang, smtp, i18n.T(lang, successKey)))
}
