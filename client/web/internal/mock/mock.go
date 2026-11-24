package mock

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

var defaultTenants = map[string]*domain.TenantData{
	"greenwood": {
		TenantID:      "tenant-greenwood-uuid-001",
		Subdomain:     "greenwood",
		SchoolName:    "Greenwood International School",
		PrimaryColor:  "#2563EB",
		LogoURL:       "/branding/greenwood-logo.png",
		Status:        "ACTIVE",
		IsCachedInRAM: true,
	},
	"oakridge": {
		TenantID:      "tenant-oakridge-uuid-002",
		Subdomain:     "oakridge",
		SchoolName:    "Oakridge STEM Academy",
		PrimaryColor:  "#059669",
		LogoURL:       "/branding/oakridge-logo.png",
		Status:        "ACTIVE",
		IsCachedInRAM: true,
	},
}

// GetMockSchoolTenants returns standard seed school tenants for offline development and testing.
func GetMockSchoolTenants() []domain.SchoolTenant {
	return []domain.SchoolTenant{
		{
			ID:             "tenant-greenwood-uuid-001",
			Name:           "Greenwood International School",
			Subdomain:      "greenwood",
			CustomDomain:   "portal.greenwood.edu",
			RegistrationNo: "REG-2026-GW01",
			Email:          "admin@greenwood.edu",
			Phone:          "+1-555-0100",
			Address:        "100 Academy Lane, Greenwood, CA",
			Status:         "ACTIVE",
			PlanID:         "growth_monthly",
			Quota: domain.TenantQuota{
				MaxStudents:  1500,
				MaxTeachers:  100,
				MaxStorageMB: 50000,
			},
			Branding: domain.TenantBranding{
				LogoURL:      "/branding/greenwood-logo.png",
				PrimaryColor: "#2563EB",
				AccentColor:  "#3B82F6",
				SchoolMotto:  "Excellence in Knowledge & Character",
			},
			OnboardingStep: 5,
			CreatedAt:      "2026-08-23T21:49:17Z",
		},
		{
			ID:             "tenant-oakridge-uuid-002",
			Name:           "Oakridge STEM Academy",
			Subdomain:      "oakridge",
			RegistrationNo: "REG-2026-OAK02",
			Email:          "admin@oakridge.edu",
			Phone:          "+1-555-0200",
			Address:        "450 Silicon Blvd, Oakridge, CA",
			Status:         "ACTIVE",
			PlanID:         "starter_monthly",
			Quota: domain.TenantQuota{
				MaxStudents:  500,
				MaxTeachers:  30,
				MaxStorageMB: 10000,
			},
			Branding: domain.TenantBranding{
				LogoURL:      "/branding/oakridge-logo.png",
				PrimaryColor: "#059669",
				AccentColor:  "#10B981",
				SchoolMotto:  "Innovate, Discover, Excel",
			},
			OnboardingStep: 5,
			CreatedAt:      "2026-08-23T21:49:17Z",
		},
	}
}

// MockUser defines mock account profiles for development.
type MockUser struct {
	Username    string
	Email       string
	FullName    string
	Password    string
	Role        string
	TenantID    string
	Subdomain   string
	Permissions []string
}

