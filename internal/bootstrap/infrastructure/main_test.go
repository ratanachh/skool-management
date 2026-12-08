package infrastructure_test

import (
	"testing"

	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestMain stops the package's shared PostgreSQL container once its tests have run.
func TestMain(m *testing.M) { testutil.Main(m) }
