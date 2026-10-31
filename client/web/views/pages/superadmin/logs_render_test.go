package superadmin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

func TestLogs_Render(t *testing.T) {
	var buf bytes.Buffer
	user := navigation.NewSuperAdminUser("Super Admin", "en")
	err := superadmin.Logs("en", user, "Skool Cloud").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render superadmin Logs: %v", err)
	}

	html := buf.String()
	for _, want := range []string{
		"Live Cluster Event Stream",
		"overflow-x-auto",
		"min-w-[820px]",
		"Timestamp",
		"Level",
		"Service",
		"Tenant",
		"Event Message",
		"Status / Latency",
		"auth-service",
		"gateway-proxy",
		"tenant-service",
		"Scroll horizontally to view details",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered superadmin Logs missing %q", want)
		}
	}
}

