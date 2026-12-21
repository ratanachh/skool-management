package infrastructure_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/internal/asset/infrastructure"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/storage"
)

// fakePolicySource is read from background goroutines too, so its failure is switched with a lock.
type fakePolicySource struct {
	policy *platformclient.GatewayPolicy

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

func TestCheckUpload(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
			policy := infrastructure.NewUploadPolicy(&fakePolicySource{policy: &platformclient.GatewayPolicy{Uploads: tt.limits}})
			if err := policy.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := policy.CheckUpload(tt.contentType, tt.size); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestUploadPolicy_FailedReadKeepsTheLastValue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	source := &fakePolicySource{policy: &platformclient.GatewayPolicy{Uploads: platformclient.UploadLimits{MaxUploadSizeMB: 1}}}
	policy := infrastructure.NewUploadPolicy(source)
	if err := policy.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	source.setDown(errors.New("tenant-service is down"))
	if err := policy.Refresh(ctx); err == nil {
		t.Fatal("want the read's error")
	}
	if err := policy.CheckUpload("image/png", 2<<20); !errors.Is(err, storage.ErrFileTooLarge) {
		t.Errorf("a failed read must keep the last known limit: err = %v", err)
	}
}

func TestUploadPolicy_NothingKnownYetAppliesOnlyTheServiceLimits(t *testing.T) {
	t.Parallel()
	policy := infrastructure.NewUploadPolicy(&fakePolicySource{down: errors.New("tenant-service is down")})
	if err := policy.CheckUpload("video/mp4", 1<<40); err != nil {
		t.Errorf("with nothing known, the service's own limits are all that apply: %v", err)
	}
}
