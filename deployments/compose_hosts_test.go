package deployments_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	modulePath = "github.com/ratanachh/skool-management"
	configPath = modulePath + "/pkg/config"
)

// clientConstructors lists every function that builds a client for a downstream
// service from a base URL, with the pkg/config endpoint that URL must come from.
// Their first argument must be written as cfg.Services.<Endpoint>.TargetURL(...).
var clientConstructors = map[string]string{
	modulePath + "/pkg/academicclient.NewClient":        "AcademicService",
	modulePath + "/pkg/billingclient.NewClient":         "BillingService",
	modulePath + "/pkg/memberclient.NewClient":          "MemberService",
	modulePath + "/pkg/platformclient.NewClient":        "TenantService",
	modulePath + "/pkg/tenantclient.NewClient":          "TenantService",
	modulePath + "/internal/gateway/tenantresolver.New": "TenantService",
}

// internalHTTPNew is the constructor the client packages above wrap. Only their
// NewClient may call it, once, passing on its own base URL (see checkWrapping).
const internalHTTPNew = modulePath + "/pkg/internalhttp.New"

// outboundFiles are the only files that may use a raw HTTP client, dialer or
// proxy. A new entry needs a reason: these calls are invisible to this test
// unless the base URL comes through one of clientConstructors.
var outboundFiles = map[string]string{
	"internal/bootstrap/infrastructure/zitadel_admin.go":     "calls Zitadel",
	"internal/gateway/handler/proxy_handler.go":              "proxies to the URLs of RoutingService, built from cfg.Services",
	"internal/gateway/handler/asset_proxy.go":                "streams to asset-service's URL from RoutingService, built from cfg.Services",
	"internal/gateway/tenantresolver/resolver.go":            "a listed client constructor",
	"internal/notification/infrastructure/webpush_sender.go": "posts Web Push to allowlisted public push services through netguard, never a compose host",
	"pkg/internalhttp/client.go":                             "transport of the client packages",
	"pkg/mailer/mailer.go":                                   "dials the SMTP server",
	"pkg/zitadel/client.go":                                  "calls Zitadel",
	"pkg/zitadel/serviceaccount.go":                          "calls Zitadel",
	"pkg/zitadel/transport.go":                               "calls Zitadel",
	"pkg/zitadel/verifier.go":                                "calls Zitadel",
}

// outboundSymbols matches, per package, the names that make an outbound call.
// Methods are covered by the types that declare them.
var outboundSymbols = map[string]*regexp.Regexp{
	"net":                         regexp.MustCompile(`^(Dial.*|Dialer)$`),
	"net/rpc":                     regexp.MustCompile(`.`),
	"crypto/tls":                  regexp.MustCompile(`^(Dial.*|Dialer)$`),
	"os/exec":                     regexp.MustCompile(`.`),
	"net/http":                    regexp.MustCompile(`^(Client|Transport|DefaultClient|DefaultTransport|NewRequest.*|Get|Head|Post|PostForm)$`),
	"net/http/httputil":           regexp.MustCompile(`^(ReverseProxy|NewSingleHostReverseProxy|ClientConn|NewClientConn|NewProxyClientConn)$`),
	"github.com/gofiber/fiber/v2": regexp.MustCompile(`^(Client|Agent|AcquireClient|AcquireAgent|Get|Head|Post|Put|Patch|Delete)$`),
	"github.com/gofiber/fiber/v2/middleware/proxy": regexp.MustCompile(`.`),
	"github.com/valyala/fasthttp":                  regexp.MustCompile(`^(Client|HostClient|PipelineClient|LBClient|Do.*|Get.*|Post.*|Dial.*|TCPDialer)$`),
	"google.golang.org/grpc":                       regexp.MustCompile(`^(Dial.*|NewClient)$`),
}

// serviceAddress matches text that names a downstream service's address or the
// environment variable holding it. Only pkg/config may spell either.
var serviceAddress = regexp.MustCompile(`://[a-z]+-service\b|://(localhost|127\.0\.0\.1):808[1-7]\b|[A-Z]_SERVICE_(HOST|URL|PORT)\b`)

// addressLiterals are constants serviceAddress matches that are not dial targets.
var addressLiterals = map[string]string{
	"http://auth-service:8081/internal/zitadel/callback": "OIDC redirect URI registered in Zitadel",
}

// tools are the binaries under cmd that do not run in the Compose stack.
var tools = []string{"identity-keygen", "service-keygen", "vapid-keygen"}

var (
	hostVar = regexp.MustCompile(`^([A-Z]+)_SERVICE_HOST$`)
	// endpointVar matches every variable pkg/config reads a downstream endpoint
	// from. A *_URL or SERVICES_* one would override *_SERVICE_HOST.
	endpointVar = regexp.MustCompile(`^(SERVICES_)?[A-Z_]+_SERVICE_(HOST|URL|PORT)$`)
)

type composeService struct {
	Build       any               `yaml:"build"`
	Environment map[string]string `yaml:"environment"`
	Volumes     []string          `yaml:"volumes"`
	Entrypoint  any               `yaml:"entrypoint"`
	Profiles    []string          `yaml:"profiles"`
	// The settings below can change where a host name or variable points.
	EnvFile     any `yaml:"env_file"`
	Extends     any `yaml:"extends"`
	ExtraHosts  any `yaml:"extra_hosts"`
	Links       any `yaml:"links"`
	NetworkMode any `yaml:"network_mode"`
	Networks    any `yaml:"networks"`
	Ports       any `yaml:"ports"`
	// Start order.
	DependsOn   map[string]composeDependency `yaml:"depends_on"`
	Restart     string                       `yaml:"restart"`
	Healthcheck struct {
		Test any `yaml:"test"`
	} `yaml:"healthcheck"`
}

