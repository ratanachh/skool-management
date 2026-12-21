package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// -------------------------------------------------------------
// Performance Reviews Handlers
// -------------------------------------------------------------

// CreateReview godoc
// @Summary      Record staff performance appraisal
// @Description  Add an annual/periodic performance evaluation with 1-5 rating and goals. The reviewer is the
// @Description  caller (never the body); nobody may review their own staff record (403).
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.CreateReviewDTO true "Performance review payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/reviews [post]
func (h *MemberHTTPHandler) CreateReview(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	staffID := c.Params("id")
	var dto service.CreateReviewDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	// The reviewer is the caller, never a name in the body.
	dto.ReviewerID = middleware.UserID(c)
	review, err := h.svc.CreateReview(ctx, schoolID, staffID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, review)
}

// ListReviews godoc
// @Summary      List staff performance reviews
// @Description  Get historical evaluations and ratings for a staff member
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/reviews [get]
func (h *MemberHTTPHandler) ListReviews(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	staffID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	reviews, err := h.svc.ListReviews(ctx, schoolID, staffID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, reviews)
}
