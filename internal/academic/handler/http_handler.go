package handler

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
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
	// Every role can read the academic structure (academic:read). Changing it is school-admin only
	// (academic:write). Teachers additionally author lesson plans and study materials, and read
	// their own schedule and dashboard.
	read := middleware.RequirePermission(rbac.PermAcademicRead)
	write := middleware.RequirePermission(rbac.PermAcademicWrite)
	staff := middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin)
	teacher := middleware.RequireRole(rbac.RoleTeacher)

	academic := router.Group("/academic")

	// Academic Years & Terms
	academic.Get("/years", read, h.ListAcademicYears)
	academic.Get("/years/active", read, h.GetActiveAcademicYear)
	academic.Get("/years/:id", read, h.GetAcademicYear)
	academic.Post("/years", write, h.CreateAcademicYear)
	academic.Post("/years/:id/set-active", write, h.SetActiveAcademicYear)
	academic.Get("/terms", read, h.ListAcademicTerms)
	academic.Post("/terms", write, h.CreateAcademicTerm)

	// Classes & Sections
	academic.Get("/classes", read, h.ListClasses)
	academic.Get("/classes/:id", read, h.GetClass)
	academic.Post("/classes", write, h.CreateClass)
	academic.Get("/sections", read, h.ListSections)
	academic.Get("/sections/:id", read, h.GetSection)
	academic.Post("/sections", write, h.CreateSection)

	// Subjects Catalog
	academic.Get("/subjects", read, h.ListSubjects)
	academic.Get("/subjects/:id", read, h.GetSubject)
	academic.Post("/subjects", write, h.CreateSubject)

	// Curriculum / Class-Subject Mappings
	academic.Get("/curriculum/mappings", read, h.ListClassSubjectMappings)
	academic.Post("/curriculum/mappings", write, h.AssignClassSubject)
	academic.Delete("/curriculum/mappings/:id", write, h.DeleteClassSubjectMapping)

	// Timetable & Scheduling
	academic.Get("/timetable/periods", read, h.ListPeriods)
	academic.Get("/timetable/periods/:id", read, h.GetPeriod)
	academic.Post("/timetable/periods", write, h.CreatePeriod)
	academic.Put("/timetable/periods/:id", write, h.UpdatePeriod)
	academic.Delete("/timetable/periods/:id", write, h.DeletePeriod)

	academic.Get("/timetable/slots", read, h.ListSlots)
	academic.Get("/timetable/slots/:id", read, h.GetSlot)
	academic.Post("/timetable/slots", write, h.AssignSlot)
	academic.Delete("/timetable/slots/:id", write, h.DeleteSlot)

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

// createStatus maps the error of a create that may name a staff member: 503 when the staff lookup
// could not answer, otherwise 400.
func createStatus(err error) int {
	if errors.Is(err, domain.ErrStaffLookupUnavailable) {
		return fiber.StatusServiceUnavailable
	}
	return fiber.StatusBadRequest
}

// -------------------------------------------------------------
// Academic Years & Terms
// -------------------------------------------------------------

// ListAcademicYears godoc
// @Summary      List academic years
// @Description  Get all academic years and sessions configured for the school tenant
// @Tags         academic
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.AcademicYear}
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/years [get]
func (h *AcademicHTTPHandler) ListAcademicYears(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	years, err := h.svc.ListAcademicYears(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, years)
}

// GetActiveAcademicYear godoc
// @Summary      Get current active academic year
// @Description  Retrieve the currently active school academic year session
// @Tags         academic
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.AcademicYear}
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/years/active [get]
func (h *AcademicHTTPHandler) GetActiveAcademicYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	year, err := h.svc.GetActiveAcademicYear(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, year)
}

// GetAcademicYear godoc
// @Summary      Get academic year by ID
// @Description  Retrieve details of an academic year by its ID
// @Tags         academic
// @Produce      json
// @Param        id  path  string  true  "Academic Year ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.AcademicYear}
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/years/{id} [get]
func (h *AcademicHTTPHandler) GetAcademicYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	year, err := h.svc.GetAcademicYear(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, year)
}

// CreateAcademicYear godoc
// @Summary      Create an academic year
// @Description  Define a new school academic year calendar session
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateAcademicYearDTO true "Academic year details"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.AcademicYear}
// @Failure      400 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Router       /academic/years [post]
func (h *AcademicHTTPHandler) CreateAcademicYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateAcademicYearDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	year, err := h.svc.CreateAcademicYear(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	c.Status(fiber.StatusCreated)
	return response.Success(c, year)
}