type composeDependency struct {
	Condition string `yaml:"condition"`
}

type composeFile struct {
	Services map[string]composeService `yaml:"services"`
	// Files pulled in could publish ports that portProblems does not see.
	Include any `yaml:"include"`
	// A macvlan, routed or host network can make a service reachable without a published port.
	Networks any `yaml:"networks"`
}

type listedPackage struct {
	ImportPath     string
	Name           string
	Dir            string
	Export         string
	Standard       bool
	GoFiles        []string
	CgoFiles       []string
	IgnoredGoFiles []string
	Deps           []string
}

// TestComposeServiceHosts fails when a Go service in docker-compose.yml dials a
// downstream service whose <TARGET>_SERVICE_HOST is not set to that compose
// service's name. pkg/config defaults every host to 127.0.0.1, which inside a
// container is the caller's own loopback. It also fails on host variables a
// service sets but never uses, and on any client built in a way that would hide
// the downstream service from this test (see inspect), apart from the blind
// spots listed at inspect.
func TestComposeServiceHosts(t *testing.T) {
	mod := loadModule(t)
	compose := readCompose(t, "docker-compose.yml")

	dials := map[string]map[string]bool{} // import path -> endpoints it dials
	for path, pkg := range mod.packages {
		if !strings.HasPrefix(path, modulePath+"/") {
			continue
		}
		if len(pkg.IgnoredGoFiles) > 0 || len(pkg.CgoFiles) > 0 {
			t.Errorf("%s has files this test does not read: %v %v", path, pkg.IgnoredGoFiles, pkg.CgoFiles)
		}
		files := make([]*ast.File, 0, len(pkg.GoFiles))
		for _, name := range pkg.GoFiles {
			files = append(files, mod.parse(t, filepath.Join(pkg.Dir, name), nil))
		}
		used, problems := mod.inspect(t, path, files)
		for _, p := range problems {
			t.Error(p)
		}
		dials[path] = used
	}

	for _, name := range sortedKeys(outboundFiles) {
		if !mod.outboundSeen[name] {
			t.Errorf("outboundFiles lists %s, which makes no outbound call; remove it", name)
		}
	}

	cmds, err := os.ReadDir(filepath.Join("..", "cmd"))
	if err != nil {
		t.Fatalf("read cmd: %v", err)
	}
	callers := map[string]map[string]bool{}
	for _, c := range cmds {
		if !c.IsDir() || slices.Contains(tools, c.Name()) {
			continue
		}
		path := modulePath + "/cmd/" + c.Name()
		pkg, ok := mod.packages[path]
		if !ok {
			t.Fatalf("go list does not know %s", path)
		}
		used := map[string]bool{}
		for _, dep := range append(pkg.Deps, path) {
			for target := range dials[dep] {
				used[target] = true
			}
		}
		callers[c.Name()] = used
	}
	if len(callers) == 0 {
		t.Fatal("no Go services found under cmd")
	}
	for _, p := range composeProblems(compose, callers) {
		t.Error(p)
	}
}

