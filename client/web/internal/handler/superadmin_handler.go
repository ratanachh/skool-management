package handler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

// --- Super Admin Role Handlers ---

// SuperAdminOverview
// @Description Renders super admin platform dashboard overview with real API metrics
// @Router /superadmin [get]
func (h *PageHandler) SuperAdminOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, user, schoolName := h.getAuthenticatedUser(c, "role.superadmin")
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	var loadErrs superadmin.LoadErrors

	// 1. Fetch live platform analytics KPIs and activities from API
	var analyticsData domain.PlatformDashboardData
	if h.client != nil {
		if data, err := h.client.GetPlatformAnalytics(ctx, token); err == nil && data != nil {
			analyticsData = *data
		} else if err != nil {
			log.Printf("[superadmin] fetch platform analytics API: %v", err)
			loadErrs.Stats = true
		}
	} else {
		loadErrs.Stats = true
	}

	// 2. Fetch live cluster and microservice health probe statuses
	var clusterHealth []domain.ClusterServiceStatus
	if h.client != nil {
		if health, err := h.client.GetClusterHealth(ctx); err == nil && len(health) > 0 {
			clusterHealth = health
		} else if err != nil {
			log.Printf("[superadmin] probe cluster health: %v", err)
		}
	}

	// 3. Fetch school tenants list from API
	tenants, totalCount := h.listTenants(ctx, token, "all", 1, 20)

	// Fallback KPIs synthesis from tenants if analytics API was unavailable
	if analyticsData.KPIs == nil {
		activeCount := 0
		for _, t := range tenants {
			if strings.EqualFold(t.Status, "ACTIVE") {
				activeCount++
			}
		}
		analyticsData.KPIs = &domain.PlatformAnalyticsKPIs{
			TotalSchools:  totalCount,
			ActiveSchools: activeCount,
			CalculatedAt:  time.Now(),
		}
	}

	// 4. Fetch initial page 1 of platform activities from API
	var activitiesData domain.PlatformActivitiesData
	if h.client != nil {
		if actData, err := h.client.GetPlatformActivities(ctx, token, 1, 5); err == nil && actData != nil {
			activitiesData = *actData
		} else if err != nil {
			log.Printf("[superadmin] fetch platform activities API: %v", err)
			loadErrs.List = true
		}
	} else {
		loadErrs.List = true
	}
	if !loadErrs.List && len(activitiesData.Events) == 0 && len(analyticsData.RecentActivities) > 0 {
		activitiesData = domain.PlatformActivitiesData{
			Events:     analyticsData.RecentActivities,
			Page:       1,
			PageSize:   5,
			Total:      analyticsData.TotalActivities,
			TotalPages: int((analyticsData.TotalActivities + 4) / 5),
		}
		if activitiesData.TotalPages < 1 {
			activitiesData.TotalPages = 1
		}
	}

	return Render(c, superadmin.Dashboard(lang, analyticsData, tenants, clusterHealth, activitiesData, loadErrs, user, schoolName))
}

// SuperAdminActivities
// @Summary      Get Paginated Platform Activity Feed
// @Description  Returns paginated platform activities feed as an HTMX partial
// @Tags         Platform Settings & Analytics
// @Produce      html
// @Security     BearerAuth
// @Param        page query int false "Page number (default 1)"
// @Param        page_size query int false "Page size (default 5, max 50)"
// @Success      200 {string} string "Rendered HTML fragment"
// @Router       /superadmin/activities [get]
func (h *PageHandler) SuperAdminActivities(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getAuthenticatedUser(c, "role.superadmin")
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	page := c.QueryInt("page", 1)
	if page < 1 {
		page = 1
	}
	pageSize := c.QueryInt("page_size", 5)
	if pageSize < 1 || pageSize > 50 {
		pageSize = 5
	}

	var activitiesData domain.PlatformActivitiesData
	loadFailed := false
	if h.client != nil {
		if actData, err := h.client.GetPlatformActivities(ctx, token, page, pageSize); err == nil && actData != nil {
			activitiesData = *actData
		} else if err != nil {
			log.Printf("[superadmin] fetch platform activities: %v", err)
			loadFailed = true
		}
	} else {
		loadFailed = true
	}

	return Render(c, superadmin.ActivityFeedPartial(activitiesData, lang, loadFailed))
}

