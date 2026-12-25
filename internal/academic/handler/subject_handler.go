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
	"github.com/ratanachh/skool-management/pkg/response"
)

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
	router.Get("/academic-years/current", h.LookupCurrentYear)
	router.Get("/terms", h.LookupTerms)
}

// InternalSubject is the allow-listed view of a subject sent to other services.
type InternalSubject struct {
	ID     string `json:"id"`
	Code   string `json:"code"`
	Name   string `json:"name"`
	NameKm string `json:"name_km"` // Khmer name, "" when none
	// Archived is true for an archived subject. The lookup still resolves it (names of existing rows,
	// ADR-006 section 2); assessment refuses it on new creates.
	Archived bool `json:"archived"`
}

// LookupSubjects answers assessment-service's subject-name lookup.
// @Summary      [Internal] Look up subject codes and names by ID
// @Description  Returns the id, code, name and Khmer name (name_km, "" when none) of the school's subjects among the given ids; unknown ids
// @Description  are left out. Archived subjects are included, with archived true. At most 100 ids per call. Used by assessment-service
// @Description  to show subject names and to refuse an archived subject on new creates.
// @Description  The school comes from the service token.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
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
		out = append(out, InternalSubject{ID: s.ID, Code: s.Code, Name: s.Name, NameKm: s.NameKm, Archived: s.ArchivedAt != nil})
	}
	return response.Success(c, out)
}

// ListSubjects godoc
// @Summary      List subject catalog
// @Description  Get the school's active academic subjects, course codes, credit hours, and pass marks. Each subject
// @Description  carries name_km, its Khmer name ("" when none), and archived_at (null while active). Archived subjects
// @Description  are left out unless archived=include (the setup page); any other value of archived is ignored.
// @Tags         academic
// @Produce      json
// @Param        archived query string false "include: list archived subjects too" Enums(include)
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.Subject}
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/subjects [get]
func (h *AcademicHTTPHandler) ListSubjects(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	includeArchived := c.Query("archived") == "include"
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subjects, err := h.svc.ListSubjects(ctx, schoolID, includeArchived)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, subjects)
}

// GetSubject godoc
// @Summary      Get subject by ID
// @Description  Retrieve details of an academic subject, with its Khmer name (name_km, "" when none)
// @Tags         academic
// @Produce      json
// @Param        id path string true "Subject ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.Subject}
// @Failure      401 {object} response.APIResponse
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
// @Description  Add a new subject to the school catalog. A code another subject of the school has answers 409.
// @Description  name_km (optional Khmer name) is trimmed; over 100 characters answers 400.
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateSubjectDTO true "Subject payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.Subject}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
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

	subject, err := h.svc.CreateSubject(ctx, schoolID, middleware.UserID(c), dto)
	if err != nil {
		return response.FromError(c, conflictStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, subject)
}

// UpdateSubject godoc
// @Summary      Edit a subject
// @Description  Replace the subject's code and name; no other field changes. A code another subject of the school
// @Description  has answers 409. name_km (Khmer name, trimmed, at most 100 characters, else 400): absent keeps the
// @Description  stored value, "" clears it. School admins only.
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        id      path string                   true "Subject ID"
// @Param        request body service.UpdateSubjectDTO true "New code, name and optional Khmer name"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.Subject}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/subjects/{id} [put]
func (h *AcademicHTTPHandler) UpdateSubject(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateSubjectDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subject, err := h.svc.UpdateSubject(ctx, schoolID, middleware.UserID(c), id, dto)
	if err != nil {
		return response.FromError(c, editStatus(err, domain.ErrSubjectNotFound), err)
	}
	return response.Success(c, subject)
}

// ArchiveSubject godoc
// @Summary      Archive a subject
// @Description  Archive the subject: it leaves the subject list (unless archived=include) and no new class mapping,
// @Description  timetable slot, lesson plan or study material may name it (400 "subject is archived"). Existing uses,
// @Description  marks and history stay as they are, and the subject stays readable by ID. Idempotent: archiving an
// @Description  archived subject answers 200 and publishes no event. No body. School admins only.
// @Tags         academic
// @Produce      json
// @Param        id path string true "Subject ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.Subject}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/subjects/{id}/archive [post]
func (h *AcademicHTTPHandler) ArchiveSubject(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subject, err := h.svc.ArchiveSubject(ctx, schoolID, middleware.UserID(c), id)
	if err != nil {
		return response.FromError(c, editStatus(err, domain.ErrSubjectNotFound), err)
	}
	return response.Success(c, subject)
}

// RestoreSubject godoc
// @Summary      Restore an archived subject
// @Description  Make an archived subject active again: it is listed and may be used by new records. Idempotent:
// @Description  restoring an active subject answers 200 and publishes no event. No body. School admins only.
// @Tags         academic
// @Produce      json
// @Param        id path string true "Subject ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.Subject}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/subjects/{id}/restore [post]
func (h *AcademicHTTPHandler) RestoreSubject(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subject, err := h.svc.RestoreSubject(ctx, schoolID, middleware.UserID(c), id)
	if err != nil {
		return response.FromError(c, editStatus(err, domain.ErrSubjectNotFound), err)
	}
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
// @Failure      401 {object} response.APIResponse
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
// @Description  An archived subject is refused with 400 "subject is archived" and nothing is written.
// @Description  The teacher must be an ACTIVE TEACHER of the school (else 400); 503 when that cannot be checked.
// @Description  A second mapping of the same teacher to the same subject of the same class or section is 409.
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.AssignClassSubjectDTO true "Mapping payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.ClassSubjectMapping}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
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

	mapping, err := h.svc.AssignClassSubject(ctx, schoolID, middleware.UserID(c), dto)
	if err != nil {
		return response.FromError(c, conflictStatus(err, createStatus(err)), err)
	}
	return response.Created(c, mapping)
}

// DeleteClassSubjectMapping godoc
// @Summary      Remove curriculum mapping
// @Description  Unassign a subject from a class/section
// @Tags         academic
// @Produce      json
// @Param        id path string true "Mapping ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/curriculum/mappings/{id} [delete]
func (h *AcademicHTTPHandler) DeleteClassSubjectMapping(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteClassSubjectMapping(ctx, schoolID, middleware.UserID(c), id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Curriculum mapping deleted successfully"})
}
