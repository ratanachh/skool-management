package handler

import "github.com/gofiber/fiber/v2"

// setupAdminEventRoutes registers the admin events page on the school admin group, whose role guard
// answers every other role with the not-found page. calendar.ics comes before /events/:id.
func (h *PageHandler) setupAdminEventRoutes(router fiber.Router) {
	router.Get("/events", h.AdminEvents)
	router.Post("/events", h.AdminCreateEvent)
	router.Get("/events/calendar.ics", h.CalendarFeed)
	router.Get("/events/:id", h.AdminEventEdit)
	router.Post("/events/:id", h.AdminUpdateEvent)
	router.Post("/events/:id/delete", h.AdminDeleteEvent)
}

// setupEventReaderRoutes registers the read-only events page and calendar.ics of each role's group
// (parent, student, teacher), keyed by role.
func (h *PageHandler) setupEventReaderRoutes(groups map[string]fiber.Router) {
	for role, router := range groups {
		router.Get("/events", h.eventReader(role))
		router.Get("/events/calendar.ics", h.CalendarFeed)
	}
}