// SuperAdminClusterStream streams real-time cluster service health status as Server-Sent Events (SSE).
// @Summary      Stream cluster service health status
// @Description  Real-time Server-Sent Events (SSE) pushing rendered cluster health status every 3 seconds
// @Tags         SuperAdmin
// @Produce      text/event-stream
// @Security     BearerAuth
// @Success      200 {string} string "event: cluster-status\ndata: ...\n\n"
// @Failure      401 {object} map[string]interface{}
// @Failure      404 {object} map[string]interface{}
// @Router       /superadmin/cluster/stream [get]
func (h *PageHandler) SuperAdminClusterStream(c *fiber.Ctx) error {
	c.Set("Content-Type", "text/event-stream")
	c.Set("Cache-Control", "no-cache")
	c.Set("Connection", "keep-alive")
	c.Set("Transfer-Encoding", "chunked")
	c.Set("X-Accel-Buffering", "no")

	once := c.QueryBool("once", false)
	notifyDone := c.UserContext().Done()

	c.Response().SetBodyStreamWriter(func(w *bufio.Writer) {
		sendEvent := func() error {
			var health []domain.ClusterServiceStatus
			if h.client != nil {
				probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer probeCancel()
				hRes, err := h.client.GetClusterHealth(probeCtx)
				if err == nil {
					health = hRes
				}
			}

			var buf bytes.Buffer
			if err := superadmin.ClusterStatusGrid(health).Render(context.Background(), &buf); err != nil {
				return err
			}

			overallHealth, overallSubtext := superadmin.ClusterOverallStatus(health)
			payload := struct {
				HTML           string `json:"html"`
				OverallHealth  string `json:"overallHealth"`
				OverallSubtext string `json:"overallSubtext"`
			}{
				HTML:           buf.String(),
				OverallHealth:  overallHealth,
				OverallSubtext: overallSubtext,
			}

			payloadBytes, err := json.Marshal(payload)
			if err != nil {
				return err
			}

			if _, err := fmt.Fprintf(w, "event: cluster-status\ndata: %s\n\n", payloadBytes); err != nil {
				return err
			}
			return w.Flush()
		}

		// Push initial frame immediately
		if err := sendEvent(); err != nil {
			return
		}

		if once {
			return
		}

		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				if err := sendEvent(); err != nil {
					return
				}
			case <-notifyDone:
				return
			}
		}
	})

	return nil
}

// SuperAdminTenants
// @Description Renders tenant (school) management page with live school list from API
// @Router /superadmin/tenants [get]
func (h *PageHandler) SuperAdminTenants(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	// If requested via HTMX partial, return the table fragment directly
	if c.Get("HX-Request") == "true" && c.Query("partial") == "true" {
		return h.SuperAdminTenantsTable(c)
	}

	lang, user, schoolName := h.getAuthenticatedUser(c, "role.superadmin")
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	status := c.Query("status", "all")
	page := c.QueryInt("page", 1)

	tenants, totalCount := h.listTenants(ctx, token, status, page, 50)

	return Render(c, superadmin.Tenants(lang, tenants, totalCount, user, schoolName))
}

// SuperAdminTenantsTable
// @Description Renders partial HTML fragment for tenant table and mobile cards
// @Router /superadmin/tenants/table [get]
func (h *PageHandler) SuperAdminTenantsTable(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	status := c.Query("status", "all")
	query := c.Query("q")
	plan := c.Query("plan")
	page := c.QueryInt("page", 1)

	tenants, _ := h.listTenants(ctx, token, status, page, 50)
	filtered := filterTenants(tenants, query, plan)
	return Render(c, superadmin.TenantListPartial(lang, filtered))
}

// listTenants fetches a page of tenants from the gateway, returning the page and the total count.
// A failed call is logged and shows as an empty list; in development the gateway client itself
// answers from the mock API when MOCK_API is set or the gateway is down.
func (h *PageHandler) listTenants(ctx context.Context, token string, status string, page int, pageSize int) ([]domain.SchoolTenant, int) {
	resp, err := h.client.ListTenants(ctx, token, status, page, pageSize)
	if err != nil {
		log.Printf("[superadmin] list tenants: %v", err)
		return nil, 0
	}
	if resp == nil {
		return nil, 0
	}
	total := resp.Meta.Total
	if total == 0 {
		total = len(resp.Data)
	}
	return resp.Data, total
}

// filterTenants filters school tenants by query and plan tier
func filterTenants(tenants []domain.SchoolTenant, query string, plan string) []domain.SchoolTenant {
	q := strings.TrimSpace(strings.ToLower(query))
	p := strings.TrimSpace(strings.ToLower(plan))

	if q == "" && (p == "" || p == "all") {
		return tenants
	}

	var res []domain.SchoolTenant
	for _, t := range tenants {
		matchesQuery := q == "" ||
			strings.Contains(strings.ToLower(t.Name), q) ||
			strings.Contains(strings.ToLower(t.Subdomain), q) ||
			strings.Contains(strings.ToLower(t.ID), q)

		matchesPlan := p == "" || p == "all" || strings.Contains(strings.ToLower(t.PlanID), p)

		if matchesQuery && matchesPlan {
			res = append(res, t)
		}
	}
	return res
}

// SuperAdminCreateTenant
// @Description Provisions a new school tenant via Gateway API
// @Router /superadmin/tenants [post]
func (h *PageHandler) SuperAdminCreateTenant(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	maxStudents, _ := strconv.Atoi(c.FormValue("max_students"))
	if maxStudents <= 0 {
		maxStudents = 500
	}

	req := domain.CreateTenantRequest{
		SchoolName:    strings.TrimSpace(c.FormValue("school_name")),
		Subdomain:     strings.TrimSpace(strings.ToLower(c.FormValue("subdomain"))),
		AdminEmail:    strings.TrimSpace(c.FormValue("admin_email")),
		AdminName:     strings.TrimSpace(c.FormValue("admin_name")),
		AdminPassword: c.FormValue("admin_password"),
		ContactPhone:  strings.TrimSpace(c.FormValue("contact_phone")),
		Country:       strings.TrimSpace(c.FormValue("country")),
		PlanTier:      strings.TrimSpace(c.FormValue("plan_tier")),
		PrimaryColor:  strings.TrimSpace(c.FormValue("primary_color")),
		MaxStudents:   maxStudents,
	}

	if req.SchoolName == "" || req.Subdomain == "" || req.AdminEmail == "" {
		return provisionFormError(c, fiber.StatusBadRequest, "School name, subdomain, and admin email are required")
	}

	newTenant, err := h.client.CreateTenant(ctx, token, req)
	if err != nil {
		return provisionTenantFailure(c, lang, err)
	}
	if newTenant == nil {
		log.Printf("[superadmin] provision tenant: empty response from gateway")
		return c.Status(fiber.StatusBadGateway).SendString(i18n.T(lang, "common.error.generic"))
	}

	// For HTMX partial requests, return the new row to prepend in-place alongside OOB mobile card.
	// The event closes and clears the provisioning modal.
	if c.Get("HX-Request") == "true" {
		c.Set("HX-Trigger", provisionedEvent)
		return Render(c, superadmin.TenantRowWithOOB(lang, *newTenant))
	}
	return c.Redirect("/superadmin/tenants", fiber.StatusSeeOther)
}

