package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type failingAuditRepo struct {
	domain.AuditLogRepository
}

func (failingAuditRepo) Record(context.Context, *domain.AuditLog) error {
	return errors.New("audit table unavailable")
}

// A lost audit entry must not fail the action, but it can't vanish silently either.
func TestFailedAuditWriteIsLoggedAndDoesNotFailTheAction(t *testing.T) {
	core, logs := observer.New(zap.ErrorLevel)
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = nil })

	repo := newMockUserRepository()
	svc := newAuthServiceForTest(&config.Config{}, newMockIdentityClient(), repo, failingAuditRepo{})

	if _, err := svc.GrantCustomPermissions(context.Background(), grantTarget, []string{rbac.PermAuditRead}, "usr-admin"); err != nil {
		t.Fatalf("the grant itself should succeed: %v", err)
	}
	entries := logs.FilterMessage("Failed to record audit log").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d audit failures, want 1", len(entries))
	}
	if fields := entries[0].ContextMap(); fields["action"] != "PERMISSIONS_UPDATED" || fields["error"] == nil {
		t.Errorf("log fields = %v", fields)
	}
}
