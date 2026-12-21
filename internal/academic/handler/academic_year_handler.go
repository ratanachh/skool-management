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
// @Failure      401 {object} response.APIResponse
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

// InternalCurrentYear is the allow-listed view of the current academic year sent to other services.
// Exists is false, with no dates, when the school has none: an answer, so a 404 (an older service
// without this route) is never read as "no year".
type InternalCurrentYear struct {
	Exists    bool   `json:"exists"`
	StartDate string `json:"start_date"` // YYYY-MM-DD
	EndDate   string `json:"end_date"`   // YYYY-MM-DD
}

// LookupCurrentYear answers assessment-service's attendance date window for a school admin.
// @Summary      [Internal] The school's current academic year dates
// @Description  Start and end date of the current academic year of the school named by the service token;
// @Description  exists is false when the school has no current academic year. Not routed by the API gateway.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Success      200 {object} response.APIResponse{data=InternalCurrentYear}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/academic-years/current [get]
func (h *AcademicHTTPHandler) LookupCurrentYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	year, err := h.svc.GetActiveAcademicYear(ctx, schoolID)
	if errors.Is(err, domain.ErrAcademicYearNotFound) {
		return response.Success(c, InternalCurrentYear{})
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, InternalCurrentYear{
		Exists:    true,
		StartDate: year.StartDate.Format("2006-01-02"),
		EndDate:   year.EndDate.Format("2006-01-02"),
	})
}

// GetAcademicYear godoc
// @Summary      Get academic year by ID
// @Description  Retrieve details of an academic year by its ID
// @Tags         academic
// @Produce      json
// @Param        id  path  string  true  "Academic Year ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.AcademicYear}
// @Failure      401 {object} response.APIResponse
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
// @Description  Define a new school academic year calendar session. With is_current the school's previous
// @Description  current year is cleared in the same transaction, so the last one created or activated is current.
// @Description  Optional terms are saved with the year in the same transaction (at most 20, at most one current);
// @Description  the answer then includes them. A name or dates shared with another year of the school answer 409.
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateAcademicYearDTO true "Academic year details"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.AcademicYear}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/years [post]
func (h *AcademicHTTPHandler) CreateAcademicYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateAcademicYearDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	year, err := h.svc.CreateAcademicYear(ctx, schoolID, middleware.UserID(c), dto)
	if err != nil {
		return response.FromError(c, academicStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, year)
}

// UpdateAcademicYear godoc
// @Summary      Edit an academic year
// @Description  Replace the year's name and dates, and the name and dates of the terms of the year listed in terms,
// @Description  judged together on the end state; unlisted terms are kept. A rule is judged only when the request
// @Description  changes one of its inputs. A listed term whose dates move must keep its own exam window: an exam date
// @Description  that lay within the term stays within it (400 "exam dates must lie within the term"; one already outside
// @Description  does not block). Never changes is_current, the school, a term's year or updated_at.
// @Description  School admins only. The answer includes terms (all terms of the year) only when terms were sent.
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        id      path string                        true "Academic Year ID"
// @Param        request body service.UpdateAcademicYearDTO true "New name and dates, with optional terms"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.AcademicYear}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/years/{id} [put]
func (h *AcademicHTTPHandler) UpdateAcademicYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateAcademicYearDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	year, err := h.svc.UpdateAcademicYear(ctx, schoolID, middleware.UserID(c), id, dto)
	if err != nil {
		return response.FromError(c, editStatus(err, domain.ErrAcademicYearNotFound), err)
	}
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
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/years/{id}/set-active [post]
func (h *AcademicHTTPHandler) SetActiveAcademicYear(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	yearID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.SetActiveAcademicYear(ctx, schoolID, middleware.UserID(c), yearID); err != nil {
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
// @Failure      401 {object} response.APIResponse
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
// @Description  Define a semester/term window with exam dates. With is_current the year's previous current
// @Description  term is cleared in the same transaction; other years keep theirs.
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateTermDTO true "Term details"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.AcademicTerm}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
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

	term, err := h.svc.CreateAcademicTerm(ctx, schoolID, middleware.UserID(c), dto)
	if err != nil {
		return response.FromError(c, conflictStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, term)
}

// UpdateAcademicTerm godoc
// @Summary      Edit an academic term
// @Description  Replace the term's name and dates. Changed dates must lie within the term's year and share no day
// @Description  with another term of the year, and an exam date that lay within the term must stay within it (400
// @Description  "exam dates must lie within the term"; one already outside does not block). Never changes the
// @Description  term's year, is_current, exam dates or updated_at.
// @Description  School admins only.
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        id      path string                true "Academic Term ID"
// @Param        request body service.UpdateTermDTO true "New name and dates"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.AcademicTerm}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/terms/{id} [put]
func (h *AcademicHTTPHandler) UpdateAcademicTerm(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateTermDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	term, err := h.svc.UpdateAcademicTerm(ctx, schoolID, middleware.UserID(c), id, dto)
	if err != nil {
		return response.FromError(c, editStatus(err, domain.ErrAcademicTermNotFound), err)
	}
	return response.Success(c, term)
}

// InternalTerm is the allow-listed view of a term sent to other services: its ID and dates only.
type InternalTerm struct {
	ID        string `json:"id"`
	StartDate string `json:"start_date"` // YYYY-MM-DD
	EndDate   string `json:"end_date"`   // YYYY-MM-DD
}

// LookupTerms answers assessment-service's term-dates lookup.
// @Summary      [Internal] Look up term dates by ID
// @Description  Returns the id, start_date and end_date (YYYY-MM-DD) of the school's terms among the given ids; unknown ids
// @Description  and other schools' terms are left out. At most 100 ids per call. Used by assessment-service to keep exam
// @Description  dates within the exam's term. The school comes from the service token.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        ids query string false "Comma-separated term IDs"
// @Success      200 {object} response.APIResponse{data=[]InternalTerm}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/terms [get]
func (h *AcademicHTTPHandler) LookupTerms(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var ids []string
	for _, id := range strings.Split(c.Query("ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	terms, err := h.svc.ListAcademicTermsByIDs(ctx, schoolID, ids)
	if err != nil {
		if errors.Is(err, service.ErrTooManyTermIDs) {
			return response.FromError(c, fiber.StatusBadRequest, err)
		}
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	out := make([]InternalTerm, 0, len(terms))
	for _, t := range terms {
		out = append(out, InternalTerm{ID: t.ID, StartDate: t.StartDate.Format(time.DateOnly), EndDate: t.EndDate.Format(time.DateOnly)})
	}
	return response.Success(c, out)
}
