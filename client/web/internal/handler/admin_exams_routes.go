package handler

import "github.com/gofiber/fiber/v2"

// setupAdminExamsRoutes registers the exam setup pages (INC2-07) on the school admin group, whose
// role guard answers every other role with the not-found page (AC6).
func (h *PageHandler) setupAdminExamsRoutes(router fiber.Router) {
	router.Get("/exams", h.AdminExams)
	router.Post("/exams", h.AdminCreateExam)
	router.Get("/exams/:id", h.AdminExamDetail)
	router.Post("/exams/:id", h.AdminUpdateExam)
	router.Post("/exams/:id/schedules", h.AdminAddExamSchedule)
	router.Post("/exams/:id/schedules/:scheduleId/remove", h.AdminRemoveExamSchedule)
	router.Post("/exams/:id/grading-scale", h.AdminSetExamScale)
	router.Post("/exams/:id/grading-scale/standard", h.AdminCreateStandardScale)
	router.Get("/exams/:id/marks", h.AdminExamMarks)
	router.Post("/exams/:id/marks/save", h.AdminSaveExamMarks)
	router.Post("/exams/:id/marks/publish", h.AdminPublishExam)
}
