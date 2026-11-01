package domain

import "time"

// PlatformInfo is the platform's public identity and display settings, from GET /platform/info.
type PlatformInfo struct {
	PlatformName       string   `json:"platform_name"`
	PlatformTagline    string   `json:"platform_tagline"`
	SupportEmail       string   `json:"support_email"`
	SupportPhone       string   `json:"support_phone"`
	LogoURL            string   `json:"logo_url"`
	FaviconURL         string   `json:"favicon_url"`
	TermsOfServiceURL  string   `json:"terms_of_service_url"`
	PrivacyPolicyURL   string   `json:"privacy_policy_url"`
	DateFormat         string   `json:"date_format"`
	DefaultLanguage    string   `json:"default_language"`
	SupportedLanguages []string `json:"supported_languages"`
}

// MaintenanceStatus is the public maintenance state, from GET /platform/maintenance/status.
type MaintenanceStatus struct {
	IsActive       bool       `json:"is_active"`
	NoticeMessage  string     `json:"notice_message"`
	EstimatedEndAt *time.Time `json:"estimated_end_at,omitempty"`
}
