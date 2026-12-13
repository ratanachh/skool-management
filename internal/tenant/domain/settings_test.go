package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

func TestSchoolTenant_CurrencyOrDefault(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		currency string
		want     string
	}{
		{name: "riel is returned as set", currency: "KHR", want: "KHR"},
		{name: "dollar is returned as set", currency: "USD", want: "USD"},
		{name: "empty falls back to USD", currency: "", want: "USD"},
		{name: "blank falls back to USD", currency: "   ", want: "USD"},
		{name: "surrounding spaces are trimmed", currency: " THB ", want: "THB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tenant := &domain.SchoolTenant{Regional: domain.TenantRegional{Currency: tt.currency}}
			if got := tenant.CurrencyOrDefault(); got != tt.want {
				t.Errorf("CurrencyOrDefault() = %q, want %q", got, tt.want)
			}
		})
	}
	if domain.DefaultCurrency != "USD" {
		t.Errorf("DefaultCurrency = %q, want USD (the currency formatter default)", domain.DefaultCurrency)
	}
}

func TestApplySettings_Validation(t *testing.T) {
	str := func(value string) *string { return &value }
	tests := []struct {
		name    string
		update  domain.TenantSettingsUpdate
		wantErr error
	}{
		{name: "no changes", update: domain.TenantSettingsUpdate{}},
		{name: "valid full change", update: domain.TenantSettingsUpdate{Name: str("A"), PrimaryColor: str("#000000"), LogoURL: str("/api/v1/assets/public/a/logo.png"), Timezone: str("UTC"), Currency: str("KHR"), Country: str("KH"), DefaultLanguage: str("en")}},
		{name: "https logo", update: domain.TenantSettingsUpdate{LogoURL: str("https://cdn.example.com/logo.png")}},
		{name: "cleared logo", update: domain.TenantSettingsUpdate{LogoURL: str("")}},
		{name: "css injection in color", update: domain.TenantSettingsUpdate{PrimaryColor: str("#000;}body{display:none")}, wantErr: domain.ErrInvalidColor},
		{name: "named color", update: domain.TenantSettingsUpdate{AccentColor: str("red")}, wantErr: domain.ErrInvalidColor},
		{name: "javascript logo", update: domain.TenantSettingsUpdate{LogoURL: str("javascript:alert(1)")}, wantErr: domain.ErrInvalidLogoURL},
		{name: "data logo", update: domain.TenantSettingsUpdate{LogoURL: str("data:text/html,x")}, wantErr: domain.ErrInvalidLogoURL},
		{name: "http logo", update: domain.TenantSettingsUpdate{LogoURL: str("http://evil.example/logo.png")}, wantErr: domain.ErrInvalidLogoURL},
		{name: "protocol-relative logo", update: domain.TenantSettingsUpdate{LogoURL: str("//evil.example/logo.png")}, wantErr: domain.ErrInvalidLogoURL},
		{name: "bad email", update: domain.TenantSettingsUpdate{Email: str("not-an-email")}, wantErr: domain.ErrInvalidEmail},
		{name: "unknown timezone", update: domain.TenantSettingsUpdate{Timezone: str("Mars/Olympus")}, wantErr: domain.ErrInvalidTimezone},
		{name: "empty timezone", update: domain.TenantSettingsUpdate{Timezone: str("")}, wantErr: domain.ErrInvalidTimezone},
		{name: "lowercase currency", update: domain.TenantSettingsUpdate{Currency: str("usd")}, wantErr: domain.ErrInvalidCurrency},
		{name: "long country", update: domain.TenantSettingsUpdate{Country: str("KHM")}, wantErr: domain.ErrInvalidCountry},
		{name: "unsupported language", update: domain.TenantSettingsUpdate{DefaultLanguage: str("fr")}, wantErr: domain.ErrInvalidLanguage},
		{name: "values are trimmed before validation", update: domain.TenantSettingsUpdate{Currency: str("  KHR "), Country: str(" KH"), Timezone: str("Asia/Phnom_Penh ")}},
		{name: "blank name", update: domain.TenantSettingsUpdate{Name: str("   ")}, wantErr: apperr.New("school name is required")},
		{name: "blank email", update: domain.TenantSettingsUpdate{Email: str("")}, wantErr: apperr.New("official admin email is required")},
		{name: "lowercase country", update: domain.TenantSettingsUpdate{Country: str("kh")}, wantErr: domain.ErrInvalidCountry},
		{name: "short color", update: domain.TenantSettingsUpdate{PrimaryColor: str("#FFF")}, wantErr: domain.ErrInvalidColor},
		{name: "cleared colors keep the default", update: domain.TenantSettingsUpdate{PrimaryColor: str(""), AccentColor: str("")}},
		{name: "backslash logo path", update: domain.TenantSettingsUpdate{LogoURL: str(`/\\evil.example/logo.png`)}, wantErr: domain.ErrInvalidLogoURL},
		{name: "https logo without a host", update: domain.TenantSettingsUpdate{LogoURL: str("https:///logo.png")}, wantErr: domain.ErrInvalidLogoURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant := &domain.SchoolTenant{
				Name: "School", Subdomain: "school", Email: "office@school.edu",
				Regional: domain.TenantRegional{Country: "KH", Currency: "USD", Timezone: "UTC", DefaultLanguage: "en"},
			}
			err := tenant.ApplySettings(tt.update)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr != nil && (err == nil || err.Error() != tt.wantErr.Error()) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			var validation *domain.ValidationError
			if err != nil && !errors.As(err, &validation) {
				t.Errorf("error %v is not a ValidationError, so the handler would answer 500", err)
			}
		})
	}
}

