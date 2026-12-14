package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// PushHTTPHandler exposes Web Push subscription and preference endpoints.
type PushHTTPHandler struct {
	svc *service.PushService
}

// NewPushHTTPHandler creates a PushHTTPHandler backed by svc.
func NewPushHTTPHandler(svc *service.PushService) *PushHTTPHandler {
	return &PushHTTPHandler{svc: svc}
}

// RegisterRoutes mounts the /notification/push/* and /notification/preferences routes.
// Only PARENT and STUDENT callers are permitted in Increment 2.
func (h *PushHTTPHandler) RegisterRoutes(router fiber.Router) {
	notif := router.Group("/notification", middleware.RequireRole(rbac.RoleParent, rbac.RoleStudent))

	push := notif.Group("/push")
	push.Get("/public-key", h.GetPublicKey)
	push.Post("/subscriptions", h.Subscribe)
	push.Delete("/subscriptions", h.Unsubscribe)
	push.Get("/subscriptions", h.ListSubscriptions)

	prefs := notif.Group("/preferences")
	prefs.Get("", h.GetPreferences)
	prefs.Put("", h.UpdatePreferences)
}

func pushFailureStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, domain.ErrPushDisabled):
		return fiber.StatusServiceUnavailable
	case errors.Is(err, domain.ErrPushForbidden):
		return fiber.StatusForbidden
	case errors.Is(err, domain.ErrPushEndpointConflict):
		return fiber.StatusConflict
	case errors.Is(err, domain.ErrInvalidPushEndpoint),
		errors.Is(err, domain.ErrInvalidPushKeys),
		errors.Is(err, domain.ErrInvalidPushLocale),
		errors.Is(err, domain.ErrInvalidUserAgentLabel),
		errors.Is(err, domain.ErrInvalidPreferenceEvent):
		return fiber.StatusBadRequest
	default:
		return fallback
	}
}

func failPush(c *fiber.Ctx, err error, fallback int) error {
	return response.FromError(c, pushFailureStatus(err, fallback), err)
}

// GetPublicKey godoc
// @Summary      Get VAPID public key
// @Description  Returns the environment's VAPID public key and key_id for Web Push subscription
// @Tags         push
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /notification/push/public-key [get]
func (h *PushHTTPHandler) GetPublicKey(c *fiber.Ctx) error {
	res, err := h.svc.PublicKey(callerOf(c))
	if err != nil {
		return failPush(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, res)
}

// Subscribe godoc
// @Summary      Register push subscription
// @Description  Stores or updates a browser Web Push subscription for the caller's school, user, and role
// @Tags         push
// @Accept       json
// @Produce      json
// @Param        request body service.SubscribePushRequest true "Push subscription payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /notification/push/subscriptions [post]
func (h *PushHTTPHandler) Subscribe(c *fiber.Ctx) error {
	var req service.SubscribePushRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	res, err := h.svc.Subscribe(ctx, callerOf(c), req)
	if err != nil {
		return failPush(c, err, fiber.StatusInternalServerError)
	}
	if res.Created {
		return response.Created(c, res)
	}
	return response.Success(c, res)
}

// Unsubscribe godoc
// @Summary      Delete push subscription
// @Description  Idempotently removes the caller's push subscription for the given endpoint in their school
// @Tags         push
// @Accept       json
// @Produce      json
// @Param        request body service.UnsubscribePushRequest true "Push endpoint to remove"
// @Security     BearerAuth
// @Success      204
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /notification/push/subscriptions [delete]
func (h *PushHTTPHandler) Unsubscribe(c *fiber.Ctx) error {
	var req service.UnsubscribePushRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.Unsubscribe(ctx, callerOf(c), req.Endpoint); err != nil {
		return failPush(c, err, fiber.StatusInternalServerError)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// ListSubscriptions godoc
// @Summary      List own push subscriptions
// @Description  Lists the caller's registered push devices in their school without exposing endpoints or keys
// @Tags         push
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /notification/push/subscriptions [get]
func (h *PushHTTPHandler) ListSubscriptions(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListSubscriptions(ctx, callerOf(c))
	if err != nil {
		return failPush(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, list)
}

// GetPreferences godoc
// @Summary      Get notification preferences
// @Description  Returns Q5 notification preferences for the caller's role with defaults applied
// @Tags         preferences
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /notification/preferences [get]
func (h *PushHTTPHandler) GetPreferences(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	prefs, err := h.svc.GetPreferences(ctx, callerOf(c))
	if err != nil {
		return failPush(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, prefs)
}

// UpdatePreferences godoc
// @Summary      Update notification preferences
// @Description  Saves Q5 notification preference toggles for the caller's role
// @Tags         preferences
// @Accept       json
// @Produce      json
// @Param        request body service.UpdatePreferencesRequest true "Preference toggles"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /notification/preferences [put]
func (h *PushHTTPHandler) UpdatePreferences(c *fiber.Ctx) error {
	var req service.UpdatePreferencesRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	prefs, err := h.svc.UpdatePreferences(ctx, callerOf(c), req)
	if err != nil {
		return failPush(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, prefs)
}
