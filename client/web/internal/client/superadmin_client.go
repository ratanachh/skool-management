package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// ListTenants fetches paginated school tenants for super admin management via GET /api/v1/tenants.
func (c *GatewayClient) ListTenants(ctx context.Context, token string, status string, page, pageSize int) (*domain.TenantListResponse, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}

	targetURL := fmt.Sprintf("%s/api/v1/tenants?page=%d&page_size=%d", c.gatewayBaseURL(), page, pageSize)
	if status != "" && !strings.EqualFold(status, "all") {
		targetURL += fmt.Sprintf("&status=%s", strings.ToUpper(status))
	}

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create list tenants request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to list tenants with status: %d", resp.StatusCode)
	}

	var res domain.TenantListResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("failed to decode tenant list: %w", err)
	}

	return &res, nil
}

// CreateTenant registers a new school tenant via POST /api/v1/tenants.
func (c *GatewayClient) CreateTenant(ctx context.Context, token string, tenantReq domain.CreateTenantRequest) (*domain.SchoolTenant, error) {
	bodyBytes, err := json.Marshal(tenantReq)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal create tenant request: %w", err)
	}

	targetURL := fmt.Sprintf("%s/api/v1/tenants", c.gatewayBaseURL())
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		var apiErr struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if jsonErr := json.Unmarshal(respBody, &apiErr); jsonErr == nil {
			if apiErr.Error != "" {
				return nil, fmt.Errorf("%s", apiErr.Error)
			}
			if apiErr.Message != "" {
				return nil, fmt.Errorf("%s", apiErr.Message)
			}
		}
		bodyStr := strings.TrimSpace(string(respBody))
		if bodyStr != "" {
			return nil, fmt.Errorf("%s", bodyStr)
		}
		return nil, fmt.Errorf("failed to create tenant with status: %d", resp.StatusCode)
	}

	var res domain.SingleTenantResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("failed to decode create tenant response: %w", err)
	}

	return res.Data, nil
}

// UpdateTenantStatus modifies tenant active/suspended status via PATCH /api/v1/tenants/:id/status.
func (c *GatewayClient) UpdateTenantStatus(ctx context.Context, token string, tenantID string, status string) error {
	payload := map[string]string{
		"status": strings.ToUpper(strings.TrimSpace(status)),
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal status update: %w", err)
	}

	targetURL := fmt.Sprintf("%s/api/v1/tenants/%s/status", c.gatewayBaseURL(), tenantID)
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPatch, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("failed to update tenant status with response: %d", resp.StatusCode)
	}

	return nil
}

// GetPlatformSettings retrieves the platform configuration via GET /api/v1/platform/settings.
func (c *GatewayClient) GetPlatformSettings(ctx context.Context, token string) (*domain.PlatformSettings, error) {
	targetURL := fmt.Sprintf("%s/api/v1/platform/settings", c.gatewayBaseURL())
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create get platform settings request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get platform settings with status: %d", resp.StatusCode)
	}

	var res domain.PlatformSettingsAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("failed to decode platform settings response: %w", err)
	}

	if res.Data == nil {
		return nil, fmt.Errorf("platform settings response missing data payload")
	}

	return res.Data, nil
}

// UpdatePlatformSettings updates platform configuration via PUT /api/v1/platform/settings.
func (c *GatewayClient) UpdatePlatformSettings(ctx context.Context, token string, dto domain.UpdatePlatformSettingsDTO) (*domain.PlatformSettings, error) {
	bodyBytes, err := json.Marshal(dto)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal platform settings payload: %w", err)
	}

	targetURL := fmt.Sprintf("%s/api/v1/platform/settings", c.gatewayBaseURL())
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPut, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create update platform settings request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to update platform settings with status: %d", resp.StatusCode)
	}

	var res domain.PlatformSettingsAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("failed to decode platform settings update response: %w", err)
	}

	if res.Data == nil {
		return nil, fmt.Errorf("platform settings update response missing data payload")
	}

	return res.Data, nil
}