// SetActiveAcademicYear godoc
// @Summary      Set active academic year
// @Description  Atomically switch the school tenant's active academic year
// @Tags         academic
// @Produce      json
// @Param        id path string true "Academic Year ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/years/{id}/set-active [post]
func (h *AcademicHTTPHandler) SetActiveAcademicYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	yearID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.SetActiveAcademicYear(ctx, schoolID, yearID); err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, fiber.Map{"message": "Active academic year updated successfully"})
}

// ListAcademicTerms godoc
// @Summary      List academic terms
// @Description  List terms/semesters for an academic year
// @Tags         academic
// @Produce      json
// @Param        year_id query string false "Academic Year ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.AcademicTerm}
// @Failure      500 {object} response.APIResponse
// @Router       /academic/terms [get]
func (h *AcademicHTTPHandler) ListAcademicTerms(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	yearID := c.Query("year_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	terms, err := h.svc.ListAcademicTerms(ctx, schoolID, yearID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, terms)
}

// CreateAcademicTerm godoc
// @Summary      Create an academic term / semester
// @Description  Define a semester/term window with exam dates
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateTermDTO true "Term details"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.AcademicTerm}
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/terms [post]
func (h *AcademicHTTPHandler) CreateAcademicTerm(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateTermDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	term, err := h.svc.CreateAcademicTerm(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	c.Status(fiber.StatusCreated)
	return response.Success(c, term)
}

// -------------------------------------------------------------
// Classes & Sections
// -------------------------------------------------------------

// ListClasses godoc
// @Summary      List grade classes
// @Description  Retrieve all grade levels / classes in the school
// @Tags         academic
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.GradeClass}
// @Failure      500 {object} response.APIResponse
// @Router       /academic/classes [get]
func (h *AcademicHTTPHandler) ListClasses(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	classes, err := h.svc.ListClasses(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, classes)
}

// GetClass godoc
// @Summary      Get class by ID
// @Description  Retrieve details of a specific grade class
// @Tags         academic
// @Produce      json
// @Param        id path string true "Class ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.GradeClass}
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/classes/{id} [get]
func (h *AcademicHTTPHandler) GetClass(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	class, err := h.svc.GetClass(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, class)
}

// CreateClass godoc
// @Summary      Create a grade class
// @Description  Define a new grade level / class
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateClassDTO true "Grade class payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.GradeClass}
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/classes [post]
func (h *AcademicHTTPHandler) CreateClass(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateClassDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	class, err := h.svc.CreateClass(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	c.Status(fiber.StatusCreated)
	return response.Success(c, class)
}

// ListSections godoc
// @Summary      List sections
// @Description  Retrieve sections for a class or across all classes
// @Tags         academic
// @Produce      json
// @Param        class_id query string false "Filter by Class ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.Section}
// @Failure      500 {object} response.APIResponse
// @Router       /academic/sections [get]
func (h *AcademicHTTPHandler) ListSections(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	sections, err := h.svc.ListSections(ctx, schoolID, classID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, sections)
}

// GetSection godoc
// @Summary      Get section by ID
// @Description  Retrieve details of a class section
// @Tags         academic
// @Produce      json
// @Param        id path string true "Section ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.Section}
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/sections/{id} [get]
func (h *AcademicHTTPHandler) GetSection(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	section, err := h.svc.GetSection(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, section)
}

// CreateSection godoc
// @Summary      Create a class section
// @Description  Add a new section under a grade class with capacity limits and homeroom teacher
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateSectionDTO true "Section payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.Section}
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/sections [post]
func (h *AcademicHTTPHandler) CreateSection(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateSectionDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	section, err := h.svc.CreateSection(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, createStatus(err), err)
	}
	c.Status(fiber.StatusCreated)
	return response.Success(c, section)
}

// -------------------------------------------------------------
// Subjects Catalog
// -------------------------------------------------------------

