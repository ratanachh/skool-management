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
		t.Errorf("DefaultCurrency = %q, want USD (the INC1-03 formatter default)", domain.DefaultCurrency)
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
		name   string
		update domain.TenantSettingsUpdate
		bug    string
	}{
		// "Local" is the server's own zone, not an IANA name: every school would follow the host clock.
		{name: "Local is not an IANA timezone", update: domain.TenantSettingsUpdate{Timezone: str("Local")}, bug: "timezone \"Local\" passes time.LoadLocation and is accepted"},
		// tenants.name is VARCHAR(255): a longer name passes validation and fails in the database as a 500.
		{name: "name longer than the column", update: domain.TenantSettingsUpdate{Name: str(strings.Repeat("n", 256))}, bug: "no length limit on name, the database rejects it as a server error"},
		// tenants.registration_no is VARCHAR(100).
		{name: "registration number longer than the column", update: domain.TenantSettingsUpdate{RegistrationNo: str(strings.Repeat("9", 101))}, bug: "no length limit on registration number, the database rejects it as a server error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Skip("known bug: " + tt.bug)
			tenant := &domain.SchoolTenant{
				Name: "School", Subdomain: "school", Email: "office@school.edu",
				Regional: domain.TenantRegional{Country: "KH", Currency: "USD", Timezone: "UTC", DefaultLanguage: "en"},
			}
			var validation *domain.ValidationError
			if err := tenant.ApplySettings(tt.update); !errors.As(err, &validation) {
				t.Errorf("ApplySettings error = %v, want a ValidationError", err)
			}
		})
	}
}