// provisionedEvent is triggered on the provisioning form when a school was created.
const provisionedEvent = "tenant-provisioned"

// provisionTenantFailure answers a refused or failed school provisioning. A refused value (4xx) is
// answered with its reason: a taken subdomain (409) in the admin's language, any other refusal with
// the API's message. An outage gets the generic message, and its details stay in the log.
func provisionTenantFailure(c *fiber.Ctx, lang string, err error) error {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Status == fiber.StatusConflict {
		return provisionFormError(c, fiber.StatusConflict, i18n.T(lang, "superadmin.tenants.subdomainTaken"))
	}
	if message, ok := client.ValidationMessage(err); ok {
		return provisionFormError(c, apiErr.StatusCode(), message)
	}
	log.Printf("[superadmin] provision tenant failed: %v", err)
	return provisionFormError(c, fiber.StatusInternalServerError, i18n.T(lang, "common.error.generic"))
}

// provisionFormError shows message above the provisioning form, which stays as the admin typed it.
// htmx swaps it into the form's error slot with a 200, as the admin forms' errors (adminFormFailure):
// htmx 4 would otherwise put the answer where a new school's row goes. Without htmx the status is kept.
func provisionFormError(c *fiber.Ctx, status int, message string) error {
	if c.Get("HX-Request") != "true" {
		return c.Status(status).SendString(message)
	}
	c.Set("HX-Retarget", "#provision-error")
	c.Set("HX-Reswap", "innerHTML")
	return Render(c, admin.FormError(message))
}

// SuperAdminUpdateTenantStatus
// @Description Modifies tenant active/suspended status and returns updated row/card fragment
// @Router /superadmin/tenants/{id}/status [patch]
func (h *PageHandler) SuperAdminUpdateTenantStatus(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	tenantID := strings.TrimSpace(c.Params("id"))
	if tenantID == "" {
		return c.Status(fiber.StatusBadRequest).SendString("Tenant ID is required")
	}

	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	status := strings.TrimSpace(c.FormValue("status"))
	if status == "" {
		var body struct {
			Status string `json:"status"`
		}
		_ = c.BodyParser(&body)
		status = strings.TrimSpace(body.Status)
	}
	if status == "" {
		status = "ACTIVE"
	}

	if err := h.client.UpdateTenantStatus(ctx, token, tenantID, status); err != nil {
		log.Printf("[superadmin] update status failed: %v", err)
		return c.Status(fiber.StatusInternalServerError).SendString(i18n.T(lang, "common.error.generic"))
	}

	// Re-read the tenant so the swapped-in row shows what the gateway now holds. If it can't be
	// found, ask HTMX to reload the page rather than render a made-up row.
	var updatedTenant *domain.SchoolTenant
	tenants, _ := h.listTenants(ctx, token, "all", 1, 50)
	for i := range tenants {
		if tenants[i].ID == tenantID || tenants[i].Subdomain == tenantID {
			updatedTenant = &tenants[i]
			updatedTenant.Status = status
			break
		}
	}

	// HTMX in-place swap: swap the target element with the freshly rendered component
	if c.Get("HX-Request") == "true" {
		if updatedTenant == nil {
			c.Set("HX-Refresh", "true")
			return c.SendStatus(fiber.StatusOK)
		}
		target := c.Get("HX-Target")
		if strings.HasPrefix(target, "tenant-card-") {
			return Render(c, superadmin.TenantMobileCard(lang, *updatedTenant))
		}
		return Render(c, superadmin.TenantRow(lang, *updatedTenant))
	}

	return c.SendStatus(fiber.StatusOK)
}

