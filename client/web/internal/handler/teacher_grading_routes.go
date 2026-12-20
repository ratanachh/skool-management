package handler

import "github.com/gofiber/fiber/v2"

func (h *PageHandler) setupTeacherGradingRoutes(router fiber.Router) {
	router.Get("/grading", h.TeacherGrading)
	router.Get("/grading/assignments/:assignmentId", h.TeacherAssignmentSubmissions)
	router.Post("/grading/assignments/:assignmentId/submissions/:submissionId/grade", h.TeacherGradeSubmission)
}
