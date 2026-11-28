package handler

import "github.com/gofiber/fiber/v2"

// setupStudentAssignmentRoutes registers student assignment routes (INC1-23). The list,
// GET /student/assignments, is registered in SetupRoutes; this adds the read-only detail.
func (h *PageHandler) setupStudentAssignmentRoutes(router fiber.Router) {
	router.Get("/assignments/:assignmentId", h.StudentAssignmentDetail)
}
