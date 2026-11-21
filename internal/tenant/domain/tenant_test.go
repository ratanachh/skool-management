package domain_test

import (
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
)

func TestSchoolTenant_Validate(t *testing.T) {
	tests := []struct {
		name      string
		tenant    domain.SchoolTenant
		expectErr bool
	}{
		{
			name: "valid standard tenant",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: "oxford",
			},
			expectErr: false,
		},
		{
			name: "valid 2-char subdomain",
			tenant: domain.SchoolTenant{
				Name:      "Oxford High",
				Email:     "admin@ox.edu",
				Subdomain: "ox",
			},
			expectErr: false,
		},
		{
			name: "valid 1-char subdomain",
			tenant: domain.SchoolTenant{
				Name:      "School A",
				Email:     "admin@a.edu",
				Subdomain: "a",
			},
			expectErr: false,
		},
		{
			name: "valid hyphenated subdomain",
			tenant: domain.SchoolTenant{
				Name:      "New York High",
				Email:     "admin@ny-high.edu",
				Subdomain: "ny-high",
			},
			expectErr: false,
		},
		{
			name: "missing school name",
			tenant: domain.SchoolTenant{
				Name:      "",
				Email:     "admin@oxford.edu",
				Subdomain: "oxford",
			},
			expectErr: true,
		},
		{
			name: "missing admin email",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "",
				Subdomain: "oxford",
			},
			expectErr: true,
		},
		{
			name: "subdomain starting with hyphen",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: "-oxford",
			},
			expectErr: true,
		},
		{
			name: "subdomain ending with hyphen",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: "oxford-",
			},
			expectErr: true,
		},
		{
			name: "subdomain with invalid characters",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: "oxford_school!",
			},
			expectErr: true,
		},
		{
			name: "subdomain exceeding 63 characters",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: strings.Repeat("a", 64),
			},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.tenant.Validate()
			if (err != nil) != tc.expectErr {
				t.Fatalf("Validate() error = %v, expectErr = %v", err, tc.expectErr)
			}
		})
	}
}
