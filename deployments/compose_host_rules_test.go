package deployments_test

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// serviceCalls is what each service dials, written out by hand so that a detector that stops
// seeing a client cannot also remove it from the expectation.
var serviceCalls = map[string][]string{
	"api-gateway":          {"auth", "tenant", "academic", "member", "assessment", "notification", "finance", "asset", "payroll", "billing"},
	"auth-service":         {"tenant", "member"},
	"tenant-service":       {"billing"},
	"academic-service":     {"member"},
	"assessment-service":   {"tenant", "academic", "member"},
	"notification-service": {"tenant", "academic", "member"},
	"finance-service":      {"member"},
	"asset-service":        {"tenant"},
	"billing-service":      {"member"},
	"member-service":       {"academic"},
	"payroll-service":      {"member"},
	"bootstrap-service":    {},
}

// decidedPorts is every port the compose file may publish, written out by hand. Adding one, or
// opening one to the network, is the owner's decision. All but the gateway answer only on
// this computer: the file has known default passwords and keys. File storage publishes nothing.
var decidedPorts = map[string][]string{
	"postgres":    {"127.0.0.1:5432:5432"},
	"nats":        {"127.0.0.1:4222:4222", "127.0.0.1:8222:8222"},
	"zitadel-api": {"127.0.0.1:8090:8080"},
	"mailpit":     {"127.0.0.1:8025:8025", "127.0.0.1:1025:1025"},

	"zitadel-login":        {"127.0.0.1:5001:3000"},
	"auth-service":         {"127.0.0.1:8081:8081"},
	"tenant-service":       {"127.0.0.1:8082:8082"},
	"academic-service":     {"127.0.0.1:8083:8083"},
	"member-service":       {"127.0.0.1:8084:8084"},
	"assessment-service":   {"127.0.0.1:8085:8085"},
	"notification-service": {"127.0.0.1:8086:8086"},
	"finance-service":      {"127.0.0.1:8087:8087"},
	// ADR-007 (owner, decision 016).
	"asset-service":   {"127.0.0.1:8088:8088"},
	"billing-service": {"127.0.0.1:8091:8091"},
	"payroll-service": {"127.0.0.1:8089:8089"},

	// Open on every interface.
	"api-gateway": {"8000:8080"},
}

func TestComposePublishesOnlyDecidedPorts(t *testing.T) {
	for _, problem := range portProblems(readCompose(t, "docker-compose.yml"), decidedPorts) {
		t.Error(problem)
	}
}

