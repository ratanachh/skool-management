package handler

import "github.com/gofiber/fiber/v2"

// setupAdminNoticeRoutes registers the admin noticeboard on the school admin group, whose role
// guard answers every other role with the not-found page.
func (h *PageHandler) setupAdminNoticeRoutes(router fiber.Router) {
	router.Get("/notices", h.AdminNotices)
	router.Post("/notices", h.AdminCreateNotice)
	router.Get("/notices/:id", h.AdminNoticeEdit)
	router.Post("/notices/:id", h.AdminUpdateNotice)
	router.Post("/notices/:id/delete", h.AdminDeleteNotice)
}

// setupNoticeReaderRoutes registers the read-only noticeboard of a parent, student or teacher group.
func (h *PageHandler) setupNoticeReaderRoutes(router fiber.Router, role string) {
	router.Get("/notices", h.noticeReader(role))
}