// TestComposeHostCheckRejectsUntrackedClients is the negative fixture: each
// source builds or could build a downstream client out of the test's sight.
func TestComposeHostCheckRejectsUntrackedClients(t *testing.T) {
	mod := loadModule(t)
	const cfg = `import "` + configPath + `"; `
	const member = `import "` + modulePath + `/pkg/memberclient"; `

	const (
		memberPath    = modulePath + "/pkg/memberclient"
		wrap          = `import "` + modulePath + `/pkg/internalhttp"; type Client struct{ http *internalhttp.Client }; `
		newClient     = `func NewClient(baseURL string) *Client { return &Client{internalhttp.New("member-service", baseURL, nil)} }; `
		onlyNewClient = "internalhttp.New may only be called by the NewClient"
		passParameter = "NewClient must pass its first parameter"
	)

	tests := []struct {
		name string
		path string // import path the source pretends to have; a service's main when empty
		src  string
		want string // part of the reported problem; "" means none
		used string // endpoints found, when no problem is wanted
	}{
		{name: "approved form", src: cfg + member + `func f(c *config.Config) { memberclient.NewClient(c.Services.MemberService.TargetURL("member-service", 8084), nil) }`, used: "member-service"},
		{name: "approved form across lines", src: cfg + member + "func f(c *config.Config) { memberclient.NewClient(c.\nServices.\nMemberService.\nTargetURL(\"member-service\", 8084), nil) }", used: "member-service"},
		{name: "endpoint stored in a variable", src: cfg + `func f(c *config.Config) string { e := c.Services.MemberService; return e.TargetURL("", 0) }`, want: "ServiceEndpoint"},
		{name: "pointer to an endpoint", src: cfg + `func f(c *config.Config) any { return &c.Services.MemberService }`, want: "ServiceEndpoint"},
		{name: "services stored in a variable", src: cfg + `func f(c *config.Config) string { s := c.Services; return s.MemberService.TargetURL("", 0) }`, want: "ServicesConfig"},
		{name: "helper taking an endpoint", src: cfg + `func f(e config.ServiceEndpoint) string { return e.TargetURL("", 0) }`, want: "ServiceEndpoint"},
		{name: "embedded services", src: cfg + `type T struct{ config.ServicesConfig }`, want: "ServicesConfig"},
		{name: "aliased type", src: cfg + `type E = config.ServiceEndpoint`, want: "ServiceEndpoint"},
		{name: "host field read", src: cfg + `func f(c *config.Config) string { return c.Services.MemberService.Host }`, want: "ServiceEndpoint"},
		{name: "URL field overwritten", src: cfg + `func f(c *config.Config) { c.Services.MemberService.URL = "x" }`, want: "ServiceEndpoint"},
		{name: "method value", src: cfg + `func f(c *config.Config) any { return c.Services.MemberService.TargetURL }`, want: "ServiceEndpoint"},
		{name: "method expression", src: cfg + `var f = config.ServiceEndpoint.TargetURL`, want: "ServiceEndpoint"},
		{name: "helper in pkg/config", path: configPath, src: `type ServiceEndpoint struct{ Host string }; func (e ServiceEndpoint) TargetURL(h string, p int) string { return e.Host }; func Member(e ServiceEndpoint) string { return e.TargetURL("", 0) }`, want: "ServiceEndpoint"},
		{name: "stored endpoint in pkg/config", path: configPath, src: `type ServiceEndpoint struct{ Host string }; type ServicesConfig struct{ MemberService ServiceEndpoint }; func Host(s ServicesConfig) string { return s.MemberService.Host }`, want: "ServiceEndpoint"},
		{name: "TargetURL on another type in pkg/config", path: configPath, src: `type ServiceEndpoint struct{ Host string }; type ServicesConfig struct{ MemberService ServiceEndpoint }; func (s ServicesConfig) TargetURL() string { return s.MemberService.Host }`, want: "ServiceEndpoint"},
		{name: "client with a literal URL", src: member + `func f() { memberclient.NewClient("http://elsewhere", nil) }`, want: "must be cfg.Services.MemberService.TargetURL"},
		{name: "client with a URL from a helper", src: member + `func base() string { return "x" }; func f() { memberclient.NewClient(base(), nil) }`, want: "must be cfg.Services.MemberService.TargetURL"},
		{name: "client for another service's URL", src: cfg + member + `func f(c *config.Config) { memberclient.NewClient(c.Services.TenantService.TargetURL("", 0), nil) }`, want: "must be cfg.Services.MemberService.TargetURL"},
		{name: "constructor as a value", src: member + `var build = memberclient.NewClient`, want: "must be called directly"},
		{name: "dot-imported constructor", src: `import . "` + modulePath + `/pkg/memberclient"; func f() { NewClient("x", nil) }`, want: "must be cfg.Services.MemberService.TargetURL"},
		{name: "internalhttp outside the client packages", src: `import "` + modulePath + `/pkg/internalhttp"; func f() { internalhttp.New("member-service", "x", nil) }`, want: "internalhttp.New"},
		{name: "wrapper passing its URL on", path: memberPath, src: wrap + `func NewClient(baseURL string, n int) *Client { _ = n; return &Client{internalhttp.New("member-service", baseURL, nil)} }`},
		{name: "wrapper with grouped parameters", path: memberPath, src: wrap + `func NewClient(baseURL, other string) *Client { _ = other; return &Client{internalhttp.New("member-service", baseURL, nil)} }`},
		{name: "second constructor beside NewClient", path: memberPath, src: wrap + newClient + `func NewAt(url string) *Client { return &Client{internalhttp.New("member-service", url, nil)} }`, want: onlyNewClient},
		{name: "NewClient ignoring its parameter", path: memberPath, src: wrap + `func NewClient(baseURL string) *Client { return &Client{internalhttp.New("member-service", "http://elsewhere", nil)} }`, want: passParameter},
		{name: "NewClient passing its second parameter", path: memberPath, src: wrap + `func NewClient(baseURL, other string) *Client { return &Client{internalhttp.New("member-service", other, nil)} }`, want: passParameter},
		{name: "NewClient reassigning its parameter first", path: memberPath, src: wrap + `func NewClient(baseURL string) *Client { baseURL = "http://elsewhere"; return &Client{internalhttp.New("member-service", baseURL, nil)} }`, want: "may only use baseURL"},
		{name: "NewClient changing its parameter through a pointer", path: memberPath, src: wrap + `func NewClient(baseURL string) *Client { p := &baseURL; *p = "http://elsewhere"; return &Client{internalhttp.New("member-service", baseURL, nil)} }`, want: "may only use baseURL"},
		{name: "NewClient shadowing its parameter", path: memberPath, src: wrap + `func NewClient(baseURL string) *Client { { baseURL := "http://elsewhere"; return &Client{internalhttp.New("member-service", baseURL, nil)} } }`, want: passParameter},
		{name: "NewClient concatenating to its parameter", path: memberPath, src: wrap + `func NewClient(baseURL string) *Client { return &Client{internalhttp.New("member-service", baseURL+".elsewhere", nil)} }`, want: passParameter},
		{name: "NewClient wrapping its parameter", path: memberPath, src: wrap + `func other(s string) string { return "x" }; func NewClient(baseURL string) *Client { return &Client{internalhttp.New("member-service", other(baseURL), nil)} }`, want: passParameter},
		{name: "NewClient calling internalhttp.New twice", path: memberPath, src: wrap + `func NewClient(baseURL string) *Client { c := &Client{internalhttp.New("member-service", baseURL, nil)}; c.http = internalhttp.New("member-service", "http://elsewhere", nil); return c }`, want: "exactly once, found 2"},
		{name: "NewClient building its client elsewhere", path: memberPath, src: wrap + `func NewClient(baseURL string) *Client { return &Client{} }`, want: "exactly once, found 0"},
		{name: "NewClient calling internalhttp.New in a function literal", path: memberPath, src: wrap + `func NewClient(baseURL string) func() *Client { return func() *Client { return &Client{internalhttp.New("member-service", baseURL, nil)} } }`, want: "directly, not pass it around"},
		{name: "internalhttp.New as a value inside NewClient", path: memberPath, src: wrap + `func NewClient(baseURL string) *Client { build := internalhttp.New; return &Client{build("member-service", baseURL, nil)} }`, want: "directly, not pass it around"},
		{name: "internalhttp.New as a value in a client package", path: memberPath, src: wrap + newClient + `func builder() any { return internalhttp.New }`, want: onlyNewClient},
		{name: "internalhttp.New in a method of a client package", path: memberPath, src: wrap + newClient + `func (c *Client) At(url string) { c.http = internalhttp.New("member-service", url, nil) }`, want: onlyNewClient},
		{name: "internalhttp.New in a method named NewClient", path: memberPath, src: wrap + newClient + `func (c *Client) NewClient(baseURL string) { c.http = internalhttp.New("member-service", baseURL, nil) }`, want: onlyNewClient},
		{name: "internalhttp.New in a package variable of a client package", path: memberPath, src: wrap + newClient + `var c = internalhttp.New("member-service", "http://elsewhere", nil)`, want: onlyNewClient},
		{name: "internalhttp.New dot-imported in a client package", path: memberPath, src: `import . "` + modulePath + `/pkg/internalhttp"; type W struct{ http *Client }; func NewClient(baseURL string) *W { return &W{New("member-service", baseURL, nil)} }; func NewAt(url string) *W { return &W{New("member-service", url, nil)} }`, want: onlyNewClient},
		{name: "internalhttp.New called in pkg/internalhttp", path: modulePath + "/pkg/internalhttp", src: `func New(audience string, baseURL string) int { return 0 }; func NewAt(url string) int { return New("member-service", url) }`, want: onlyNewClient},
		{name: "raw net/http client", src: `import "net/http"; var c = &http.Client{}`, want: "net/http.Client"},
		{name: "http.Get", src: `import h "net/http"; func f() { _, _ = h.Get("x") }`, want: "net/http.Get"},
		{name: "raw dial", src: `import "net"; func f() { _, _ = net.Dial("tcp", "x") }`, want: "net.Dial"},
		{name: "fiber proxy", src: `import "github.com/gofiber/fiber/v2/middleware/proxy"; var f = proxy.Forward`, want: "proxy.Forward"},
		{name: "fasthttp", src: `import "github.com/valyala/fasthttp"; var c fasthttp.Client`, want: "fasthttp.Client"},
		{name: "status constants are fine", src: `import "net/http"; var s = http.StatusOK`},
		{name: "literal service address", src: `var u = "http://member-service:8084"`, want: "service address"},
		{name: "concatenated service address", src: `const h = "member"; var u = "http://" + h + "-service"`, want: "service address"},
		{name: "loopback service address", src: `var u = "http://127.0.0.1:8084"`, want: "service address"},
		{name: "host read from the environment", src: `import "os"; var h = os.Getenv("MEMBER_SERVICE_HOST")`, want: "service address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := tt.path
			if path == "" {
				path = modulePath + "/cmd/fixture"
			}
			used, problems := mod.inspect(t, path, []*ast.File{mod.parse(t, "fixture.go", "package fixture; "+tt.src)})
			if tt.want == "" {
				if len(problems) > 0 {
					t.Errorf("problems = %v, want none", problems)
				}
				if got := strings.Join(sortedKeys(used), ","); got != tt.used {
					t.Errorf("dialed = %q, want %q", got, tt.used)
				}
				return
			}
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems = %v, want one containing %q", problems, tt.want)
			}
		})
	}
}

