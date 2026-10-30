package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

// GatewayTransport is an http.RoundTripper middleware that intercepts gateway calls
// and automatically forwards them to a local MockHandler when MOCK_API=true or
// when the real API Gateway is unreachable/timing out.
type GatewayTransport struct {
	Base         http.RoundTripper
	MockHandler  http.Handler
	MockMode     bool
	MockFallback bool
}

func (t *GatewayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// 1. Forced Mock Mode: immediately serve through MockHandler
	if t.MockMode && t.MockHandler != nil {
		rec := httptest.NewRecorder()
		t.MockHandler.ServeHTTP(rec, req)
		return rec.Result(), nil
	}

	// Buffer request body so it can be safely re-read if fallback is triggered
	var bodyBytes []byte
	if req.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		if err == nil {
			req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		}
	}

	// 2. Real API Request execution
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}

	resp, err := base.RoundTrip(req)

	// 3. Fallback to MockHandler if request failed, timed out, or returned 502/503
	isOfflineOrUnavailable := err != nil || (resp != nil && (resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable))

	if isOfflineOrUnavailable && t.MockFallback && t.MockHandler != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}

		log.Printf("[MOCK FALLBACK] Gateway call to %s %s failed (err: %v); forwarding to MockHandler", req.Method, req.URL.Path, err)

		// Recreate body stream for the mock handler
		if len(bodyBytes) > 0 {
			req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		}

		rec := httptest.NewRecorder()
		t.MockHandler.ServeHTTP(rec, req)
		return rec.Result(), nil
	}

	return resp, err
}

// GatewayClient is the single, unified API client for communicating with the Skool Gateway API.
type GatewayClient struct {
	cfg         *config.Config
	httpClient  *http.Client
	tenantCache sync.Map // string (subdomain) -> *domain.TenantData
	profiles    profileCache
}

// NewGatewayClient constructs the unified GatewayClient equipped with GatewayTransport middleware.
func NewGatewayClient(cfg *config.Config, mockHandler http.Handler) *GatewayClient {
	httpClient := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &GatewayTransport{
			Base:         http.DefaultTransport,
			MockHandler:  mockHandler,
			MockMode:     cfg.MockMode,
			MockFallback: cfg.MockFallback,
		},
	}
	return &GatewayClient{
		cfg:        cfg,
		httpClient: httpClient,
	}
}

// NewGatewayClientWithHTTP constructs a GatewayClient wrapping a custom *http.Client (useful for unit testing).
func NewGatewayClientWithHTTP(cfg *config.Config, httpClient *http.Client) *GatewayClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &GatewayClient{
		cfg:        cfg,
		httpClient: httpClient,
	}
}

// HTTPClient returns the underlying *http.Client.
func (c *GatewayClient) HTTPClient() *http.Client {
	if c.httpClient != nil {
		return c.httpClient
	}
	return http.DefaultClient
}

// Do executes an HTTP request through the Gateway client with optional debug logging.
func (c *GatewayClient) Do(req *http.Request) (*http.Response, error) {
	if c.cfg != nil && c.cfg.DebugMode {
		reqDump, _ := httputil.DumpRequestOut(req, true)
		log.Printf("\n--- GATEWAY REQUEST ---\n%s\n-----------------------\n", string(reqDump))
	}

	cli := c.HTTPClient()
	resp, err := cli.Do(req)
	if err != nil {
		if c.cfg != nil && c.cfg.DebugMode {
			log.Printf("\n--- GATEWAY ERROR ---\n%v\n---------------------\n", err)
		}
		return nil, err
	}

	if c.cfg != nil && c.cfg.DebugMode {
		respDump, _ := httputil.DumpResponse(resp, true)
		log.Printf("\n--- GATEWAY RESPONSE ---\n%s\n------------------------\n", string(respDump))
	}

	return resp, nil
}

