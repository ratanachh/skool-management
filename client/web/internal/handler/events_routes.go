package handler

import (
	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

// calendarFeedRoute is every school role's own calendar.ics. It is one route outside the role groups
// because it is a file download, not a page; the notification service picks the events from the token.
const calendarFeedRoute = "/events/calendar.ics"

// setupAdminEventRoutes registers the admin events page on the school admin group, whose role guard
// answers every other role with the not-found page.
func (h *PageHandler) setupAdminEventRoutes(router fiber.Router) {
	router.Get("/events", h.AdminEvents)
	router.Post("/events", h.AdminCreateEvent)
	router.Get("/events/:id", h.AdminEventEdit)
	router.Post("/events/:id", h.AdminUpdateEvent)
	router.Post("/events/:id/delete", h.AdminDeleteEvent)
}

// setupEventReaderRoutes registers the read-only events page of each role's group (parent, student,
// teacher), keyed by role, and calendar.ics for those roles and the school admin.
func (h *PageHandler) setupEventReaderRoutes(router fiber.Router, authMw fiber.Handler, groups map[string]fiber.Router) {
	for role, group := range groups {
		group.Get("/events", h.eventReader(role))
	}
	roles := append([]string{"teacher", "student", "parent"}, middleware.SchoolAdminRoles...)
	router.Get(calendarFeedRoute, authMw, middleware.RequireRole(roles...), h.CalendarFeed)
}