// TestComposeHostCheckRejectsWrongEnvironment checks that each way of pointing a
// caller at the wrong address in the Compose file is reported.
func TestComposeHostCheckRejectsWrongEnvironment(t *testing.T) {
	callers := map[string]map[string]bool{"a-service": {"b-service": true}, "b-service": {}}
	tests := []struct {
		name string
		yml  string
		want string
	}{
		{"correct host", `{a-service: {build: {context: ..}, environment: {B_SERVICE_HOST: b-service}}, b-service: {}}`, ""},
		{"host missing", `{a-service: {}, b-service: {}}`, `sets B_SERVICE_HOST=""`},
		{"host is loopback", `{a-service: {environment: {B_SERVICE_HOST: 127.0.0.1}}, b-service: {}}`, `B_SERVICE_HOST="127.0.0.1"`},
		{"host can be overridden", `{a-service: {environment: {B_SERVICE_HOST: "${B:-b-service}"}}, b-service: {}}`, `B_SERVICE_HOST=`},
		{"unused host", `{a-service: {environment: {B_SERVICE_HOST: b-service, C_SERVICE_HOST: c}}, b-service: {}}`, "never dials c-service"},
		{"URL overrides host", `{a-service: {environment: {B_SERVICE_HOST: b-service, B_SERVICE_URL: "http://x"}}, b-service: {}}`, "B_SERVICE_URL"},
		{"alias overrides host", `{a-service: {environment: {B_SERVICE_HOST: b-service, SERVICES_B_SERVICE_URL: "http://x"}}, b-service: {}}`, "SERVICES_B_SERVICE_URL"},
		{"port overrides port", `{a-service: {environment: {B_SERVICE_HOST: b-service, B_SERVICE_PORT: "1"}}, b-service: {}}`, "B_SERVICE_PORT"},
		{"env_file", `{a-service: {env_file: x, environment: {B_SERVICE_HOST: b-service}}, b-service: {}}`, "env_file"},
		{"extra_hosts", `{a-service: {extra_hosts: ["b-service:127.0.0.1"], environment: {B_SERVICE_HOST: b-service}}, b-service: {}}`, "extra_hosts"},
		{"network_mode", `{a-service: {network_mode: host, environment: {B_SERVICE_HOST: b-service}}, b-service: {}}`, "network_mode"},
		{"caller missing from the file", `{b-service: {}}`, "a-service is not a compose service"},
		{"target missing from the file", `{a-service: {environment: {B_SERVICE_HOST: b-service}}}`, "dials b-service, which is not a compose service"},
		{"built service without a cmd", `{a-service: {environment: {B_SERVICE_HOST: b-service}}, b-service: {}, renamed: {build: {context: ..}}}`, "renamed is built from this module"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var compose composeFile
			if err := yaml.Unmarshal([]byte("services: "+tt.yml), &compose); err != nil {
				t.Fatalf("parse fixture: %v", err)
			}
			problems := composeProblems(compose, callers)
			if tt.want == "" && len(problems) > 0 {
				t.Errorf("problems = %v, want none", problems)
			}
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems = %v, want one containing %q", problems, tt.want)
			}
		})
	}
}