// RegisterInternalRoutes mounts the reads other services make through pkg/academicclient.
// router must already require a service token (middleware.RequireServiceToken), which also
// supplies the tenant.
func (h *AcademicHTTPHandler) RegisterInternalRoutes(router fiber.Router) {
	router.Get("/subjects", h.LookupSubjects)
	router.Get("/teachers/by-user/:userId/assignments", h.LookupTeacherScope)
	router.Get("/timetable/period-slots", h.LookupPeriodSlots)
}

// InternalSubject is the allow-listed view of a subject sent to other services.
type InternalSubject struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// LookupSubjects answers assessment-service's subject-name lookup.
// @Summary      [Internal] Look up subject codes and names by ID
// @Description  Returns the id, code and name of the school's subjects among the given ids; unknown ids
// @Description  are left out. At most 100 ids per call. Used by assessment-service to show subject names.
// @Description  The school comes from the service token.
// @Tags         internal
// @Produce      json
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        ids query string false "Comma-separated subject IDs"
// @Success      200 {object} response.APIResponse{data=[]InternalSubject}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/subjects [get]
func (h *AcademicHTTPHandler) LookupSubjects(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var ids []string
	for _, id := range strings.Split(c.Query("ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subjects, err := h.svc.ListSubjectsByIDs(ctx, schoolID, ids)
	if err != nil {
		if errors.Is(err, service.ErrTooManySubjectIDs) {
			return response.FromError(c, fiber.StatusBadRequest, err)
		}
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	out := make([]InternalSubject, 0, len(subjects))
	for _, s := range subjects {
		out = append(out, InternalSubject{ID: s.ID, Code: s.Code, Name: s.Name})
	}
	return response.Success(c, out)
}

// ListSubjects godoc
// @Summary      List subject catalog
// @Description  Get all academic subjects, course codes, credit hours, and pass marks
// @Tags         academic
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.Subject}
// @Failure      500 {object} response.APIResponse
// @Router       /academic/subjects [get]
func (h *AcademicHTTPHandler) ListSubjects(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subjects, err := h.svc.ListSubjects(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, subjects)
}

// GetSubject godoc
// @Summary      Get subject by ID
// @Description  Retrieve details of an academic subject
// @Tags         academic
// @Produce      json
// @Param        id path string true "Subject ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.Subject}
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/subjects/{id} [get]
func (h *AcademicHTTPHandler) GetSubject(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subject, err := h.svc.GetSubject(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, subject)
}

// CreateSubject godoc
// @Summary      Create a subject
// @Description  Add a new subject to the school catalog
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateSubjectDTO true "Subject payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.Subject}
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/subjects [post]
func (h *AcademicHTTPHandler) CreateSubject(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateSubjectDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subject, err := h.svc.CreateSubject(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	c.Status(fiber.StatusCreated)
	return response.Success(c, subject)
}

// -------------------------------------------------------------
// Curriculum / Class-Subject Mappings
// -------------------------------------------------------------

// ListClassSubjectMappings godoc
// @Summary      List curriculum mappings
// @Description  Get subject assignments and designated teachers for classes and sections
// @Tags         academic
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.ClassSubjectMapping}
// @Failure      500 {object} response.APIResponse
// @Router       /academic/curriculum/mappings [get]
func (h *AcademicHTTPHandler) ListClassSubjectMappings(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	mappings, err := h.svc.ListClassSubjectMappings(ctx, schoolID, classID, sectionID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, mappings)
}

// AssignClassSubject godoc
// @Summary      Assign subject to class/section
// @Description  Map a subject and optional teacher to a class or section
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.AssignClassSubjectDTO true "Mapping payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.ClassSubjectMapping}
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/curriculum/mappings [post]
func (h *AcademicHTTPHandler) AssignClassSubject(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.AssignClassSubjectDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	mapping, err := h.svc.AssignClassSubject(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, createStatus(err), err)
	}
	c.Status(fiber.StatusCreated)
	return response.Success(c, mapping)
}

// DeleteClassSubjectMapping godoc
// @Summary      Remove curriculum mapping
// @Description  Unassign a subject from a class/section
// @Tags         academic
// @Produce      json
// @Param        id path string true "Mapping ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/curriculum/mappings/{id} [delete]
func (h *AcademicHTTPHandler) DeleteClassSubjectMapping(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteClassSubjectMapping(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Curriculum mapping deleted successfully"})
}

// -------------------------------------------------------------
// Timetable Periods (Bell Schedule) Handlers
// -------------------------------------------------------------

// ListPeriods godoc
// @Summary      List timetable periods
// @Description  Get configured daily bell schedule periods and recess slots
// @Tags         timetable
// @Produce      json
// @Param        day query string false "Filter by Day of Week (e.g. MONDAY, FRIDAY, ALL)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.TimetablePeriod}
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods [get]
func (h *AcademicHTTPHandler) ListPeriods(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	day := c.Query("day")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	periods, err := h.svc.ListPeriods(ctx, schoolID, day)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, periods)
}

// GetPeriod godoc
// @Summary      Get timetable period by ID
// @Description  Retrieve details of a single timetable bell period
// @Tags         timetable
// @Produce      json
// @Param        id path string true "Period ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TimetablePeriod}
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods/{id} [get]
func (h *AcademicHTTPHandler) GetPeriod(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	period, err := h.svc.GetPeriod(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, period)
}

// CreatePeriod godoc
// @Summary      Create a timetable period
// @Description  Add a new period or break to the school's bell schedule
// @Tags         timetable
// @Accept       json
// @Produce      json
// @Param        request body service.CreatePeriodDTO true "Period payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.TimetablePeriod}
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods [post]
func (h *AcademicHTTPHandler) CreatePeriod(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreatePeriodDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	period, err := h.svc.CreatePeriod(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, period)
}

// UpdatePeriod godoc
// @Summary      Update timetable period
// @Description  Update period timings, numbering, or type
// @Tags         timetable
// @Accept       json
// @Produce      json
// @Param        id path string true "Period ID"
// @Param        request body service.UpdatePeriodDTO true "Update period payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TimetablePeriod}
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods/{id} [put]
func (h *AcademicHTTPHandler) UpdatePeriod(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdatePeriodDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	period, err := h.svc.UpdatePeriod(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, period)
}

// DeletePeriod godoc
// @Summary      Delete timetable period
// @Description  Remove a bell schedule period
// @Tags         timetable
// @Produce      json
// @Param        id path string true "Period ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods/{id} [delete]
func (h *AcademicHTTPHandler) DeletePeriod(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeletePeriod(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Timetable period deleted successfully"})
}

// -------------------------------------------------------------
// Timetable Slots Handlers
// -------------------------------------------------------------

// ListSlots godoc
// @Summary      List timetable slots
// @Description  Query timetable slots by class, section, teacher, or day
// @Tags         timetable
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        teacher_id query string false "Teacher ID filter"
// @Param        day query string false "Day of week filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.TimetableSlot}
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/slots [get]
func (h *AcademicHTTPHandler) ListSlots(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	teacherID := c.Query("teacher_id")
	day := c.Query("day")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	slots, err := h.svc.ListSlots(ctx, schoolID, classID, sectionID, teacherID, day)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, slots)
}

// GetSlot godoc
// @Summary      Get timetable slot by ID
// @Description  Retrieve details of a single scheduled slot
// @Tags         timetable
// @Produce      json
// @Param        id path string true "Slot ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TimetableSlot}
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/slots/{id} [get]
func (h *AcademicHTTPHandler) GetSlot(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	slot, err := h.svc.GetSlot(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, slot)
}

// AssignSlot godoc
// @Summary      Assign timetable slot
// @Description  Schedule a class period slot with automatic teacher and room conflict detection
// @Tags         timetable
// @Accept       json
// @Produce      json
// @Param        request body service.AssignSlotDTO true "Slot assignment payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.TimetableSlot}
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/timetable/slots [post]
func (h *AcademicHTTPHandler) AssignSlot(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.AssignSlotDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	slot, err := h.svc.AssignSlot(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, createStatus(err), err)
	}
	return response.Created(c, slot)
}

