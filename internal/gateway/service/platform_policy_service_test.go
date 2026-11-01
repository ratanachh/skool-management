package service_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/storage"
)

// fakePolicySource is read from background goroutines too, so its failure is switched with a lock.
type fakePolicySource struct {
	policy *platformclient.GatewayPolicy
	flags  map[string]map[string]bool

	mu   sync.Mutex
	down error
}

func (f *fakePolicySource) setDown(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = err
}

func (f *fakePolicySource) GetGatewayPolicy(context.Context) (*platformclient.GatewayPolicy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.policy, f.down
}

func (f *fakePolicySource) GetFeatureFlags(_ context.Context, tenantID string) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.flags[tenantID], f.down
}

func TestMayPassMaintenance(t *testing.T) {
	state := platformclient.MaintenanceState{AllowedIPs: []string{"203.0.113.7", " 10.0.0.0/8 ", "2001:db8::1", "not-an-address"}}
	tests := []struct {
		ip   string
		want bool
	}{
		{"203.0.113.7", true},
		{"10.20.30.40", true},
		{"2001:db8::1", true},
		{"::ffff:203.0.113.7", true},
		{"203.0.113.8", false},
		{"127.0.0.1", false},
		{"", false},
		{"not-an-address", false},
	}
	for _, tt := range tests {
		if got := service.MayPassMaintenance(state, tt.ip); got != tt.want {
			t.Errorf("MayPassMaintenance(%q) = %v, want %v", tt.ip, got, tt.want)
		}
	}
	if service.MayPassMaintenance(platformclient.MaintenanceState{}, "203.0.113.7") {
		t.Error("an empty list must let nobody through")
	}
}

func TestCheckUpload(t *testing.T) {
	limits := platformclient.UploadLimits{MaxUploadSizeMB: 2, AllowedMIMETypes: []string{"image/png", "Application/PDF"}}
	tests := []struct {
		name        string
		limits      platformclient.UploadLimits
		contentType string
		size        int64
		want        error
	}{
		{name: "allowed", limits: limits, contentType: "image/png", size: 1 << 20},
		{name: "at the limit", limits: limits, contentType: "image/png", size: 2 << 20},
		{name: "over the limit", limits: limits, contentType: "image/png", size: 2<<20 + 1, want: storage.ErrFileTooLarge},
		{name: "blocked type", limits: limits, contentType: "video/mp4", size: 1, want: storage.ErrFileTypeNotAllowed},
		{name: "empty type is refused when a list is set", limits: limits, contentType: "", size: 1, want: storage.ErrFileTypeNotAllowed},
		{name: "parameters and case are ignored", limits: limits, contentType: "application/pdf; charset=binary", size: 1},
		{name: "unknown size passes the size rule", limits: limits, contentType: "image/png", size: 0},
		{name: "no list allows any type", limits: platformclient.UploadLimits{MaxUploadSizeMB: 2}, contentType: "video/mp4", size: 1},
		{name: "no limit allows any size", limits: platformclient.UploadLimits{}, contentType: "video/mp4", size: 1 << 40},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := service.NewPlatformPolicyService(&fakePolicySource{policy: &platformclient.GatewayPolicy{Uploads: tt.limits}})
			if err := svc.RefreshPolicy(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := svc.CheckUpload(tt.contentType, tt.size); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestPlatformPolicy_FailedReadKeepsTheLastValue(t *testing.T) {
	ctx := context.Background()
	source := &fakePolicySource{policy: &platformclient.GatewayPolicy{Maintenance: platformclient.MaintenanceState{IsActive: true}}}
	svc := service.NewPlatformPolicyService(source)
	if err := svc.RefreshPolicy(ctx); err != nil {
		t.Fatal(err)
	}
	source.setDown(errors.New("tenant-service is down"))
	if err := svc.RefreshPolicy(ctx); err == nil {
		t.Fatal("want the read's error")
	}
	if !svc.Maintenance().IsActive {
		t.Error("a failed read must keep the last known maintenance state")
	}
}

func TestPlatformPolicy_NothingKnownYetAllowsTraffic(t *testing.T) {
	svc := service.NewPlatformPolicyService(&fakePolicySource{down: errors.New("tenant-service is down")})
	if svc.Maintenance().IsActive {
		t.Error("with nothing known, maintenance must not block traffic")
	}
	if err := svc.CheckUpload("video/mp4", 1<<40); err != nil {
		t.Errorf("with nothing known, the gateway's own limits are all that apply: %v", err)
	}
}

func TestFeatureEnabled(t *testing.T) {
	ctx := context.Background()
	source := &fakePolicySource{flags: map[string]map[string]bool{
		"off":    {platformclient.FeatureParentPortal: false},
		"on":     {platformclient.FeatureParentPortal: true},
		"absent": {"something_else": false},
	}}
	svc := service.NewPlatformPolicyService(source)
	for _, tenantID := range []string{"off", "on", "absent"} {
		if err := svc.RefreshFeatureFlags(ctx, tenantID); err != nil {
			t.Fatal(err)
		}
	}
	for tenantID, want := range map[string]bool{"off": false, "on": true, "absent": true, "never-read": true} {
		if got := svc.FeatureEnabled(tenantID, platformclient.FeatureParentPortal); got != want {
			t.Errorf("school %q: enabled = %v, want %v", tenantID, got, want)
		}
	}
	source.setDown(errors.New("tenant-service is down"))
	if err := svc.RefreshFeatureFlags(ctx, "off"); err == nil {
		t.Fatal("want the read's error")
	}
	if svc.FeatureEnabled("off", platformclient.FeatureParentPortal) {
		t.Error("a failed read must keep a school's last known flags")
	}
}

func TestAssetService_AppliesUploadRules(t *testing.T) {
	ctx := context.Background()
	policies := service.NewPlatformPolicyService(&fakePolicySource{policy: &platformclient.GatewayPolicy{
		Uploads: platformclient.UploadLimits{MaxUploadSizeMB: 1, AllowedMIMETypes: []string{"image/png"}},
	}})
	if err := policies.RefreshPolicy(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := defaultTestAssetConfig()
	cfg.UploadRules = policies
	svc := service.NewAssetService(&mockStorageClient{}, cfg)

	// Below the gateway's own limits, so only the platform's settings can refuse these.
	if _, err := svc.GeneratePresignedUploadURL(ctx, service.PresignUploadDTO{TenantID: "t", FileName: "a.png", ContentType: "image/png", FileSize: 2 << 20}); !errors.Is(err, storage.ErrFileTooLarge) {
		t.Errorf("presign over the size: err = %v", err)
	}
	if _, err := svc.GeneratePresignedUploadURL(ctx, service.PresignUploadDTO{TenantID: "t", FileName: "a.mp4", ContentType: "video/mp4", FileSize: 1}); !errors.Is(err, storage.ErrFileTypeNotAllowed) {
		t.Errorf("presign blocked type: err = %v", err)
	}
	if _, err := svc.InitiateMultipart(ctx, service.InitiateMultipartDTO{TenantID: "t", FileName: "a.mp4", ContentType: "video/mp4"}); !errors.Is(err, storage.ErrFileTypeNotAllowed) {
		t.Errorf("multipart blocked type: err = %v", err)
	}
	if _, err := svc.UploadSmallAsset(ctx, service.UploadSmallAssetDTO{TenantID: "t", Visibility: "public", Category: "c", Filename: "a.png", ContentType: "image/png", Size: 2 << 20}); !errors.Is(err, storage.ErrFileTooLarge) {
		t.Errorf("small upload over the size: err = %v", err)
	}
}