// composeProblems compares what each caller dials with the Compose file.
func composeProblems(compose composeFile, callers map[string]map[string]bool) []string {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	for _, name := range sortedKeys(callers) {
		used := callers[name]
		svc, ok := compose.Services[name]
		if !ok {
			report("%s is not a compose service; add it, or list cmd/%s in tools", name, name)
			continue
		}
		for setting, value := range map[string]any{
			"env_file": svc.EnvFile, "extends": svc.Extends, "extra_hosts": svc.ExtraHosts,
			"links": svc.Links, "network_mode": svc.NetworkMode, "networks": svc.Networks,
		} {
			if value != nil {
				report("%s uses %s, which this test cannot check", name, setting)
			}
		}
		for _, target := range sortedKeys(used) {
			key := strings.ToUpper(strings.ReplaceAll(target, "-", "_")) + "_HOST"
			if _, ok := compose.Services[target]; !ok {
				report("%s dials %s, which is not a compose service", name, target)
				continue
			}
			if got := svc.Environment[key]; got != target {
				report("%s dials %s but sets %s=%q; want %q", name, target, key, got, target)
			}
		}
		for _, key := range sortedKeys(svc.Environment) {
			if m := hostVar.FindStringSubmatch(key); m != nil {
				if target := strings.ToLower(m[1]) + "-service"; !used[target] {
					report("%s sets %s but never dials %s", name, key, target)
				}
			} else if endpointVar.MatchString(key) {
				report("%s sets %s, which overrides the <TARGET>_SERVICE_HOST this test checks", name, key)
			}
		}
	}
	for _, name := range sortedKeys(compose.Services) {
		build, _ := compose.Services[name].Build.(map[string]any)
		context, _ := build["context"].(string)
		if s, ok := compose.Services[name].Build.(string); ok {
			context = s
		}
		if _, ok := callers[name]; !ok && context != "" && filepath.Clean(context) == ".." {
			report("%s is built from this module but has no cmd/%s", name, name)
		}
	}
	return problems
}

// module is this module's packages, with the compiled type information of all
// their dependencies.
type module struct {
	packages map[string]listedPackage
	fset     *token.FileSet
	importer types.Importer
	// outboundSeen is the files found to use outboundSymbols.
	outboundSeen map[string]bool
}

// loadModule lists every binary under cmd and the packages it links.
func loadModule(t *testing.T) *module {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", "-export", "-json=ImportPath,Name,Dir,Export,Standard,GoFiles,CgoFiles,IgnoredGoFiles,Deps", "./cmd/...")
	cmd.Dir = ".."
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, stderr.String())
	}
	m := &module{packages: map[string]listedPackage{}, fset: token.NewFileSet(), outboundSeen: map[string]bool{}}
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p listedPackage
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("parse go list output: %v", err)
		}
		m.packages[p.ImportPath] = p
	}
	m.importer = importer.ForCompiler(m.fset, "gc", func(path string) (io.ReadCloser, error) {
		p, ok := m.packages[path]
		if !ok || p.Export == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(p.Export)
	})
	return m
}

func (m *module) parse(t *testing.T, name string, src any) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(m.fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return f
}

