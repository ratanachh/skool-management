package deployments_test

import (
	"fmt"
	"go/ast"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// serviceCalls is what each service dials, written out by hand so that a detector that stops
// seeing a client cannot also remove it from the expectation.
var serviceCalls = map[string][]string{
	"api-gateway":          {"auth", "tenant", "academic", "member", "assessment", "notification", "finance"},
	"auth-service":         {"tenant", "member"},
	"tenant-service":       {"member"},
	"academic-service":     {"member"},
	"assessment-service":   {"academic", "member"},
	"notification-service": {"tenant"},
	"finance-service":      {"member"},
	"member-service":       {},
	"bootstrap-service":    {},
}

func TestComposeGivesEveryServiceItsDownstreamHosts(t *testing.T) {
	callers := map[string]map[string]bool{}
	for name, targets := range serviceCalls {
		callers[name] = map[string]bool{}
		for _, target := range targets {
			callers[name][target+"-service"] = true
		}
	}
	if problems := composeProblems(readCompose(t, "docker-compose.yml"), callers); len(problems) > 0 {
		t.Fatalf("problems = %v, want none", problems)
	}

	for name, targets := range serviceCalls {
		for _, target := range targets {
			key := strings.ToUpper(target) + "_SERVICE_HOST"
			want := fmt.Sprintf("%s dials %s-service but sets %s=", name, target, key)
			for label, change := range map[string]func(map[string]string){
				"missing":           func(env map[string]string) { delete(env, key) },
				"another service":   func(env map[string]string) { env[key] = "bootstrap-service" },
				"loopback":          func(env map[string]string) { env[key] = "127.0.0.1" },
				"suffixed by a dot": func(env map[string]string) { env[key] += "." },
			} {
				t.Run(name+" "+target+" "+label, func(t *testing.T) {
					compose := readCompose(t, "docker-compose.yml")
					change(compose.Services[name].Environment)
					problems := composeProblems(compose, callers)
					if len(problems) != 1 || !strings.HasPrefix(problems[0], want) {
						t.Errorf("problems = %v, want exactly one starting %q", problems, want)
					}
				})
			}
		}
	}
}

func TestComposeHostCheckRejectsEveryOutboundPackage(t *testing.T) {
	mod := loadModule(t)
	const cfg = `import "` + configPath + `"; `
	tests := []struct {
		name string
		src  string
		want string
	}{
		{"tls dial", `import "crypto/tls"; func f() { _, _ = tls.Dial("tcp", "x", nil) }`, "crypto/tls.Dial"},
		{"external command", `import "os/exec"; var c = exec.Command("curl")`, "os/exec.Command"},
		{"reverse proxy", `import "net/http/httputil"; var p httputil.ReverseProxy`, "httputil.ReverseProxy"},
		{"http transport", `import "net/http"; var r http.RoundTripper = &http.Transport{}`, "net/http.Transport"},
		{"default transport", `import "net/http"; var r = http.DefaultTransport`, "net/http.DefaultTransport"},
		{"embedded http client", `import "net/http"; type c struct{ *http.Client }`, "net/http.Client"},
		{"allocated http client", `import "net/http"; var c = new(http.Client)`, "net/http.Client"},
		{"fiber agent", `import "github.com/gofiber/fiber/v2"; var a = fiber.AcquireAgent`, "fiber/v2.AcquireAgent"},
		{"localhost service address", `var u = "http://localhost:8084"`, "service address"},
		{"parameter pointing to an endpoint", cfg + `func f(e *config.ServiceEndpoint) {}`, "ServiceEndpoint"},
		{"range over endpoints", cfg + `func f(c *config.Config) { for _, e := range []any{c.Services.MemberService} { _ = e } }`, "ServiceEndpoint"},
		{"whole services marshalled", cfg + `import "encoding/json"; func f(c *config.Config) { _, _ = json.Marshal(c.Services) }`, "ServicesConfig"},
		{"pointer to services", cfg + `func f(c *config.Config) any { return &c.Services }`, "ServicesConfig"},
		{"endpoint passed as a generic argument", cfg + `func g[T any](v T) T { return v }; func f(c *config.Config) any { return g(c.Services.MemberService) }`, "ServiceEndpoint"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, problems := mod.inspect(t, modulePath+"/cmd/fixture", []*ast.File{mod.parse(t, "fixture.go", "package fixture; "+tt.src)})
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems = %v, want one containing %q", problems, tt.want)
			}
		})
	}
}

func TestComposeHostCheckRejectsNetworkSettings(t *testing.T) {
	callers := map[string]map[string]bool{"a-service": {"b-service": true}, "b-service": {}}
	for _, setting := range []string{"links: [b-service]", "networks: [other]", "extends: {service: x}"} {
		t.Run(setting, func(t *testing.T) {
			var compose composeFile
			doc := "services: {a-service: {" + setting + ", environment: {B_SERVICE_HOST: b-service}}, b-service: {}}"
			if err := yaml.Unmarshal([]byte(doc), &compose); err != nil {
				t.Fatalf("parse fixture: %v", err)
			}
			name, _, _ := strings.Cut(setting, ":")
			if problems := composeProblems(compose, callers); len(problems) != 1 || !strings.Contains(problems[0], "uses "+name) {
				t.Errorf("problems = %v, want exactly one about %s", problems, name)
			}
		})
	}
}