// ToggleMaintenance modifies maintenance mode via PATCH /api/v1/platform/maintenance.
func (c *GatewayClient) ToggleMaintenance(ctx context.Context, token string, dto domain.ToggleMaintenanceDTO) (*domain.MaintenanceConfig, error) {
	bodyBytes, err := json.Marshal(dto)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal maintenance toggle payload: %w", err)
	}

	targetURL := fmt.Sprintf("%s/api/v1/platform/maintenance", c.gatewayBaseURL())
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPatch, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create toggle maintenance request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to toggle maintenance with status: %d", resp.StatusCode)
	}

	var res domain.MaintenanceAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("failed to decode maintenance response: %w", err)
	}

	if res.Data == nil {
		return nil, fmt.Errorf("maintenance response missing data payload")
	}

	return res.Data, nil
}

// GetPlatformAnalytics fetches live aggregated SaaS KPIs and recent events via GET /api/v1/platform/analytics.
func (c *GatewayClient) GetPlatformAnalytics(ctx context.Context, token string) (*domain.PlatformDashboardData, error) {
	targetURL := fmt.Sprintf("%s/api/v1/platform/analytics", c.gatewayBaseURL())
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create get platform analytics request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get platform analytics with status: %d", resp.StatusCode)
	}

	var res domain.PlatformAnalyticsAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("failed to decode platform analytics response: %w", err)
	}

	if res.Data == nil {
		return nil, fmt.Errorf("platform analytics response missing data payload")
	}

	return res.Data, nil
}

// GetPlatformActivities fetches paginated platform activity events via GET /api/v1/platform/activities.
func (c *GatewayClient) GetPlatformActivities(ctx context.Context, token string, page int, pageSize int) (*domain.PlatformActivitiesData, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 5
	}

	targetURL := fmt.Sprintf("%s/api/v1/platform/activities?page=%d&page_size=%d", c.gatewayBaseURL(), page, pageSize)
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create get platform activities request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get platform activities with status: %d", resp.StatusCode)
	}

	var res domain.PlatformActivitiesAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("failed to decode platform activities response: %w", err)
	}

	total := int64(len(res.Data))
	totalPages := 1
	if res.Meta != nil {
		total = res.Meta.Total
		totalPages = res.Meta.TotalPages
		if totalPages < 1 && total > 0 {
			totalPages = int((total + int64(pageSize) - 1) / int64(pageSize))
		}
	}

	return &domain.PlatformActivitiesData{
		Events:     res.Data,
		Page:       page,
		PageSize:   pageSize,
		Total:      total,
		TotalPages: totalPages,
	}, nil
}

type serviceProbeSpec struct {
	Name        string
	Description string
	EnvVar      string
	DefaultURL  string
}

var platformServiceProbes = []serviceProbeSpec{
	{
		Name:        "API Gateway & Auth Proxy",
		Description: "HTTP reverse proxy • Rate limiting & JWT verification active",
		EnvVar:      "GATEWAY_URL",
		DefaultURL:  "http://localhost:8000",
	},
	{
		Name:        "Authentication & Identity Service",
		Description: "Zitadel IAM integration • User sessions & credentials management",
		EnvVar:      "AUTH_SERVICE_URL",
		DefaultURL:  "http://localhost:8081",
	},
	{
		Name:        "Tenant & School Management API",
		Description: "Multi-tenant routing • Tenant isolated database sharding",
		EnvVar:      "TENANT_SERVICE_URL",
		DefaultURL:  "http://localhost:8082",
	},
	{
		Name:        "Academic Structure & Curriculum",
		Description: "Academic years, terms, courses & class schedules",
		EnvVar:      "ACADEMIC_SERVICE_URL",
		DefaultURL:  "http://localhost:8083",
	},
	{
		Name:        "Member & Staff Management",
		Description: "Student admissions, guardian KYC & faculty payroll engine",
		EnvVar:      "MEMBER_SERVICE_URL",
		DefaultURL:  "http://localhost:8084",
	},
	{
		Name:        "Assessment & Attendance Service",
		Description: "Daily student attendance, grading curves & report cards",
		EnvVar:      "ASSESSMENT_SERVICE_URL",
		DefaultURL:  "http://localhost:8085",
	},
	{
		Name:        "Notification & Dispatch Service",
		Description: "Real-time notifications, bulletins & email delivery",
		EnvVar:      "NOTIFICATION_SERVICE_URL",
		DefaultURL:  "http://localhost:8086",
	},
	{
		Name:        "Finance & Tuition Billing",
		Description: "Fee structures, student invoicing & fee collection",
		EnvVar:      "FINANCE_SERVICE_URL",
		DefaultURL:  "http://localhost:8087",
	},
}

