package handler

import "github.com/gofiber/fiber/v2"

// setupNotificationRoutes registers the notification settings page and the calls its script makes
// (S-NOTIF) under a role group that gets pushes: /parent or /student. The group already requires
// the session and the role. The script reads the public key itself, through this site's /api/v1
// gateway proxy (GET /api/v1/notification/push/public-key).
func (h *PageHandler) setupNotificationRoutes(router fiber.Router, role string) {
	router.Get("/notifications", h.notificationSettings(role))
	router.Post("/notifications/subscription", h.NotificationSubscribe)
	router.Delete("/notifications/subscription", h.NotificationUnsubscribe)
	router.Put("/notifications/preferences", h.NotificationPreferenceUpdate)
}
