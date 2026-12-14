package handler

import (
	"context"
	"errors"
	"log"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/notifications"
)

// noticeboardSwitchShown shows the "New school notice" switch. It stays off until the noticeboard
// ships: until then the switch would change nothing. The noticeboard story sets it to true.
const noticeboardSwitchShown = false

// maxPushEndpointLength is the longest endpoint the notification service stores.
const maxPushEndpointLength = 1024

// pushKeyPattern is a base64url key of a browser push subscription, without padding.
var pushKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// eventKeys are the i18n keys of one event's switch (ui-spec I2-4.9).
type eventKeys struct {
	label        string
	studentLabel string
	desc         string
}

// notificationEvents are the Q5 events the page knows; the preferences API says which the role gets.
var notificationEvents = map[string]eventKeys{
	"attendance.absent": {label: "notif.event.absent.label", desc: "notif.event.absent.desc"},
	"attendance.late":   {label: "notif.event.late.label"},
	"exam.published":    {label: "notif.event.results.label", studentLabel: "notif.event.results.labelStudent"},
	"invoice.issued":    {label: "notif.event.invoice.label"},
	"invoice.overdue":   {label: "notif.event.overdue.label", desc: "notif.event.overdue.desc"},
	"notice.posted":     {label: "notif.event.notice.label"},
}

// notificationRows turns the API's events into the page's switches, in the API's order. An event the
// page has no text for is left out, as is the noticeboard while showNoticeboard is off.
func notificationRows(role string, prefs []domain.NotificationPreference, showNoticeboard bool) []notifications.EventRow {
	rows := make([]notifications.EventRow, 0, len(prefs))
	for _, pref := range prefs {
		keys, ok := notificationEvents[pref.Event]
		if !ok || pref.Event == "notice.posted" && !showNoticeboard {
			continue
		}
		label := keys.label
		if role == "student" && keys.studentLabel != "" {
			label = keys.studentLabel
		}
		rows = append(rows, notifications.EventRow{Event: pref.Event, LabelKey: label, DescKey: keys.desc, Enabled: pref.Enabled})
	}
	return rows
}

// validPushEndpoint accepts what a browser's push service hands out: an https URL with a host, no
// credentials, at most maxPushEndpointLength long. The notification service checks its host list.
func validPushEndpoint(endpoint string) bool {
	if len(endpoint) > maxPushEndpointLength {
		return false
	}
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// pushLocale is the language the subscription's pushes are written in: the page's own.
func pushLocale(lang string) string {
	if lang == "km" {
		return "km"
	}
	return "en"
}

// userAgentLabel names the browser and system of a device, for the person's list of devices. It
// keeps no version and nothing else of the User-Agent.
func userAgentLabel(ua string) string {
	browser := "Browser"
	switch {
	case strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "Firefox/"), strings.Contains(ua, "FxiOS/"):
		browser = "Firefox"
	case strings.Contains(ua, "Chrome/"), strings.Contains(ua, "CriOS/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	system := ""
	switch {
	case strings.Contains(ua, "Android"):
		system = "Android"
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"):
		system = "iOS"
	case strings.Contains(ua, "Mac OS X"), strings.Contains(ua, "Macintosh"):
		system = "macOS"
	case strings.Contains(ua, "Windows"):
		system = "Windows"
	case strings.Contains(ua, "Linux"):
		system = "Linux"
	}
	if system == "" {
		return browser
	}
	return browser + " on " + system
}

// notificationFailure answers a failed notification call with a status the script can act on and
// the localized generic message, never the gateway's text.
func notificationFailure(c *fiber.Ctx, lang string, what string, err error) error {
	status := fiber.StatusBadGateway
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case fiber.StatusBadRequest, fiber.StatusUnauthorized, fiber.StatusServiceUnavailable:
			status = apiErr.Status
		}
	}
	log.Printf("notifications: %s: %v", what, err)
	return c.Status(status).JSON(fiber.Map{"error": i18n.T(lang, "common.error.generic")})
}

// notificationSettings renders the settings page of a role (parent or student).
func (h *PageHandler) notificationSettings(role string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		return h.NotificationSettings(c, role)
	}
}

