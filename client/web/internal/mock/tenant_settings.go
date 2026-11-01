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

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	view := mockTenantSettingsView(overrides)
	_ = json.NewEncoder(w).Encode(domain.TenantSettingsAPIResponse{Success: true, Data: &view})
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
	_ = json.NewEncoder(w).Encode(domain.TenantSettingsAPIResponse{Message: message})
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
