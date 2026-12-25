package handler

import (
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
)

type PageHandler struct {
	cfg    *config.Config
	client *client.GatewayClient
}

func NewDashboardHandler(cfg *config.Config, gatewayClient ...*client.GatewayClient) *PageHandler {
	var cli *client.GatewayClient
	if len(gatewayClient) > 0 && gatewayClient[0] != nil {
		cli = gatewayClient[0]
	} else {
		cli = client.NewGatewayClient(cfg, nil)
	}
	return &PageHandler{
		cfg:    cfg,
		client: cli,
	}
}

// SetupRoutes registers all protected dashboard navigation routes for all 5 roles.
func (h *PageHandler) SetupRoutes(router fiber.Router) {
	authMw := middleware.RequireAuth(h.client)

	// Root dispatcher
	router.Get("/", authMw, h.GetDashboard)

	// Admin Subpages
	h.setupAdminRoutes(router.Group("/admin", authMw, middleware.RequireRole(middleware.SchoolAdminRoles...)))

	// Teacher Subpages
	teacherGroup := router.Group("/teacher", authMw, middleware.RequireRole("teacher"))
	teacherGroup.Get("/", h.TeacherOverview)
	teacherGroup.Get("/classes", h.TeacherClasses)
	h.setupTeacherGradingRoutes(teacherGroup)
	h.setupTeacherAttendanceRoutes(teacherGroup)
	teacherGroup.Get("/schedule", h.TeacherSchedule)
	h.setupTeacherPayslipsRoutes(teacherGroup)
	h.setupTeacherExamsRoutes(teacherGroup)
	h.setupNoticeReaderRoutes(teacherGroup, "teacher")

	// Student Subpages
	studentGroup := router.Group("/student", authMw, middleware.RequireRole("student"))
	studentGroup.Get("/", h.StudentOverview)
	studentGroup.Get("/assignments", h.StudentAssignments)
	studentGroup.Get("/courses", h.StudentCourses)
	studentGroup.Get("/grades", h.StudentGrades)
	studentGroup.Get("/schedule", h.StudentSchedule)
	h.setupStudentAssignmentRoutes(studentGroup)
	h.setupStudentGradeRoutes(studentGroup)
	h.setupNotificationRoutes(studentGroup, "student")
	h.setupNoticeReaderRoutes(studentGroup, "student")

	// Parent Subpages
	parentGroup := router.Group("/parent", authMw, middleware.RequireRole("parent"))
	parentGroup.Get("/", h.ParentOverview)
	parentGroup.Get("/children", h.ParentChildren)
	parentGroup.Get("/progress", h.ParentProgress)
	parentGroup.Get("/tuition", h.ParentTuition)
	parentGroup.Get("/attendance", h.ParentAttendance)
	h.setupParentProgressRoutes(parentGroup)
	h.setupParentTuitionRoutes(parentGroup)
	h.setupNotificationRoutes(parentGroup, "parent")
	h.setupNoticeReaderRoutes(parentGroup, "parent")
	h.setupEventReaderRoutes(router, authMw, map[string]fiber.Router{"teacher": teacherGroup, "student": studentGroup, "parent": parentGroup})

	// Super Admin Subpages
	superGroup := router.Group("/superadmin", authMw, middleware.RequireRole("superadmin", "super_admin"))
	superGroup.Get("/", h.SuperAdminOverview)
	superGroup.Get("/cluster/stream", h.SuperAdminClusterStream)
	superGroup.Get("/activities", h.SuperAdminActivities)
	superGroup.Get("/tenants", h.SuperAdminTenants)
	superGroup.Get("/tenants/table", h.SuperAdminTenantsTable)
	superGroup.Post("/tenants", h.SuperAdminCreateTenant)
	superGroup.Patch("/tenants/:id/status", h.SuperAdminUpdateTenantStatus)
	superGroup.Get("/tenants/:id/settings", h.SuperAdminTenantSettings)
	superGroup.Put("/tenants/:id/settings", h.SuperAdminUpdateTenantSettings)
	superGroup.Delete("/tenants/:id/settings/:section", h.SuperAdminResetTenantSettingsSection)
	superGroup.Get("/subscriptions", h.SuperAdminSubscriptions)
	superGroup.Get("/subscriptions/table", h.SuperAdminSubscriptionsTable)
	superGroup.Post("/subscriptions/:id/change-plan", h.SuperAdminChangeSubscriptionPlan)
	superGroup.Post("/subscriptions/:id/cancel", h.SuperAdminCancelSubscription)
	superGroup.Get("/logs", h.SuperAdminLogs)
	superGroup.Get("/logs/table", h.SuperAdminLogsTable)
	superGroup.Get("/logs/export", h.SuperAdminExportLogs)
	superGroup.Get("/settings", h.SuperAdminSettings)
	superGroup.Put("/settings", h.SuperAdminUpdateSettings)
	superGroup.Patch("/maintenance", h.SuperAdminToggleMaintenance)

	// Public privacy notice (stub)
	h.SetupPrivacyRoutes(router)
}

func (h *PageHandler) getLangAndUser(c *fiber.Ctx) (string, string, string) {
	lang := "en"
	if l, ok := c.Locals("lang").(string); ok && l != "" {
		lang = l
	}
	userName := ""
	if fn, ok := c.Locals("fullName").(string); ok && fn != "" {
		userName = fn
	} else if un, ok := c.Locals("username").(string); ok && un != "" {
		userName = un
	}
	schoolName := ""
	if sn, ok := c.Locals("schoolName").(string); ok && sn != "" {
		schoolName = sn
	}
	// If schoolName is not in token claims, fetch the real school name directly from Gateway Tenant Lookup API
	if schoolName == "" && h.client != nil {
		if sub, ok := c.Locals("tenantSubdomain").(string); ok && sub != "" {
			schoolName = h.client.FetchSchoolName(c.UserContext(), sub)
			c.Locals("schoolName", schoolName)
		}
	}
	return lang, userName, schoolName
}

func (h *PageHandler) getAuthenticatedUser(c *fiber.Ctx, defaultRoleKey string) (string, navigation.UserInfo, string) {
	lang, userName, schoolName := h.getLangAndUser(c)
	roleName := i18n.T(lang, defaultRoleKey)
	if roleName == "" || roleName == defaultRoleKey {
		roleName = "Super Administrator"
	}
	if userName == "" {
		userName = roleName
	}
	if schoolName == "" {
		schoolName = "Skool Cloud"
	}
	user := navigation.UserInfo{
		Name:     userName,
		RoleName: roleName,
	}
	return lang, user, schoolName
}

// GetDashboard @Description Renders the appropriate role dashboard based on authenticated user claims
// @Router / [get]
func (h *PageHandler) GetDashboard(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx

	role, _ := c.Locals("role").(string)
	lang, _, schoolName := h.getLangAndUser(c)

	switch strings.ToLower(strings.TrimSpace(role)) {
	case "admin", "school_admin":
		return h.AdminOverview(c)
	case "teacher":
		return h.TeacherOverview(c)
	case "student":
		return h.StudentOverview(c)
	case "parent":
		return h.ParentOverview(c)
	case "superadmin", "super_admin":
		return h.SuperAdminOverview(c)
	default:
		c.Status(fiber.StatusNotFound)
		return Render(c, errorPages.NotFound(lang, schoolName))
	}
}
