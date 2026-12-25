package handler

import (
	"errors"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

type AcademicHTTPHandler struct {
	svc   *service.AcademicService
	scope *service.TeacherScopeService
}

// NewAcademicHTTPHandler builds the handler. Pass WithTeacherScope to enable the teacher-scope
// routes and self checks; without it they fail closed for teachers.
func NewAcademicHTTPHandler(svc *service.AcademicService, opts ...Option) *AcademicHTTPHandler {
	h := &AcademicHTTPHandler{svc: svc}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

func (h *AcademicHTTPHandler) RegisterRoutes(router fiber.Router) {
	// Every role can read the academic structure (academic:read). Changing it is school-admin only,
	// by role as well as by permission (academic:write): a user holding a stored academic:write grant
	// and a super admin are refused, since the structure decides a teacher's scope. Teachers
	// additionally author lesson plans and study materials, and read their own schedule and dashboard.
	read := middleware.RequirePermission(rbac.PermAcademicRead)
	write := middleware.RequirePermission(rbac.PermAcademicWrite)
	admin := schoolAdminOnly
	staff := middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin)
	teacher := middleware.RequireRole(rbac.RoleTeacher)

	academic := router.Group("/academic")

	// Academic Years & Terms
	academic.Get("/years", read, h.ListAcademicYears)
	academic.Get("/years/active", read, h.GetActiveAcademicYear)
	academic.Get("/years/:id", read, h.GetAcademicYear)
	academic.Post("/years", write, admin, h.CreateAcademicYear)
	academic.Put("/years/:id", write, admin, h.UpdateAcademicYear)
	academic.Post("/years/:id/set-active", write, admin, h.SetActiveAcademicYear)
	academic.Get("/terms", read, h.ListAcademicTerms)
	academic.Post("/terms", write, admin, h.CreateAcademicTerm)
	academic.Put("/terms/:id", write, admin, h.UpdateAcademicTerm)

	// Classes & Sections
	academic.Get("/classes", read, h.ListClasses)
	academic.Get("/classes/:id", read, h.GetClass)
	academic.Post("/classes", write, admin, h.CreateClass)
	academic.Get("/sections", read, h.ListSections)
	academic.Get("/sections/:id", read, h.GetSection)
	academic.Post("/sections", write, admin, h.CreateSection)

	// Subjects Catalog
	academic.Get("/subjects", read, h.ListSubjects)
	academic.Get("/subjects/:id", read, h.GetSubject)
	academic.Post("/subjects", write, admin, h.CreateSubject)
	academic.Put("/subjects/:id", write, admin, h.UpdateSubject)
	// Archive and restore; there is no delete route: a subject is archived, never removed.
	academic.Post("/subjects/:id/archive", write, admin, h.ArchiveSubject)
	academic.Post("/subjects/:id/restore", write, admin, h.RestoreSubject)

	// Curriculum / Class-Subject Mappings
	academic.Get("/curriculum/mappings", read, h.ListClassSubjectMappings)
	academic.Post("/curriculum/mappings", write, admin, h.AssignClassSubject)
	academic.Delete("/curriculum/mappings/:id", write, admin, h.DeleteClassSubjectMapping)

	// Timetable & Scheduling
	academic.Get("/timetable/periods", read, h.ListPeriods)
	academic.Get("/timetable/periods/:id", read, h.GetPeriod)
	academic.Post("/timetable/periods", write, admin, h.CreatePeriod)
	academic.Put("/timetable/periods/:id", write, admin, h.UpdatePeriod)
	academic.Delete("/timetable/periods/:id", write, admin, h.DeletePeriod)

	academic.Get("/timetable/slots", read, h.ListSlots)
	academic.Get("/timetable/slots/:id", read, h.GetSlot)
	academic.Post("/timetable/slots", write, admin, h.AssignSlot)
	academic.Delete("/timetable/slots/:id", write, admin, h.DeleteSlot)

	academic.Get("/timetable/grid", read, h.GetClassTimetableGrid)
	// The /me routes come before :teacherId so "me" is never taken as a staff ID.
	academic.Get("/timetable/teachers/me", teacher, h.GetMyTeacherSchedule)
	academic.Get("/timetable/teachers/:teacherId", staff, h.GetTeacherSchedule)

	// Lesson Plans & Curriculum Tracking
	academic.Get("/lesson-plans", staff, h.ListLessonPlans)
	academic.Get("/lesson-plans/:id", staff, h.GetLessonPlan)
	academic.Post("/lesson-plans", staff, h.CreateLessonPlan)
	academic.Put("/lesson-plans/:id", staff, h.UpdateLessonPlan)
	academic.Delete("/lesson-plans/:id", staff, h.DeleteLessonPlan)

	// Study Materials & Digital Content
	academic.Get("/materials", read, h.ListStudyMaterials)
	academic.Get("/materials/:id", read, h.GetStudyMaterial)
	academic.Post("/materials", staff, h.CreateStudyMaterial)
	academic.Put("/materials/:id", staff, h.UpdateStudyMaterial)
	academic.Delete("/materials/:id", staff, h.DeleteStudyMaterial)

	// Teacher Academic Dashboard
	academic.Get("/teachers/me/scope", teacher, h.GetMyTeacherScope)
	academic.Get("/teachers/me/dashboard", teacher, h.GetMyTeacherDashboard)
	academic.Get("/teachers/:teacherId/dashboard", staff, h.GetTeacherDashboard)
}

// schoolAdminOnly lets only a signed-in SCHOOL_ADMIN through: 401 without a user, otherwise 403 for
// every other role. Unlike middleware.RequireRole it does not let SUPER_ADMIN through, so no
// superadmin request writes a school's academic structure.
func schoolAdminOnly(c *fiber.Ctx) error {
	if middleware.UserID(c) == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required")
	}
	if middleware.UserRole(c) != rbac.RoleSchoolAdmin {
		return response.Error(c, fiber.StatusForbidden, "Forbidden: insufficient role privileges")
	}
	return c.Next()
}

