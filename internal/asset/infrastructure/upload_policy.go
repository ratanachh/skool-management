// Package infrastructure connects asset-service's use cases to the outside: object storage through
// pkg/storage, and the platform's upload settings read from tenant-service.
package infrastructure

import (
	"context"
	"mime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/storage"
	"go.uber.org/zap"
)

const (
	// How long a read setting is used before it is read again, so a change takes up to this long to apply.
	policyRefreshInterval = 15 * time.Second
	policyReadTimeout     = 3 * time.Second
)

// PolicySource reads the platform settings. Satisfied by *platformclient.Client.
type PolicySource interface {
	GetGatewayPolicy(ctx context.Context) (*platformclient.GatewayPolicy, error)
}

// UploadPolicy applies the platform's upload settings (service.UploadRules). An upload never waits
// for a read: it uses what is known and a stale value is refreshed in the background, so a slow or
// down tenant-service can't slow uploads down. A failed read keeps the last known value, and with
// none known the platform rules aren't applied: only the service's own limits are. This is the rule
// the API gateway applied when it hosted the asset routes.
type UploadPolicy struct {
	source PolicySource

	policy        atomic.Pointer[platformclient.GatewayPolicy]
	policyChecked atomic.Int64
	policyReading atomic.Bool
}

// NewUploadPolicy builds the policy around source.
func NewUploadPolicy(source PolicySource) *UploadPolicy {
	return &UploadPolicy{source: source}
}

// Refresh reads the settings now, keeping the last known value if the read fails.
func (p *UploadPolicy) Refresh(ctx context.Context) error {
	policy, err := p.source.GetGatewayPolicy(ctx)
	if err != nil {
		return err
	}
	p.policy.Store(policy)
	return nil
}

func (p *UploadPolicy) current() platformclient.UploadLimits {
	if time.Since(time.Unix(0, p.policyChecked.Load())) >= policyRefreshInterval && p.policyReading.CompareAndSwap(false, true) {
		p.policyChecked.Store(time.Now().UnixNano())
		go func() {
			defer p.policyReading.Store(false)
			ctx, cancel := context.WithTimeout(context.Background(), policyReadTimeout)
			defer cancel()
			if err := p.Refresh(ctx); err != nil {
				logger.Warn("Could not read the platform upload settings: using the last known value", zap.Error(err))
			}
		}()
	}
	if policy := p.policy.Load(); policy != nil {
		return policy.Uploads
	}
	return platformclient.UploadLimits{}
}

// CheckUpload applies the platform's upload rules, which can only lower the limits the service is
// configured with. size is ignored when not positive, as when a multipart upload doesn't declare one.
func (p *UploadPolicy) CheckUpload(contentType string, size int64) error {
	limits := p.current()
	if limits.MaxUploadSizeMB > 0 && size > int64(limits.MaxUploadSizeMB)<<20 {
		return storage.ErrFileTooLarge
	}
	if len(limits.AllowedMIMETypes) == 0 {
		return nil
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.ToLower(strings.TrimSpace(contentType))
	}
	if !slices.ContainsFunc(limits.AllowedMIMETypes, func(allowed string) bool { return strings.EqualFold(strings.TrimSpace(allowed), mediaType) }) {
		return storage.ErrFileTypeNotAllowed
	}
	return nil
}