// inspect type-checks one package and returns the compose names of the services
// it dials, with the constructs it can see that would hide one. It works on
// resolved types rather than source text, so import aliases, line breaks and
// variables do not get around it. It allows a downstream address in one form only,
// cfg.Services.<X>Service.TargetURL(...):
//   - no other use of config.ServicesConfig or config.ServiceEndpoint, in
//     pkg/config too;
//   - that call, and the endpoint of the right service, as the base URL of every
//     client constructor;
//   - internalhttp.New only inside a listed NewClient (see checkWrapping);
//   - raw HTTP clients, dialers and proxies only in outboundFiles;
//   - no service address or endpoint variable spelled out.
//
// This guards against misconfiguration. It is not a security boundary: code
// written to get around it can. Known blind spots, which need a reviewer:
//   - reflection or encoding over *config.Config, and calls made inside
//     third-party packages;
//   - everything in outboundFiles, which exempts whole files: a raw client or a
//     new exported helper there, another constructor in pkg/internalhttp, or
//     tenantresolver.New ignoring its base URL;
//   - the approved form on a zero or hand-built config.Config, a wrong default
//     host or port passed to TargetURL, and changed bindings or defaults in
//     pkg/config, or a TargetURL there that ignores Host;
//   - an endpoint swapped in the gateway's routing map;
//   - stdlib dialers missing from outboundSymbols, such as net/smtp,
//     net/textproto, log/syslog, httptest and syscall;
//   - an environment variable set at run time before the config is loaded, and a
//     main package nested below cmd/<name>;
//   - Compose settings other than those in composeService: an override file,
//     include, entrypoint, another dockerfile, a duplicate hostname, a target's
//     changed PORT, and ENV in a Dockerfile;
//   - a client's base URL changed after construction (an Option or setter in a
//     new file of pkg/internalhttp or tenantresolver), a client package using an
//     internalhttp.Client built for another service or held in a package
//     variable, and go:linkname.
func (m *module) inspect(t *testing.T, path string, files []*ast.File) (map[string]bool, []string) {
	t.Helper()
	info := &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{},
		Uses:  map[*ast.Ident]types.Object{},
		Defs:  map[*ast.Ident]types.Object{},
	}
	conf := types.Config{Importer: m.importer}
	if _, err := conf.Check(path, m.fset, files, info); err != nil {
		t.Fatalf("type-check %s: %v", path, err)
	}

	used := map[string]bool{}
	var problems []string
	inConfig := path == configPath
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("module root: %v", err)
	}

	for _, file := range files {
		name := m.fset.Position(file.Pos()).Filename
		if rel, err := filepath.Rel(root, name); err == nil {
			name = filepath.ToSlash(rel)
		}
		var stack []ast.Node
		parent := func(n int) ast.Node {
			if len(stack) <= n {
				return nil
			}
			return stack[len(stack)-1-n]
		}
		report := func(n ast.Node, format string, args ...any) {
			problems = append(problems, fmt.Sprintf("%s:%d: ", name, m.fset.Position(n.Pos()).Line)+fmt.Sprintf(format, args...))
		}
		checkWrapping(file, info, path, report)
		ast.Inspect(file, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, n)

			if id, ok := n.(*ast.Ident); ok {
				m.checkIdent(id, info, name, parent, report)
			}
			expr, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			tv, ok := info.Types[expr]
			if !ok {
				return true
			}
			if tv.Value != nil && tv.Value.Kind() == constant.String && !inConfig {
				s := constant.StringVal(tv.Value)
				if _, allowed := addressLiterals[s]; serviceAddress.MatchString(s) && !allowed {
					report(n, "%q spells out a service address; use cfg.Services.<X>Service.TargetURL(...)", s)
				}
			}
			switch configType(tv.Type) {
			case "ServicesConfig":
				sel, ok := parent(1).(*ast.SelectorExpr)
				if !(ok && sel.X == expr && !tv.IsType()) && !(inConfig && tv.IsType()) {
					report(n, "config.ServicesConfig may only be used as cfg.Services.<X>Service.TargetURL(...)")
				}
			case "ServiceEndpoint":
				if inConfig {
					sel, ok := parent(1).(*ast.SelectorExpr)
					port := ok && sel.X == expr && sel.Sel.Name == "Port"
					if !tv.IsType() && !port && !inTargetURL(info, stack) {
						report(n, "config.ServiceEndpoint may only be read by TargetURL, or for its port, in pkg/config")
					}
					break
				}
				if endpoint := dialedEndpoint(info, parent(2)); endpoint != "" && ast.Unparen(parent(2).(*ast.CallExpr).Fun).(*ast.SelectorExpr).X == expr {
					used[strings.ToLower(strings.TrimSuffix(endpoint, "Service"))+"-service"] = true
				} else {
					report(n, "config.ServiceEndpoint may only be used as cfg.Services.<X>Service.TargetURL(...)")
				}
			}
			return true
		})
	}
	return used, problems
}

// checkIdent reports the uses of client constructors and outbound packages that
// inspect does not allow.
func (m *module) checkIdent(id *ast.Ident, info *types.Info, file string, parent func(int) ast.Node, report func(ast.Node, string, ...any)) {
	obj := info.Uses[id]
	if obj == nil || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
		return // not a package-level name
	}
	from, full := obj.Pkg().Path(), obj.Pkg().Path()+"."+obj.Name()

	if re := outboundSymbols[from]; re != nil && re.MatchString(obj.Name()) {
		m.outboundSeen[file] = true
		if _, ok := outboundFiles[file]; !ok {
			report(id, "%s makes outbound calls this test cannot follow; use a client package", full)
		}
	}
	endpoint, ok := clientConstructors[full]
	if !ok {
		return
	}
	// The callee is the identifier itself (dot import) or the selector around it.
	var fun ast.Node = id
	call := parent(1)
	if sel, ok := call.(*ast.SelectorExpr); ok && sel.Sel == id {
		fun, call = sel, parent(2)
	}
	c, ok := call.(*ast.CallExpr)
	if !ok || ast.Node(c.Fun) != fun {
		report(id, "%s must be called directly, not passed around", full)
		return
	}
	if len(c.Args) == 0 || dialedEndpoint(info, c.Args[0]) != endpoint {
		report(id, "the base URL of %s must be cfg.Services.%s.TargetURL(...)", full, endpoint)
	}
}

