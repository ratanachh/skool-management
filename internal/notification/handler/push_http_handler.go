package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// PushHTTPHandler serves /notification/push/* and /notification/preferences routes.
type PushHTTPHandler struct {
	svc *service.PushService
}

// NewPushHTTPHandler constructs a PushHTTPHandler.
func NewPushHTTPHandler(svc *service.PushService) *PushHTTPHandler {
	return &PushHTTPHandler{svc: svc}
}

// RegisterRoutes mounts push subscription and preference routes under /notification.
func (h *PushHTTPHandler) RegisterRoutes(router fiber.Router) {
	notif := router.Group("/notification")
	notif.Get("/push/vapid-public-key", h.GetVAPIDPublicKey)
	notif.Get("/push/subscriptions", h.ListSubscriptions)
	notif.Post("/push/subscriptions", h.Subscribe)
	notif.Delete("/push/subscriptions", h.Unsubscribe)
	notif.Get("/preferences", h.GetPreferences)
	notif.Put("/preferences", h.SetPreferences)
}

type unsubscribePushRequest struct {
	Endpoint string `json:"endpoint"`
}

type setPreferencesRequest struct {
	Preferences []domain.NotificationPreferenceItem `json:"preferences"`
}

// GetVAPIDPublicKey godoc
// @Summary      Get VAPID public key
// @Description  Returns the public VAPID application server key for Web Push subscription.
// @Tags         notification
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /notification/push/vapid-public-key [get]
func (h *PushHTTPHandler) GetVAPIDPublicKey(c *fiber.Ctx) error {
	return response.Success(c, fiber.Map{"public_key": h.svc.VAPIDPublicKey()})
}

// ListSubscriptions godoc
// @Summary      List caller's push subscriptions
// @Description  Lists Web Push subscriptions for the authenticated parent or student in the current school.
// @Tags         notification
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /notification/push/subscriptions [get]
func (h *PushHTTPHandler) ListSubscriptions(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subs, err := h.svc.ListSubscriptions(ctx, middleware.TenantID(c), middleware.UserID(c), string(middleware.UserRole(c)))
	if err != nil {
		return response.FromError(c, pushErrorStatus(err), err)
	}
	return response.Success(c, subs)
}

// Subscribe godoc
// @Summary      Register a push subscription
// @Description  Stores or updates a Web Push subscription for the authenticated parent or student.
// @Tags         notification
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /notification/push/subscriptions [post]
func (h *PushHTTPHandler) Subscribe(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var req service.SubscribePushRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "invalid request body")
	}

	sub, err := h.svc.Subscribe(ctx, middleware.TenantID(c), middleware.UserID(c), string(middleware.UserRole(c)), req)
	if err != nil {
		return response.FromError(c, pushErrorStatus(err), err)
	}
	return response.Created(c, sub)
}

// Unsubscribe godoc
// @Summary      Remove a push subscription
// @Description  Removes a Web Push subscription owned by the caller in the current school.
// @Tags         notification
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /notification/push/subscriptions [delete]
func (h *PushHTTPHandler) Unsubscribe(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	endpoint := c.Query("endpoint")
	if endpoint == "" && len(c.Body()) > 0 {
		var req unsubscribePushRequest
		if err := c.BodyParser(&req); err != nil {
			return response.Error(c, fiber.StatusBadRequest, "invalid request body")
		}
		endpoint = req.Endpoint
	}

	if err := h.svc.Unsubscribe(ctx, middleware.TenantID(c), middleware.UserID(c), string(middleware.UserRole(c)), endpoint); err != nil {
		return response.FromError(c, pushErrorStatus(err), err)
	}
	return response.Success(c, fiber.Map{"deleted": true})
}

// GetPreferences godoc
// @Summary      Get notification preferences
// @Description  Returns notification preferences merged with role defaults for the authenticated user.
// @Tags         notification
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /notification/preferences [get]
func (h *PushHTTPHandler) GetPreferences(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	prefs, err := h.svc.GetPreferences(ctx, middleware.TenantID(c), middleware.UserID(c), string(middleware.UserRole(c)))
	if err != nil {
		return response.FromError(c, pushErrorStatus(err), err)
	}
	return response.Success(c, prefs)
}

// SetPreferences godoc
// @Summary      Update notification preferences
// @Description  Updates per-event notification preferences for the authenticated parent or student.
// @Tags         notification
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /notification/preferences [put]
func (h *PushHTTPHandler) SetPreferences(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var req setPreferencesRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "invalid request body")
	}

	prefs, err := h.svc.SetPreferences(ctx, middleware.TenantID(c), middleware.UserID(c), string(middleware.UserRole(c)), req.Preferences)
	if err != nil {
		return response.FromError(c, pushErrorStatus(err), err)
	}
	return response.Success(c, prefs)
}

func pushErrorStatus(err error) int {
	switch {
	case errors.Is(err, domain.ErrPushRoleForbidden):
		return fiber.StatusForbidden
	case errors.Is(err, domain.ErrPushEndpointConflict):
		return fiber.StatusConflict
	case errors.Is(err, domain.ErrPushSubscriptionMissing):
		return fiber.StatusNotFound
	case errors.Is(err, domain.ErrInvalidPushSubscription), errors.Is(err, domain.ErrInvalidPreferenceEvent):
		return fiber.StatusBadRequest
	default:
		return fiber.StatusInternalServerError
	}
}
