package handler

import "github.com/gofiber/fiber/v2"

// setupAdminRoutes registers the school admin pages on a group that already requires the role.
func (h *PageHandler) setupAdminRoutes(adminGroup fiber.Router) {
	adminGroup.Get("/", h.AdminOverview)

	adminGroup.Get("/students", h.AdminStudents)
	adminGroup.Get("/students/table", h.AdminStudentsTable)
	adminGroup.Get("/students/:id", h.AdminStudentDetail)
	adminGroup.Post("/students", h.AdminCreateStudent)

	adminGroup.Get("/teachers", h.AdminTeachers)
	adminGroup.Get("/teachers/table", h.AdminTeachersTable)
	adminGroup.Get("/teachers/:id", h.AdminTeacherDetail)
	adminGroup.Post("/teachers", h.AdminCreateTeacher)

	adminGroup.Get("/classes", h.AdminClasses)
	adminGroup.Post("/classes", h.AdminCreateClass)
	adminGroup.Post("/sections", h.AdminCreateSection)

	adminGroup.Get("/attendance", h.AdminAttendance)

	adminGroup.Get("/settings", h.AdminSettings)
	adminGroup.Put("/settings", h.AdminUpdateSettings)
	adminGroup.Post("/settings/logo", h.AdminUploadLogo)
	adminGroup.Delete("/settings/logo", h.AdminDeleteLogo)
	adminGroup.Put("/settings/smtp", h.AdminUpdateSMTP)
	adminGroup.Delete("/settings/smtp", h.AdminResetSMTP)
}
