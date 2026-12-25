package mock

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

var (
	mockSettingsMu sync.RWMutex
	mockSettings   = GetMockPlatformSettings()

	mockTenantsMu sync.RWMutex
	mockTenants   = GetMockSchoolTenants()
)

// MockHandler is a standalone HTTP handler that mocks backend microservices and the API gateway.
type MockHandler struct {
	cfg *config.Config
}

// NewHandler creates a new MockHandler.
func NewHandler(cfg *config.Config) http.Handler {
	return &MockHandler{cfg: cfg}
}

func (h *MockHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	// Falling back to the mock must not fake a save: during a real gateway outage, a school's change
	// would appear to succeed and be lost. Only explicit mock mode accepts writes here.
	if r.Method != http.MethodGet && !h.cfg.MockMode && isSchoolAdminPath(path) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "The service is temporarily unavailable"})
		return
	}
	// Portal demo data only in explicit mock mode: during an outage (MOCK_FALLBACK) a parent must not
	// see demo grades as their child's. Before the school admin routes, which would read
	// /staff/payslips as a staff member ID.
	if h.cfg.MockMode && servePortal(w, r) {
		return
	}
	if h.cfg.MockMode && serveNotification(w, r) {
		return
	}
	if h.cfg.MockMode && (serveTimetablePeriods(w, r) || serveClassSubjectMappings(w, r) || serveTimetableBuilder(w, r)) {
		return
	}
	if serveSchoolAdmin(w, r) {
		return
	}

	if h.handleSchoolSMTP(w, r, path) {
		return
	}
	if h.handleTenantSettings(w, r, path) {
		return
	}

	switch {
	// Tenant Lookup: GET /api/v1/tenants/public/lookup
	case strings.HasSuffix(path, "/tenants/public/lookup") && r.Method == http.MethodGet:
		h.handleTenantLookup(w, r)

	// List Tenants: GET /api/v1/tenants
	case (strings.HasSuffix(path, "/tenants") || strings.HasSuffix(path, "/tenants/")) && r.Method == http.MethodGet:
		h.handleListTenants(w, r)

	// Create Tenant: POST /api/v1/tenants
	case (strings.HasSuffix(path, "/tenants") || strings.HasSuffix(path, "/tenants/")) && r.Method == http.MethodPost:
		h.handleCreateTenant(w, r)

	// Update Status: PATCH /api/v1/tenants/:id/status
	case strings.Contains(path, "/tenants/") && strings.HasSuffix(path, "/status") && r.Method == http.MethodPatch:
		h.handleUpdateTenantStatus(w, r)

	// User Login: POST /api/v1/auth/login
	case strings.HasSuffix(path, "/auth/login") && r.Method == http.MethodPost:
		h.handleLogin(w, r)

	// Refresh Token: POST /api/v1/auth/refresh
	case strings.HasSuffix(path, "/auth/refresh") && r.Method == http.MethodPost:
		h.handleRefreshToken(w, r)

	// User Profile: GET /api/v1/auth/me
	case strings.HasSuffix(path, "/auth/me") && r.Method == http.MethodGet:
		h.handleCurrentUser(w, r)

	// Assets: GET /api/v1/assets/public/*
	case strings.Contains(path, "/assets/public") && r.Method == http.MethodGet:
		h.handleAssets(w, r)

	// Public platform information
	case strings.HasSuffix(path, "/platform/info") && r.Method == http.MethodGet:
		h.handlePlatformInfo(w, r)

	// Platform Settings: GET /api/v1/platform/settings
	case strings.HasSuffix(path, "/platform/settings") && r.Method == http.MethodGet:
		h.handleGetPlatformSettings(w, r)

	// Platform Settings: PUT /api/v1/platform/settings
	case strings.HasSuffix(path, "/platform/settings") && r.Method == http.MethodPut:
		h.handleUpdatePlatformSettings(w, r)

	// Maintenance: PATCH /api/v1/platform/maintenance
	case strings.HasSuffix(path, "/platform/maintenance") && r.Method == http.MethodPatch:
		h.handleToggleMaintenance(w, r)

	// Maintenance Status: GET /api/v1/platform/maintenance/status
	case strings.HasSuffix(path, "/platform/maintenance/status") && r.Method == http.MethodGet:
		h.handleGetMaintenanceStatus(w, r)

	// Platform Analytics: GET /api/v1/platform/analytics
	case strings.HasSuffix(path, "/platform/analytics") && r.Method == http.MethodGet:
		h.handleGetPlatformAnalytics(w, r)

	// Platform Activities: GET /api/v1/platform/activities
	case strings.HasSuffix(path, "/platform/activities") && r.Method == http.MethodGet:
		h.handleGetPlatformActivities(w, r)

	// Health and Readiness: GET /ready, GET /health
	case (strings.HasSuffix(path, "/ready") || strings.HasSuffix(path, "/health")) && r.Method == http.MethodGet:
		h.handleGetClusterReadiness(w, r)

	// Generic fallback for any other microservice endpoint during offline UI dev
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data":    map[string]interface{}{},
			"message": "Mock API response (Gateway offline or mocked)",
		})
	}
}

