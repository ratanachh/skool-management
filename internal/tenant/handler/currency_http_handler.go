package handler

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// currencyReaderRoles are the roles that may read their own school's currency. It is a role list,
// not a permission, so PARENT and STUDENT gain no permission (tenant:read stays admin-only).
var currencyReaderRoles = []rbac.Role{rbac.RoleSchoolAdmin, rbac.RoleTeacher, rbac.RoleParent, rbac.RoleStudent}

var (
	errCurrencyRoleForbidden = apperr.New("Forbidden: insufficient role privileges")
	errTenantContextRequired = apperr.New("Tenant context is required")
	errCurrencyTenantMissing = apperr.New("Tenant not found")
)

// SchoolCurrency is everything a portal caller learns from their school's settings: its currency
// and its time zone. Timezone is empty when the school's stored zone is not a valid IANA zone.
type SchoolCurrency struct {
	Currency string `json:"currency" example:"KHR"`
	Timezone string `json:"timezone" example:"Asia/Phnom_Penh"`
}

// GetMyCurrency godoc
// @Summary      Get the caller's school currency and time zone
// @Description  Returns the ISO 4217 currency and the IANA time zone of the school the caller belongs to, taken from their verified identity. Currency is USD when the school has not set one; timezone is empty when the stored zone is not a valid IANA zone. No other setting is returned. Roles: SCHOOL_ADMIN, TEACHER, PARENT, STUDENT; SUPER_ADMIN gets 403.
// @Tags         Tenants
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.APIResponse{data=handler.SchoolCurrency}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /tenants/me/currency [get]
func (h *TenantHandler) GetMyCurrency(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	// middleware.RequireRole lets a super admin through; this route serves school members only.
	if !slices.Contains(currencyReaderRoles, middleware.UserRole(c)) {
		return response.FromError(c, fiber.StatusForbidden, errCurrencyRoleForbidden)
	}
	schoolID := middleware.TenantID(c)
	if schoolID == "" {
		return response.FromError(c, fiber.StatusBadRequest, errTenantContextRequired)
	}
	settings, err := h.svc.GetSchoolPortalSettings(ctx, schoolID)
	if err != nil {
		if errors.Is(err, domain.ErrTenantNotFound) {
			return response.FromError(c, fiber.StatusNotFound, errCurrencyTenantMissing)
		}
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, SchoolCurrency{Currency: settings.Currency, Timezone: settings.Timezone})
}
