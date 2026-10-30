package storage_test

import (
	"testing"

	"github.com/ratanachh/skool-management/pkg/storage"
)

func TestBuildPublicKey(t *testing.T) {
	tenantID := "sch_greenwood_101"
	category := "branding"
	filename := "logo light.svg"

	key := storage.BuildPublicKey(tenantID, category, filename)
	if key == "" {
		t.Fatal("expected non-empty key")
	}

	extractedTenant, err := storage.ExtractTenantFromKey(key)
	if err != nil {
		t.Fatalf("failed to extract tenant from key: %v", err)
	}
	if extractedTenant != tenantID {
		t.Fatalf("expected tenant %s, got %s", tenantID, extractedTenant)
	}
}

func TestBuildPrivateKey(t *testing.T) {
	tenantID := "sch_greenwood_101"
	category := "assignments"
	entityID := "asg_550e"
	filename := "submission_final.pdf"

	key := storage.BuildPrivateKey(tenantID, category, entityID, filename)
	if key == "" {
		t.Fatal("expected non-empty key")
	}

	extractedTenant, err := storage.ExtractTenantFromKey(key)
	if err != nil {
		t.Fatalf("failed to extract tenant from key: %v", err)
	}
	if extractedTenant != tenantID {
		t.Fatalf("expected tenant %s, got %s", tenantID, extractedTenant)
	}
}

func TestExtractTenantFromKey_Validation(t *testing.T) {
	tests := []struct {
		name        string
		key         string
		expectedErr bool
		expected    string
	}{
		{
			name:        "valid clean tenant key",
			key:         "tenant_abc/avatars/2026-09/uuid_avatar.png",
			expectedErr: false,
			expected:    "tenant_abc",
		},
		{
			name:        "valid legacy public key",
			key:         "public/tenant_abc/avatars/2026-09/uuid_avatar.png",
			expectedErr: false,
			expected:    "tenant_abc",
		},
		{
			name:        "valid legacy private key",
			key:         "private/tenant_xyz/grades/std_1/report.pdf",
			expectedErr: false,
			expected:    "tenant_xyz",
		},
		{
			name:        "path empty",
			key:         "",
			expectedErr: true,
		},
		{
			name:        "empty tenant legacy",
			key:         "public//avatars/img.jpg",
			expectedErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := storage.ExtractTenantFromKey(tt.key)
			if (err != nil) != tt.expectedErr {
				t.Fatalf("ExtractTenantFromKey(%q) error = %v, expectedErr = %v", tt.key, err, tt.expectedErr)
			}
			if !tt.expectedErr && got != tt.expected {
				t.Fatalf("ExtractTenantFromKey(%q) = %q, expected %q", tt.key, got, tt.expected)
			}
		})
	}
}
