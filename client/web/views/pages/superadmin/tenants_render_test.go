package superadmin_test

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

// The subdomain input's pattern must compile with the v flag browsers now use for pattern
// attributes: there an unescaped "-" in a character class is a SyntaxError, and the browser drops
// the check. It must also accept exactly what tenant-service accepts as a subdomain.
func TestTenants_SubdomainPattern(t *testing.T) {
	var buf bytes.Buffer
	user := navigation.NewSuperAdminUser("Super Admin", "en")
	if err := superadmin.Tenants("en", nil, 0, user).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	match := regexp.MustCompile(`name="subdomain"[^>]*?pattern="([^"]*)"|pattern="([^"]*)"[^>]*?name="subdomain"`).FindStringSubmatch(buf.String())
	if match == nil {
		t.Fatal("the subdomain input has no pattern")
	}
	pattern := match[1] + match[2]
	const want = `[a-z0-9]([a-z0-9\-]{0,61}[a-z0-9])?`
	if pattern != want {
		t.Fatalf("pattern = %q, want %q (an unescaped - fails under the v flag)", pattern, want)
	}

	// A browser anchors the pattern as ^(?:pattern)$; tenant-service's rule is
	// ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ (internal/tenant/domain/tenant.go).
	browser := regexp.MustCompile(`^(?:` + pattern + `)$`)
	server := regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	long := "a" + string(bytes.Repeat([]byte("b"), 61)) + "c"
	for _, value := range []string{"gamma", "a", "a-b", "9lives", "-a", "a-", "A", "a.b", "a_b", "", long, long + "d"} {
		if browser.MatchString(value) != server.MatchString(value) {
			t.Errorf("%q: the form says %v, tenant-service says %v", value, browser.MatchString(value), server.MatchString(value))
		}
	}
}

// The provisioning form clears its error slot on htmx 4's before:request event and closes the
// modal on the tenant-provisioned event the handler sends in HX-Trigger after a school is created.
func TestTenants_ProvisionFormListensForHtmx4AndServerEvents(t *testing.T) {
	var buf bytes.Buffer
	user := navigation.NewSuperAdminUser("Super Admin", "en")
	if err := superadmin.Tenants("en", nil, 0, user).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	form := regexp.MustCompile(`(?s)<form[^>]*hx-post="/superadmin/tenants"[^>]*>`).FindString(buf.String())
	if form == "" {
		t.Fatal("no provisioning form posting to /superadmin/tenants")
	}
	for _, want := range []string{
		`hx-target="#tenants-table-body"`,
		`hx-swap="afterbegin"`,
		`@htmx:before:request="document.getElementById('provision-error').innerHTML = ''"`,
		`@tenant-provisioned="showProvisionModal = false; $el.reset()"`,
	} {
		if !strings.Contains(form, want) {
			t.Errorf("provisioning form lacks %s\nform: %s", want, form)
		}
	}
	if !strings.Contains(buf.String(), `id="provision-error"`) {
		t.Error("no #provision-error slot for the handler's HX-Retarget")
	}
}