func TestComposePortCheck(t *testing.T) {
	decided := map[string][]string{"db": {"127.0.0.1:5432:5432"}}
	tests := []struct {
		name  string
		yaml  string
		wants []string // how the problems start; none means accepted
	}{
		{"short loopback", `ports: ["127.0.0.1:5432:5432"]`, nil},
		{"short loopback tcp", `ports: ["127.0.0.1:5432:5432/tcp"]`, nil},
		{"long loopback", `ports: [{target: 5432, published: "5432", host_ip: 127.0.0.1, protocol: tcp}]`, nil},
		{"long loopback with a number", `ports: [{target: 5432, published: 5432, host_ip: 127.0.0.1}]`, nil},
		{"short without address", `ports: ["5432:5432"]`, []string{"db publishes 5432:5432", "db does not publish"}},
		{"short every interface", `ports: ["0.0.0.0:5432:5432"]`, []string{"db publishes 0.0.0.0", "db does not publish"}},
		{"short every IPv6 interface", `ports: ["[::]:5432:5432"]`, []string{"db publishes [::]", "db does not publish"}},
		{"short variable address", `ports: ["${IP:-127.0.0.1}:5432:5432"]`, []string{"db publishes ${IP", "db does not publish"}},
		{"short port only", `ports: [5432]`, []string{"db publishes 5432", "db does not publish"}},
		{"short udp", `ports: ["127.0.0.1:5432:5432/udp"]`, []string{"db publishes 127.0.0.1:5432:5432/udp", "db does not publish"}},
		{"short range", `ports: ["127.0.0.1:5432-5433:5432-5433"]`, []string{"db publishes", "db does not publish"}},
		{"long without address", `ports: [{target: 5432, published: "5432"}]`, []string{"db publishes 5432:5432", "db does not publish"}},
		{"long every interface", `ports: [{target: 5432, published: "5432", host_ip: 0.0.0.0}]`, []string{"db publishes 0.0.0.0", "db does not publish"}},
		{"long empty address", `ports: [{target: 5432, published: "5432", host_ip: ""}]`, []string{"db publishes :5432", "db does not publish"}},
		{"long udp", `ports: [{target: 5432, published: "5432", host_ip: 127.0.0.1, protocol: udp}]`, []string{"db publishes map", "db does not publish"}},
		{"long host mode", `ports: [{target: 5432, published: "5432", host_ip: 127.0.0.1, mode: host}]`, []string{"db publishes map", "db does not publish"}},
		{"long other target", `ports: [{target: 5433, published: "5432", host_ip: 127.0.0.1}]`, []string{"db publishes 127.0.0.1:5432:5433", "db does not publish"}},
		{"long other published port", `ports: [{target: 5432, published: "5433", host_ip: 127.0.0.1}]`, []string{"db publishes 127.0.0.1:5433:5432", "db does not publish"}},
		{"same port opened twice", `ports: ["127.0.0.1:5432:5432", "5432:5432"]`, []string{"db publishes 5432:5432"}},
		{"new loopback port", `ports: ["127.0.0.1:5432:5432", "127.0.0.1:5433:5433"]`, []string{"db publishes 127.0.0.1:5433"}},
		{"ports missing", `image: db`, []string{"db does not publish"}},
		{"ports not a list", `ports: "5432:5432"`, []string{"db has ports", "db does not publish"}},
		{"host network", `{network_mode: host, ports: ["127.0.0.1:5432:5432"]}`, []string{"db uses network_mode"}},
		{"extends", `{extends: other, ports: ["127.0.0.1:5432:5432"]}`, []string{"db uses extends"}},
		{"new service", "ports: [\"127.0.0.1:5432:5432\"]\n  cache:\n    ports: [\"127.0.0.1:6379:6379\"]", []string{"cache publishes"}},
		{"new service listed last", "ports: [\"127.0.0.1:5432:5432\"]\n  web:\n    ports: [\"6379:6379\"]", []string{"web publishes"}},
		{"service network", `{networks: [lan], ports: ["127.0.0.1:5432:5432"]}`, []string{"db uses networks"}},
		{"macvlan network", "ports: [\"127.0.0.1:5432:5432\"]\nnetworks: {default: {driver: macvlan}}", []string{"the file defines networks"}},
		{"routed network", "ports: [\"127.0.0.1:5432:5432\"]\nnetworks: {default: {driver_opts: {com.docker.network.bridge.gateway_mode_ipv4: routed}}}", []string{"the file defines networks"}},
		{"external host network", "ports: [\"127.0.0.1:5432:5432\"]\nnetworks: {default: {name: host, external: true}}", []string{"the file defines networks"}},
		{"include", "ports: [\"127.0.0.1:5432:5432\"]\ninclude: [other.yml]", []string{"the file uses include"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			compose, err := parseCompose([]byte("services:\n  db:\n    " + tt.yaml + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			problems := portProblems(compose, decided)
			if len(problems) != len(tt.wants) {
				t.Fatalf("problems = %v, want %v", problems, tt.wants)
			}
			for i, want := range tt.wants {
				if !strings.HasPrefix(problems[i], want) {
					t.Errorf("problem %d = %q, want it to start %q", i, problems[i], want)
				}
			}
		})
	}
}

func TestComposePortCheckNeedsEveryDecidedService(t *testing.T) {
	for _, name := range sortedKeys(decidedPorts) {
		t.Run(name, func(t *testing.T) {
			compose := readCompose(t, "docker-compose.yml")
			delete(compose.Services, name)
			want := name + " is not in the file"
			if problems := portProblems(compose, decidedPorts); len(problems) != 1 || problems[0] != want {
				t.Errorf("problems = %v, want exactly %q", problems, want)
			}
		})
	}
}

func TestComposeFileHasOneDocument(t *testing.T) {
	one := "services:\n  db:\n    image: db\n"
	for name, raw := range map[string]string{
		"second document": one + "---\nservices:\n  db:\n    ports: [\"5432:5432\"]\n",
		"empty second":    one + "---\n",
		"broken second":   one + "---\n{",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseCompose([]byte(raw)); err == nil {
				t.Error("accepted, want an error")
			}
		})
	}
	if _, err := parseCompose([]byte("---\n" + one)); err != nil {
		t.Errorf("one document: %v", err)
	}
}