// SuperAdminSubscriptions
// @Summary      Renders subscription and billing management page
// @Description  Renders the SaaS Plans & Billing dashboard with MRR metrics, plan catalog, and tenant subscriptions
// @Tags         SuperAdmin
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Rendered HTML page"
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /superadmin/subscriptions [get]
func (h *PageHandler) SuperAdminSubscriptions(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, user, schoolName := h.getAuthenticatedUser(c, "role.superadmin")
	token := c.Cookies("access_token")

	var loadErrs superadmin.LoadErrors

	plans, errPlans := h.fetchSubscriptionPlans(ctx, token)
	if errPlans != nil {
		loadErrs.Plans = true
	}

	allSubsPage, errAllSubs := h.fetchTenantSubscriptions(ctx, token, domain.SubscriptionFilter{
		Page:     1,
		PageSize: 1000,
	})
	if errAllSubs != nil {
		loadErrs.Stats = true
	}

	var allSubs []domain.TenantSubscription
	if allSubsPage != nil {
		allSubs = allSubsPage.Subscriptions
	}
	stats := computeSubscriptionStats(plans, allSubs)

	page, errSubs := h.fetchTenantSubscriptions(ctx, token, domain.SubscriptionFilter{
		Page:     1,
		PageSize: 10,
	})
	var subPage domain.SubscriptionPage
	if errSubs != nil {
		loadErrs.List = true
	} else if page != nil {
		subPage = *page
	}

	return Render(c, superadmin.Subscriptions(lang, stats, plans, subPage, loadErrs, user, schoolName))
}

// SuperAdminSubscriptionsTable
// @Summary      Renders tenant subscriptions table partial
// @Description  Returns the HTMX partial for paginated and filtered tenant subscriptions
// @Tags         SuperAdmin
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Rendered HTML table fragment"
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /superadmin/subscriptions/table [get]
func (h *PageHandler) SuperAdminSubscriptionsTable(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getAuthenticatedUser(c, "role.superadmin")
	token := c.Cookies("access_token")

	page := c.QueryInt("page", 1)
	pageSize := c.QueryInt("page_size", 10)
	status := c.Query("status", "all")
	search := c.Query("q", "")
	planID := c.Query("plan_id", "all")

	plans, _ := h.fetchSubscriptionPlans(ctx, token)
	subPage, err := h.fetchTenantSubscriptions(ctx, token, domain.SubscriptionFilter{
		Search:   search,
		Status:   status,
		PlanID:   planID,
		Page:     page,
		PageSize: pageSize,
	})
	loadFailed := false
	var data domain.SubscriptionPage
	if err != nil {
		loadFailed = true
	} else if subPage != nil {
		data = *subPage
	}

	return Render(c, superadmin.SubscriptionsTablePartial(lang, data, plans, loadFailed))
}

// SuperAdminChangeSubscriptionPlan
// @Summary      Update tenant subscription plan tier
// @Description  Upgrades or downgrades a school tenant's subscription plan with immediate proration
// @Tags         SuperAdmin
// @Accept       x-www-form-urlencoded
// @Produce      html
// @Security     BearerAuth
// @Param        id path string true "Subscription or Tenant ID"
// @Success      200 {string} string "Rendered updated row or table"
// @Failure      400 {string} string "Invalid plan requested"
// @Failure      500 {string} string "Failed to update plan"
// @Router       /superadmin/subscriptions/{id}/change-plan [post]
func (h *PageHandler) SuperAdminChangeSubscriptionPlan(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getAuthenticatedUser(c, "role.superadmin")

	id := c.Params("id")
	newPlanID := c.FormValue("new_plan_id")
	if strings.TrimSpace(newPlanID) == "" {
		return c.Status(fiber.StatusBadRequest).SendString(i18n.T(lang, "common.error.generic"))
	}

	token := c.Cookies("access_token")
	var err error
	if h.client != nil {
		err = h.client.ChangeTenantSubscriptionPlan(ctx, token, id, newPlanID)
	} else {
		err = fmt.Errorf("gateway client is not configured")
	}

	if err != nil {
		log.Printf("[superadmin] change subscription plan failed: %v", err)
		return c.Status(fiber.StatusBadGateway).SendString(i18n.T(lang, "common.error.generic"))
	}

	toastMsg := i18n.T(lang, "superadmin.subscriptions.planChanged")
	toastJSON, _ := json.Marshal(map[string]interface{}{
		"showToast": map[string]interface{}{
			"success": true,
			"message": toastMsg,
		},
	})
	c.Set("HX-Trigger", string(toastJSON))

	plans, _ := h.fetchSubscriptionPlans(ctx, token)
	subPage, _ := h.fetchTenantSubscriptions(ctx, token, domain.SubscriptionFilter{
		Page:     c.QueryInt("page", 1),
		PageSize: c.QueryInt("page_size", 10),
		Status:   c.Query("status", "all"),
		Search:   c.Query("q", ""),
		PlanID:   c.Query("plan_id", "all"),
	})
	var pageData domain.SubscriptionPage
	if subPage != nil {
		pageData = *subPage
	}
	return Render(c, superadmin.SubscriptionsTablePartial(lang, pageData, plans, false))
}

