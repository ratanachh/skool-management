package config_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// endpointTargets lists each downstream endpoint with the variable prefix Compose sets and its
// local port. The Compose host test trusts this mapping: it checks only the variable's value.
var endpointTargets = []struct {
	prefix string
	port   int
	of     func(config.ServicesConfig) config.ServiceEndpoint
}{
	{"AUTH", 8081, func(s config.ServicesConfig) config.ServiceEndpoint { return s.AuthService }},
	{"TENANT", 8082, func(s config.ServicesConfig) config.ServiceEndpoint { return s.TenantService }},
	{"ACADEMIC", 8083, func(s config.ServicesConfig) config.ServiceEndpoint { return s.AcademicService }},
	{"MEMBER", 8084, func(s config.ServicesConfig) config.ServiceEndpoint { return s.MemberService }},
	{"ASSESSMENT", 8085, func(s config.ServicesConfig) config.ServiceEndpoint { return s.AssessmentService }},
	{"NOTIFICATION", 8086, func(s config.ServicesConfig) config.ServiceEndpoint { return s.NotificationService }},
	{"FINANCE", 8087, func(s config.ServicesConfig) config.ServiceEndpoint { return s.FinanceService }},
}

// loadServices loads the config with only env set among the endpoint variables.
func loadServices(t *testing.T, env map[string]string) config.ServicesConfig {
	t.Helper()
	keys := []string{"APP_ENV", "TENANT_DATABASE_URL"}
	for _, e := range endpointTargets {
		for _, suffix := range []string{"HOST", "URL", "PORT"} {
			keys = append(keys, e.prefix+"_SERVICE_"+suffix, "SERVICES_"+e.prefix+"_SERVICE_"+suffix)
		}
	}
	for _, key := range keys {
		// t.Setenv restores the machine's own value afterwards.
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("ZITADEL_URL", "http://localhost:8090")
	t.Setenv("SERVICE_TOKEN_KEY_TENANT_SERVICE", servicetokentest.ServiceKey("tenant-service"))
	t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", servicetokentest.ServicePublicKeys("api-gateway", "auth-service", "notification-service"))
	t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", servicetokentest.PublicKey)
	t.Setenv("SETTINGS_ENCRYPTION_KEY", validServiceSecret)
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Chdir(t.TempDir())
	cfg, err := config.LoadConfig("tenant-service")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	return cfg.Services
}

func TestServiceEndpointVariablesReachTheirOwnService(t *testing.T) {
	defaults := func() map[string]string {
		urls := map[string]string{}
		for _, e := range endpointTargets {
			urls[e.prefix] = fmt.Sprintf("http://127.0.0.1:%d", e.port)
		}
		return urls
	}
	check := func(t *testing.T, env map[string]string, want map[string]string) {
		t.Helper()
		services := loadServices(t, env)
		for _, e := range endpointTargets {
			if got := e.of(services).TargetURL("unused-default", 1); got != want[e.prefix] {
				t.Errorf("%s endpoint = %q, want %q", e.prefix, got, want[e.prefix])
			}
		}
	}

	t.Run("no variables", func(t *testing.T) { check(t, nil, defaults()) })
	for _, e := range endpointTargets {
		tests := []struct {
			name string
			env  map[string]string
			want string
		}{
			{"host", map[string]string{e.prefix + "_SERVICE_HOST": "chosen"}, fmt.Sprintf("http://chosen:%d", e.port)},
			{"port", map[string]string{e.prefix + "_SERVICE_PORT": "9"}, "http://127.0.0.1:9"},
			{"URL without its trailing slash", map[string]string{e.prefix + "_SERVICE_URL": "https://chosen/base/"}, "https://chosen/base"},
			{"URL before host", map[string]string{e.prefix + "_SERVICE_URL": "http://chosen:9", e.prefix + "_SERVICE_HOST": "other"}, "http://chosen:9"},
			// Why Compose may not set the alias: it wins over the variable the Compose host test checks.
			{"alias before host", map[string]string{e.prefix + "_SERVICE_HOST": "other", "SERVICES_" + e.prefix + "_SERVICE_HOST": "chosen"}, fmt.Sprintf("http://chosen:%d", e.port)},
		}
		for _, tt := range tests {
			t.Run(e.prefix+" "+tt.name, func(t *testing.T) {
				want := defaults()
				want[e.prefix] = tt.want
				check(t, tt.env, want)
			})
		}
	}
}

func TestTargetURLFallsBackToItsArguments(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		endpoint config.ServiceEndpoint
		host     string
		want     string
	}{
		{"default host and port", config.ServiceEndpoint{}, "member-service", "http://member-service:8084"},
		{"loopback without a default host", config.ServiceEndpoint{}, "", "http://127.0.0.1:8084"},
		{"default port only", config.ServiceEndpoint{Host: "h"}, "member-service", "http://h:8084"},
		{"default host only", config.ServiceEndpoint{Port: 9}, "member-service", "http://member-service:9"},
		{"no argument overrides the config", config.ServiceEndpoint{Host: "h", Port: 9}, "member-service", "http://h:9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.endpoint.TargetURL(tt.host, 8084); got != tt.want {
				t.Errorf("TargetURL = %q, want %q", got, tt.want)
			}
		})
	}
}