// NotificationSettings renders the notification settings page: this device's state (filled in by the
// script) and a switch per event the role gets, with the saved choice or the default.
// @Summary Notification settings page
// @Description Renders S-NOTIF for a parent or student from GET /notification/preferences
// @Tags notifications
// @Produce html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Router /parent/notifications [get]
// @Router /student/notifications [get]
func (h *PageHandler) NotificationSettings(c *fiber.Ctx, role string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	props := notifications.SettingsProps{
		Lang:       lang,
		UserName:   userName,
		SchoolName: schoolName,
		Role:       role,
		Path:       "/" + role + "/notifications",
	}
	prefs, err := h.client.GetNotificationPreferences(ctx, c.Cookies("access_token"))
	if err != nil {
		log.Printf("notification settings: load preferences: %v", err)
		props.Failed = true
		return Render(c, notifications.Settings(props))
	}
	props.Events = notificationRows(role, prefs, noticeboardSwitchShown)
	return Render(c, notifications.Settings(props))
}

// NotificationSubscribe stores this device's push subscription, in the page's language.
// @Summary Turn on notifications on this device
// @Description Sends the browser's subscription (form fields endpoint, p256dh, auth) to POST /notification/push/subscriptions with the page locale
// @Tags notifications
// @Accept x-www-form-urlencoded
// @Produce json
// @Security BearerAuth
// @Success 204 {string} string "Stored"
// @Failure 400 {object} map[string]string
// @Failure 502 {object} map[string]string
// @Router /parent/notifications/subscription [post]
// @Router /student/notifications/subscription [post]
func (h *PageHandler) NotificationSubscribe(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)

	sub := domain.PushSubscription{
		Endpoint:       strings.TrimSpace(c.FormValue("endpoint")),
		Keys:           domain.PushKeys{P256dh: c.FormValue("p256dh"), Auth: c.FormValue("auth")},
		Locale:         pushLocale(lang),
		UserAgentLabel: userAgentLabel(c.Get(fiber.HeaderUserAgent)),
	}
	if !validPushEndpoint(sub.Endpoint) || !pushKeyPattern.MatchString(sub.Keys.P256dh) || !pushKeyPattern.MatchString(sub.Keys.Auth) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": i18n.T(lang, "common.error.generic")})
	}
	if err := h.client.SubscribePush(ctx, c.Cookies("access_token"), sub); err != nil {
		return notificationFailure(c, lang, "subscribe", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// NotificationUnsubscribe deletes this device's push subscription ("Turn off on this device").
// @Summary Turn off notifications on this device
// @Description Deletes the subscription of the form field endpoint via DELETE /notification/push/subscriptions; the preferences stay
// @Tags notifications
// @Accept x-www-form-urlencoded
// @Produce json
// @Security BearerAuth
// @Success 204 {string} string "Deleted"
// @Failure 400 {object} map[string]string
// @Failure 502 {object} map[string]string
// @Router /parent/notifications/subscription [delete]
// @Router /student/notifications/subscription [delete]
func (h *PageHandler) NotificationUnsubscribe(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)

	endpoint := strings.TrimSpace(c.FormValue("endpoint"))
	if !validPushEndpoint(endpoint) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": i18n.T(lang, "common.error.generic")})
	}
	if err := h.client.UnsubscribePush(ctx, c.Cookies("access_token"), endpoint); err != nil {
		return notificationFailure(c, lang, "unsubscribe", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// NotificationPreferenceUpdate turns one event on or off for the signed-in user.
// @Summary Save one notification choice
// @Description Sends form fields event and enabled (true/false) to PUT /notification/preferences
// @Tags notifications
// @Accept x-www-form-urlencoded
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]string
// @Failure 502 {object} map[string]string
// @Router /parent/notifications/preferences [put]
// @Router /student/notifications/preferences [put]
func (h *PageHandler) NotificationPreferenceUpdate(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)

	event := c.FormValue("event")
	enabled := c.FormValue("enabled")
	if _, known := notificationEvents[event]; !known || enabled != "true" && enabled != "false" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": i18n.T(lang, "common.error.generic")})
	}
	saved, err := h.client.UpdateNotificationPreference(ctx, c.Cookies("access_token"), event, enabled == "true")
	if err != nil {
		return notificationFailure(c, lang, "save preference", err)
	}
	events := make([]fiber.Map, 0, len(saved))
	for _, pref := range saved {
		events = append(events, fiber.Map{"event": pref.Event, "enabled": pref.Enabled})
	}
	return c.JSON(fiber.Map{"events": events})
}