// SuperAdminCancelSubscription
// @Summary      Cancel tenant subscription
// @Description  Cancels an active tenant subscription at period end or immediately
// @Tags         SuperAdmin
// @Produce      html
// @Security     BearerAuth
// @Param        id path string true "Subscription or Tenant ID"
// @Success      200 {string} string "Rendered updated row or table"
// @Failure      500 {string} string "Failed to cancel subscription"
// @Router       /superadmin/subscriptions/{id}/cancel [post]
func (h *PageHandler) SuperAdminCancelSubscription(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getAuthenticatedUser(c, "role.superadmin")

	id := c.Params("id")
	token := c.Cookies("access_token")
	var err error
	if h.client != nil {
		err = h.client.CancelTenantSubscription(ctx, token, id, true)
	} else {
		err = fmt.Errorf("gateway client is not configured")
	}

	if err != nil {
		log.Printf("[superadmin] cancel subscription failed: %v", err)
		return c.Status(fiber.StatusBadGateway).SendString(i18n.T(lang, "common.error.generic"))
	}

	toastMsg := i18n.T(lang, "superadmin.subscriptions.cancelled")
	toastJSON, _ := json.Marshal(map[string]interface{}{
		"showToast": map[string]interface{}{
			"success": true,
			"message": toastMsg,
		},
	})
	c.Set("HX-Trigger", string(toastJSON))

	plans, _ := h.fetchSubscriptionPlans(ctx, token)
	subPage, _ := h.fetchTenantSubscriptions(ctx, token, domain.SubscriptionFilter{
		Page:     c.QueryInt("page", 1),
		PageSize: c.QueryInt("page_size", 10),
		Status:   c.Query("status", "all"),
		Search:   c.Query("q", ""),
		PlanID:   c.Query("plan_id", "all"),
	})
	var pageData domain.SubscriptionPage
	if subPage != nil {
		pageData = *subPage
	}
	return Render(c, superadmin.SubscriptionsTablePartial(lang, pageData, plans, false))
}

// SuperAdminLogs
// @Summary      Renders platform logs and system health page
// @Description  Renders the System Health & Audit Logs dashboard with live cluster metrics and filterable audit trails
// @Tags         SuperAdmin
// @Produce      html
// @Security     BearerAuth
// @Success      200 {string} string "Rendered HTML page"
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /superadmin/logs [get]
func (h *PageHandler) SuperAdminLogs(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if c.Get("HX-Request") == "true" && c.Query("partial") == "true" {
		return h.SuperAdminLogsTable(c)
	}

	lang, user, schoolName := h.getAuthenticatedUser(c, "role.superadmin")
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	filter := domain.SuperAdminLogFilter{
		TenantID: c.Query("tenant_id"),
		Level:    c.Query("level", "all"),
		Search:   c.Query("q"),
		Page:     c.QueryInt("page", 1),
		PageSize: c.QueryInt("page_size", 20),
	}

	var loadErrs superadmin.LoadErrors

	logsPage, err := h.fetchAuditLogs(ctx, token, filter)
	var data domain.AuditLogPage
	if err != nil {
		log.Printf("[superadmin] fetch audit logs: %v", err)
		loadErrs.List = true
	} else if logsPage != nil {
		data = *logsPage
	}

	// Fetch cluster health for stats
	var clusterHealth []domain.ClusterServiceStatus
	if h.client != nil {
		probeCtx, probeCancel := context.WithTimeout(ctx, 2*time.Second)
		defer probeCancel()
		if health, hErr := h.client.GetClusterHealth(probeCtx); hErr == nil {
			clusterHealth = health
		} else {
			loadErrs.Stats = true
		}
	} else {
		loadErrs.Stats = true
	}

	// Fetch tenants for tenant filter dropdown
	tenants, _ := h.listTenants(ctx, token, "all", 1, 100)

	stats := computeLogStats(clusterHealth, data.Total)

	return Render(c, superadmin.Logs(lang, data, stats, tenants, filter, loadErrs, user, schoolName))
}

// SuperAdminLogsTable
// @Summary      Get Paginated Platform Audit Logs Table Fragment
// @Description  Returns paginated and filtered audit logs table as an HTMX partial
// @Tags         SuperAdmin
// @Produce      html
// @Security     BearerAuth
// @Param        tenant_id query string false "Tenant ID or Subdomain"
// @Param        level query string false "Log level (all, info, audit, warn)"
// @Param        q query string false "Search query"
// @Param        page query int false "Page number"
// @Param        page_size query int false "Page size"
// @Success      200 {string} string "Rendered HTML fragment"
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /superadmin/logs/table [get]
func (h *PageHandler) SuperAdminLogsTable(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	filter := domain.SuperAdminLogFilter{
		TenantID: c.Query("tenant_id"),
		Level:    c.Query("level", "all"),
		Search:   c.Query("q"),
		Page:     c.QueryInt("page", 1),
		PageSize: c.QueryInt("page_size", 20),
	}

	logsPage, err := h.fetchAuditLogs(ctx, token, filter)
	loadFailed := false
	var data domain.AuditLogPage
	if err != nil {
		log.Printf("[superadmin] fetch audit logs partial: %v", err)
		loadFailed = true
	} else if logsPage != nil {
		data = *logsPage
	}

	return Render(c, superadmin.LogsTablePartial(lang, data, loadFailed))
}

