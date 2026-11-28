package handler

import "github.com/gofiber/fiber/v2"

// setupStudentGradeRoutes registers student grade routes (INC1-24).
// GET /student/grades (?exam=) is the existing route in page_handler.go and is served by
// StudentGrades (api-contract section 4); the story adds no new web route.
func (h *PageHandler) setupStudentGradeRoutes(router fiber.Router) {
}
