package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/settingsfields"
)

// currencyRepo serves FindByID from a map; the embedded interface panics on any other call, which
// proves the currency read touches nothing else.
type currencyRepo struct {
	domain.TenantRepository
	tenants map[string]*domain.SchoolTenant
	err     error
	calls   []string
}

func (r *currencyRepo) FindByID(_ context.Context, id string) (*domain.SchoolTenant, error) {
	r.calls = append(r.calls, id)
	if r.err != nil {
		return nil, r.err
	}
	tenant, ok := r.tenants[id]
	if !ok {
		return nil, domain.ErrTenantNotFound
	}
	return tenant, nil
}

func TestTenantService_GetSchoolPortalSettings(t *testing.T) {
	t.Parallel()
	errDB := errors.New("connection refused")
	// school builds the tenant as the repository does, from its stored fields: no field for an empty
	// currency, and no timezone field when zone is nil (a school that never saved one).
	school := func(t *testing.T, currency string, zone *string) map[string]*domain.SchoolTenant {
		t.Helper()
		var fields []settingsfields.Field
		if currency != "" {
			fields = append(fields, settingsfields.Field{Section: domain.SectionRegional, Name: "currency", Value: currency, Type: settingsfields.TypeString})
		}
		if zone != nil {
			fields = append(fields, settingsfields.Field{Section: domain.SectionRegional, Name: "timezone", Value: *zone, Type: settingsfields.TypeString})
		}
		tenant := &domain.SchoolTenant{ID: "school-a"}
		if err := tenant.ApplyConfigFields(fields); err != nil {
			t.Fatalf("ApplyConfigFields: %v", err)
		}
		return map[string]*domain.SchoolTenant{"school-a": tenant}
	}
	saved := func(zone string) *string { return &zone }
	phnomPenh := saved("Asia/Phnom_Penh")
	tests := []struct {
		name     string
		currency string
		zone     *string
		noSchool bool
		repoErr  error
		school   string
		want     service.SchoolPortalSettings
		wantErr  error
	}{
		{name: "KHR school", currency: "KHR", zone: phnomPenh, school: "school-a", want: service.SchoolPortalSettings{Currency: "KHR", Timezone: "Asia/Phnom_Penh"}},
		{name: "USD school", currency: "USD", zone: phnomPenh, school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "Asia/Phnom_Penh"}},
		{name: "no currency set is USD", zone: phnomPenh, school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "Asia/Phnom_Penh"}},
		{name: "school zone outside Cambodia", currency: "USD", zone: saved("America/New_York"), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "America/New_York"}},
		{name: "zone is trimmed", currency: "USD", zone: saved(" Asia/Tokyo "), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "Asia/Tokyo"}},
		{name: "saved UTC stays UTC", currency: "USD", zone: saved("UTC"), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "UTC"}},
		{name: "never saved zone is empty, not the UTC default", currency: "USD", school: "school-a", want: service.SchoolPortalSettings{Currency: "USD"}},
		{name: "invalid zone is empty", currency: "USD", zone: saved("Mars/Olympus"), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD"}},
		{name: "server-local zone is empty", currency: "USD", zone: saved("Local"), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD"}},
		{name: "blank zone is empty", currency: "USD", zone: saved(" "), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD"}},
		{name: "unknown school is not found", currency: "KHR", school: "school-b", wantErr: domain.ErrTenantNotFound},
		{name: "repository error is wrapped", noSchool: true, repoErr: errDB, school: "school-a", wantErr: errDB},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := &currencyRepo{err: tt.repoErr}
			if !tt.noSchool {
				repo.tenants = school(t, tt.currency, tt.zone)
			}
			got, err := service.NewTenantService(repo, nil, nil).GetSchoolPortalSettings(context.Background(), tt.school)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
				if got != (service.SchoolPortalSettings{}) {
					t.Errorf("settings = %+v on error, want empty", got)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("settings = %+v, want %+v", got, tt.want)
			}
			if len(repo.calls) != 1 || repo.calls[0] != tt.school {
				t.Errorf("FindByID calls = %v, want exactly [%s]", repo.calls, tt.school)
			}
		})
	}
}