// SuperAdminExportLogs
// @Summary      Export Platform Audit Logs as CSV
// @Description  Exports filtered platform audit logs in CSV format for security and compliance audits
// @Tags         SuperAdmin
// @Produce      text/csv
// @Security     BearerAuth
// @Success      200 {string} string "CSV file content"
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /superadmin/logs/export [get]
func (h *PageHandler) SuperAdminExportLogs(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 15*time.Second)
	defer cancel()

	lang, _, _ := h.getAuthenticatedUser(c, "role.superadmin")
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	filter := domain.SuperAdminLogFilter{
		TenantID: c.Query("tenant_id"),
		Level:    c.Query("level", "all"),
		Search:   c.Query("q"),
		Page:     1,
		PageSize: 500,
	}

	logsPage, err := h.fetchAuditLogs(ctx, token, filter)
	if err != nil {
		log.Printf("[superadmin] export audit logs: %v", err)
		return c.Status(fiber.StatusInternalServerError).SendString(i18n.T(lang, "common.error.generic"))
	}

	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)

	// Write CSV Header
	_ = writer.Write([]string{"ID", "Timestamp", "Level", "Tenant", "Username", "Action", "Resource", "IPAddress", "UserAgent"})

	for _, l := range logsPage.Logs {
		tenant := l.TenantID
		if tenant == "" {
			tenant = "system"
		}
		_ = writer.Write([]string{
			l.ID,
			l.Timestamp.Format("2006-01-02 15:04:05"),
			l.Level(),
			tenant,
			l.Username,
			l.Action,
			l.Resource,
			l.IPAddress,
			l.UserAgent,
		})
	}
	writer.Flush()

	c.Set("Content-Type", "text/csv; charset=utf-8")
	c.Set("Content-Disposition", "attachment; filename=audit-logs-export.csv")
	return c.Send(buf.Bytes())
}

// fetchAuditLogs wraps client call with error return (no mock fallback).
func (h *PageHandler) fetchAuditLogs(ctx context.Context, token string, filter domain.SuperAdminLogFilter) (*domain.AuditLogPage, error) {
	if h.client != nil {
		res, err := h.client.ListSuperAdminAuditLogs(ctx, token, filter)
		if err == nil && res != nil {
			return res, nil
		}
		if err != nil {
			log.Printf("[superadmin] fetch audit logs: %v", err)
			return nil, err
		}
	}
	return nil, fmt.Errorf("gateway client is not configured")
}

// computeLogStats calculates summary metrics for top cards.
func computeLogStats(clusterHealth []domain.ClusterServiceStatus, totalAudits int) domain.LogSystemStats {
	gwLatency := "—"
	gwStatus := "—"
	healthyCount := 0
	totalCount := len(clusterHealth)

	for _, s := range clusterHealth {
		if strings.Contains(strings.ToLower(s.Name), "gateway") {
			if s.Latency != "" && s.Latency != "Down" {
				gwLatency = s.Latency
			}
			if s.Status != "" {
				gwStatus = s.Status
			}
		}
		if strings.EqualFold(s.Status, "healthy") {
			healthyCount++
		}
	}

	workersSubtext := fmt.Sprintf("%d / %d Healthy", healthyCount, totalCount)
	if totalCount > 0 && healthyCount == totalCount {
		workersSubtext = fmt.Sprintf("%d / %d Healthy • Cluster Optimal", healthyCount, totalCount)
	}

	securitySubtext := "WAF & Security Audit Trails Active"
	if totalAudits > 0 {
		securitySubtext = fmt.Sprintf("%d Security Events Recorded", totalAudits)
	}

	return domain.LogSystemStats{
		GatewayLatency:  gwLatency,
		GatewayStatus:   gwStatus,
		SecurityAudits:  totalAudits,
		SecuritySubtext: securitySubtext,
		HealthyServices: healthyCount,
		TotalServices:   totalCount,
		WorkersSubtext:  workersSubtext,
	}
}

func (h *PageHandler) fetchSubscriptionPlans(ctx context.Context, token string) ([]domain.SubscriptionPlan, error) {
	if h.client != nil {
		plans, err := h.client.ListSubscriptionPlans(ctx, token, false)
		if err == nil {
			return plans, nil
		}
		log.Printf("[superadmin] fetch subscription plans: %v", err)
		return nil, err
	}
	return nil, fmt.Errorf("gateway client is not configured")
}

func (h *PageHandler) fetchTenantSubscriptions(ctx context.Context, token string, filter domain.SubscriptionFilter) (*domain.SubscriptionPage, error) {
	if h.client != nil {
		page, err := h.client.ListTenantSubscriptions(ctx, token, filter)
		if err == nil && page != nil {
			return page, nil
		}
		if err != nil {
			log.Printf("[superadmin] fetch tenant subscriptions: %v", err)
			return nil, err
		}
	}
	return nil, fmt.Errorf("gateway client is not configured")
}

func computeSubscriptionStats(plans []domain.SubscriptionPlan, subs []domain.TenantSubscription) domain.SubscriptionStats {
	planMap := make(map[string]domain.SubscriptionPlan, len(plans))
	for _, p := range plans {
		planMap[p.ID] = p
	}

	var totalMRR float64
	var active, trialing, pastDue, suspended int

	for _, s := range subs {
		switch strings.ToUpper(s.Status) {
		case "ACTIVE":
			active++
			if p, ok := planMap[s.PlanID]; ok {
				if p.PricingModel != domain.PricingModelFree {
					if p.FlatPrice > 0 {
						if strings.EqualFold(s.BillingCycle, "YEARLY") {
							totalMRR += p.FlatPrice / 12
						} else {
							totalMRR += p.FlatPrice
						}
					}
				}
			}
		case "TRIALING":
			trialing++
		case "PAST_DUE":
			pastDue++
		case "SUSPENDED":
			suspended++
		}
	}

	arr := totalMRR * 12

	return domain.SubscriptionStats{
		MRR:            fmt.Sprintf("$%s", formatPriceComma(int64(totalMRR))),
		ARR:            fmt.Sprintf("$%s", formatPriceComma(int64(arr))),
		ARRSubtext:     "Based on 12-month run-rate",
		ActiveCount:    active,
		TrialingCount:  trialing,
		PastDueCount:   pastDue,
		SuspendedCount: suspended,
		TotalSchools:   len(subs),
	}
}

