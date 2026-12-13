package handler

import "github.com/gofiber/fiber/v2"

// setupTeacherExamsRoutes registers the teacher exam list and marksheet routes (INC2-08)
// on the teacher group, whose role guard answers every other role with the not-found page.
func (h *PageHandler) setupTeacherExamsRoutes(router fiber.Router) {
	router.Get("/exams", h.TeacherExams)
	router.Get("/exams/:id", h.TeacherExamMarksheet)
	router.Post("/exams/:id/marks", h.TeacherSaveMarksheet)
	router.Post("/exams/:id/publish", h.TeacherPublishExam)
}

// setupAdminExamMarksRoutes registers the school admin marksheet routes (INC2-08) on the admin group,
// whose role guard answers every other role with the not-found page.
func (h *PageHandler) setupAdminExamMarksRoutes(router fiber.Router) {
	router.Get("/exams/:id/marks", h.AdminExamMarksheet)
	router.Post("/exams/:id/marks", h.AdminSaveMarksheet)
	router.Post("/exams/:id/marks/publish", h.AdminPublishExam)
}