func (h *MockHandler) handleTenantLookup(w http.ResponseWriter, r *http.Request) {
	subdomain := r.URL.Query().Get("subdomain")
	if subdomain == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "subdomain is required",
		})
		return
	}

	tenantData := GetTenant(subdomain, h.cfg.DefaultTenant, h.cfg.DefaultLogo, h.cfg.DefaultColor)
	if tenantData == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "tenant not found",
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(domain.TenantLookupResponse{Data: tenantData})
}

func (h *MockHandler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req domain.LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(domain.AuthResponse{
			Success: false,
			Error:   "Invalid request payload",
		})
		return
	}

	authResp, err := Authenticate(req.Username, req.Password, req.Subdomain, req.TenantID)
	if err != nil || (authResp != nil && !authResp.Success) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		errMsg := "Invalid username or password"
		if authResp != nil && authResp.Error != "" {
			errMsg = authResp.Error
		}
		_ = json.NewEncoder(w).Encode(domain.AuthResponse{
			Success: false,
			Error:   errMsg,
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(authResp)
}

func (h *MockHandler) handleRefreshToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.RefreshToken) == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(domain.AuthResponse{
			Success: false,
			Error:   "refresh_token is required",
		})
		return
	}

	authResp := Refresh(req.RefreshToken)
	w.Header().Set("Content-Type", "application/json")
	if !authResp.Success {
		w.WriteHeader(http.StatusUnauthorized)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	_ = json.NewEncoder(w).Encode(authResp)
}

func (h *MockHandler) handleCurrentUser(w http.ResponseWriter, r *http.Request) {
	username := "developer"
	fullName := "Dev User (developer)"
	role := "student"

	tokenStr := ""
	if cookie, err := r.Cookie("access_token"); err == nil && cookie.Value != "" {
		tokenStr = cookie.Value
	} else if authHdr := r.Header.Get("Authorization"); authHdr != "" {
		tokenStr = authHdr
	}

	if tokenStr != "" {
		if sess, err := session.ParseDemoToken(tokenStr); err == nil && sess != nil {
			if sess.Username != "" {
				username = sess.Username
			}
			if sess.FullName != "" {
				fullName = sess.FullName
			}
			if sess.Role != "" {
				role = sess.Role
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data": map[string]interface{}{
			"username":  username,
			"full_name": fullName,
			"role":      role,
		},
	})
}

func (h *MockHandler) handleAssets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	// 1x1 transparent PNG
	transparentPNG := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
		0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
		0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
	}
	_, _ = w.Write(transparentPNG)
}