func formatPriceComma(n int64) string {
	in := fmt.Sprintf("%d", n)
	out := make([]byte, len(in)+(len(in)-1)/3)
	for i, j, k := len(in)-1, len(out)-1, 0; i >= 0; i, j, k = i-1, j-1, k+1 {
		if k > 0 && k%3 == 0 {
			out[j] = ','
			j--
		}
		out[j] = in[i]
	}
	return string(out)
}

// SuperAdminSettings
// @Description Renders platform settings page with live OpenAPI configuration
// @Router /superadmin/settings [get]
func (h *PageHandler) SuperAdminSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, user, schoolName := h.getAuthenticatedUser(c, "role.superadmin")
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	// Don't render a blank form when the settings can't be loaded: saving it would overwrite them.
	settings, err := h.client.GetPlatformSettings(ctx, token)
	if err != nil || settings == nil {
		log.Printf("[superadmin] get platform settings: %v", err)
		return c.Status(fiber.StatusBadGateway).SendString("Platform settings are unavailable right now. Please try again.")
	}

	return Render(c, superadmin.Settings(lang, *settings, user, schoolName))
}

// SuperAdminUpdateSettings
// @Description Updates platform settings sections (General, Security, Storage, SMTP, SMS, Subscription, Features)
// @Router /superadmin/settings [put]
func (h *PageHandler) SuperAdminUpdateSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	section := strings.TrimSpace(c.FormValue("section"))
	dto := domain.UpdatePlatformSettingsDTO{}

	switch section {
	case "general":
		dto.General = &domain.GeneralConfig{
			PlatformName:      c.FormValue("platform_name"),
			PlatformTagline:   c.FormValue("platform_tagline"),
			SupportEmail:      c.FormValue("support_email"),
			SupportPhone:      c.FormValue("support_phone"),
			LogoURL:           c.FormValue("logo_url"),
			FaviconURL:        c.FormValue("favicon_url"),
			TermsOfServiceURL: c.FormValue("terms_of_service_url"),
			PrivacyPolicyURL:  c.FormValue("privacy_policy_url"),
		}
	case "localization":
		dto.Localization = localizationFromForm(c)
	case "security":
		minPass, _ := strconv.Atoi(c.FormValue("min_password_length"))
		maxLogin, _ := strconv.Atoi(c.FormValue("max_login_attempts"))
		lockout, _ := strconv.Atoi(c.FormValue("lockout_duration_mins"))
		sessionTimeout, _ := strconv.Atoi(c.FormValue("session_timeout_mins"))
		dto.Security = &domain.SecurityPolicyConfig{
			MinPasswordLength:   minPass,
			RequireUppercase:    c.FormValue("require_uppercase") == "true",
			RequireNumbers:      c.FormValue("require_numbers") == "true",
			RequireSpecialChars: c.FormValue("require_special_chars") == "true",
			MaxLoginAttempts:    maxLogin,
			LockoutDurationMins: lockout,
			SessionTimeoutMins:  sessionTimeout,
			MFAEnforcement:      c.FormValue("mfa_enforcement"),
		}
	case "storage":
		maxUpload, _ := strconv.Atoi(c.FormValue("max_upload_size_mb"))
		dto.Storage = &domain.StorageConfig{
			Provider:        c.FormValue("storage_provider"),
			BucketName:      c.FormValue("bucket_name"),
			Region:          c.FormValue("region"),
			Endpoint:        c.FormValue("endpoint"),
			AccessKey:       c.FormValue("access_key"),
			SecretKey:       c.FormValue("secret_key"),
			MaxUploadSizeMB: maxUpload,
			CDNEndpoint:     c.FormValue("cdn_endpoint"),
		}
	case "smtp":
		port, _ := strconv.Atoi(c.FormValue("smtp_port"))
		dto.SMTP = &domain.SMTPConfig{
			Provider:   c.FormValue("smtp_provider"),
			Host:       c.FormValue("smtp_host"),
			Port:       port,
			Username:   c.FormValue("smtp_username"),
			Password:   c.FormValue("smtp_password"),
			FromEmail:  c.FormValue("smtp_from_email"),
			Encryption: c.FormValue("smtp_encryption"),
			IsEnabled:  c.FormValue("smtp_enabled") == "true",
		}
	case "sms":
		dto.SMS = &domain.SMSConfig{
			Provider:   c.FormValue("sms_provider"),
			SenderID:   c.FormValue("sms_sender_id"),
			AccountSID: c.FormValue("sms_account_sid"),
			AuthToken:  c.FormValue("sms_auth_token"),
			IsEnabled:  c.FormValue("sms_enabled") == "true",
		}
	case "subscription":
		trial, _ := strconv.Atoi(c.FormValue("default_trial_days"))
		grace, _ := strconv.Atoi(c.FormValue("grace_period_days"))
		maxStudents, _ := strconv.Atoi(c.FormValue("default_max_students"))
		maxTeachers, _ := strconv.Atoi(c.FormValue("default_max_teachers"))
		storageMB, _ := strconv.ParseInt(c.FormValue("default_storage_mb"), 10, 64)
		dto.Subscription = &domain.SubscriptionDefaultsConfig{
			DefaultTrialDays:   trial,
			GracePeriodDays:    grace,
			DefaultPlanID:      c.FormValue("default_plan_id"),
			DefaultMaxStudents: maxStudents,
			DefaultMaxTeachers: maxTeachers,
			DefaultStorageMB:   storageMB,
		}
	case "backup_schedule":
		retention, _ := strconv.Atoi(c.FormValue("retention_days"))
		dto.BackupSchedule = &domain.BackupScheduleConfig{
			IsEnabled:     c.FormValue("backup_enabled") == "true",
			Frequency:     c.FormValue("backup_frequency"),
			BackupTimeUTC: c.FormValue("backup_time_utc"),
			RetentionDays: retention,
			StorageBucket: c.FormValue("storage_bucket"),
		}
	case "feature_flags":
		flags := map[string]bool{
			"enable_ai_grading_assistant": c.FormValue("enable_ai_grading_assistant") == "true",
			"enable_sms_broadcasts":       c.FormValue("enable_sms_broadcasts") == "true",
			"enable_online_examinations":  c.FormValue("enable_online_examinations") == "true",
			"enable_parent_portal_app":    c.FormValue("enable_parent_portal_app") == "true",
			"enable_digital_id_cards":     c.FormValue("enable_digital_id_cards") == "true",
			"enable_khqr_payments":        c.FormValue("enable_khqr_payments") == "true",
		}
		dto.FeatureFlags = flags
	default:
		_ = c.BodyParser(&dto)
	}

	if _, err := h.client.UpdatePlatformSettings(ctx, token, dto); err != nil {
		log.Printf("[superadmin] update settings failed: %v", err)
		if c.Get("HX-Request") == "true" {
			return Render(c, superadmin.SettingsToast(false, i18n.T(lang, "common.error.generic")))
		}
		return c.Status(fiber.StatusInternalServerError).SendString(i18n.T(lang, "common.error.generic"))
	}

	if c.Get("HX-Request") == "true" {
		return Render(c, superadmin.SettingsToast(true, i18n.T(lang, "superadmin.settings.saveSuccess")))
	}

	return c.Redirect("/superadmin/settings", fiber.StatusSeeOther)
}

