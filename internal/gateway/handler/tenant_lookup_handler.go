package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	pkgLogger "github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/response"
	"go.uber.org/zap"
)

// TenantLookupHandler exposes the public school-discovery endpoint.
type TenantLookupHandler struct {
	svc *service.TenantLookupService
}

func NewTenantLookupHandler(svc *service.TenantLookupService) *TenantLookupHandler {
	return &TenantLookupHandler{svc: svc}
}

func (h *TenantLookupHandler) RegisterRoutes(router fiber.Router) {
	router.Get("/tenants/public/lookup", h.Lookup)
}

// Lookup godoc
// @Summary      Public school lookup by subdomain
// @Description  Resolves school name, status, and branding from the tenant database (cached in gateway memory and reloaded after its TTL)
// @Tags         Tenant Discovery (Public)
// @Produce      json
// @Param        subdomain query string true "School subdomain"
// @Success      200 {object} response.APIResponse{data=service.TenantLookupDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      502 {object} response.APIResponse
// @Router       /tenants/public/lookup [get]
func (h *TenantLookupHandler) Lookup(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subdomain := c.Query("subdomain")
	if subdomain == "" {
		subdomain = c.Get("X-Tenant-Subdomain")
	}

	tenant, err := h.svc.Lookup(ctx, subdomain)
	switch {
	case err == nil:
		return response.Success(c, tenant)
	case errors.Is(err, service.ErrSubdomainRequired):
		return response.Error(c, fiber.StatusBadRequest, service.ErrSubdomainRequired.Error())
	case errors.Is(err, service.ErrTenantNotFound):
		return response.Error(c, fiber.StatusNotFound, "School subdomain not found")
	default:
		pkgLogger.Error("Tenant lookup failed", zap.String("subdomain", subdomain), zap.Error(err))
		return response.Error(c, fiber.StatusBadGateway, "Tenant service is unavailable")
	}
}
