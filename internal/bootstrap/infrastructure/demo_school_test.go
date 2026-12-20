package infrastructure_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
)

// A demo school database that refuses connections is a transient error, without the password.
func TestEnsureDemoSchoolData_RefusedConnectionIsTransient(t *testing.T) {
	t.Parallel()
	for _, urls := range [][2]string{{refusingDatabaseURL(t), ""}, {"", refusingDatabaseURL(t)}} {
		err := (infrastructure.Seeds{}).EnsureDemoSchoolData(context.Background(), urls[0], urls[1], domain.SeededUsers{})
		if err == nil || !domain.IsTransient(err) {
			t.Fatalf("err = %v, want a transient error", err)
		}
		if strings.Contains(err.Error(), "not-in-errors-pw") {
			t.Errorf("the error shows the database password: %v", err)
		}
	}
}