// localizationFromForm reads the Localization tab. The default language is always kept in the
// supported list, so schools can't default to a language they don't offer.
func localizationFromForm(c *fiber.Ctx) *domain.LocalizationConfig {
	cfg := &domain.LocalizationConfig{
		DefaultTimezone: strings.TrimSpace(c.FormValue("default_timezone")),
		DefaultCurrency: strings.ToUpper(strings.TrimSpace(c.FormValue("default_currency"))),
		DateFormat:      strings.TrimSpace(c.FormValue("date_format")),
		DefaultLanguage: strings.TrimSpace(c.FormValue("default_language")),
	}
	supported := []string{}
	if cfg.DefaultLanguage != "" {
		supported = append(supported, cfg.DefaultLanguage)
	}
	for _, raw := range formValues(c, "supported_languages") {
		if v := strings.TrimSpace(raw); v != "" && !slices.Contains(supported, v) {
			supported = append(supported, v)
		}
	}
	cfg.SupportedLanguages = supported
	return cfg
}

// formValues returns every value submitted for a repeated form field (e.g. a checkbox group),
// from a urlencoded or multipart body.
func formValues(c *fiber.Ctx, key string) []string {
	if form, err := c.MultipartForm(); err == nil && form != nil {
		return form.Value[key]
	}
	var values []string
	for _, v := range c.Request().PostArgs().PeekMulti(key) {
		values = append(values, string(v))
	}
	return values
}

// SuperAdminToggleMaintenance
// @Description Activates or deactivates maintenance mode and returns updated banner
// @Router /superadmin/maintenance [patch]
func (h *PageHandler) SuperAdminToggleMaintenance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	isActive := c.FormValue("is_active") == "true"
	notice := strings.TrimSpace(c.FormValue("notice_message"))
	allowedIPsStr := strings.TrimSpace(c.FormValue("allowed_ips"))
	var ips []string
	if allowedIPsStr != "" {
		for p := range strings.SplitSeq(allowedIPsStr, ",") {
			trimmed := strings.TrimSpace(p)
			if trimmed != "" {
				ips = append(ips, trimmed)
			}
		}
	}

	dto := domain.ToggleMaintenanceDTO{
		IsActive:      isActive,
		NoticeMessage: notice,
		AllowedIPs:    ips,
	}

	resConfig, err := h.client.ToggleMaintenance(ctx, token, dto)
	if err != nil {
		log.Printf("[superadmin] toggle maintenance failed: %v", err)
		return c.Status(fiber.StatusInternalServerError).SendString(i18n.T(lang, "common.error.generic"))
	}
	if resConfig == nil {
		log.Printf("[superadmin] toggle maintenance: empty response from gateway")
		return c.Status(fiber.StatusBadGateway).SendString(i18n.T(lang, "common.error.generic"))
	}

	if c.Get("HX-Request") == "true" {
		return Render(c, superadmin.MaintenanceBanner(lang, *resConfig))
	}

	return c.Redirect("/superadmin/settings", fiber.StatusSeeOther)
}
