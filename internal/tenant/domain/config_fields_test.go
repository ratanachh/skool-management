package domain_test

import (
	"testing"

	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/settingsfields"
)

func TestConfigFields_RoundTrip(t *testing.T) {
	tests := []struct {
		name   string
		tenant domain.SchoolTenant
		want   domain.SchoolTenant
	}{
		{
			name: "every value set",
			tenant: domain.SchoolTenant{
				Phone:    "+855-12-345",
				Branding: domain.TenantBranding{LogoURL: "/logo.png", PrimaryColor: "#111111", AccentColor: "#222222", SchoolMotto: `Learn "well"`},
				Regional: domain.TenantRegional{Country: "KH", Currency: "KHR", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"},
				Policies: domain.TenantPolicies{RequireStaff2FA: true, ParentSelfRegistration: true},
			},
			want: domain.SchoolTenant{
				Phone:    "+855-12-345",
				Branding: domain.TenantBranding{LogoURL: "/logo.png", PrimaryColor: "#111111", AccentColor: "#222222", SchoolMotto: `Learn "well"`},
				Regional: domain.TenantRegional{Country: "KH", Currency: "KHR", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"},
				Policies: domain.TenantPolicies{RequireStaff2FA: true, ParentSelfRegistration: true},
			},
		},
		{
			name:   "a new school reads the old column defaults",
			tenant: domain.SchoolTenant{},
			want:   domain.SchoolTenant{Regional: domain.TenantRegional{Country: "US", Currency: "USD", Timezone: "UTC", DefaultLanguage: "en"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields, err := tt.tenant.ConfigFields()
			if err != nil {
				t.Fatal(err)
			}
			var got domain.SchoolTenant
			if err := got.ApplyConfigFields(fields); err != nil {
				t.Fatal(err)
			}
			if got.Phone != tt.want.Phone || got.Branding != tt.want.Branding || got.Regional != tt.want.Regional || got.Policies != tt.want.Policies {
				t.Errorf("got %+v / %+v / %+v", got.Branding, got.Regional, got.Policies)
			}
		})
	}

	t.Run("no fields means all defaults", func(t *testing.T) {
		got := domain.SchoolTenant{Policies: domain.TenantPolicies{RequireStaff2FA: true}}
		if err := got.ApplyConfigFields(nil); err != nil {
			t.Fatal(err)
		}
		if got.Regional.Timezone != "UTC" || got.Policies.RequireStaff2FA {
			t.Errorf("got %+v / %+v", got.Regional, got.Policies)
		}
	})
	t.Run("an empty regional value gets no row", func(t *testing.T) {
		fields, err := (&domain.SchoolTenant{}).ConfigFields()
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range fields {
			if field.Section == domain.SectionRegional {
				t.Errorf("unexpected field %+v", field)
			}
		}
	})
}

func TestApplyConfigFields_BadValues(t *testing.T) {
	tests := []struct {
		name  string
		field settingsfields.Field
	}{
		{name: "not JSON", field: settingsfields.Field{Section: domain.SectionPolicies, Name: "require_staff_2fa", Value: "maybe", Type: settingsfields.TypeBoolean}},
		{name: "wrong type", field: settingsfields.Field{Section: domain.SectionPolicies, Name: "require_staff_2fa", Value: "1", Type: settingsfields.TypeNumber}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tenant domain.SchoolTenant
			if err := tenant.ApplyConfigFields([]settingsfields.Field{tt.field}); err == nil {
				t.Error("expected an error instead of a silently wrong policy")
			}
		})
	}
}