// DeleteSlot godoc
// @Summary      Delete timetable slot
// @Description  Unassign a scheduled timetable period slot
// @Tags         timetable
// @Produce      json
// @Param        id path string true "Slot ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/slots/{id} [delete]
func (h *AcademicHTTPHandler) DeleteSlot(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteSlot(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Timetable slot deleted successfully"})
}

// -------------------------------------------------------------
// Schedule Viewers & Aggregation Handlers
// -------------------------------------------------------------

// GetClassTimetableGrid godoc
// @Summary      Get class weekly timetable grid
// @Description  Retrieve structured 2D schedule grid (Days x Periods) for a grade class or section
// @Tags         timetable
// @Produce      json
// @Param        class_id query string true "Class ID"
// @Param        section_id query string false "Section ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TimetableGrid}
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/grid [get]
func (h *AcademicHTTPHandler) GetClassTimetableGrid(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")

	if classID == "" {
		return response.Error(c, fiber.StatusBadRequest, "class_id query parameter is required")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	grid, err := h.svc.GetClassTimetableGrid(ctx, schoolID, classID, sectionID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, grid)
}

// GetTeacherSchedule godoc
// @Summary      Get teacher individual schedule
// @Description  Retrieve weekly scheduled periods and total teaching load for a specific teacher
// @Tags         timetable
// @Produce      json
// @Description  A TEACHER may read only their own staff ID (else 403; use /academic/timetable/teachers/me);
// @Description  SCHOOL_ADMIN any teacher of the school. 503 when a teacher's permissions cannot be checked.
// @Param        teacherId path string true "Teacher staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TeacherSchedule}
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/timetable/teachers/{teacherId} [get]
func (h *AcademicHTTPHandler) GetTeacherSchedule(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := c.Params("teacherId")

	if teacherID == "" {
		return response.Error(c, fiber.StatusBadRequest, "teacherId path parameter is required")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.scope.AuthorizeTeacherRecord(ctx, schoolID, middleware.UserID(c), middleware.UserRole(c), teacherID); err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusForbidden), err)
	}

	schedule, err := h.svc.GetTeacherSchedule(ctx, schoolID, teacherID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, schedule)
}

