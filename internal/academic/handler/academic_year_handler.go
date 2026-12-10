package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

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
		return response.FromError(c, academicStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, year)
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
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/years/{id}/set-active [post]
func (h *AcademicHTTPHandler) SetActiveAcademicYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	yearID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.SetActiveAcademicYear(ctx, schoolID, yearID); err != nil {
		return response.FromError(c, academicStatus(err, fiber.StatusBadRequest), err)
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
		return response.FromError(c, conflictStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, term)
}