// LookupTenant queries GET /api/v1/tenants/public/lookup?subdomain=... with thread-safe caching.
func (c *GatewayClient) LookupTenant(ctx context.Context, subdomain string) (*domain.TenantData, error) {
	clean := strings.TrimSpace(strings.ToLower(subdomain))
	if clean == "" {
		return nil, fmt.Errorf("subdomain is required")
	}

	// 1. Check in-memory cache
	if val, ok := c.tenantCache.Load(clean); ok {
		if data, ok := val.(*domain.TenantData); ok && data != nil {
			return data, nil
		}
	}

	gatewayURL := "http://localhost:8080"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	url := fmt.Sprintf("%s/api/v1/tenants/public/lookup?subdomain=%s", gatewayURL, clean)
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create lookup request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tenant lookup failed with status %d", resp.StatusCode)
	}

	var apiResp domain.TenantLookupResponse
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return nil, fmt.Errorf("failed to decode tenant response: %w", err)
	}
	if apiResp.Data == nil {
		return nil, fmt.Errorf("empty tenant data received")
	}

	c.tenantCache.Store(clean, apiResp.Data)
	return apiResp.Data, nil
}

// FetchSchoolName returns the verified school name for a tenant subdomain, using cached tenant data or querying the Gateway.
func (c *GatewayClient) FetchSchoolName(ctx context.Context, subdomain string) string {
	clean := strings.TrimSpace(strings.ToLower(subdomain))
	switch clean {
	case "", "admin", "global", "system":
		return "Skool Cloud"
	}

	tenantData, err := c.LookupTenant(ctx, clean)
	if err == nil && tenantData != nil && tenantData.SchoolName != "" {
		return strings.TrimSpace(tenantData.SchoolName)
	}

	return session.FormatSchoolName(clean)
}

// RefreshToken exchanges a refresh token for a new access token and refresh token via POST /api/v1/auth/refresh.
func (c *GatewayClient) RefreshToken(ctx context.Context, refreshToken string) (*domain.AuthResponse, error) {
	cleanToken := strings.TrimSpace(refreshToken)
	if cleanToken == "" {
		return nil, fmt.Errorf("refresh token is required")
	}

	payload := map[string]string{
		"refresh_token": cleanToken,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to encode refresh payload: %w", err)
	}

	gatewayURL := "http://localhost:8080"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	url := fmt.Sprintf("%s/api/v1/auth/refresh", gatewayURL)
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create refresh request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token refresh failed with status %d", resp.StatusCode)
	}

	var authResp domain.AuthResponse
	if err := json.NewDecoder(resp.Body).Decode(&authResp); err != nil {
		return nil, fmt.Errorf("failed to decode refresh response: %w", err)
	}
	if !authResp.Success || authResp.Data == nil || authResp.Data.AccessToken == "" {
		return nil, fmt.Errorf("invalid refresh response received from gateway")
	}

	return &authResp, nil
}

// ListTenants fetches paginated school tenants for super admin management via GET /api/v1/tenants.
func (c *GatewayClient) ListTenants(ctx context.Context, token string, status string, page, pageSize int) (*domain.TenantListResponse, error) {
	gatewayURL := "http://localhost:8000"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}

	targetURL := fmt.Sprintf("%s/api/v1/tenants?page=%d&page_size=%d", gatewayURL, page, pageSize)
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
	gatewayURL := "http://localhost:8000"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	bodyBytes, err := json.Marshal(tenantReq)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal create tenant request: %w", err)
	}

	targetURL := fmt.Sprintf("%s/api/v1/tenants", gatewayURL)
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
	gatewayURL := "http://localhost:8000"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	payload := map[string]string{
		"status": strings.ToUpper(strings.TrimSpace(status)),
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal status update: %w", err)
	}

	targetURL := fmt.Sprintf("%s/api/v1/tenants/%s/status", gatewayURL, tenantID)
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
	gatewayURL := "http://localhost:8000"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	targetURL := fmt.Sprintf("%s/api/v1/platform/settings", gatewayURL)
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
	gatewayURL := "http://localhost:8000"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	bodyBytes, err := json.Marshal(dto)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal platform settings payload: %w", err)
	}

	targetURL := fmt.Sprintf("%s/api/v1/platform/settings", gatewayURL)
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
	gatewayURL := "http://localhost:8000"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	bodyBytes, err := json.Marshal(dto)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal maintenance toggle payload: %w", err)
	}

	targetURL := fmt.Sprintf("%s/api/v1/platform/maintenance", gatewayURL)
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