func TestComposeFileStandsAlone(t *testing.T) {
	found, err := otherComposeFiles(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Errorf("%v beside docker-compose.yml: compose may load it, and the checks do not read it", found)
	}

	for _, name := range []string{
		"compose.yaml", "compose.yml", "docker-compose.yaml", "Docker-Compose.yml",
		"compose.override.yaml", "compose.override.yml", "docker-compose.override.yaml", "docker-compose.override.yml",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, file := range []string{"init.sh", "values.yml", name} {
				if err := os.WriteFile(filepath.Join(dir, file), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			found, err := otherComposeFiles(dir)
			if err != nil || len(found) != 1 || found[0] != name {
				t.Errorf("found %v (%v), want [%s]", found, err, name)
			}
		})
	}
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

// requiredVariable is a compose value that comes from the environment and has no default.
var requiredVariable = regexp.MustCompile(`^\$\{([A-Z_]+):\?[^}]*\}$`)

func TestComposeStorageCredentialsHaveNoDefault(t *testing.T) {
	compose := readCompose(t, "docker-compose.yml")
	for service, names := range map[string][]string{
		"minio":              {"MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD"},
		"minio-init-buckets": {"MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD", "MINIO_ACCESS_KEY", "MINIO_SECRET_KEY"},
	} {
		for _, name := range names {
			value := compose.Services[service].Environment[name]
			if match := requiredVariable.FindStringSubmatch(value); match == nil || match[1] != name {
				t.Errorf("%s: %s = %q, want ${%s:?...}", service, name, value, name)
			}
		}
	}

	raw, err := os.ReadFile("docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "minioadmin") {
		t.Error("docker-compose.yml contains MinIO's well-known default credentials")
	}
}

func TestComposeDoesNotPublishStorage(t *testing.T) {
	compose := readCompose(t, "docker-compose.yml")
	for _, name := range []string{"minio", "minio-init-buckets"} {
		svc, ok := compose.Services[name]
		if !ok {
			t.Fatalf("%s is not in the file", name)
		}
		if svc.Ports != nil {
			t.Errorf("%s publishes %v: only asset-service may reach storage", name, svc.Ports)
		}
		if _, ok := decidedPorts[name]; ok {
			t.Errorf("%s has decided ports %v", name, decidedPorts[name])
		}
	}
}

// Only asset-service holds storage credentials (ADR-007): its own limited key, never the root pair.
func TestComposeGivesAssetServiceItsOwnStorageKey(t *testing.T) {
	assets := readCompose(t, "docker-compose.yml").Services["asset-service"]
	if got := assets.Environment["MINIO_ENDPOINT"]; got != "minio:9000" {
		t.Errorf("MINIO_ENDPOINT = %q, want minio:9000 on the compose network", got)
	}
	for _, name := range []string{"MINIO_ACCESS_KEY", "MINIO_SECRET_KEY"} {
		value := assets.Environment[name]
		if match := requiredVariable.FindStringSubmatch(value); match == nil || match[1] != name {
			t.Errorf("%s = %q, want ${%s:?...}", name, value, name)
		}
	}
	for name, value := range assets.Environment {
		if strings.Contains(name, "ROOT") || strings.Contains(value, "MINIO_ROOT") {
			t.Errorf("asset-service gets the storage root pair through %s", name)
		}
	}
	if _, ok := assets.Environment["MINIO_PUBLIC_ENDPOINT"]; ok {
		t.Error("asset-service hands out a public storage address, but storage is not published")
	}
	if got := assets.DependsOn["minio-init-buckets"].Condition; got != "service_completed_successfully" {
		t.Errorf("depends_on minio-init-buckets = %q, want service_completed_successfully: the key exists only after the init", got)
	}
}

// The gateway reaches files only through asset-service: no storage address or key of any kind.
func TestComposeGivesTheGatewayNoStorageCredentials(t *testing.T) {
	gateway := readCompose(t, "docker-compose.yml").Services["api-gateway"]
	for name, value := range gateway.Environment {
		if strings.HasPrefix(name, "MINIO_") || strings.Contains(value, "MINIO_") || strings.HasPrefix(name, "STORAGE_ACCESS") {
			t.Errorf("the gateway still gets storage settings through %s", name)
		}
	}
	if _, ok := gateway.DependsOn["minio-init-buckets"]; ok {
		t.Error("the gateway still waits for the storage init")
	}
	if got := gateway.DependsOn["asset-service"].Condition; got != "service_healthy" {
		t.Errorf("depends_on asset-service = %q, want service_healthy: uploads would fail with 502 at first", got)
	}
}

func TestComposeRunsTheStorageInit(t *testing.T) {
	init := readCompose(t, "docker-compose.yml").Services["minio-init-buckets"]
	if got := fmt.Sprint(init.Entrypoint); got != "[/bin/sh /init-buckets.sh]" {
		t.Errorf("entrypoint = %s, want the init script and nothing after it", got)
	}
	if len(init.Profiles) > 0 {
		t.Errorf("profiles = %v: a plain `up` would skip the init", init.Profiles)
	}
	for _, volume := range []string{
		"./minio/init-buckets.sh:/init-buckets.sh:ro",
		"./minio/gateway-policy.json:/gateway-policy.json:ro",
	} {
		if !slices.Contains(init.Volumes, volume) {
			t.Errorf("volumes = %v, want %s", init.Volumes, volume)
		}
	}
}

// runStorageInit runs the init script with an mc that records its arguments and fails at call
// number failAt (0: never).
// initScriptTimeout bounds one run of the storage init script, which with its fake mc takes
// milliseconds.
const initScriptTimeout = 30 * time.Second

// runInitScript runs minio/init-buckets.sh with only env, and returns its output and exit error. A
// run still going after initScriptTimeout is killed with every process it started. On a developer's
// Mac the launch of the fake mc, a script written a moment before, can be held indefinitely by the
// host's check of new executables, which says nothing about the script: there the test is skipped.
// In CI (CI set), where that does not happen, a run that does not finish fails the test.
func runInitScript(t *testing.T, env []string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), initScriptTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "minio/init-buckets.sh")
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("the storage init did not finish within %s: %s", initScriptTimeout, out)
		}
		t.Skipf("the storage init did not finish within %s on this host (a held launch of the fake mc); CI runs it", initScriptTimeout)
	}
	return out, err
}