// SeedUsers contains the standard platform test accounts.
var SeedUsers = []MockUser{
	{
		Username:    "superadmin",
		Email:       "superadmin@skoolsaas.com",
		FullName:    "Global Administrator",
		Password:    "AdminSecret123!",
		Role:        "SUPER_ADMIN",
		TenantID:    "system-global",
		Subdomain:   "admin",
		Permissions: []string{"tenant:read", "tenant:write", "tenant:delete", "audit:read"},
	},
	{
		Username:    "greenwood.admin",
		Email:       "principal@greenwood.edu",
		FullName:    "Robert Greenwood",
		Password:    "AdminSecret123!",
		Role:        "SCHOOL_ADMIN",
		TenantID:    "tenant-greenwood-uuid-001",
		Subdomain:   "greenwood",
		Permissions: []string{"academic:read", "academic:write", "member:read", "member:write"},
	},
	{
		Username:    "sarah.teacher",
		Email:       "sarah.jenkins@greenwood.edu",
		FullName:    "Sarah Jenkins",
		Password:    "TeacherSecret123!",
		Role:        "TEACHER",
		TenantID:    "tenant-greenwood-uuid-001",
		Subdomain:   "greenwood",
		Permissions: []string{"academic:read", "grades:write", "attendance:write"},
	},
	{
		Username:    "alex.student",
		Email:       "alex.morgan@student.greenwood.edu",
		FullName:    "Alex Morgan",
		Password:    "StudentSecret123!",
		Role:        "STUDENT",
		TenantID:    "tenant-greenwood-uuid-001",
		Subdomain:   "greenwood",
		Permissions: []string{"academic:read", "grades:read"},
	},
	{
		Username:    "parent.mary",
		Email:       "mary.morgan@gmail.com",
		FullName:    "Mary Morgan",
		Password:    "ParentSecret123!",
		Role:        "PARENT",
		TenantID:    "tenant-greenwood-uuid-001",
		Subdomain:   "greenwood",
		Permissions: []string{"academic:read", "grades:read", "attendance:read"},
	},
	{
		Username:    "oakridge.admin",
		Email:       "admin@oakridge.edu",
		FullName:    "Oakridge Administrator",
		Password:    "AdminSecret123!",
		Role:        "SCHOOL_ADMIN",
		TenantID:    "tenant-oakridge-uuid-002",
		Subdomain:   "oakridge",
		Permissions: []string{"academic:read", "academic:write", "member:read", "member:write"},
	},
	{
		Username:    "oakridge.teacher",
		Email:       "marcus.vance@oakridge.edu",
		FullName:    "Marcus Vance",
		Password:    "TeacherSecret123!",
		Role:        "TEACHER",
		TenantID:    "tenant-oakridge-uuid-002",
		Subdomain:   "oakridge",
		Permissions: []string{"academic:read", "grades:write", "attendance:write"},
	},
}

// GetTenant returns mock branding information for a given subdomain.
// titleCase uppercases the first rune of each space-separated word.
func titleCase(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		r, size := utf8.DecodeRuneInString(w)
		if r != utf8.RuneError {
			words[i] = string(unicode.ToUpper(r)) + w[size:]
		}
	}
	return strings.Join(words, " ")
}

func GetTenant(subdomain string, defaultTenant, defaultLogo, defaultColor string) *domain.TenantData {
	sub := strings.TrimSpace(strings.ToLower(subdomain))
	if sub == "" || sub == defaultTenant {
		return nil
	}

	if t, exists := defaultTenants[sub]; exists {
		return t
	}

	// Dynamically generate branding for arbitrary school subdomains in dev
	titleName := titleCase(strings.ReplaceAll(sub, "-", " ")) + " School"
	return &domain.TenantData{
		TenantID:      fmt.Sprintf("mock-tenant-%s-uuid", sub),
		Subdomain:     sub,
		SchoolName:    titleName,
		PrimaryColor:  defaultColor,
		LogoURL:       defaultLogo,
		Status:        "ACTIVE",
		IsCachedInRAM: true,
	}
}