// checkWrapping reports every use of internalhttp.New except one call per listed
// NewClient, made directly in its body with that function's first parameter as
// the URL. The parameter may have no other use, so it cannot be reassigned, have
// its address taken or be captured; comparing objects rather than names rules
// out a shadowing variable.
func checkWrapping(file *ast.File, info *types.Info, path string, report func(ast.Node, string, ...any)) {
	for _, decl := range file.Decls {
		var uses []*ast.Ident
		ast.Inspect(decl, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && isInternalHTTPNew(info.Uses[id]) {
				uses = append(uses, id)
			}
			return true
		})

		fn, ok := decl.(*ast.FuncDecl)
		listed := ok && fn.Recv == nil && fn.Name.Name == "NewClient" && clientConstructors[path+".NewClient"] != ""
		if !listed {
			for _, id := range uses {
				report(id, "internalhttp.New may only be called by the NewClient of a package in clientConstructors")
			}
			continue
		}
		if len(uses) != 1 {
			report(fn, "NewClient must use internalhttp.New exactly once, found %d", len(uses))
			continue
		}

		// Function literals are skipped: one could run any number of times, or never.
		var call *ast.CallExpr
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.CallExpr:
				if callee(n) == uses[0] {
					call = n
				}
			}
			return true
		})
		if call == nil {
			report(uses[0], "NewClient must call internalhttp.New directly, not pass it around")
			continue
		}

		var param types.Object
		if params := fn.Type.Params.List; len(params) > 0 && len(params[0].Names) > 0 {
			param = info.Defs[params[0].Names[0]]
		}
		var arg *ast.Ident
		if len(call.Args) > 1 {
			arg, _ = call.Args[1].(*ast.Ident)
		}
		if param == nil || arg == nil || info.Uses[arg] != param {
			report(call, "NewClient must pass its first parameter to internalhttp.New as the URL")
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id != arg && info.Uses[id] == param {
				report(id, "NewClient may only use %s as the URL of internalhttp.New", id.Name)
			}
			return true
		})
	}
}

// isInternalHTTPNew reports whether obj is the function internalhttp.New.
func isInternalHTTPNew(obj types.Object) bool {
	return obj != nil && obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope() &&
		obj.Pkg().Path()+"."+obj.Name() == internalHTTPNew
}

// callee returns the identifier that names the function c calls, if any.
func callee(c *ast.CallExpr) *ast.Ident {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f
	case *ast.SelectorExpr:
		return f.Sel
	}
	return nil
}

// dialedEndpoint returns the ServicesConfig field X when n is exactly the call
// <services>.X.TargetURL(...), and "" otherwise.
func dialedEndpoint(info *types.Info, n ast.Node) string {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return ""
	}
	method, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || method.Sel.Name != "TargetURL" {
		return ""
	}
	field, ok := method.X.(*ast.SelectorExpr)
	if !ok || configType(info.Types[field].Type) != "ServiceEndpoint" || configType(info.Types[field.X].Type) != "ServicesConfig" {
		return ""
	}
	return field.Sel.Name
}

// inTargetURL reports whether the enclosing declaration is ServiceEndpoint's TargetURL method.
func inTargetURL(info *types.Info, stack []ast.Node) bool {
	for _, n := range stack {
		if f, ok := n.(*ast.FuncDecl); ok {
			return f.Recv != nil && f.Name.Name == "TargetURL" &&
				configType(info.Types[f.Recv.List[0].Type].Type) == "ServiceEndpoint"
		}
	}
	return false
}

// configType names the pkg/config endpoint type t is or points to, "" if neither.
func configType(t types.Type) string {
	if t == nil {
		return ""
	}
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != configPath {
		return ""
	}
	if n := named.Obj().Name(); n == "ServicesConfig" || n == "ServiceEndpoint" {
		return n
	}
	return ""
}

// portProblems compares every published port with the ports that were decided, written as
// [address:]published:target. A port without an address is open on every interface.
func portProblems(compose composeFile, decided map[string][]string) []string {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if compose.Include != nil {
		report("the file uses include, which this test cannot check")
	}
	if compose.Networks != nil {
		report("the file defines networks, which can open ports this test cannot see")
	}
	for _, name := range sortedKeys(decided) {
		if _, ok := compose.Services[name]; !ok {
			report("%s is not in the file", name)
		}
	}
	for _, name := range sortedKeys(compose.Services) {
		svc := compose.Services[name]
		for setting, value := range map[string]any{"extends": svc.Extends, "network_mode": svc.NetworkMode, "networks": svc.Networks} {
			if value != nil {
				report("%s uses %s, which can publish ports this test cannot see", name, setting)
			}
		}
		entries, ok := svc.Ports.([]any)
		if svc.Ports != nil && !ok {
			report("%s has ports that are not a list", name)
		}
		var published []string
		for _, entry := range entries {
			port := publishedPort(entry)
			published = append(published, port)
			if !slices.Contains(decided[name], port) {
				report("%s publishes %s, which was not decided", name, port)
			}
		}
		for _, port := range decided[name] {
			if !slices.Contains(published, port) {
				report("%s does not publish %s", name, port)
			}
		}
	}
	return problems
}

// publishedPort writes a short or long syntax entry as [address:]published:target. Anything it does
// not know stays in the text, so it equals no decided port.
func publishedPort(entry any) string {
	long, ok := entry.(map[string]any)
	if !ok {
		return strings.TrimSuffix(fmt.Sprint(entry), "/tcp")
	}
	for key, value := range long {
		switch key {
		case "target", "published", "host_ip", "name", "app_protocol":
		case "protocol":
			if value != "tcp" {
				return fmt.Sprint(long)
			}
		default:
			return fmt.Sprint(long)
		}
	}
	port := fmt.Sprintf("%v:%v", long["published"], long["target"])
	if ip, ok := long["host_ip"]; ok {
		port = fmt.Sprintf("%v:%s", ip, port)
	}
	return port
}

func readCompose(t *testing.T, path string) composeFile {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	compose, err := parseCompose(raw)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return compose
}

// parseCompose refuses a second YAML document: compose merges it, and the checks would not see it.
func parseCompose(raw []byte) (composeFile, error) {
	var compose composeFile
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&compose); err != nil {
		return composeFile{}, err
	}
	var second any
	if err := decoder.Decode(&second); err != io.EOF {
		return composeFile{}, fmt.Errorf("more than one YAML document (%v)", err)
	}
	return compose, nil
}

// composeFileName matches the names compose loads on its own, and other files that look like them.
var composeFileName = regexp.MustCompile(`(?i)^(docker-)?compose.*\.ya?ml$`)

