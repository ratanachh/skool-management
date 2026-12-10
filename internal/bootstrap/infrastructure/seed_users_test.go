package infrastructure_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
)

// usersByName answers EnsureUser with "id-<username>", or fails for the username in fail.
type usersByName struct{ fail string }

func (u usersByName) EnsureUser(_ context.Context, username string, _ string, _ string, _ string, _ string, _ string, _ map[string]any) (string, error) {
	if username == u.fail {
		return "", errors.New("idp unavailable")
	}
	return "id-" + username, nil
}

func TestEnsureSeedUsers_ReturnsEachLoginsUserIDByTenantAndEmail(t *testing.T) {
	t.Parallel()
	seeded, err := (infrastructure.Seeds{}).EnsureSeedUsers(context.Background(), usersByName{fail: "alex.student"})
	if err != nil {
		t.Fatal(err)
	}
	greenwood := seeded.ForTenant(infrastructure.DemoTenantID)
	if got := greenwood["sarah.jenkins@greenwood.edu"]; got != "id-sarah.teacher" {
		t.Errorf("sarah = %q, want id-sarah.teacher", got)
	}
	if _, ok := greenwood["alex.morgan@student.greenwood.edu"]; ok {
		t.Error("a login that failed has a user ID")
	}
	if _, ok := greenwood["marcus.vance@oakridge.edu"]; ok {
		t.Error("another school's login is listed under the demo school")
	}
	if got := seeded.ForTenant("tenant-oakridge-uuid-002")["marcus.vance@oakridge.edu"]; got == "" {
		t.Error("the other school's login is missing")
	}
}