// ListSuperAdminAuditLogs fetches paginated multi-tenant audit logs for superadmin via GET /api/v1/auth/audit-logs.
func (c *GatewayClient) ListSuperAdminAuditLogs(ctx context.Context, token string, filter domain.SuperAdminLogFilter) (*domain.AuditLogPage, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	path := fmt.Sprintf("/api/v1/auth/audit-logs?page=%d&page_size=%d", page, pageSize)
	if filter.TenantID != "" && filter.TenantID != "all" {
		path += "&tenant_id=" + url.QueryEscape(filter.TenantID)
	}

	var logs []domain.AuditLog
	var meta domain.PageMeta
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &logs, &meta); err != nil {
		return nil, err
	}

	total := meta.Total
	if total == 0 && len(logs) > 0 {
		total = len(logs)
	}
	totalPages := meta.TotalPages
	if totalPages < 1 {
		totalPages = 1
	}

	// Filter in-memory if level or search keyword are specified
	isFiltered := false
	if filter.Level != "" && filter.Level != "all" {
		isFiltered = true
		var matched []domain.AuditLog
		for _, l := range logs {
			if strings.EqualFold(l.Level(), filter.Level) {
				matched = append(matched, l)
			}
		}
		logs = matched
	}

	if filter.Search != "" {
		isFiltered = true
		tokens := strings.Fields(strings.ToLower(strings.TrimSpace(filter.Search)))
		if len(tokens) > 0 {
			var matched []domain.AuditLog
			for _, l := range logs {
				detailsStr := ""
				if len(l.Details) > 0 {
					if b, err := json.Marshal(l.Details); err == nil {
						detailsStr = strings.ToLower(string(b))
					}
				}
				usernameLower := strings.ToLower(l.Username)
				if usernameLower == "" {
					usernameLower = "system worker"
				}
				actionLower := strings.ToLower(l.Action)
				resourceLower := strings.ToLower(l.Resource)
				ipLower := strings.ToLower(l.IPAddress)
				tenantLower := strings.ToLower(l.TenantID)
				levelLower := strings.ToLower(l.Level())

				allTokensMatch := true
				for _, token := range tokens {
					tokenMatches := strings.Contains(usernameLower, token) ||
						strings.Contains(actionLower, token) ||
						strings.Contains(resourceLower, token) ||
						strings.Contains(ipLower, token) ||
						strings.Contains(tenantLower, token) ||
						strings.Contains(levelLower, token) ||
						strings.Contains(detailsStr, token)
					if !tokenMatches {
						allTokensMatch = false
						break
					}
				}
				if allTokensMatch {
					matched = append(matched, l)
				}
			}
			logs = matched
		}
	}

	if isFiltered {
		total = len(logs)
		totalPages = (total + pageSize - 1) / pageSize
		if totalPages < 1 {
			totalPages = 1
		}
	}

	return &domain.AuditLogPage{
		Logs:       logs,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	}, nil
}