func (h *MockHandler) handleListTenants(w http.ResponseWriter, r *http.Request) {
	mockTenantsMu.RLock()
	tenants := make([]domain.SchoolTenant, len(mockTenants))
	copy(tenants, mockTenants)
	mockTenantsMu.RUnlock()

	statusFilter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))

	filtered := make([]domain.SchoolTenant, 0, len(tenants))
	for _, t := range tenants {
		if statusFilter == "" || statusFilter == "ALL" || strings.ToUpper(t.Status) == statusFilter {
			filtered = append(filtered, t)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(domain.TenantListResponse{
		Success: true,
		Data:    filtered,
		Meta: domain.TenantListMeta{
			Page:     1,
			PageSize: 20,
			Total:    len(filtered),
		},
	})
}

func (h *MockHandler) handleCreateTenant(w http.ResponseWriter, r *http.Request) {
	var req domain.CreateTenantRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "Invalid request payload"})
		return
	}

	req.SchoolName = strings.TrimSpace(req.SchoolName)
	req.Subdomain = strings.ToLower(strings.TrimSpace(req.Subdomain))
	req.AdminEmail = strings.TrimSpace(req.AdminEmail)

	if req.SchoolName == "" || req.Subdomain == "" || req.AdminEmail == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "School name, subdomain, and admin email are required"})
		return
	}

	if strings.HasPrefix(req.Subdomain, "duplicate") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "subdomain is already registered"})
		return
	}

	planID := req.PlanTier
	if planID == "" {
		planID = "plan-growth-monthly"
	}
	maxStudents := req.MaxStudents
	if maxStudents <= 0 {
		maxStudents = 500
	}
	primaryColor := req.PrimaryColor
	if primaryColor == "" {
		primaryColor = "#2563EB"
	}

	mockTenantsMu.Lock()
	defer mockTenantsMu.Unlock()

	for i, t := range mockTenants {
		if strings.EqualFold(t.Subdomain, req.Subdomain) {
			updatedTenant := domain.SchoolTenant{
				ID:        t.ID,
				Name:      req.SchoolName,
				Subdomain: req.Subdomain,
				Email:     req.AdminEmail,
				Status:    t.Status,
				PlanID:    planID,
				Quota: domain.TenantQuota{
					MaxStudents: maxStudents,
					MaxTeachers: req.MaxTeachers,
				},
				Branding: domain.TenantBranding{
					PrimaryColor: primaryColor,
				},
				OnboardingStep: 1,
				CreatedAt:      t.CreatedAt,
			}
			mockTenants[i] = updatedTenant
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(domain.SingleTenantResponse{
				Success: true,
				Data:    &updatedTenant,
				Message: "School provisioned successfully",
			})
			return
		}
	}

	newTenant := domain.SchoolTenant{
		ID:        "tenant-" + req.Subdomain + "-uuid-999",
		Name:      req.SchoolName,
		Subdomain: req.Subdomain,
		Email:     req.AdminEmail,
		Status:    "ACTIVE",
		PlanID:    planID,
		Quota: domain.TenantQuota{
			MaxStudents: maxStudents,
			MaxTeachers: req.MaxTeachers,
		},
		Branding: domain.TenantBranding{
			PrimaryColor: primaryColor,
		},
		OnboardingStep: 1,
		CreatedAt:      time.Now().Format(time.RFC3339),
	}

	mockTenants = append([]domain.SchoolTenant{newTenant}, mockTenants...)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(domain.SingleTenantResponse{
		Success: true,
		Data:    &newTenant,
		Message: "School provisioned successfully",
	})
}