// Authenticate verifies credentials against mock seed users or generates role-scoped mock responses.
func Authenticate(username, password, subdomain, tenantID string) (*domain.AuthResponse, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return nil, errors.New("username and password are required")
	}

	// Negative testing password check
	if password == "wrongpass" || password == "invalid" {
		return &domain.AuthResponse{
			Success: false,
			Error:   "Invalid username or password",
		}, nil
	}

	// 1. Try matching predefined seed users, by username or email (the login form accepts either)
	for _, u := range SeedUsers {
		if strings.EqualFold(u.Username, username) || strings.EqualFold(u.Email, username) {
			if password != u.Password && password != "testpass" {
				return &domain.AuthResponse{
					Success: false,
					Error:   "Invalid username or password",
				}, nil
			}
			// Tenant isolation check
			if subdomain != "" && !strings.EqualFold(subdomain, "admin") && !strings.EqualFold(u.Subdomain, subdomain) && u.Role != "SUPER_ADMIN" {
				return &domain.AuthResponse{
					Success: false,
					Error:   "Invalid credentials for this school domain",
				}, nil
			}
			return makeAuthResponse(u.Username, u.Email, u.FullName, u.Role, u.TenantID, u.Subdomain, u.Permissions), nil
		}
	}

	// 2. Convenience role aliases for rapid dev testing (e.g. username "admin", "teacher")
	if password != "testpass" && password != "AdminSecret123!" && password != "TeacherSecret123!" && password != "StudentSecret123!" && password != "ParentSecret123!" {
		return &domain.AuthResponse{
			Success: false,
			Error:   "Invalid username or password",
		}, nil
	}

	sub := subdomain
	if sub == "" {
		sub = "greenwood"
	}
	tid := tenantID
	if tid == "" {
		if t, ok := defaultTenants[strings.ToLower(sub)]; ok {
			tid = t.TenantID
		} else {
			tid = "tenant-mock-uuid-001"
		}
	}

	lower := strings.ToLower(username)
	// "superadmin" must be checked before "admin", which it also contains.
	switch {
	case strings.Contains(lower, "superadmin"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Super Admin", "SUPER_ADMIN", "system-global", "admin", []string{"all"}), nil
	case strings.Contains(lower, "admin"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Administrator", "SCHOOL_ADMIN", tid, sub, []string{"all"}), nil
	case lower == "teacher" || strings.Contains(lower, "teacher"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Teacher", "TEACHER", tid, sub, []string{"teaching"}), nil
	case lower == "parent" || strings.Contains(lower, "parent"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Parent", "PARENT", tid, sub, []string{"parental"}), nil
	case lower == "student" || strings.Contains(lower, "student"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Student", "STUDENT", tid, sub, []string{"student"}), nil
	default:
		// Default to student for arbitrary accounts in mock dev mode
		return makeAuthResponse(username, username+"@skool.app", titleCase(username), "STUDENT", tid, sub, []string{"student"}), nil
	}
}

// refreshTokenPrefix starts every mock refresh token; the rest is the username it was issued to.
const refreshTokenPrefix = "mock-refresh-token-"

// Refresh reissues a session for the user a mock refresh token was issued to. A refresh carries no
// password or school, so a seed user gets their own profile back as-is, and any other name gets
// the same alias account it logged in with.
func Refresh(refreshToken string) *domain.AuthResponse {
	username, ok := strings.CutPrefix(strings.TrimSpace(refreshToken), refreshTokenPrefix)
	if !ok || username == "" {
		return &domain.AuthResponse{Success: false, Error: "Invalid or expired refresh token"}
	}
	for _, u := range SeedUsers {
		if strings.EqualFold(u.Username, username) {
			return makeAuthResponse(u.Username, u.Email, u.FullName, u.Role, u.TenantID, u.Subdomain, u.Permissions)
		}
	}
	resp, err := Authenticate(username, "testpass", "", "")
	if err != nil || resp == nil || !resp.Success {
		return &domain.AuthResponse{Success: false, Error: "Invalid or expired refresh token"}
	}
	return resp
}

func generateMockJWT(username, email, fullName, role, tenantID, subdomain string) string {
	mockSchool := ""
	if td := GetTenant(subdomain, "", "", ""); td != nil {
		mockSchool = td.SchoolName
	}
	if mockSchool == "" {
		mockSchool = session.FormatSchoolName(subdomain)
	}

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	claims := map[string]interface{}{
		"sub":                fmt.Sprintf("mock-user-%s-id", username),
		"preferred_username": username,
		"name":               fullName,
		"email":              email,
		"role":               role,
		"roles":              []string{role},
		"tenant_id":          tenantID,
		"tenant_subdomain":   subdomain,
		"school_name":        mockSchool,
		"exp":                time.Now().Add(24 * time.Hour).Unix(),
	}
	payloadBytes, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("mock-dev-signature"))
	return fmt.Sprintf("%s.%s.%s", header, payload, sig)
}

func makeAuthResponse(username, email, fullName, role, tenantID, subdomain string, perms []string) *domain.AuthResponse {
	return &domain.AuthResponse{
		Success: true,
		Data: &domain.AuthData{
			AccessToken:  generateMockJWT(username, email, fullName, role, tenantID, subdomain),
			RefreshToken: refreshTokenPrefix + username,
			ExpiresIn:    86400,
			TokenType:    "Bearer",
			User: domain.UserAccount{
				ID:        fmt.Sprintf("mock-user-%s-id", username),
				Username:  username,
				Email:     email,
				FullName:  fullName,
				Role:      role,
				TenantID:  tenantID,
				Subdomain: subdomain,
			},
			Permissions: perms,
		},
	}
}

// GetMockPlatformSettings provides default platform settings for offline dev and tests.
func GetMockPlatformSettings() domain.PlatformSettings {
	return domain.PlatformSettings{
		ID: "platform-settings-default",
		General: domain.GeneralConfig{
			PlatformName:      "Skool Management Cloud",
			PlatformTagline:   "Next-Generation Intelligent School Management SaaS",
			SupportEmail:      "support@skoolsaas.com",
			SupportPhone:      "+1-800-555-SKOOL",
			LogoURL:           "/branding/platform-logo.png",
			FaviconURL:        "/branding/favicon.ico",
			TermsOfServiceURL: "https://skoolsaas.com/terms",
			PrivacyPolicyURL:  "https://skoolsaas.com/privacy",
		},
		Security: domain.SecurityPolicyConfig{
			MinPasswordLength:   8,
			RequireUppercase:    true,
			RequireNumbers:      true,
			RequireSpecialChars: true,
			MaxLoginAttempts:    5,
			LockoutDurationMins: 15,
			SessionTimeoutMins:  60,
			MFAEnforcement:      "OPTIONAL",
		},
		Storage: domain.StorageConfig{
			Provider:        "S3",
			BucketName:      "skool-saas-assets-prod",
			Region:          "ap-southeast-1",
			CDNEndpoint:     "https://cdn.skoolsaas.com",
			MaxUploadSizeMB: 25,
			AllowedMIMETypes: []string{
				"application/pdf",
				"image/jpeg",
				"image/png",
				"image/webp",
			},
		},
		Subscription: domain.SubscriptionDefaultsConfig{
			DefaultTrialDays:   30,
			GracePeriodDays:    7,
			DefaultPlanID:      "standard",
			DefaultMaxStudents: 500,
			DefaultMaxTeachers: 50,
			DefaultStorageMB:   10240,
		},
		FeatureFlags: map[string]bool{
			"enable_ai_grading_assistant": true,
			"enable_sms_broadcasts":       true,
			"enable_online_examinations":  true,
			"enable_parent_portal_app":    true,
			"enable_digital_id_cards":     true,
			"enable_khqr_payments":        true,
		},
		SMTP: domain.SMTPConfig{
			Provider:   "SENDGRID",
			Host:       "smtp.sendgrid.net",
			Port:       587,
			Username:   "apikey",
			FromEmail:  "no-reply@skoolsaas.com",
			FromName:   "Skool Management Platform",
			Encryption: "TLS",
			IsEnabled:  false,
		},
		SMS: domain.SMSConfig{
			Provider:  "TWILIO",
			SenderID:  "SKOOL_ALERT",
			IsEnabled: false,
		},
		Localization: domain.LocalizationConfig{
			DefaultTimezone:    "Asia/Phnom_Penh",
			DefaultCurrency:    "USD",
			DateFormat:         "YYYY-MM-DD",
			DefaultLanguage:    "en",
			SupportedLanguages: []string{"en", "km"},
		},
		Maintenance: domain.MaintenanceConfig{
			IsActive:      false,
			NoticeMessage: "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
			AllowedIPs:    []string{"127.0.0.1", "::1"},
		},
		BackupSchedule: domain.BackupScheduleConfig{
			IsEnabled:     true,
			Frequency:     "DAILY",
			BackupTimeUTC: "02:00",
			RetentionDays: 30,
			StorageBucket: "skool-backups-prod",
		},
		UpdatedAt: time.Now().UTC(),
	}
}

// GetMockPlatformDashboardData provides default analytics and KPIs for offline dev and tests.
func GetMockPlatformDashboardData() domain.PlatformDashboardData {
	return domain.PlatformDashboardData{
		KPIs: &domain.PlatformAnalyticsKPIs{
			TotalSchools:        3,
			ActiveSchools:       3,
			TrialSchools:        0,
			SuspendedSchools:    0,
			DeactivatedSchools:  0,
			TotalStudents:       4250,
			TotalTeachers:       195,
			TotalParents:        3800,
			TotalAdmins:         8,
			DailyActiveUsers:    2840,
			MonthlyNewSchools:   1,
			MonthlyNewStudents:  320,
			EnrollmentGrowthPct: 8.5,
			CalculatedAt:        time.Now(),
		},
		RecentActivities: allMockActivityEvents[:3],
		TotalActivities:  int64(len(allMockActivityEvents)),
	}
}

var allMockActivityEvents = []*domain.SystemActivityEvent{
	{
		ID:          "act-1",
		EventType:   "SCHOOL_PROVISIONED",
		Description: "Greenwood International School successfully deployed to cluster",
		TenantID:    "tenant-greenwood-uuid-001",
		ActorName:   "Global Administrator",
		CreatedAt:   time.Now().Add(-10 * time.Minute),
	},
	{
		ID:          "act-2",
		EventType:   "SETTINGS_UPDATED",
		Description: "Global security policy updated: MFA enforced for School Administrators",
		ActorName:   "Global Administrator",
		CreatedAt:   time.Now().Add(-45 * time.Minute),
	},
	{
		ID:          "act-3",
		EventType:   "BACKUP_COMPLETED",
		Description: "Automated snapshot backup verified across all tenant shards",
		ActorName:   "System Worker",
		CreatedAt:   time.Now().Add(-2 * time.Hour),
	},
	{
		ID:          "act-4",
		EventType:   "PLAN_UPGRADED",
		Description: "Oakridge High School upgraded subscription tier to Enterprise",
		TenantID:    "tenant-oakridge-uuid-002",
		ActorName:   "Finance Director",
		CreatedAt:   time.Now().Add(-3 * time.Hour),
	},
	{
		ID:          "act-5",
		EventType:   "MEMBER_ADMISSION_BATCH",
		Description: "Bulk student registration completed: 140 new enrollments",
		TenantID:    "tenant-greenwood-uuid-001",
		ActorName:   "Registrar Office",
		CreatedAt:   time.Now().Add(-5 * time.Hour),
	},
	{
		ID:          "act-6",
		EventType:   "STORAGE_QUOTA_ALERT",
		Description: "Object storage cluster capacity expanded with 2TB NVMe pool",
		ActorName:   "DevOps Engineer",
		CreatedAt:   time.Now().Add(-8 * time.Hour),
	},
	{
		ID:          "act-7",
		EventType:   "MAINTENANCE_TOGGLED",
		Description: "Scheduled platform maintenance window concluded ahead of schedule",
		ActorName:   "Site Reliability Team",
		CreatedAt:   time.Now().Add(-12 * time.Hour),
	},
	{
		ID:          "act-8",
		EventType:   "SECURITY_AUDIT",
		Description: "Quarterly SOC2 access control credentials rotation verified",
		ActorName:   "Security Auditor",
		CreatedAt:   time.Now().Add(-24 * time.Hour),
	},
}

// GetMockPlatformActivities returns a paginated subset of mock activity events.
func GetMockPlatformActivities(page int, pageSize int) domain.PlatformActivitiesData {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 5
	}

	total := int64(len(allMockActivityEvents))
	totalPages := int((total + int64(pageSize) - 1) / int64(pageSize))
	if totalPages < 1 {
		totalPages = 1
	}

	start := (page - 1) * pageSize
	if start >= len(allMockActivityEvents) {
		return domain.PlatformActivitiesData{
			Events:     []*domain.SystemActivityEvent{},
			Page:       page,
			PageSize:   pageSize,
			Total:      total,
			TotalPages: totalPages,
		}
	}

	end := start + pageSize
	if end > len(allMockActivityEvents) {
		end = len(allMockActivityEvents)
	}

	return domain.PlatformActivitiesData{
		Events:     allMockActivityEvents[start:end],
		Page:       page,
		PageSize:   pageSize,
		Total:      total,
		TotalPages: totalPages,
	}
}

var allMockSuperAdminAuditLogs = []domain.AuditLog{
	{
		ID:        "log-101",
		TenantID:  "greenwood",
		Username:  "sarah.teacher",
		Action:    "USER_LOGIN",
		Resource:  "auth-service",
		IPAddress: "192.168.1.42",
		UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36",
		Details:   map[string]interface{}{"method": "PASSWORD", "auth_provider": "local", "risk": "low"},
		Timestamp: time.Now().Add(-2 * time.Minute),
	},
	{
		ID:        "log-102",
		TenantID:  "greenwood",
		Username:  "gateway-proxy",
		Action:    "ROUTE_DISPATCH",
		Resource:  "gateway-proxy",
		IPAddress: "10.0.0.1",
		UserAgent: "Gateway/1.0",
		Details:   map[string]interface{}{"path": "/api/v1/auth/me", "latency_ms": 11, "status": 200},
		Timestamp: time.Now().Add(-5 * time.Minute),
	},
	{
		ID:        "log-103",
		TenantID:  "system",
		Username:  "tenant-service",
		Action:    "SUBDOMAIN_RESOLVED",
		Resource:  "tenant-service",
		IPAddress: "127.0.0.1",
		UserAgent: "Internal/RPC",
		Details:   map[string]interface{}{"subdomain": "greenwood", "tenant_id": "tenant-greenwood-uuid-001", "cache": "HIT"},
		Timestamp: time.Now().Add(-8 * time.Minute),
	},
	{
		ID:        "log-104",
		TenantID:  "oakridge",
		Username:  "principal@oakridge.edu",
		Action:    "LOGIN_FAILED",
		Resource:  "auth-service",
		IPAddress: "203.0.113.195",
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0.0.0",
		Details:   map[string]interface{}{"reason": "invalid_credentials", "attempt": 3, "ip_blocked": false},
		Timestamp: time.Now().Add(-14 * time.Minute),
	},
	{
		ID:        "log-105",
		TenantID:  "system",
		Username:  "cron-scheduler",
		Action:    "DB_SNAPSHOT_COMPLETED",
		Resource:  "cron-scheduler",
		IPAddress: "127.0.0.1",
		UserAgent: "System/Worker",
		Details:   map[string]interface{}{"tenants_count": 124, "duration_sec": 42.1, "status": "SUCCESS"},
		Timestamp: time.Now().Add(-25 * time.Minute),
	},
	{
		ID:        "log-106",
		TenantID:  "system",
		Username:  "superadmin",
		Action:    "SETTINGS_UPDATED",
		Resource:  "platform-settings",
		IPAddress: "192.168.1.10",
		UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/122.0.0.0",
		Details:   map[string]interface{}{"section": "rate_limiter", "threshold": 120, "updated_by": "superadmin"},
		Timestamp: time.Now().Add(-42 * time.Minute),
	},
	{
		ID:        "log-107",
		TenantID:  "greenwood",
		Username:  "michael.chen",
		Action:    "MFA_ENABLED",
		Resource:  "auth-service",
		IPAddress: "192.168.1.45",
		UserAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)",
		Details:   map[string]interface{}{"mfa_type": "TOTP", "verified": true},
		Timestamp: time.Now().Add(-1 * time.Hour),
	},
	{
		ID:        "log-108",
		TenantID:  "oakridge",
		Username:  "admin@oakridge.edu",
		Action:    "ROLE_ASSIGNED",
		Resource:  "auth-service",
		IPAddress: "203.0.113.195",
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0.0.0",
		Details:   map[string]interface{}{"target_user": "john.doe@oakridge.edu", "role": "TEACHER", "previous_role": "STAFF"},
		Timestamp: time.Now().Add(-2 * time.Hour),
	},
	{
		ID:        "log-109",
		TenantID:  "oakridge",
		Username:  "hacker@suspicious.net",
		Action:    "ACCOUNT_LOCKED",
		Resource:  "auth-service",
		IPAddress: "198.51.100.77",
		UserAgent: "curl/7.68.0",
		Details:   map[string]interface{}{"target": "finance@oakridge.edu", "reason": "repeated_failed_attempts", "duration": "30m"},
		Timestamp: time.Now().Add(-3 * time.Hour),
	},
}

// GetMockSuperAdminAuditLogs returns filtered, paginated mock audit logs.
func GetMockSuperAdminAuditLogs(filter domain.SuperAdminLogFilter) *domain.AuditLogPage {
	var filtered []domain.AuditLog
	for _, l := range allMockSuperAdminAuditLogs {
		// Filter Tenant
		if filter.TenantID != "" && !strings.EqualFold(filter.TenantID, "all") {
			if strings.EqualFold(filter.TenantID, "system") {
				if l.TenantID != "" && !strings.EqualFold(l.TenantID, "system") && !strings.EqualFold(l.TenantID, "system-global") {
					continue
				}
			} else {
				match := strings.EqualFold(l.TenantID, filter.TenantID)
				if !match {
					for _, t := range GetMockSchoolTenants() {
						if (strings.EqualFold(t.ID, filter.TenantID) || strings.EqualFold(t.Subdomain, filter.TenantID)) &&
							(strings.EqualFold(l.TenantID, t.Subdomain) || strings.EqualFold(l.TenantID, t.ID)) {
							match = true
							break
						}
					}
				}
				if !match {
					continue
				}
			}
		}
		// Filter Level
		if filter.Level != "" && !strings.EqualFold(filter.Level, "all") {
			if !strings.EqualFold(l.Level(), filter.Level) {
				continue
			}
		}
		// Filter Search Keyword (Multi-token, multi-field matching)
		if filter.Search != "" {
			tokens := strings.Fields(strings.ToLower(strings.TrimSpace(filter.Search)))
			if len(tokens) > 0 {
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
				if !allTokensMatch {
					continue
				}
			}
		}
		filtered = append(filtered, l)
	}

	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 {
		pageSize = 20
	}

	total := len(filtered)
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}

	start := (page - 1) * pageSize
	if start >= total {
		return &domain.AuditLogPage{
			Logs:       []domain.AuditLog{},
			Page:       page,
			PageSize:   pageSize,
			Total:      total,
			TotalPages: totalPages,
		}
	}

	end := start + pageSize
	if end > total {
		end = total
	}

	return &domain.AuditLogPage{
		Logs:       filtered[start:end],
		Page:       page,
		PageSize:   pageSize,
		Total:      total,
		TotalPages: totalPages,
	}
}