// createStatus maps the error of a create that may name a staff member: 503 when the staff lookup
// could not answer, otherwise 400.
func createStatus(err error) int {
	if errors.Is(err, domain.ErrStaffLookupUnavailable) {
		return fiber.StatusServiceUnavailable
	}
	return fiber.StatusBadRequest
}

// conflictStatus answers 409 for a request that clashes with a stored record (a double booking,
// an overlapping term, year or period, a period with lessons, a duplicate year name or subject code, a year that would exclude its
// terms), otherwise fallback. A missing parent the request
// names stays fallback (a bad request), so use it for creates.
func conflictStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, domain.ErrTeacherConflict), errors.Is(err, domain.ErrRoomConflict),
		errors.Is(err, domain.ErrClassSlotConflict), errors.Is(err, domain.ErrTermOverlap),
		errors.Is(err, domain.ErrDuplicateAcademicYear), errors.Is(err, domain.ErrCurrentCalendarConflict),
		errors.Is(err, domain.ErrYearOverlap), errors.Is(err, domain.ErrDuplicateSubjectCode),
		errors.Is(err, domain.ErrYearExcludesTerms), errors.Is(err, domain.ErrPeriodOverlap),
		errors.Is(err, domain.ErrPeriodInUse), errors.Is(err, domain.ErrDuplicateMapping):
		return fiber.StatusConflict
	default:
		return fallback
	}
}

// academicStatus is conflictStatus for a request on an existing record (an update or an
// activation): 404 when that record is missing or another school's, 409 on a clash, otherwise
// fallback.
func academicStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, domain.ErrAcademicYearNotFound), errors.Is(err, domain.ErrPeriodNotFound):
		return fiber.StatusNotFound
	default:
		return conflictStatus(err, fallback)
	}
}

// editStatus maps the error of an edit of an existing record: 404 when it is one of notFound (the
// record named by the path), 409 on a clash, 400 for any other refusal the client can read (an
// apperr), otherwise 500 (a lock wait past the context, a database failure).
func editStatus(err error, notFound error) int {
	if errors.Is(err, notFound) {
		return fiber.StatusNotFound
	}
	if status := conflictStatus(err, 0); status != 0 {
		return status
	}
	if _, ok := apperr.Message(err); ok {
		return fiber.StatusBadRequest
	}
	return fiber.StatusInternalServerError
}

// callerOf is the verified user and role of the request, for the service's ownership checks.
func callerOf(c *fiber.Ctx) service.Caller {
	return service.Caller{UserID: middleware.UserID(c), Role: middleware.UserRole(c)}
}

// lessonCreateStatus maps the error of a lesson plan or study material create: 503 and 403 as in
// lessonStatus, otherwise 400, since a parent it names that is not found is a bad request.
func lessonCreateStatus(err error) int {
	if errors.Is(err, domain.ErrLessonPlanNotFound) || errors.Is(err, domain.ErrMaterialNotFound) {
		return fiber.StatusBadRequest
	}
	return lessonStatus(err, fiber.StatusBadRequest)
}

// lessonStatus maps a lesson plan or study material error: 503 when the teacher's scope, the staff
// lookup or a learner's class lookup could not answer, 403 when a teacher writes outside their own name or grants, 404 when the
// record is missing or not the caller's to see, otherwise fallback.
func lessonStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, domain.ErrTeacherScopeUnavailable), errors.Is(err, domain.ErrStaffLookupUnavailable),
		errors.Is(err, domain.ErrLearnerScopeUnavailable):
		return fiber.StatusServiceUnavailable
	case errors.Is(err, domain.ErrNotLessonAuthor):
		return fiber.StatusForbidden
	case errors.Is(err, domain.ErrLessonPlanNotFound), errors.Is(err, domain.ErrMaterialNotFound):
		return fiber.StatusNotFound
	default:
		return fallback
	}
}