func (h *MockHandler) handleUpdateTenantStatus(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	parts := strings.Split(strings.Trim(path, "/"), "/")
	var tenantID string
	for i, p := range parts {
		if p == "tenants" && i+1 < len(parts) {
			tenantID = parts[i+1]
			break
		}
	}

	var req struct {
		Status string `json:"status"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if tenantID != "" && req.Status != "" {
		mockTenantsMu.Lock()
		for i := range mockTenants {
			if mockTenants[i].ID == tenantID {
				mockTenants[i].Status = strings.ToUpper(strings.TrimSpace(req.Status))
				break
			}
		}
		mockTenantsMu.Unlock()
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Tenant status updated successfully",
	})
}

func (h *MockHandler) handlePlatformInfo(w http.ResponseWriter, _ *http.Request) {
	mockSettingsMu.RLock()
	settings := mockSettings
	mockSettingsMu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.PlatformInfo{
		PlatformName:       settings.General.PlatformName,
		PlatformTagline:    settings.General.PlatformTagline,
		SupportEmail:       settings.General.SupportEmail,
		SupportPhone:       settings.General.SupportPhone,
		LogoURL:            settings.General.LogoURL,
		FaviconURL:         settings.General.FaviconURL,
		TermsOfServiceURL:  settings.General.TermsOfServiceURL,
		PrivacyPolicyURL:   settings.General.PrivacyPolicyURL,
		DateFormat:         settings.Localization.DateFormat,
		DefaultLanguage:    settings.Localization.DefaultLanguage,
		SupportedLanguages: settings.Localization.SupportedLanguages,
	}})
}

func (h *MockHandler) handleGetPlatformSettings(w http.ResponseWriter, r *http.Request) {
	mockSettingsMu.RLock()
	data := mockSettings
	mockSettingsMu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(domain.PlatformSettingsAPIResponse{
		Success: true,
		Message: "Platform settings retrieved successfully",
		Data:    &data,
	})
}

func (h *MockHandler) handleUpdatePlatformSettings(w http.ResponseWriter, r *http.Request) {
	var dto domain.UpdatePlatformSettingsDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"message": "Invalid settings payload",
		})
		return
	}

	mockSettingsMu.Lock()
	if dto.General != nil {
		mockSettings.General = *dto.General
	}
	if dto.Security != nil {
		mockSettings.Security = *dto.Security
	}
	if dto.Storage != nil {
		mockSettings.Storage = *dto.Storage
	}
	if dto.Subscription != nil {
		mockSettings.Subscription = *dto.Subscription
	}
	if dto.FeatureFlags != nil {
		mockSettings.FeatureFlags = dto.FeatureFlags
	}
	if dto.SMTP != nil {
		mockSettings.SMTP = *dto.SMTP
	}
	if dto.SMS != nil {
		mockSettings.SMS = *dto.SMS
	}
	if dto.Localization != nil {
		mockSettings.Localization = *dto.Localization
	}
	if dto.Maintenance != nil {
		mockSettings.Maintenance = *dto.Maintenance
	}
	if dto.BackupSchedule != nil {
		mockSettings.BackupSchedule = *dto.BackupSchedule
	}
	mockSettings.UpdatedAt = time.Now().UTC()
	updated := mockSettings
	mockSettingsMu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(domain.PlatformSettingsAPIResponse{
		Success: true,
		Message: "Platform settings updated successfully",
		Data:    &updated,
	})
}

func (h *MockHandler) handleToggleMaintenance(w http.ResponseWriter, r *http.Request) {
	var dto domain.ToggleMaintenanceDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"message": "Invalid maintenance payload",
		})
		return
	}

	mockSettingsMu.Lock()
	mockSettings.Maintenance.IsActive = dto.IsActive
	if dto.NoticeMessage != "" {
		mockSettings.Maintenance.NoticeMessage = dto.NoticeMessage
	}
	if dto.EstimatedEndAt != nil {
		mockSettings.Maintenance.EstimatedEndAt = dto.EstimatedEndAt
	}
	if len(dto.AllowedIPs) > 0 {
		mockSettings.Maintenance.AllowedIPs = dto.AllowedIPs
	}
	res := mockSettings.Maintenance
	mockSettingsMu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(domain.MaintenanceAPIResponse{
		Success: true,
		Message: "Maintenance status updated successfully",
		Data:    &res,
	})
}

func (h *MockHandler) handleGetMaintenanceStatus(w http.ResponseWriter, r *http.Request) {
	mockSettingsMu.RLock()
	res := mockSettings.Maintenance
	mockSettingsMu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(domain.MaintenanceAPIResponse{
		Success: true,
		Data:    &res,
	})
}

func (h *MockHandler) handleGetPlatformAnalytics(w http.ResponseWriter, r *http.Request) {
	data := GetMockPlatformDashboardData()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(domain.PlatformAnalyticsAPIResponse{
		Success: true,
		Data:    &data,
	})
}

func (h *MockHandler) handleGetClusterReadiness(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  "ready",
		"service": "api-gateway",
		"checks": map[string]any{
			"postgres": map[string]any{
				"status":     "up",
				"latency_ms": 2,
			},
			"nats": map[string]any{
				"status":     "up",
				"latency_ms": 1,
			},
		},
	})
}

func (h *MockHandler) handleGetPlatformActivities(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	if pageSize < 1 {
		pageSize = 5
	}
	data := GetMockPlatformActivities(page, pageSize)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(domain.PlatformActivitiesAPIResponse{
		Success: true,
		Data:    data.Events,
		Meta: &domain.PaginationMeta{
			Total:      data.Total,
			Page:       data.Page,
			PageSize:   data.PageSize,
			TotalPages: data.TotalPages,
		},
	})
}
