package mock

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

var (
	mockTenantOverridesMu sync.Mutex
	mockTenantOverrides   = map[string]domain.TenantSettingsOverrides{}
	mockSchoolSMTP        = domain.SchoolSMTP{Source: domain.SMTPSourceGlobal}
)

// handleTenantSettings answers the school settings override routes for offline UI work. It reports
// whether path was one of them.
func (h *MockHandler) handleTenantSettings(w http.ResponseWriter, r *http.Request, path string) bool {
	_, rest, found := strings.Cut(path, "/platform/tenants/")
	if !found {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[1] != "settings" {
		return false
	}
	tenantID := parts[0]
	if h.refuseFakeSave(w, r) {
		return true
	}

	mockTenantOverridesMu.Lock()
	defer mockTenantOverridesMu.Unlock()
	overrides := mockTenantOverrides[tenantID]

	switch {
	case r.Method == http.MethodGet && len(parts) == 2:
	case r.Method == http.MethodPut && len(parts) == 2:
		var update domain.TenantSettingsOverrides
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
			writeTenantSettingsError(w, "Invalid settings payload")
			return true
		}
		if update.FeatureFlags != nil {
			overrides.FeatureFlags = update.FeatureFlags
		}
		if update.Security != nil {
			overrides.Security = update.Security
		}
		if update.SMTP != nil {
			update.SMTP.Password = maskIfSet(update.SMTP.Password)
			overrides.SMTP = update.SMTP
		}
		if update.SMS != nil {
			update.SMS.AuthToken = maskIfSet(update.SMS.AuthToken)
			overrides.SMS = update.SMS
		}
	case r.Method == http.MethodDelete && len(parts) == 3:
		switch parts[2] {
		case domain.OverrideSectionFeatureFlags:
			overrides.FeatureFlags = nil
		case domain.OverrideSectionSecurity:
			overrides.Security = nil
		case domain.OverrideSectionSMTP:
			overrides.SMTP = nil
		case domain.OverrideSectionSMS:
			overrides.SMS = nil
		default:
			writeTenantSettingsError(w, "this settings section can't be overridden for a school")
			return true
		}
	default:
		return false
	}
	mockTenantOverrides[tenantID] = overrides

	writeMockData(w, http.StatusOK, mockTenantSettingsView(overrides), nil)
	return true
}

// refuseFakeSave stops a write during a real gateway outage from appearing to succeed and being lost.
// Only explicit mock mode accepts writes.
func (h *MockHandler) refuseFakeSave(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || h.cfg.MockMode {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "The service is temporarily unavailable"})
	return true
}

// handleSchoolSMTP answers a school admin's mail settings routes for offline UI work.
func (h *MockHandler) handleSchoolSMTP(w http.ResponseWriter, r *http.Request, path string) bool {
	if !strings.HasSuffix(path, "/platform/settings/smtp") {
		return false
	}
	if h.refuseFakeSave(w, r) {
		return true
	}
	mockTenantOverridesMu.Lock()
	defer mockTenantOverridesMu.Unlock()
	switch r.Method {
	case http.MethodPut:
		var smtp domain.SMTPConfig
		if err := json.NewDecoder(r.Body).Decode(&smtp); err != nil {
			writeTenantSettingsError(w, "Invalid mail server settings")
			return true
		}
		smtp.Password = maskIfSet(smtp.Password)
		mockSchoolSMTP = domain.SchoolSMTP{Source: domain.SMTPSourceSchool, SMTP: &smtp}
	case http.MethodDelete:
		mockSchoolSMTP = domain.SchoolSMTP{Source: domain.SMTPSourceGlobal}
	}
	writeMockData(w, http.StatusOK, mockSchoolSMTP, nil)
	return true
}

func maskIfSet(secret string) string {
	if secret == "" {
		return ""
	}
	return "********"
}

func writeTenantSettingsError(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": message})
}

func mockTenantSettingsView(overrides domain.TenantSettingsOverrides) domain.TenantSettingsView {
	mockSettingsMu.RLock()
	settings := mockSettings
	mockSettingsMu.RUnlock()

	global := domain.TenantSettingsOverrides{FeatureFlags: settings.FeatureFlags, Security: &settings.Security, SMTP: &settings.SMTP, SMS: &settings.SMS}
	effective := global
	effective.FeatureFlags = map[string]bool{}
	for name, enabled := range global.FeatureFlags {
		effective.FeatureFlags[name] = enabled
	}
	for name, enabled := range overrides.FeatureFlags {
		effective.FeatureFlags[name] = enabled
	}
	if overrides.Security != nil {
		effective.Security = overrides.Security
	}
	if overrides.SMTP != nil {
		effective.SMTP = overrides.SMTP
	}
	if overrides.SMS != nil {
		effective.SMS = overrides.SMS
	}
	return domain.TenantSettingsView{Overrides: overrides, Global: global, Effective: effective}
}
