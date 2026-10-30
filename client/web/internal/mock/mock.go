package mock

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/config"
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
func GetTenant(subdomain string, defaultTenant, defaultLogo, defaultColor string) *domain.TenantData {
	sub := strings.TrimSpace(strings.ToLower(subdomain))
	if sub == "" || sub == defaultTenant {
		return nil
	}

	if t, exists := defaultTenants[sub]; exists {
		return t
	}

	// Dynamically generate branding for arbitrary school subdomains in dev
	titleName := strings.Title(strings.ReplaceAll(sub, "-", " ")) + " School"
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

	// 1. Try matching predefined seed users
	for _, u := range SeedUsers {
		if strings.EqualFold(u.Username, username) {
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
	switch {
	case lower == "admin" || strings.Contains(lower, "admin"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Administrator", "SCHOOL_ADMIN", tid, sub, []string{"all"}), nil
	case lower == "superadmin":
		return makeAuthResponse(username, username+"@skool.app", "Mock Super Admin", "SUPER_ADMIN", "system-global", "admin", []string{"all"}), nil
	case lower == "teacher" || strings.Contains(lower, "teacher"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Teacher", "TEACHER", tid, sub, []string{"teaching"}), nil
	case lower == "parent" || strings.Contains(lower, "parent"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Parent", "PARENT", tid, sub, []string{"parental"}), nil
	case lower == "student" || strings.Contains(lower, "student"):
		return makeAuthResponse(username, username+"@skool.app", "Mock Student", "STUDENT", tid, sub, []string{"student"}), nil
	default:
		// Default to student for arbitrary accounts in mock dev mode
		return makeAuthResponse(username, username+"@skool.app", strings.Title(username), "STUDENT", tid, sub, []string{"student"}), nil
	}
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
			RefreshToken: fmt.Sprintf("mock-refresh-token-%s", username),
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

// HandleMockAPI handles downstream /api/v1 requests when the backend API is offline.
func HandleMockAPI(c *fiber.Ctx, cfg *config.Config) error {
	path := c.Path()

	// Tenant Lookup: /api/v1/tenants/public/lookup
	if strings.Contains(path, "/tenants/public/lookup") {
		sub := c.Query("subdomain")
		tenantData := GetTenant(sub, cfg.DefaultTenant, cfg.DefaultLogo, cfg.DefaultColor)
		if tenantData != nil {
			return c.JSON(fiber.Map{
				"success": true,
				"data":    tenantData,
			})
		}
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"success": false,
			"error":   "tenant not found",
		})
	}

	// Auth Refresh: /api/v1/auth/refresh
	if strings.Contains(path, "/auth/refresh") && c.Method() == fiber.MethodPost {
		var req struct {
			RefreshToken string `json:"refresh_token"`
		}
		_ = c.BodyParser(&req)
		username := "greenwood.admin"
		if strings.HasPrefix(req.RefreshToken, "mock-refresh-token-") {
			username = strings.TrimPrefix(req.RefreshToken, "mock-refresh-token-")
		}
		authResp, err := Authenticate(username, "AdminSecret123!", "greenwood", "tenant-greenwood-uuid-001")
		if err != nil || authResp == nil {
			authResp, _ = Authenticate("developer", "", "greenwood", "")
		}
		return c.JSON(authResp)
	}

	// Profile: /api/v1/auth/me
	if strings.Contains(path, "/auth/me") {
		username := "developer"
		fullName := "Development User"
		role := "student"

		if sess := session.FromContext(c); sess != nil {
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
		return c.JSON(fiber.Map{
			"success": true,
			"data": fiber.Map{
				"username":  username,
				"full_name": fullName,
				"role":      role,
			},
		})
	}

	// Assets mock: /api/v1/assets/public/*
	if strings.Contains(path, "/assets/public") {
		// Return 1x1 transparent PNG or empty response with 200 OK so UI won't show broken link errors
		c.Set("Content-Type", "image/png")
		// 1x1 transparent PNG bytes
		transparentPNG := []byte{
			0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
			0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
			0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
			0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
			0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
			0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
		}
		return c.Send(transparentPNG)
	}

	// Default fallback for any other microservice endpoint during offline UI dev
	return c.JSON(fiber.Map{
		"success": true,
		"data":    fiber.Map{},
		"message": "Mock API response (Gateway offline)",
	})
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
			NoticeMessage: "Skool Management SaaS is undergoing scheduled maintenance. Services will resume shortly.",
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