// -------------------------------------------------------------
// Lesson Plans & Curriculum Tracking Handlers
// -------------------------------------------------------------

// ListLessonPlans godoc
// @Summary      List lesson plans
// @Description  Retrieve structured curriculum lesson plans filtered by teacher, class, subject, or status
// @Tags         lesson-plans
// @Produce      json
// @Param        teacher_id query string false "Teacher ID filter"
// @Param        class_id query string false "Class ID filter"
// @Param        subject_id query string false "Subject ID filter"
// @Param        status query string false "Status filter (PLANNED, IN_PROGRESS, COMPLETED, DRAFT)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/lesson-plans [get]
func (h *AcademicHTTPHandler) ListLessonPlans(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := c.Query("teacher_id")
	classID := c.Query("class_id")
	subjectID := c.Query("subject_id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListLessonPlans(ctx, schoolID, teacherID, classID, subjectID, status)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetLessonPlan godoc
// @Summary      Get lesson plan by ID
// @Description  Retrieve detailed lesson plan objectives, activities, resources, and completion status
// @Tags         lesson-plans
// @Produce      json
// @Param        id path string true "Lesson Plan ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/lesson-plans/{id} [get]
func (h *AcademicHTTPHandler) GetLessonPlan(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	plan, err := h.svc.GetLessonPlan(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, plan)
}

// CreateLessonPlan godoc
// @Summary      Create lesson plan
// @Description  Add a new structured curriculum lesson plan with learning objectives and planned activities
// @Tags         lesson-plans
// @Accept       json
// @Produce      json
// @Param        request body service.CreateLessonPlanDTO true "Lesson plan payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/lesson-plans [post]
func (h *AcademicHTTPHandler) CreateLessonPlan(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateLessonPlanDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	plan, err := h.svc.CreateLessonPlan(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, createStatus(err), err)
	}
	return response.Created(c, plan)
}

// UpdateLessonPlan godoc
// @Summary      Update lesson plan
// @Description  Modify lesson plan details, update completion percentage, or mark as completed
// @Tags         lesson-plans
// @Accept       json
// @Produce      json
// @Param        id path string true "Lesson Plan ID"
// @Param        request body service.UpdateLessonPlanDTO true "Lesson plan update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/lesson-plans/{id} [put]
func (h *AcademicHTTPHandler) UpdateLessonPlan(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateLessonPlanDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	plan, err := h.svc.UpdateLessonPlan(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, plan)
}

// DeleteLessonPlan godoc
// @Summary      Delete lesson plan
// @Description  Remove a lesson plan from the curriculum registry
// @Tags         lesson-plans
// @Produce      json
// @Param        id path string true "Lesson Plan ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/lesson-plans/{id} [delete]
func (h *AcademicHTTPHandler) DeleteLessonPlan(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteLessonPlan(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Lesson plan deleted successfully"})
}

// -------------------------------------------------------------
// Study Materials & Digital Content Handlers
// -------------------------------------------------------------

// ListStudyMaterials godoc
// @Summary      List study materials
// @Description  Retrieve downloadable educational digital resources filtered by subject, class, or teacher
// @Tags         study-materials
// @Produce      json
// @Param        teacher_id query string false "Teacher ID filter"
// @Param        class_id query string false "Class ID filter"
// @Param        subject_id query string false "Subject ID filter"
// @Param        status query string false "Status filter (PUBLISHED, DRAFT, SCHEDULED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/materials [get]
func (h *AcademicHTTPHandler) ListStudyMaterials(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := c.Query("teacher_id")
	classID := c.Query("class_id")
	subjectID := c.Query("subject_id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListStudyMaterials(ctx, schoolID, teacherID, classID, subjectID, status)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetStudyMaterial godoc
// @Summary      Get study material by ID
// @Description  Retrieve study material details and increment download counter
// @Tags         study-materials
// @Produce      json
// @Param        id path string true "Study Material ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/materials/{id} [get]
func (h *AcademicHTTPHandler) GetStudyMaterial(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	material, err := h.svc.GetStudyMaterial(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, material)
}

// CreateStudyMaterial godoc
// @Summary      Upload study material
// @Description  Publish a new digital learning resource (PDF, presentation, worksheet, or video link)
// @Tags         study-materials
// @Accept       json
// @Produce      json
// @Param        request body service.CreateStudyMaterialDTO true "Study material payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/materials [post]
func (h *AcademicHTTPHandler) CreateStudyMaterial(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateStudyMaterialDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	material, err := h.svc.CreateStudyMaterial(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, createStatus(err), err)
	}
	return response.Created(c, material)
}

// UpdateStudyMaterial godoc
// @Summary      Update study material
// @Description  Modify study material metadata, publishing schedule, or resource URL
// @Tags         study-materials
// @Accept       json
// @Produce      json
// @Param        id path string true "Study Material ID"
// @Param        request body service.UpdateStudyMaterialDTO true "Update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/materials/{id} [put]
func (h *AcademicHTTPHandler) UpdateStudyMaterial(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateStudyMaterialDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	material, err := h.svc.UpdateStudyMaterial(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, material)
}

// DeleteStudyMaterial godoc
// @Summary      Delete study material
// @Description  Remove a study material document from the digital repository
// @Tags         study-materials
// @Produce      json
// @Param        id path string true "Study Material ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/materials/{id} [delete]
func (h *AcademicHTTPHandler) DeleteStudyMaterial(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteStudyMaterial(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Study material deleted successfully"})
}

// -------------------------------------------------------------
// Teacher Academic Dashboard Handlers
// -------------------------------------------------------------

// GetTeacherDashboard godoc
// @Summary      Get teacher academic dashboard
// @Description  Retrieve educator workspace overview: today's scheduled classes, current & next periods, syllabus completion rates, and quick action metrics
// @Tags         teachers
// @Produce      json
// @Description  A TEACHER may read only their own staff ID (else 403; use /academic/teachers/me/dashboard);
// @Description  SCHOOL_ADMIN any teacher of the school. 503 when a teacher's permissions cannot be checked.
// @Param        teacherId path string true "Teacher staff ID"
// @Param        date query string false "Date (YYYY-MM-DD, defaults to today)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/teachers/{teacherId}/dashboard [get]
func (h *AcademicHTTPHandler) GetTeacherDashboard(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := c.Params("teacherId")
	dateStr := c.Query("date")

	var targetDate time.Time
	if dateStr != "" {
		parsed, err := time.Parse("2006-01-02", dateStr)
		if err == nil {
			targetDate = parsed
		}
	}
	if targetDate.IsZero() {
		targetDate = time.Now()
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if teacherID == "" {
		return response.Error(c, fiber.StatusBadRequest, "teacherId path parameter is required")
	}
	if err := h.scope.AuthorizeTeacherRecord(ctx, schoolID, middleware.UserID(c), middleware.UserRole(c), teacherID); err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusForbidden), err)
	}

	dashboard, err := h.svc.GetTeacherDashboard(ctx, schoolID, teacherID, targetDate)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, dashboard)
}
