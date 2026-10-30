package handler

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

// --- Super Admin Role Handlers ---

// SuperAdminOverview
// @Description Renders super admin platform dashboard overview with real API metrics
// @Router /superadmin [get]
func (h *PageHandler) SuperAdminOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	lang, userName, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	tenants := mock.GetMockSchoolTenants()
	totalCount := len(tenants)

	if h.client != nil {
		resp, err := h.client.ListTenants(ctx, token, "all", 1, 20)
		if err == nil && resp != nil && len(resp.Data) > 0 {
			tenants = resp.Data
			totalCount = resp.Meta.Total
			if totalCount == 0 {
				totalCount = len(tenants)
			}
		}
	}

	return Render(c, superadmin.Dashboard(lang, tenants, totalCount, userName))
}

// SuperAdminTenants
// @Description Renders tenant (school) management page with live school list from API
// @Router /superadmin/tenants [get]
func (h *PageHandler) SuperAdminTenants(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	// If requested via HTMX partial, return the table fragment directly
	if c.Get("HX-Request") == "true" && c.Query("partial") == "true" {
		return h.SuperAdminTenantsTable(c)
	}

	lang, userName, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	status := c.Query("status", "all")
	page := c.QueryInt("page", 1)

	tenants := mock.GetMockSchoolTenants()
	totalCount := len(tenants)

	if h.client != nil {
		resp, err := h.client.ListTenants(ctx, token, status, page, 50)
		if err == nil && resp != nil && len(resp.Data) > 0 {
			tenants = resp.Data
			totalCount = resp.Meta.Total
			if totalCount == 0 {
				totalCount = len(tenants)
			}
		}
	}

	return Render(c, superadmin.Tenants(lang, tenants, totalCount, userName))
}

// SuperAdminTenantsTable
// @Description Renders partial HTML fragment for tenant table and mobile cards
// @Router /superadmin/tenants/table [get]
func (h *PageHandler) SuperAdminTenantsTable(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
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

	tenants := mock.GetMockSchoolTenants()
	if h.client != nil {
		resp, err := h.client.ListTenants(ctx, token, status, page, 50)
		if err == nil && resp != nil && len(resp.Data) > 0 {
			tenants = resp.Data
		}
	}

	filtered := filterTenants(tenants, query, plan)
	return Render(c, superadmin.TenantListPartial(lang, filtered))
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
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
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
		return c.Status(fiber.StatusBadRequest).SendString("school_name, subdomain, and admin_email are required")
	}

	var newTenant *domain.SchoolTenant
	if h.client != nil {
		created, err := h.client.CreateTenant(ctx, token, req)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString("Failed to provision tenant: " + err.Error())
		}
		newTenant = created
	}

	if newTenant == nil {
		newTenant = &domain.SchoolTenant{
			ID:        "tenant-" + req.Subdomain + "-uuid-999",
			Name:      req.SchoolName,
			Subdomain: req.Subdomain,
			Email:     req.AdminEmail,
			Status:    "ACTIVE",
			PlanID:    req.PlanTier,
			Quota: domain.TenantQuota{
				MaxStudents: req.MaxStudents,
				MaxTeachers: 50,
			},
			Branding: domain.TenantBranding{
				PrimaryColor: req.PrimaryColor,
			},
		}
	}

	// For HTMX partial requests, return the new row to prepend in-place
	if c.Get("HX-Request") == "true" {
		return Render(c, superadmin.TenantRow(lang, *newTenant))
	}
	return c.Redirect("/superadmin/tenants", fiber.StatusSeeOther)
}

// SuperAdminUpdateTenantStatus
// @Description Modifies tenant active/suspended status and returns updated row/card fragment
// @Router /superadmin/tenants/{id}/status [patch]
func (h *PageHandler) SuperAdminUpdateTenantStatus(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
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

	if h.client != nil {
		if err := h.client.UpdateTenantStatus(ctx, token, tenantID, status); err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString("Failed to update status: " + err.Error())
		}
	}

	// Locate or build updated tenant for immediate in-place DOM replacement
	updatedTenant := domain.SchoolTenant{
		ID:        tenantID,
		Name:      "School " + tenantID,
		Subdomain: tenantID,
		Status:    status,
		PlanID:    "GROWTH",
		Quota: domain.TenantQuota{
			MaxStudents: 500,
			MaxTeachers: 50,
		},
	}
	for _, t := range mock.GetMockSchoolTenants() {
		if t.ID == tenantID || t.Subdomain == tenantID {
			updatedTenant = t
			updatedTenant.Status = status
			break
		}
	}
	if h.client != nil {
		if resp, err := h.client.ListTenants(ctx, token, "all", 1, 50); err == nil && resp != nil {
			for _, t := range resp.Data {
				if t.ID == tenantID || t.Subdomain == tenantID {
					updatedTenant = t
					updatedTenant.Status = status
					break
				}
			}
		}
	}

	// HTMX in-place swap: swap the target element with the freshly rendered component
	if c.Get("HX-Request") == "true" {
		target := c.Get("HX-Target")
		if strings.HasPrefix(target, "tenant-card-") {
			return Render(c, superadmin.TenantMobileCard(lang, updatedTenant))
		}
		return Render(c, superadmin.TenantRow(lang, updatedTenant))
	}

	return c.SendStatus(fiber.StatusOK)
}

// SuperAdminSubscriptions
// @Description Renders subscription management page
// @Router /superadmin/subscriptions [get]
func (h *PageHandler) SuperAdminSubscriptions(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, superadmin.Subscriptions(lang, userName, schoolName))
}

// SuperAdminLogs
// @Description Renders platform logs page
// @Router /superadmin/logs [get]
func (h *PageHandler) SuperAdminLogs(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, superadmin.Logs(lang, userName, schoolName))
}

// SuperAdminSettings
// @Description Renders platform settings page with live OpenAPI configuration
// @Router /superadmin/settings [get]
func (h *PageHandler) SuperAdminSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}

	settings := mock.GetMockPlatformSettings()
	if h.client != nil {
		if s, err := h.client.GetPlatformSettings(ctx, token); err == nil && s != nil {
			settings = *s
		}
	}

	return Render(c, superadmin.Settings(lang, settings, userName, schoolName))
}

// SuperAdminUpdateSettings
// @Description Updates platform settings sections (General, Security, Storage, SMTP, SMS, Subscription, Features)
// @Router /superadmin/settings [put]
func (h *PageHandler) SuperAdminUpdateSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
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

	if h.client != nil {
		if _, err := h.client.UpdatePlatformSettings(ctx, token, dto); err != nil {
			if c.Get("HX-Request") == "true" {
				return Render(c, superadmin.SettingsToast(false, "Failed to save: "+err.Error()))
			}
			return c.Status(fiber.StatusInternalServerError).SendString(err.Error())
		}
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
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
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

	var resConfig *domain.MaintenanceConfig
	if h.client != nil {
		res, err := h.client.ToggleMaintenance(ctx, token, dto)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString("Failed to toggle maintenance: " + err.Error())
		}
		resConfig = res
	} else {
		resConfig = &domain.MaintenanceConfig{
			IsActive:      isActive,
			NoticeMessage: notice,
			AllowedIPs:    ips,
		}
	}

	if c.Get("HX-Request") == "true" {
		return Render(c, superadmin.MaintenanceBanner(lang, *resConfig))
	}

	return c.Redirect("/superadmin/settings", fiber.StatusSeeOther)
}