func runStorageInit(t *testing.T, failAt int) (calls []string, err error) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	mc := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> '%s'\n[ $(wc -l < '%s') -ne %d ]\n", log, log, failAt)
	if err := os.WriteFile(filepath.Join(dir, "mc"), []byte(mc), 0o700); err != nil { //nolint:gosec // must be executable
		t.Fatal(err)
	}
	out, err := runInitScript(t, []string{
		"PATH=" + dir + ":/usr/bin:/bin",
		"MINIO_ROOT_USER=root-user", "MINIO_ROOT_PASSWORD=root pass$word",
		"MINIO_ACCESS_KEY=gateway-key", "MINIO_SECRET_KEY=gateway pass$word",
	})
	raw, readErr := os.ReadFile(log)
	if readErr != nil {
		t.Fatalf("the script called nothing: %v\n%s", readErr, out)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n"), err
}

func TestStorageInitClosesBothBucketsAndLimitsTheGateway(t *testing.T) {
	calls, err := runStorageInit(t, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"alias set myminio http://minio:9000 root-user root pass$word",
		"mb --ignore-existing myminio/skool-public",
		"mb --ignore-existing myminio/skool-private",
		"anonymous set none myminio/skool-public",
		"anonymous set none myminio/skool-private",
		"admin policy create myminio skool-gateway /gateway-policy.json",
		"admin user add myminio gateway-key gateway pass$word",
		"admin policy attach myminio skool-gateway --user gateway-key",
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestStorageInitStopsWithoutItsCredentials(t *testing.T) {
	all := []string{"MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD", "MINIO_ACCESS_KEY", "MINIO_SECRET_KEY"}
	for _, missing := range all {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "mc"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil { //nolint:gosec // must be executable
			t.Fatal(err)
		}
		env := []string{"PATH=" + dir + ":/usr/bin:/bin"}
		for _, name := range all {
			if name != missing {
				env = append(env, name+"=some-value")
			}
		}
		if out, err := runInitScript(t, env); err == nil {
			t.Errorf("the init succeeded without %s: %s", missing, out)
		}
	}
}

func TestStorageInitFailsWhenAnyStepFails(t *testing.T) {
	calls, err := runStorageInit(t, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i, call := range calls {
		done, err := runStorageInit(t, i+1)
		if err == nil {
			t.Errorf("%q failed and the init succeeded", call)
		}
		if len(done) != i+1 {
			t.Errorf("%q failed and the init went on: %v", call, done[i+1:])
		}
	}
}

func TestStorageGatewayPolicyReachesOnlyObjectsInItsBuckets(t *testing.T) {
	raw, err := os.ReadFile("minio/gateway-policy.json")
	if err != nil {
		t.Fatal(err)
	}
	var policy struct {
		Version   string
		Statement []struct {
			Effect   string
			Action   []string
			Resource []string
		}
	}
	// Unknown fields are refused: NotAction, NotResource and Condition change what a statement grants.
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policy); err != nil {
		t.Fatal(err)
	}
	if policy.Version != "2012-10-17" {
		t.Errorf("version %q", policy.Version)
	}
	granted := map[string][]string{}
	for _, statement := range policy.Statement {
		if statement.Effect != "Allow" {
			t.Errorf("effect %q", statement.Effect)
		}
		for _, resource := range statement.Resource {
			granted[resource] = append(granted[resource], statement.Action...)
		}
	}
	want := map[string][]string{}
	for _, bucket := range []string{"skool-public", "skool-private"} {
		// Without ListBucket a missing object answers "denied" instead of "not found".
		want["arn:aws:s3:::"+bucket] = []string{"s3:GetBucketLocation", "s3:ListBucket"}
		want["arn:aws:s3:::"+bucket+"/*"] = []string{
			"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload",
		}
	}
	if fmt.Sprint(granted) != fmt.Sprint(want) {
		t.Errorf("policy grants %v, want %v", granted, want)
	}
}

func TestImageBuildsLeaveOutEnvFiles(t *testing.T) {
	raw, err := os.ReadFile("../.dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	// ".env" alone names only the one beside .dockerignore, not deployments/.env.
	if !slices.Contains(strings.Fields(string(raw)), "**/.env") {
		t.Error(".dockerignore does not exclude **/.env: credentials would enter the image builds")
	}
}

// A service whose config validation requires a key stops at start without it (pkg/config).
func TestComposeGivesEachServiceTheKeysItsConfigRequires(t *testing.T) {
	compose := readCompose(t, "docker-compose.yml")
	for service, names := range map[string][]string{
		"tenant-service": {"SETTINGS_ENCRYPTION_KEY"},
		"auth-service":   {"AUTH_SEALING_KEY"},
	} {
		for _, name := range names {
			if compose.Services[service].Environment[name] == "" {
				t.Errorf("%s: %s is not set, so the service exits on config validation", service, name)
			}
		}
	}
}

// Services listen on IPv4 only; BusyBox wget resolves localhost to ::1 first and does not fall
// back, so a healthcheck naming localhost never passes and dependent services never start.
func TestComposeHealthchecksUseIPv4Loopback(t *testing.T) {
	compose := readCompose(t, "docker-compose.yml")
	for name, service := range compose.Services {
		test := fmt.Sprint(service.Healthcheck.Test)
		if strings.Contains(test, "wget") && strings.Contains(test, "localhost") {
			t.Errorf("%s: healthcheck %s uses localhost; use 127.0.0.1", name, test)
		}
	}
}