// GetClusterHealth probes the live microservice health and dependency endpoints via real GET /ready probes.
func (c *GatewayClient) GetClusterHealth(ctx context.Context) ([]domain.ClusterServiceStatus, error) {
	if c.cfg != nil && c.cfg.MockMode {
		return defaultClusterHealth("Healthy", "P99: 14ms", "success"), nil
	}

	// Use a direct HTTP client with tight timeout so offline ports fail immediately without blocking
	probeClient := &http.Client{
		Timeout: 800 * time.Millisecond,
	}

	results := make([]domain.ClusterServiceStatus, len(platformServiceProbes))
	var wg sync.WaitGroup

	var mu sync.Mutex
	var postgresFound bool
	var postgresLatency int64
	var natsFound bool
	var natsLatency int64

	for i, spec := range platformServiceProbes {
		wg.Add(1)
		go func(idx int, s serviceProbeSpec) {
			defer wg.Done()

			baseURL := os.Getenv(s.EnvVar)
			if baseURL == "" {
				if s.EnvVar == "GATEWAY_URL" && c.cfg != nil && c.cfg.GatewayURL != "" {
					baseURL = c.cfg.GatewayURL
				} else {
					baseURL = s.DefaultURL
				}
			}
			baseURL = strings.TrimRight(baseURL, "/")

			probeURL := fmt.Sprintf("%s/ready", baseURL)
			reqCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
			defer cancel()

			start := time.Now()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, probeURL, nil)
			if err != nil {
				results[idx] = domain.ClusterServiceStatus{
					Name:        s.Name,
					Description: s.Description,
					Status:      "Offline",
					Latency:     "Down",
					BadgeType:   "danger",
				}
				return
			}
			req.Header.Set("Accept", "application/json")

			resp, err := probeClient.Do(req)
			elapsed := time.Since(start)

			if err != nil {
				results[idx] = domain.ClusterServiceStatus{
					Name:        s.Name,
					Description: s.Description,
					Status:      "Offline",
					Latency:     "Down",
					BadgeType:   "danger",
				}
				return
			}
			defer resp.Body.Close()

			var readiness struct {
				Status string `json:"status"`
				Data   struct {
					Status  string `json:"status"`
					Service string `json:"service"`
					Checks  map[string]struct {
						Status    string `json:"status"`
						LatencyMS int64  `json:"latency_ms"`
					} `json:"checks"`
				} `json:"data"`
				Checks map[string]struct {
					Status    string `json:"status"`
					LatencyMS int64  `json:"latency_ms"`
				} `json:"checks"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&readiness)

			checks := readiness.Checks
			if len(checks) == 0 && len(readiness.Data.Checks) > 0 {
				checks = readiness.Data.Checks
			}

			if pg, ok := checks["postgres"]; ok && strings.EqualFold(pg.Status, "up") {
				mu.Lock()
				postgresFound = true
				if postgresLatency == 0 || pg.LatencyMS < postgresLatency {
					postgresLatency = pg.LatencyMS
				}
				mu.Unlock()
			}

			if n, ok := checks["nats"]; ok && strings.EqualFold(n.Status, "up") {
				mu.Lock()
				natsFound = true
				if natsLatency == 0 || n.LatencyMS < natsLatency {
					natsLatency = n.LatencyMS
				}
				mu.Unlock()
			}

			if resp.StatusCode == http.StatusOK {
				results[idx] = domain.ClusterServiceStatus{
					Name:        s.Name,
					Description: s.Description,
					Status:      "Healthy",
					Latency:     fmt.Sprintf("P99: %dms", elapsed.Milliseconds()),
					BadgeType:   "success",
				}
			} else {
				results[idx] = domain.ClusterServiceStatus{
					Name:        s.Name,
					Description: s.Description,
					Status:      "Degraded",
					Latency:     fmt.Sprintf("HTTP %d", resp.StatusCode),
					BadgeType:   "warning",
				}
			}
		}(i, spec)
	}

	wg.Wait()

	// Append PostgreSQL status from real readiness checks
	dbStatus := "Offline"
	dbBadge := "danger"
	dbLatency := "Down"
	if postgresFound {
		dbStatus = "Healthy"
		dbBadge = "success"
		dbLatency = fmt.Sprintf("Ping: %dms", postgresLatency)
	}
	results = append(results, domain.ClusterServiceStatus{
		Name:        "PostgreSQL Multi-Tenant Shards",
		Description: "Connection pool active • Primary + read replica pool",
		Status:      dbStatus,
		Latency:     dbLatency,
		BadgeType:   dbBadge,
	})

	// Append NATS status from real readiness checks
	natsStatus := "Offline"
	natsBadge := "danger"
	natsLatencyStr := "Down"
	if natsFound {
		natsStatus = "Healthy"
		natsBadge = "success"
		natsLatencyStr = fmt.Sprintf("RTT: %dms", natsLatency)
	}
	results = append(results, domain.ClusterServiceStatus{
		Name:        "NATS Event Bus & Message Queue",
		Description: "Asynchronous events • Worker queues & outbox dispatcher",
		Status:      natsStatus,
		Latency:     natsLatencyStr,
		BadgeType:   natsBadge,
	})

	return results, nil
}

func defaultClusterHealth(status string, latency string, badge string) []domain.ClusterServiceStatus {
	return []domain.ClusterServiceStatus{
		{
			Name:        "API Gateway & Auth Proxy",
			Description: "HTTP reverse proxy • Rate limiting & JWT verification active",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "Authentication & Identity Service",
			Description: "Zitadel IAM integration • User sessions & credentials management",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "Tenant & School Management API",
			Description: "Multi-tenant routing • Tenant isolated database sharding",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "Member & Staff Management",
			Description: "Student admissions, guardian KYC & faculty payroll engine",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "Academic Structure & Curriculum",
			Description: "Academic years, terms, courses & class schedules",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "Assessment & Attendance Service",
			Description: "Daily student attendance, grading curves & report cards",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "Notification & Dispatch Service",
			Description: "Real-time notifications, bulletins & email delivery",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "Finance & Tuition Billing",
			Description: "Fee structures, student invoicing & fee collection",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "PostgreSQL Multi-Tenant Shards",
			Description: "Connection pool active • Primary + read replica pool",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
		{
			Name:        "NATS Event Bus & Message Queue",
			Description: "Asynchronous events • Worker queues & outbox dispatcher",
			Status:      status,
			Latency:     fmt.Sprintf("Probe: %s", latency),
			BadgeType:   badge,
		},
	}
}

// ListSubscriptionPlans fetches purchasable SaaS pricing tiers from GET /api/v1/plans.
func (c *GatewayClient) ListSubscriptionPlans(ctx context.Context, token string, activeOnly bool) ([]domain.SubscriptionPlan, error) {
	targetURL := fmt.Sprintf("%s/api/v1/plans", c.gatewayBaseURL())
	if activeOnly {
		targetURL += "?active_only=true"
	}

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create list plans request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gateway returned status %d", resp.StatusCode)
	}

	var apiResp struct {
		Data []domain.SubscriptionPlan `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return nil, fmt.Errorf("failed to decode subscription plans: %w", err)
	}
	if apiResp.Data == nil {
		return nil, errors.New("subscription plans data missing from response")
	}
	return apiResp.Data, nil
}

// ListTenantSubscriptions fetches tenant subscriptions from GET /api/v1/subscriptions.
func (c *GatewayClient) ListTenantSubscriptions(ctx context.Context, token string, filter domain.SubscriptionFilter) (*domain.SubscriptionPage, error) {
	baseURL := fmt.Sprintf("%s/api/v1/subscriptions", c.gatewayBaseURL())
	v := url.Values{}
	if filter.Status != "" && !strings.EqualFold(filter.Status, "all") {
		v.Set("status", strings.ToUpper(filter.Status))
	}
	if len(v) > 0 {
		baseURL += "?" + v.Encode()
	}

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create list subscriptions request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gateway returned status %d", resp.StatusCode)
	}

	var apiResp struct {
		Data []domain.TenantSubscription `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return nil, fmt.Errorf("failed to decode tenant subscriptions: %w", err)
	}
	if apiResp.Data == nil {
		return nil, errors.New("tenant subscriptions data missing from response")
	}

	// Filter in memory for search/pagination
	var filtered []domain.TenantSubscription
	q := strings.ToLower(strings.TrimSpace(filter.Search))
	planID := strings.TrimSpace(filter.PlanID)

	for _, s := range apiResp.Data {
		if planID != "" && planID != "all" && !strings.EqualFold(s.PlanID, planID) {
			continue
		}
		if q != "" {
			match := strings.Contains(strings.ToLower(s.SchoolName), q) ||
				strings.Contains(strings.ToLower(s.Subdomain), q) ||
				strings.Contains(strings.ToLower(s.PlanName), q) ||
				strings.Contains(strings.ToLower(s.TenantID), q)
			if !match {
				continue
			}
		}
		filtered = append(filtered, s)
	}

	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 {
		pageSize = 10
	}

	total := len(filtered)
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}

	start := (page - 1) * pageSize
	if start >= total {
		return &domain.SubscriptionPage{
			Subscriptions: []domain.TenantSubscription{},
			Page:          page,
			PageSize:      pageSize,
			Total:         total,
			TotalPages:    totalPages,
		}, nil
	}

	end := start + pageSize
	if end > total {
		end = total
	}

	return &domain.SubscriptionPage{
		Subscriptions: filtered[start:end],
		Page:          page,
		PageSize:      pageSize,
		Total:         total,
		TotalPages:    totalPages,
	}, nil
}

// ChangeTenantSubscriptionPlan calls POST /api/v1/subscriptions/:id/change-plan.
func (c *GatewayClient) ChangeTenantSubscriptionPlan(ctx context.Context, token string, subID string, newPlanID string) error {
	targetURL := fmt.Sprintf("%s/api/v1/subscriptions/%s/change-plan", c.gatewayBaseURL(), subID)
	payload, _ := json.Marshal(map[string]string{"new_plan_id": newPlanID})

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("failed to create change plan request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("gateway returned status %d", resp.StatusCode)
	}
	return nil
}

// CancelTenantSubscription calls POST /api/v1/subscriptions/:id/cancel.
func (c *GatewayClient) CancelTenantSubscription(ctx context.Context, token string, subID string, atPeriodEnd bool) error {
	targetURL := fmt.Sprintf("%s/api/v1/subscriptions/%s/cancel", c.gatewayBaseURL(), subID)
	payload, _ := json.Marshal(map[string]bool{"at_period_end": atPeriodEnd})

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("failed to create cancel subscription request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("gateway returned status %d", resp.StatusCode)
	}
	return nil
}


// GetPlatformInfo reads the platform's public identity and display settings.
func (c *GatewayClient) GetPlatformInfo(ctx context.Context) (*domain.PlatformInfo, error) {
	var info domain.PlatformInfo
	if err := c.callJSON(ctx, "", http.MethodGet, "/api/v1/platform/info", nil, &info, nil); err != nil {
		return nil, err
	}
	return &info, nil
}

// GetMaintenanceStatus reads the public maintenance state.
func (c *GatewayClient) GetMaintenanceStatus(ctx context.Context) (*domain.MaintenanceStatus, error) {
	var status domain.MaintenanceStatus
	if err := c.callJSON(ctx, "", http.MethodGet, "/api/v1/platform/maintenance/status", nil, &status, nil); err != nil {
		return nil, err
	}
	return &status, nil
}