func TestApplySettings_ValuesTheStoreCannotHoldAreRejected(t *testing.T) {
	str := func(value string) *string { return &value }
	tests := []struct {
		name    string
		update  domain.TenantSettingsUpdate
		wantErr error
	}{
		// "Local" is the server's own zone, not an IANA name: every school would follow the host clock.
		{name: "Local is not an IANA timezone", update: domain.TenantSettingsUpdate{Timezone: str("Local")}, wantErr: domain.ErrInvalidTimezone},
		// tenants.name is VARCHAR(255): a longer name would fail in the database as a 500.
		{name: "name longer than the column", update: domain.TenantSettingsUpdate{Name: str(strings.Repeat("n", 256))}, wantErr: domain.ErrNameTooLong},
		// The limit counts characters, as VARCHAR does: 255 Khmer letters fit although they are 765 bytes.
		{name: "Khmer name at the column limit", update: domain.TenantSettingsUpdate{Name: str(strings.Repeat("ក", 255))}},
		{name: "Khmer name over the column limit", update: domain.TenantSettingsUpdate{Name: str(strings.Repeat("ក", 256))}, wantErr: domain.ErrNameTooLong},
		// tenants.registration_no is VARCHAR(100).
		{name: "registration number longer than the column", update: domain.TenantSettingsUpdate{RegistrationNo: str(strings.Repeat("9", 101))}, wantErr: domain.ErrRegistrationNoTooLong},
		{name: "registration number at the column limit", update: domain.TenantSettingsUpdate{RegistrationNo: str(strings.Repeat("9", 100))}},
		// tenants.email is VARCHAR(255).
		{name: "email longer than the column", update: domain.TenantSettingsUpdate{Email: str(strings.Repeat("a", 250) + "@school.edu")}, wantErr: domain.ErrEmailTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant := &domain.SchoolTenant{
				Name: "School", Subdomain: "school", Email: "office@school.edu",
				Regional: domain.TenantRegional{Country: "KH", Currency: "USD", Timezone: "UTC", DefaultLanguage: "en"},
			}
			err := tenant.ApplySettings(tt.update)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var validation *domain.ValidationError
			if !errors.As(err, &validation) || !errors.Is(err, tt.wantErr) {
				t.Errorf("ApplySettings error = %v, want a ValidationError wrapping %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateRegistration(t *testing.T) {
	tests := []struct {
		name    string
		change  func(tenant *domain.SchoolTenant)
		wantErr error
	}{
		// Stored empty, so the school keeps following the defaults; validation must not fill them in.
		{name: "empty regional values follow the defaults", change: func(tenant *domain.SchoolTenant) { tenant.Regional = domain.TenantRegional{} }},
		{name: "invalid admin email", change: func(tenant *domain.SchoolTenant) { tenant.Email = "not-an-email" }, wantErr: domain.ErrInvalidEmail},
		{name: "invalid primary color", change: func(tenant *domain.SchoolTenant) { tenant.Branding.PrimaryColor = "red;}" }, wantErr: domain.ErrInvalidColor},
		{name: "platform default timezone Local", change: func(tenant *domain.SchoolTenant) { tenant.Regional.Timezone = "Local" }, wantErr: domain.ErrInvalidTimezone},
		{name: "name longer than the column", change: func(tenant *domain.SchoolTenant) { tenant.Name = strings.Repeat("n", 256) }, wantErr: domain.ErrNameTooLong},
		{name: "invalid subdomain", change: func(tenant *domain.SchoolTenant) { tenant.Subdomain = "a.b" }, wantErr: domain.ErrInvalidSubdomain},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant := &domain.SchoolTenant{
				Name: "School", Subdomain: "school", Email: "office@school.edu",
				Branding: domain.TenantBranding{PrimaryColor: "#2563EB", LogoURL: "/branding/school-logo.png"},
				Regional: domain.TenantRegional{Country: "KH", Currency: "USD", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"},
			}
			tt.change(tenant)
			regionalBefore := tenant.Regional
			err := tenant.ValidateRegistration()
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if tenant.Regional != regionalBefore {
					t.Errorf("validation changed the regional values to %+v", tenant.Regional)
				}
				return
			}
			var validation *domain.ValidationError
			if !errors.As(err, &validation) || !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateRegistration error = %v, want a ValidationError wrapping %v", err, tt.wantErr)
			}
		})
	}
}
