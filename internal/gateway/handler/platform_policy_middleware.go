package handler

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// MaintenanceCode marks a response as maintenance, so a client can show the notice instead of an error.
const MaintenanceCode = "PLATFORM_MAINTENANCE"

// platformNoticeHeader tells the web client this answer is a notice to show in place of the page.
const platformNoticeHeader = "X-Platform-Notice"

// maintenanceOpenRoutes keep working during maintenance. Sign-in and token refresh must stay open or a
// super admin couldn't get in to end it, and the rest lets sign-in pages show the school and the notice.
var maintenanceOpenRoutes = []string{
	"/api/v1/auth/login",
	"/api/v1/auth/logout",
	"/api/v1/auth/refresh",
	"/api/v1/tenants/public",
	"/api/v1/platform/maintenance/status",
	"/api/v1/platform/info",
	"/api/v1/assets/public",
	"/api/v1/health",
	"/api/v1/ready",
}

func maintenanceOpen(path string) bool {
	for _, route := range maintenanceOpenRoutes {
		if path == route || strings.HasPrefix(path, route+"/") {
			return true
		}
	}
	return false
}

type maintenanceResponse struct {
	Success        bool       `json:"success"`
	Error          string     `json:"error"`
	Code           string     `json:"code"`
	EstimatedEndAt *time.Time `json:"estimated_end_at,omitempty"`
}

// NewMaintenanceMiddleware answers 503 with the notice while maintenance is on. It runs after
// authentication, which is what identifies a super admin. Addresses come from c.IP(), which only
// believes a forwarded address from a trusted proxy.
func NewMaintenanceMiddleware(policies *service.PlatformPolicyService) fiber.Handler {
	return func(c *fiber.Ctx) error {
		state := policies.Maintenance()
		if !state.IsActive || maintenanceOpen(c.Path()) || middleware.UserRole(c) == rbac.RoleSuperAdmin ||
			service.MayPassMaintenance(state, c.IP()) {
			return c.Next()
		}
		c.Set(platformNoticeHeader, "maintenance")
		return c.Status(fiber.StatusServiceUnavailable).JSON(maintenanceResponse{
			Error: state.NoticeMessage, Code: MaintenanceCode, EstimatedEndAt: state.EstimatedEndAt,
		})
	}
}

// parentPortalOpenPrefixes stay open to a parent when their school's portal is off, so they can still sign
// out and see their own account.
var parentPortalOpenPrefixes = []string{"/api/v1/auth", "/api/v1/tenants/public", "/api/v1/platform", "/api/v1/assets/public"}

// NewParentPortalMiddleware refuses a parent's requests when their school has the parent portal off.
// Parents only ever use the portal, and its routes span several services, so the role decides.
func NewParentPortalMiddleware(policies *service.PlatformPolicyService) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if middleware.UserRole(c) != rbac.RoleParent {
			return c.Next()
		}
		tenantID := middleware.TenantID(c)
		if tenantID == "" || policies.FeatureEnabled(tenantID, platformclient.FeatureParentPortal) {
			return c.Next()
		}
		for _, prefix := range parentPortalOpenPrefixes {
			if strings.HasPrefix(c.Path(), prefix) {
				return c.Next()
			}
		}
		c.Set(platformNoticeHeader, "parent-portal-disabled")
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"success": false, "error": "The parent portal is not available for this school", "code": "PARENT_PORTAL_DISABLED",
		})
	}
}
