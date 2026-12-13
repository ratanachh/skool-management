package handler

import "github.com/gofiber/fiber/v2"

// setupTeacherExamsRoutes registers the teacher exam list and marksheet routes on the teacher group.
func (h *PageHandler) setupTeacherExamsRoutes(router fiber.Router) {
	router.Get("/exams", h.TeacherExams)
	router.Get("/exams/:id", h.TeacherExamMarks)
	router.Post("/exams/:id/save", h.TeacherSaveExamMarks)
	router.Post("/exams/:id/publish", h.TeacherPublishExam)
}