// otherComposeFiles lists files in dir that compose could load with, or in place of, docker-compose.yml.
func otherComposeFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, entry := range entries {
		if entry.Name() != "docker-compose.yml" && composeFileName.MatchString(entry.Name()) {
			found = append(found, entry.Name())
		}
	}
	return found, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// startOrderProblems lists what in compose would let auth, tenant, the gateway or the Login UI
// start on a half-built setup, or a service start before what it needs can answer.
func startOrderProblems(compose composeFile) []string {
	var problems []string
	needs := func(service string, dependency string, condition string) {
		if got := compose.Services[service].DependsOn[dependency].Condition; got != condition {
			problems = append(problems, fmt.Sprintf("%s waits for %s to be %q, want %q", service, dependency, got, condition))
		}
	}
	needs("bootstrap-service", "zitadel-api", "service_healthy")
	needs("bootstrap-service", "postgres", "service_healthy")
	// Restarted, a failed bootstrap would let its dependants start once a later attempt passed;
	// it retries each step itself instead.
	if restart := compose.Services["bootstrap-service"].Restart; restart != "" && restart != "no" {
		problems = append(problems, fmt.Sprintf("bootstrap-service has restart %q, want none", restart))
	}
	for _, service := range []string{"auth-service", "tenant-service", "zitadel-login"} {
		needs(service, "bootstrap-service", "service_completed_successfully")
	}
	needs("api-gateway", "auth-service", "service_healthy")
	needs("api-gateway", "tenant-service", "service_healthy")

	// The server the postgres image runs its init scripts on listens on the socket only.
	test := fmt.Sprint(compose.Services["postgres"].Healthcheck.Test)
	if !strings.Contains(test, "pg_isready") || !strings.Contains(test, "-h 127.0.0.1") {
		problems = append(problems, fmt.Sprintf("postgres healthcheck %s does not check over TCP (pg_isready -h 127.0.0.1)", test))
	}

	// NATS has no healthcheck. A service that dials it once at startup (pkg/serviceapp) must be
	// restarted if NATS was not up yet; it also waits for a healthy Postgres, which takes longer
	// than NATS to come up. The gateway keeps redialling NATS in the background instead.
	for _, name := range slices.Sorted(maps.Keys(compose.Services)) {
		service := compose.Services[name]
		if service.Environment["NATS_URL"] == "" || name == "api-gateway" {
			continue
		}
		if service.Restart != "on-failure:5" {
			problems = append(problems, fmt.Sprintf("%s dials NATS once but has restart %q, want on-failure:5", name, service.Restart))
		}
		needs(name, "postgres", "service_healthy")
		needs(name, "nats", "service_started")
	}
	return problems
}

func TestComposeStartOrder(t *testing.T) {
	t.Parallel()
	for _, problem := range startOrderProblems(readCompose(t, "docker-compose.yml")) {
		t.Error(problem)
	}
}

// Each start-order rule catches the change it is there for.
func TestComposeStartOrderCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(compose composeFile)
		want   string
	}{
		{"bootstrap starts on a Zitadel that only started", func(c composeFile) {
			c.Services["bootstrap-service"].DependsOn["zitadel-api"] = composeDependency{Condition: "service_started"}
		}, `bootstrap-service waits for zitadel-api to be "service_started"`},
		{"bootstrap starts before Postgres is healthy", func(c composeFile) { delete(c.Services["bootstrap-service"].DependsOn, "postgres") }, "bootstrap-service waits for postgres"},
		{"bootstrap is restarted", func(c composeFile) {
			setService(c, "bootstrap-service", func(s *composeService) { s.Restart = "on-failure:3" })
		}, `bootstrap-service has restart "on-failure:3"`},
		{"auth starts when bootstrap only started", func(c composeFile) {
			c.Services["auth-service"].DependsOn["bootstrap-service"] = composeDependency{Condition: "service_started"}
		}, "auth-service waits for bootstrap-service"},
		{"tenant does not wait for bootstrap", func(c composeFile) { delete(c.Services["tenant-service"].DependsOn, "bootstrap-service") }, "tenant-service waits for bootstrap-service"},
		{"the Login UI does not wait for bootstrap", func(c composeFile) { delete(c.Services["zitadel-login"].DependsOn, "bootstrap-service") }, "zitadel-login waits for bootstrap-service"},
		{"the gateway does not wait for a healthy auth", func(c composeFile) { delete(c.Services["api-gateway"].DependsOn, "auth-service") }, "api-gateway waits for auth-service"},
		{"the gateway does not wait for a healthy tenant", func(c composeFile) { delete(c.Services["api-gateway"].DependsOn, "tenant-service") }, "api-gateway waits for tenant-service"},
		{"the Postgres healthcheck uses the socket", func(c composeFile) {
			setService(c, "postgres", func(s *composeService) { s.Healthcheck.Test = []any{"CMD-SHELL", "pg_isready -U postgres"} })
		}, "postgres healthcheck"},
		{"a NATS user is not restarted", func(c composeFile) { setService(c, "academic-service", func(s *composeService) { s.Restart = "" }) }, `academic-service dials NATS once but has restart ""`},
		{"a NATS user does not wait for Postgres", func(c composeFile) { delete(c.Services["member-service"].DependsOn, "postgres") }, "member-service waits for postgres"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			compose := readCompose(t, "docker-compose.yml")
			tt.change(compose)
			problems := startOrderProblems(compose)
			if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, tt.want) }) {
				t.Errorf("problems = %v, want one with %q", problems, tt.want)
			}
		})
	}
}

func setService(compose composeFile, name string, change func(s *composeService)) {
	service := compose.Services[name]
	change(&service)
	compose.Services[name] = service
}
