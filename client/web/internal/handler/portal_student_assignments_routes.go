package handler

import "github.com/gofiber/fiber/v2"

// setupStudentAssignmentRoutes registers student assignment routes (INC1-23). The list,
// GET /student/assignments, is registered in SetupRoutes; this adds the detail and the hand-in form.
func (h *PageHandler) setupStudentAssignmentRoutes(router fiber.Router) {
	router.Get("/assignments/:assignmentId", h.StudentAssignmentDetail)
	router.Post("/assignments/:assignmentId/submission", h.StudentSubmitHomework)
}
