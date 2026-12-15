package infrastructure_test

import (
	"context"
	"errors"
	"strings"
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
	seeded, err := (infrastructure.Seeds{}).EnsureSeedUsers(context.Background(), usersByName{})
	if err != nil {
		t.Fatal(err)
	}
	greenwood := seeded.ForTenant(infrastructure.DemoTenantID)
	if got := greenwood["sarah.jenkins@greenwood.edu"]; got != "id-sarah.teacher" {
		t.Errorf("sarah = %q, want id-sarah.teacher", got)
	}
	if _, ok := greenwood["marcus.vance@oakridge.edu"]; ok {
		t.Error("another school's login is listed under the demo school")
	}
	if got := seeded.ForTenant("tenant-oakridge-uuid-002")["marcus.vance@oakridge.edu"]; got == "" {
		t.Error("the other school's login is missing")
	}
}

// A demo user that still fails (after the retries of the users it is given) fails the seed, naming
// the user, instead of leaving the demo school with a login missing.
func TestEnsureSeedUsers_FailsOnAUserThatFails(t *testing.T) {
	t.Parallel()
	seeded, err := (infrastructure.Seeds{}).EnsureSeedUsers(context.Background(), usersByName{fail: "alex.student"})
	if err == nil || !strings.Contains(err.Error(), "failed to ensure seed user alex.student: idp unavailable") {
		t.Fatalf("err = %v", err)
	}
	if seeded != nil {
		t.Errorf("seeded = %v, want nil", seeded)
	}
}
