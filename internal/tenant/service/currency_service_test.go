package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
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
	school := func(currency string, zone ...string) map[string]*domain.SchoolTenant {
		regional := domain.TenantRegional{Currency: currency, Timezone: "Asia/Phnom_Penh"}
		if len(zone) > 0 {
			regional.Timezone = zone[0]
		}
		return map[string]*domain.SchoolTenant{"school-a": {ID: "school-a", Regional: regional}}
	}
	tests := []struct {
		name    string
		tenants map[string]*domain.SchoolTenant
		repoErr error
		school  string
		want    service.SchoolPortalSettings
		wantErr error
	}{
		{name: "KHR school", tenants: school("KHR"), school: "school-a", want: service.SchoolPortalSettings{Currency: "KHR", Timezone: "Asia/Phnom_Penh"}},
		{name: "USD school", tenants: school("USD"), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "Asia/Phnom_Penh"}},
		{name: "no currency set is USD", tenants: school(""), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "Asia/Phnom_Penh"}},
		{name: "school zone outside Cambodia", tenants: school("USD", "America/New_York"), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "America/New_York"}},
		{name: "zone is trimmed", tenants: school("USD", " Asia/Tokyo "), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD", Timezone: "Asia/Tokyo"}},
		{name: "invalid zone is empty", tenants: school("USD", "Mars/Olympus"), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD"}},
		{name: "server-local zone is empty", tenants: school("USD", "Local"), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD"}},
		{name: "no zone is empty", tenants: school("USD", ""), school: "school-a", want: service.SchoolPortalSettings{Currency: "USD"}},
		{name: "unknown school is not found", tenants: school("KHR"), school: "school-b", wantErr: domain.ErrTenantNotFound},
		{name: "repository error is wrapped", repoErr: errDB, school: "school-a", wantErr: errDB},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := &currencyRepo{tenants: tt.tenants, err: tt.repoErr}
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
