package service

import (
	"context"
	"mime"
	"net/netip"
	"slices"
	"strings"
	"sync"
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
	// A school gets a feature flag entry only once it's used, so this stays small and is cleared when full.
	maxCachedFlagSchools = 10000
)

// PlatformPolicySource reads what the gateway enforces. Satisfied by *platformclient.Client.
type PlatformPolicySource interface {
	GetGatewayPolicy(ctx context.Context) (*platformclient.GatewayPolicy, error)
	GetFeatureFlags(ctx context.Context, tenantID string) (map[string]bool, error)
}

type cachedFlags struct {
	flags     map[string]bool
	checkedAt time.Time
	reading   bool
}

// PlatformPolicyService keeps the settings the gateway enforces close at hand. Requests never wait for
// a read: they use what is known and a stale value is refreshed in the background, so a slow or down
// tenant-service can't slow down or stop other services' traffic. A failed read keeps the last known
// value, and with none known the rules aren't applied.
type PlatformPolicyService struct {
	source PlatformPolicySource

	policy         atomic.Pointer[platformclient.GatewayPolicy]
	policyChecked  atomic.Int64
	policyReading  atomic.Bool
	flagsMu        sync.Mutex
	flagsBySchool  map[string]*cachedFlags
	refreshTimeout time.Duration
}

// NewPlatformPolicyService builds the service around source.
func NewPlatformPolicyService(source PlatformPolicySource) *PlatformPolicyService {
	return &PlatformPolicyService{source: source, flagsBySchool: map[string]*cachedFlags{}, refreshTimeout: policyReadTimeout}
}

// RefreshPolicy reads the gateway policy now, keeping the last known value if the read fails.
func (s *PlatformPolicyService) RefreshPolicy(ctx context.Context) error {
	policy, err := s.source.GetGatewayPolicy(ctx)
	if err != nil {
		return err
	}
	s.policy.Store(policy)
	return nil
}

func (s *PlatformPolicyService) current() platformclient.GatewayPolicy {
	if time.Since(time.Unix(0, s.policyChecked.Load())) >= policyRefreshInterval && s.policyReading.CompareAndSwap(false, true) {
		s.policyChecked.Store(time.Now().UnixNano())
		go func() {
			defer s.policyReading.Store(false)
			ctx, cancel := context.WithTimeout(context.Background(), s.refreshTimeout)
			defer cancel()
			if err := s.RefreshPolicy(ctx); err != nil {
				logger.Warn("Could not read gateway policy: using the last known value", zap.Error(err))
			}
		}()
	}
	if policy := s.policy.Load(); policy != nil {
		return *policy
	}
	return platformclient.GatewayPolicy{}
}

// Maintenance returns the maintenance state to enforce.
func (s *PlatformPolicyService) Maintenance() platformclient.MaintenanceState {
	return s.current().Maintenance
}

// MayPassMaintenance reports whether ip is one of the allowed addresses or networks.
func MayPassMaintenance(state platformclient.MaintenanceState, ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, allowed := range state.AllowedIPs {
		allowed = strings.TrimSpace(allowed)
		if network, err := netip.ParsePrefix(allowed); err == nil {
			if network.Contains(addr) {
				return true
			}
			continue
		}
		if other, err := netip.ParseAddr(allowed); err == nil && other.Unmap() == addr {
			return true
		}
	}
	return false
}

// CheckUpload applies the platform's upload rules, which can only lower the limits the gateway is
// configured with. size is ignored when not positive, as when a multipart upload doesn't declare one.
func (s *PlatformPolicyService) CheckUpload(contentType string, size int64) error {
	limits := s.current().Uploads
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

// RefreshFeatureFlags reads a school's flags now, keeping the last known ones if the read fails.
func (s *PlatformPolicyService) RefreshFeatureFlags(ctx context.Context, tenantID string) error {
	flags, err := s.source.GetFeatureFlags(ctx, tenantID)
	if err != nil {
		return err
	}
	s.flagsMu.Lock()
	defer s.flagsMu.Unlock()
	if entry := s.flagEntry(tenantID); entry != nil {
		entry.flags = flags
	}
	return nil
}

// flagEntry returns the school's entry, creating it. The caller holds flagsMu.
func (s *PlatformPolicyService) flagEntry(tenantID string) *cachedFlags {
	entry, ok := s.flagsBySchool[tenantID]
	if !ok {
		if len(s.flagsBySchool) >= maxCachedFlagSchools {
			s.flagsBySchool = map[string]*cachedFlags{}
		}
		entry = &cachedFlags{}
		s.flagsBySchool[tenantID] = entry
	}
	return entry
}

// FeatureEnabled reports whether a school has a feature. An unset flag counts as on, so adding or
// forgetting a flag never turns a feature off, and an unknown state allows it: flags aren't a security
// control.
func (s *PlatformPolicyService) FeatureEnabled(tenantID string, flag string) bool {
	s.flagsMu.Lock()
	entry := s.flagEntry(tenantID)
	flags := entry.flags
	stale := time.Since(entry.checkedAt) >= policyRefreshInterval && !entry.reading
	if stale {
		entry.reading = true
		entry.checkedAt = time.Now()
	}
	s.flagsMu.Unlock()

	if stale {
		go func() {
			defer func() {
				s.flagsMu.Lock()
				defer s.flagsMu.Unlock()
				entry.reading = false
			}()
			ctx, cancel := context.WithTimeout(context.Background(), s.refreshTimeout)
			defer cancel()
			if err := s.RefreshFeatureFlags(ctx, tenantID); err != nil {
				logger.Warn("Could not read feature flags: using the last known value", zap.String("tenant_id", tenantID), zap.Error(err))
			}
		}()
	}
	enabled, set := flags[flag]
	return !set || enabled
}
