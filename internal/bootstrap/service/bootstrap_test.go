package service_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
	"github.com/ratanachh/skool-management/internal/bootstrap/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestDemoDataEnabled(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{"true": true, "": false, "false": false, "TRUE": false, "1": false, "yes": false} {
		if got := service.DemoDataEnabled(value); got != want {
			t.Errorf("DemoDataEnabled(%q) = %v, want %v", value, got, want)
		}
	}
}

// fakeRun records every step Run takes, in order, and fails the step named in failStep.
type fakeRun struct {
	mu          sync.Mutex
	steps       []string
	failStep    string
	tokenErrors int // the first tokenErrors token requests fail
	output      map[string]string
	users       []string
	tenantDemo  *bool
	schoolUsers domain.SeededUsers // the users EnsureDemoSchoolData was given
}

func (f *fakeRun) step(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, name)
	if name == f.failStep {
		return errors.New(name + " broke")
	}
	return nil
}

func (f *fakeRun) Token(context.Context) (string, error) {
	if f.tokenErrors > 0 {
		f.tokenErrors--
		return "", errors.New("zitadel is still starting")
	}
	return "svc-token", f.step("token")
}

func (f *fakeRun) EnsureLoginClientRole(context.Context, string, string) error {
	return f.step("login client role")
}
func (f *fakeRun) EnsureLoginClientPAT(context.Context, string, string, string) error {
	return f.step("login client PAT")
}
func (f *fakeRun) EnsureLoginV2Feature(context.Context, string, string) error {
	return f.step("login v2")
}
func (f *fakeRun) EnsureLoginPolicyLockdown(context.Context, string, string) error {
	return f.step("login policy")
}
func (f *fakeRun) EnsurePasswordChangeNotificationDisabled(context.Context, string) error {
	return f.step("password change email")
}
func (f *fakeRun) EnsureProject(context.Context, string, string) (string, error) {
	return "proj-1", f.step("project")
}
func (f *fakeRun) EnsureApplication(context.Context, string, string, string, string) (string, error) {
	return "client-1", f.step("application")
}
func (f *fakeRun) EnsureProjectRoleAssertion(context.Context, string, string) error {
	return f.step("project role assertion")
}
func (f *fakeRun) EnsureAccessTokenRoleAssertion(context.Context, string, string, string) error {
	return f.step("access token role assertion")
}
func (f *fakeRun) EnsureProjectRole(context.Context, string, string, string) error {
	return f.step("role")
}
func (f *fakeRun) Users(string, string) domain.UserEnsurer { return f }
func (f *fakeRun) EnsureSeedUsers(context.Context, domain.UserEnsurer) (domain.SeededUsers, error) {
	seeded := domain.SeededUsers{}
	seeded.Add("tenant-1", "Teacher@School.test", "user-teacher")
	return seeded, f.step("seed users")
}
func (f *fakeRun) EnsureDemoSchoolData(_ context.Context, _ string, _ string, users domain.SeededUsers) error {
	f.mu.Lock()
	f.schoolUsers = users
	f.mu.Unlock()
	return f.step("demo school data")
}
func (f *fakeRun) EnsureTenantDatabase(_ context.Context, _ string, demoData bool) error {
	f.tenantDemo = &demoData
	return f.step("tenant database")
}
func (f *fakeRun) EnsureUser(_ context.Context, username string, _ string, _ string, _ string, _ string, _ string, _ map[string]any) (string, error) {
	f.users = append(f.users, username)
	return "user-1", f.step("user")
}

func (f *fakeRun) deps() service.Deps {
	return service.Deps{
		Tokens:        f,
		ServiceUserID: func() (string, error) { return "sa-1", nil },
		Zitadel:       f,
		Seeds:         f,
		WriteOutput: func(_ string, values map[string]string) error {
			f.output = values
			return f.step("output")
		},
		Wait: func(time.Duration) <-chan time.Time {
			ch := make(chan time.Time, 1)
			ch <- time.Time{}
			return ch
		},
	}
}

func env(values map[string]string) func(key string) string {
	return func(key string) string { return values[key] }
}

func baseConfig() service.Config {
	return service.Config{TenantDBURL: "postgres://tenant", Getenv: env(nil)}
}

func TestRun(t *testing.T) {
	t.Parallel()
	zitadelSteps := []string{"token", "login client role", "login client PAT", "login v2", "login policy",
		"password change email", "project", "application", "project role assertion", "access token role assertion"}
	for range rbac.Roles() {
		zitadelSteps = append(zitadelSteps, "role")
	}
	admin := map[string]string{"INITIAL_ADMIN_USERNAME": "root", "INITIAL_ADMIN_EMAIL": "root@x.io", "INITIAL_ADMIN_PASSWORD": "S3cret!pass"}

	tests := []struct {
		name      string
		config    func(cfg *service.Config)
		failStep  string
		wantSteps []string
		wantErr   string
	}{
		{
			name:      "a real deployment sets up Zitadel and the tenant database, without demo data",
			wantSteps: append(slices.Clone(zitadelSteps), "tenant database", "output"),
		},
		{
			name:      "the initial admin is created after the roles",
			config:    func(cfg *service.Config) { cfg.Getenv = env(admin) },
			wantSteps: append(slices.Clone(zitadelSteps), "user", "tenant database", "output"),
		},
		{
			name:      "demo data seeds the demo users and schools",
			config:    func(cfg *service.Config) { cfg.SeedDemoData = "true" },
			wantSteps: append(slices.Clone(zitadelSteps), "seed users", "demo school data", "tenant database", "output"),
		},
		{
			name:      "no tenant database URL skips the database",
			config:    func(cfg *service.Config) { cfg.TenantDBURL = "" },
			wantSteps: append(slices.Clone(zitadelSteps), "output"),
		},
		{
			name:      "demo data in production is refused before anything is seeded",
			config:    func(cfg *service.Config) { cfg.SeedDemoData, cfg.AppEnv = "true", "production" },
			wantSteps: zitadelSteps,
			wantErr:   "refusing SEED_DEMO_DATA=true in production",
		},
		{
			name:      "an incomplete initial admin stops the run",
			config:    func(cfg *service.Config) { cfg.Getenv = env(map[string]string{"INITIAL_ADMIN_USERNAME": "root"}) },
			wantSteps: zitadelSteps,
			wantErr:   "INITIAL_ADMIN_USERNAME, INITIAL_ADMIN_EMAIL and INITIAL_ADMIN_PASSWORD must be set together",
		},
		{
			name:      "a failed Zitadel step stops the run",
			failStep:  "project",
			wantSteps: zitadelSteps[:7],
			wantErr:   `step "ensure the project" failed: project broke`,
		},
		{
			name:      "a failed demo user stops the run",
			config:    func(cfg *service.Config) { cfg.SeedDemoData = "true" },
			failStep:  "seed users",
			wantSteps: append(slices.Clone(zitadelSteps), "seed users"),
			wantErr:   "failed to ensure the demo users: seed users broke",
		},
		{
			name:      "a failed demo school stops the run",
			config:    func(cfg *service.Config) { cfg.SeedDemoData = "true" },
			failStep:  "demo school data",
			wantSteps: append(slices.Clone(zitadelSteps), "seed users", "demo school data"),
			wantErr:   `step "ensure the demo school data" failed: demo school data broke`,
		},
		{
			name:      "a failed tenant database stops the run before the output is written",
			failStep:  "tenant database",
			wantSteps: append(slices.Clone(zitadelSteps), "tenant database"),
			wantErr:   `step "prepare the tenant database" failed: tenant database broke`,
		},
		{
			name:      "a failed initial admin stops the run",
			config:    func(cfg *service.Config) { cfg.Getenv = env(admin) },
			failStep:  "user",
			wantSteps: append(slices.Clone(zitadelSteps), "user"),
			wantErr:   `step "ensure user root" failed: user broke`,
		},
		{
			name:      "a failed login policy lockdown stops the run",
			failStep:  "login policy",
			wantSteps: zitadelSteps[:5],
			wantErr:   `step "lock down the login policy" failed: login policy broke`,
		},
		{
			name:      "a failed output file fails the run",
			failStep:  "output",
			wantSteps: append(slices.Clone(zitadelSteps), "tenant database", "output"),
			wantErr:   "failed to write output file: output broke",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			if tt.config != nil {
				tt.config(&cfg)
			}
			f := &fakeRun{failStep: tt.failStep}

			err := service.Run(context.Background(), cfg, f.deps())

			if tt.wantErr == "" && err != nil {
				t.Fatalf("Run: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if !slices.Equal(f.steps, tt.wantSteps) {
				t.Errorf("steps = %v\nwant    %v", f.steps, tt.wantSteps)
			}
		})
	}
}

// The demo school's records are seeded with the user IDs of the demo logins just ensured, so its
// staff can be linked to them.
func TestRun_PassesTheSeededUsersToTheDemoSchool(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.SeedDemoData = "true"
	f := &fakeRun{}
	if err := service.Run(context.Background(), cfg, f.deps()); err != nil {
		t.Fatal(err)
	}
	if got := f.schoolUsers.ForTenant("tenant-1")["teacher@school.test"]; got != "user-teacher" {
		t.Errorf("demo school data got %v, want teacher@school.test linked to user-teacher", f.schoolUsers)
	}
}

func TestRun_WritesTheProjectAndClientIDs(t *testing.T) {
	t.Parallel()
	f := &fakeRun{}
	cfg := baseConfig()
	cfg.SeedDemoData = "true"
	if err := service.Run(context.Background(), cfg, f.deps()); err != nil {
		t.Fatal(err)
	}
	if f.output["ZITADEL_PROJECT_ID"] != "proj-1" || f.output["ZITADEL_CLIENT_ID"] != "client-1" {
		t.Errorf("output = %v", f.output)
	}
	if f.tenantDemo == nil || !*f.tenantDemo {
		t.Errorf("the tenant database wasn't told to seed the demo school")
	}
}

func TestRun_TokenRetries(t *testing.T) {
	t.Parallel()
	t.Run("waits for Zitadel to start", func(t *testing.T) {
		t.Parallel()
		f := &fakeRun{tokenErrors: 3}
		if err := service.Run(context.Background(), baseConfig(), f.deps()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("gives up after 15 attempts", func(t *testing.T) {
		t.Parallel()
		f := &fakeRun{tokenErrors: 15}
		err := service.Run(context.Background(), baseConfig(), f.deps())
		if err == nil || !strings.Contains(err.Error(), `step "authenticate the service user" failed after 15 attempts: zitadel is still starting`) {
			t.Fatalf("err = %v", err)
		}
		if len(f.steps) != 0 {
			t.Errorf("steps after a failed login: %v", f.steps)
		}
	})
	t.Run("stops when the context ends", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		f := &fakeRun{tokenErrors: 1}
		deps := f.deps()
		deps.Wait = func(time.Duration) <-chan time.Time { return nil }
		if err := service.Run(ctx, baseConfig(), deps); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	})
}

// fakeZitadel is a Zitadel with state, serving every call Run makes, so a run against it can be
// failed at any call and the state it leaves checked. Object IDs are fixed (proj-1, app-1, user-1,
// ...), so a call is named by its method and path.
type fakeZitadel struct {
	mu      sync.Mutex
	members map[string][]string // user ID to instance roles
	pats    map[string]string   // PAT ID to token, of the service account
	nextID  map[string]int      // by kind of object

	loginPolicy        map[string]any
	loginPolicyPuts    int
	passwordChangeMail bool
	loginV2BaseURI     string

	projects     map[string]string // name to ID
	roleAsserted bool
	apps         map[string]string // name to client ID
	roles        map[string]bool

	users    map[string]string            // username to ID
	metadata map[string]map[string]string // user ID to metadata
	grants   map[string][]string          // user ID to role keys on proj-1

	calls  map[string]int // by "METHOD path"
	faults map[string][]fault
	hidden map[string]int // search path to how many more searches miss the newest object
}

// fault is what one call meets instead of an ordinary answer.
type fault struct {
	refused bool   // no answer at all: connection refused
	status  int    // the answer's status, with body; the call is not applied
	body    string //
	lost    bool   // the call is applied, then answered 503: the reply was lost
	hide    bool   // with lost: the next two searches do not list what it made yet
}

var (
	refused = fault{refused: true}
	down    = fault{status: http.StatusServiceUnavailable, body: `{"code":14,"message":"upstream connect error"}`}
	lost    = fault{lost: true}
)

func newFakeZitadel() *fakeZitadel {
	return &fakeZitadel{
		members:            map[string][]string{},
		pats:               map[string]string{},
		loginPolicy:        map[string]any{"allowRegister": true, "hidePasswordReset": false, "allowUsernamePassword": true},
		passwordChangeMail: true,
		projects:           map[string]string{},
		apps:               map[string]string{},
		roles:              map[string]bool{},
		users:              map[string]string{},
		metadata:           map[string]map[string]string{},
		grants:             map[string][]string{},
		nextID:             map[string]int{},
		calls:              map[string]int{},
		faults:             map[string][]fault{},
		hidden:             map[string]int{},
	}
}

// send is the fake's SendFunc. Faults for a call are used up in order, one per call.
func (f *fakeZitadel) send(_ context.Context, method string, rawURL string, token string, body []byte) (int, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0, nil, err
	}
	key := method + " " + u.Path
	f.calls[key]++
	if queue := f.faults[key]; len(queue) > 0 {
		next := queue[0]
		f.faults[key] = queue[1:]
		switch {
		case next.refused:
			return 0, nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
		case next.lost:
			f.serve(method, u.Path, token, body)
			if next.hide {
				f.hideNewest(u.Path)
			}
			return http.StatusServiceUnavailable, []byte(`{"code":14,"message":"no healthy upstream"}`), nil
		default:
			return next.status, []byte(next.body), nil
		}
	}
	status, out := f.serve(method, u.Path, token, body)
	return status, out, nil
}

// hideNewest makes the next two searches that would list what path just created miss it: the one
// before the create is tried again, and the one after that create meets a conflict.
func (f *fakeZitadel) hideNewest(path string) {
	switch {
	case path == "/management/v1/projects":
		f.hidden["/management/v1/projects/_search"] += 2
	case strings.HasSuffix(path, "/apps/oidc"):
		f.hidden["/management/v1/projects/proj-1/apps/_search"] += 2
	case path == "/v2/users/human":
		f.hidden["/v2/users"] += 2
	case strings.HasSuffix(path, "/grants"):
		f.hidden["/management/v1/users/grants/_search"] += 2
	}
}

func (f *fakeZitadel) misses(searchPath string) bool {
	if f.hidden[searchPath] > 0 {
		f.hidden[searchPath]--
		return true
	}
	return false
}

func (f *fakeZitadel) id(prefix string) string {
	f.nextID[prefix]++
	return fmt.Sprintf("%s-%d", prefix, f.nextID[prefix])
}

func reply(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

var conflict = []byte(`{"code":6,"message":"already exists (V3-DKcYh)"}`)

// serve answers one call the way Zitadel v4 does, for the calls Run makes.
func (f *fakeZitadel) serve(method string, path string, token string, body []byte) (int, []byte) {
	var in map[string]any
	_ = json.Unmarshal(body, &in)
	if token != "svc-token" && path != "/auth/v1/users/me" {
		return http.StatusUnauthorized, []byte(`{"code":16}`)
	}
	switch {
	case method == http.MethodPost && path == "/admin/v1/members":
		user, _ := in["userId"].(string)
		if _, ok := f.members[user]; ok {
			return http.StatusConflict, conflict
		}
		f.members[user] = []string{"IAM_LOGIN_CLIENT"}
		return http.StatusOK, []byte(`{}`)
	case method == http.MethodPut && path == "/admin/v1/members/sa-1":
		f.members["sa-1"] = []string{"IAM_OWNER", "IAM_LOGIN_CLIENT"}
		return http.StatusOK, []byte(`{}`)

	case method == http.MethodGet && path == "/auth/v1/users/me":
		for _, pat := range f.pats {
			if token == pat {
				return http.StatusOK, []byte(`{"user":{"id":"sa-1"}}`)
			}
		}
		return http.StatusUnauthorized, []byte(`{"code":16,"message":"Errors.Token.Invalid"}`)
	case method == http.MethodPost && path == "/management/v1/users/sa-1/pats/_search":
		result := []map[string]any{}
		for id := range f.pats {
			result = append(result, map[string]any{"id": id, "expirationDate": "2099-01-01T00:00:00Z"})
		}
		return http.StatusOK, reply(map[string]any{"result": result})
	case method == http.MethodDelete && strings.HasPrefix(path, "/management/v1/users/sa-1/pats/"):
		id := strings.TrimPrefix(path, "/management/v1/users/sa-1/pats/")
		if _, ok := f.pats[id]; !ok {
			return http.StatusNotFound, []byte(`{"code":5}`)
		}
		delete(f.pats, id)
		return http.StatusOK, []byte(`{}`)
	case method == http.MethodPost && path == "/v2/users/sa-1/pats":
		id := f.id("pat")
		f.pats[id] = "token-of-" + id
		return http.StatusOK, reply(map[string]any{"tokenId": id, "token": f.pats[id]})

	case method == http.MethodPut && path == "/v2/features/instance":
		loginV2, _ := in["loginV2"].(map[string]any)
		f.loginV2BaseURI, _ = loginV2["baseUri"].(string)
		return http.StatusOK, []byte(`{}`)
	case method == http.MethodGet && path == "/admin/v1/policies/login":
		return http.StatusOK, reply(map[string]any{"policy": f.loginPolicy})
	case method == http.MethodPut && path == "/admin/v1/policies/login":
		f.loginPolicy = in
		f.loginPolicyPuts++
		return http.StatusOK, []byte(`{}`)
	case method == http.MethodGet && path == "/admin/v1/policies/notification":
		return http.StatusOK, reply(map[string]any{"policy": map[string]any{"passwordChange": f.passwordChangeMail}})
	case method == http.MethodPut && path == "/admin/v1/policies/notification":
		f.passwordChangeMail, _ = in["passwordChange"].(bool)
		return http.StatusOK, []byte(`{}`)

	case method == http.MethodPost && path == "/management/v1/projects/_search":
		result := []map[string]any{}
		if id, ok := f.projects["skool-management"]; ok && !f.misses(path) {
			result = append(result, map[string]any{"id": id})
		}
		return http.StatusOK, reply(map[string]any{"result": result})
	case method == http.MethodPost && path == "/management/v1/projects":
		name, _ := in["name"].(string)
		if _, ok := f.projects[name]; ok {
			return http.StatusConflict, conflict
		}
		f.projects[name] = "proj-1"
		f.roleAsserted, _ = in["projectRoleAssertion"].(bool)
		return http.StatusOK, reply(map[string]any{"id": "proj-1"})
	case method == http.MethodGet && path == "/management/v1/projects/proj-1":
		return http.StatusOK, reply(map[string]any{"project": map[string]any{"name": "skool-management", "projectRoleAssertion": f.roleAsserted}})
	case method == http.MethodPut && path == "/management/v1/projects/proj-1":
		f.roleAsserted, _ = in["projectRoleAssertion"].(bool)
		return http.StatusOK, []byte(`{}`)
	case method == http.MethodPost && path == "/management/v1/projects/proj-1/apps/_search":
		result := []map[string]any{}
		if clientID, ok := f.apps["skool-backend"]; ok && !f.misses(path) {
			result = append(result, map[string]any{"id": "app-1", "name": "skool-backend",
				"oidcConfig": map[string]any{"clientId": clientID, "accessTokenRoleAssertion": true}})
		}
		return http.StatusOK, reply(map[string]any{"result": result})
	case method == http.MethodPost && path == "/management/v1/projects/proj-1/apps/oidc":
		name, _ := in["name"].(string)
		if _, ok := f.apps[name]; ok {
			return http.StatusConflict, conflict
		}
		f.apps[name] = "client-1"
		return http.StatusOK, reply(map[string]any{"appId": "app-1", "clientId": "client-1"})
	case method == http.MethodPost && path == "/management/v1/projects/proj-1/roles":
		key, _ := in["roleKey"].(string)
		if f.roles[key] {
			return http.StatusConflict, conflict
		}
		f.roles[key] = true
		return http.StatusOK, []byte(`{}`)

	case method == http.MethodPost && path == "/v2/users":
		var search struct {
			Queries []struct {
				UserNameQuery struct {
					UserName string `json:"userName"`
				} `json:"userNameQuery"`
			} `json:"queries"`
		}
		_ = json.Unmarshal(body, &search)
		result := []map[string]any{}
		if len(search.Queries) == 1 {
			if id, ok := f.users[search.Queries[0].UserNameQuery.UserName]; ok && !f.misses(path) {
				result = append(result, map[string]any{"userId": id})
			}
		}
		return http.StatusOK, reply(map[string]any{"result": result})
	case method == http.MethodPost && path == "/v2/users/human":
		username, _ := in["username"].(string)
		if _, ok := f.users[username]; ok {
			return http.StatusConflict, conflict
		}
		id := f.id("user")
		f.users[username] = id
		return http.StatusOK, reply(map[string]any{"userId": id})
	case method == http.MethodPost && strings.HasSuffix(path, "/metadata"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/v2/users/"), "/metadata")
		var set struct {
			Metadata []struct{ Key, Value string } `json:"metadata"`
		}
		_ = json.Unmarshal(body, &set)
		if f.metadata[id] == nil {
			f.metadata[id] = map[string]string{}
		}
		for _, entry := range set.Metadata {
			value, _ := base64.StdEncoding.DecodeString(entry.Value)
			f.metadata[id][entry.Key] = string(value)
		}
		return http.StatusOK, []byte(`{}`)
	case method == http.MethodPost && path == "/management/v1/users/grants/_search":
		var search struct {
			Queries []struct {
				UserIDQuery *struct {
					UserID string `json:"userId"`
				} `json:"userIdQuery"`
			} `json:"queries"`
		}
		_ = json.Unmarshal(body, &search)
		result := []map[string]any{}
		for _, q := range search.Queries {
			if q.UserIDQuery == nil {
				continue
			}
			if roles, ok := f.grants[q.UserIDQuery.UserID]; ok && !f.misses(path) {
				result = append(result, map[string]any{"id": "grant-" + q.UserIDQuery.UserID, "roleKeys": roles})
			}
		}
		return http.StatusOK, reply(map[string]any{"result": result})
	case method == http.MethodPost && strings.HasSuffix(path, "/grants"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/management/v1/users/"), "/grants")
		if _, ok := f.grants[id]; ok {
			return http.StatusConflict, conflict
		}
		var grant struct {
			RoleKeys []string `json:"roleKeys"`
		}
		_ = json.Unmarshal(body, &grant)
		f.grants[id] = grant.RoleKeys
		return http.StatusOK, []byte(`{}`)
	}
	return http.StatusNotFound, []byte(`{"code":5,"message":"no such call in the fake"}`)
}

// zitadelRun is a run of the real Run and ZitadelAdmin against a fakeZitadel, with an initial
// admin, so it makes every Zitadel call Run can make.
type zitadelRun struct {
	zitadel  *fakeZitadel
	patPath  string
	waits    []time.Duration
	output   map[string]string
	seeds    service.Seeds // nil: noSeeds
	tenantDB string
}

func newZitadelRun(t *testing.T) *zitadelRun {
	t.Helper()
	return &zitadelRun{zitadel: newFakeZitadel(), patPath: filepath.Join(t.TempDir(), "login-client.pat")}
}

func (r *zitadelRun) run(ctx context.Context) error {
	return r.runWithWait(ctx, func(d time.Duration) <-chan time.Time {
		r.waits = append(r.waits, d)
		ch := make(chan time.Time, 1)
		ch <- time.Time{}
		return ch
	})
}

func (r *zitadelRun) runWithWait(ctx context.Context, wait func(d time.Duration) <-chan time.Time) error {
	seeds := r.seeds
	if seeds == nil {
		seeds = noSeeds{}
	}
	cfg := service.Config{
		TenantDBURL:        r.tenantDB,
		LoginPATPath:       r.patPath,
		LoginBaseURI:       "http://login/ui/v2/login",
		DefaultRedirectURI: "http://console",
		AppRedirectURI:     "http://auth/callback",
		Getenv:             env(map[string]string{"INITIAL_ADMIN_USERNAME": "root", "INITIAL_ADMIN_EMAIL": "root@x.io", "INITIAL_ADMIN_PASSWORD": "S3cret!pass"}),
	}
	deps := service.Deps{
		Tokens:        tokenFunc(func(context.Context) (string, error) { return "svc-token", nil }),
		ServiceUserID: func() (string, error) { return "sa-1", nil },
		Zitadel:       infrastructure.NewZitadelAdmin("http://zitadel", r.zitadel.send),
		Seeds:         seeds,
		WriteOutput: func(_ string, values map[string]string) error {
			r.output = values
			return nil
		},
		Wait: wait,
	}
	return service.Run(ctx, cfg, deps)
}

type tokenFunc func(ctx context.Context) (string, error)

func (f tokenFunc) Token(ctx context.Context) (string, error) { return f(ctx) }

type noSeeds struct{}

func (noSeeds) EnsureSeedUsers(context.Context, domain.UserEnsurer) (domain.SeededUsers, error) {
	return domain.SeededUsers{}, nil
}
func (noSeeds) EnsureDemoSchoolData(context.Context, string, string, domain.SeededUsers) error {
	return nil
}
func (noSeeds) EnsureTenantDatabase(context.Context, string, bool) error { return nil }

// checkComplete fails t unless the fake holds exactly one finished setup: the service account a
// login client, one PAT, the one in the file, the login policy locked down, one project with its
// app and every role, and the initial admin once, with metadata and one grant.
func (r *zitadelRun) checkComplete(t *testing.T) {
	t.Helper()
	f := r.zitadel
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.members["sa-1"], "IAM_LOGIN_CLIENT") {
		t.Errorf("service account roles = %v, want IAM_LOGIN_CLIENT", f.members["sa-1"])
	}
	stored, err := os.ReadFile(r.patPath)
	if err != nil {
		t.Fatalf("PAT file: %v", err)
	}
	if len(f.pats) != 1 || !slices.Contains(slices.Collect(maps.Values(f.pats)), string(stored)) {
		t.Errorf("%d PATs, file holds a PAT Zitadel knows: %v; want exactly one, the stored one",
			len(f.pats), slices.Contains(slices.Collect(maps.Values(f.pats)), string(stored)))
	}
	if f.loginV2BaseURI != "http://login/ui/v2/login" {
		t.Errorf("loginV2 baseUri = %q", f.loginV2BaseURI)
	}
	if f.loginPolicy["allowRegister"] != false || f.loginPolicy["hidePasswordReset"] != true || f.loginPolicy["defaultRedirectUri"] != "http://console" {
		t.Errorf("login policy not locked down: %v", f.loginPolicy)
	}
	if f.passwordChangeMail {
		t.Error("password-change email still on")
	}
	if len(f.projects) != 1 || len(f.apps) != 1 || !f.roleAsserted {
		t.Errorf("projects %v, apps %v, role assertion %v; want one each, asserted", f.projects, f.apps, f.roleAsserted)
	}
	for _, role := range rbac.Roles() {
		if !f.roles[string(role)] {
			t.Errorf("role %s missing", role)
		}
	}
	if len(f.users) != 1 || f.users["root"] == "" {
		t.Fatalf("users = %v, want root once", f.users)
	}
	id := f.users["root"]
	if got := f.metadata[id]; got["tenant_id"] != rbac.PlatformTenantID || got["role"] != string(rbac.RoleSuperAdmin) || got["tenant_subdomain"] != "admin" {
		t.Errorf("admin metadata = %v", got)
	}
	if got := f.grants[id]; !slices.Equal(got, []string{string(rbac.RoleSuperAdmin)}) || len(f.grants) != 1 {
		t.Errorf("grants = %v, want the admin's SUPER_ADMIN only", f.grants)
	}
	if r.output["ZITADEL_PROJECT_ID"] != "proj-1" || r.output["ZITADEL_CLIENT_ID"] != "client-1" {
		t.Errorf("output = %v", r.output)
	}
}

// everyZitadelCall is every call a first run against an empty Zitadel makes, after the token.
var everyZitadelCall = []string{
	"POST /admin/v1/members",
	"POST /management/v1/users/sa-1/pats/_search",
	"POST /v2/users/sa-1/pats",
	"PUT /v2/features/instance",
	"GET /admin/v1/policies/login",
	"PUT /admin/v1/policies/login",
	"GET /admin/v1/policies/notification",
	"PUT /admin/v1/policies/notification",
	"POST /management/v1/projects/_search",
	"POST /management/v1/projects",
	"POST /management/v1/projects/proj-1/apps/_search",
	"POST /management/v1/projects/proj-1/apps/oidc",
	"GET /management/v1/projects/proj-1",
	"POST /management/v1/projects/proj-1/roles",
	"POST /v2/users",
	"POST /v2/users/human",
	"POST /v2/users/user-1/metadata",
	"POST /management/v1/users/grants/_search",
	"POST /management/v1/users/user-1/grants",
}

func TestRun_MakesEveryZitadelCallListed(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.checkComplete(t)
	made := slices.Sorted(maps.Keys(r.zitadel.calls))
	if want := slices.Sorted(slices.Values(everyZitadelCall)); !slices.Equal(made, want) {
		t.Errorf("calls made = %v\nlisted       %v", made, want)
	}
}

// Every call survives Zitadel refusing the connection and then answering 503, and the run ends
// with the same setup as one that met no failure.
func TestRun_RetriesEveryZitadelCallThatFailsForNow(t *testing.T) {
	t.Parallel()
	for _, call := range everyZitadelCall {
		t.Run(call, func(t *testing.T) {
			t.Parallel()
			r := newZitadelRun(t)
			r.zitadel.faults[call] = []fault{refused, down}
			if err := r.run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			r.checkComplete(t)
			if len(r.waits) != 2 {
				t.Errorf("waited %d times, want 2", len(r.waits))
			}
		})
	}
}

// A write Zitadel applied but whose answer was lost (503) converges when it is tried again: one
// project, one application, one role set, one user with one grant, one PAT, and that one stored.
// With hide, the next searches do not list the new object yet either, so the create is tried again
// and meets a conflict while the object is still not listed.
func TestRun_ConvergesWhenTheAnswerToAWriteIsLost(t *testing.T) {
	t.Parallel()
	writes := []string{
		"POST /admin/v1/members",
		"POST /v2/users/sa-1/pats",
		"PUT /v2/features/instance",
		"PUT /admin/v1/policies/login",
		"PUT /admin/v1/policies/notification",
		"POST /management/v1/projects",
		"POST /management/v1/projects/proj-1/apps/oidc",
		"POST /management/v1/projects/proj-1/roles",
		"POST /v2/users/human",
		"POST /v2/users/user-1/metadata",
		"POST /management/v1/users/user-1/grants",
	}
	for _, call := range writes {
		for _, hide := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s hidden from the next search %v", call, hide), func(t *testing.T) {
				t.Parallel()
				r := newZitadelRun(t)
				// Lost three times in a row: each lost PAT must be removed before the next is issued.
				r.zitadel.faults[call] = []fault{lost, lost, lost}
				if hide {
					// Lost once, then not listed: the next create meets a conflict with nothing found.
					r.zitadel.faults[call] = []fault{{lost: true, hide: true}}
				}
				if err := r.run(context.Background()); err != nil {
					t.Fatalf("Run: %v", err)
				}
				r.checkComplete(t)
			})
		}
	}
}

// A PAT whose answer was lost on every attempt leaves at most one PAT nobody uses.
func TestRun_LeavesAtMostOneUnusedPATWhenEveryAttemptIsLost(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	faults := make([]fault, 15)
	for i := range faults {
		faults[i] = lost
	}
	r.zitadel.faults["POST /v2/users/sa-1/pats"] = faults
	err := r.run(context.Background())
	if err == nil || !strings.Contains(err.Error(), `step "ensure the login-client PAT" failed after 15 attempts`) {
		t.Fatalf("err = %v", err)
	}
	if n := len(r.zitadel.pats); n != 1 {
		t.Errorf("%d PATs left, want 1", n)
	}
	if _, err := os.Stat(r.patPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a PAT file was written: %v", err)
	}
	// The rerun removes it and stores the one it issues.
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.checkComplete(t)
}

// Statuses that are answers, not outages, end the step at once; "already exists" is read from the
// status alone. The step is named in the error.
func TestRun_DoesNotRetryAnswers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		call    string
		fault   fault
		wantErr string
	}{
		{"400", "PUT /v2/features/instance", fault{status: 400, body: `{"code":3}`}, `step "enable the loginV2 feature" failed: zitadel PUT /v2/features/instance failed (status 400)`},
		{"401", "GET /admin/v1/policies/login", fault{status: 401, body: `{"code":16}`}, `step "lock down the login policy" failed: failed to read login policy: zitadel GET /admin/v1/policies/login failed (status 401)`},
		{"403", "POST /management/v1/projects/proj-1/roles", fault{status: 403, body: `{"code":7}`}, `step "ensure role SUPER_ADMIN" failed: zitadel POST /management/v1/projects/proj-1/roles failed (status 403)`},
		{"409 where nothing is created", "PUT /admin/v1/policies/login", fault{status: 409, body: `{"code":6}`}, `step "lock down the login policy" failed: failed to update login policy: zitadel PUT /admin/v1/policies/login failed (status 409)`},
		{"a 400 that says already exists is not taken for one", "POST /management/v1/projects/proj-1/roles", fault{status: 400, body: `{"message":"Role already exists (409)"}`}, `step "ensure role SUPER_ADMIN" failed: zitadel POST /management/v1/projects/proj-1/roles failed (status 400)`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newZitadelRun(t)
			r.zitadel.faults[tt.call] = []fault{tt.fault}
			err := r.run(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v\nwant %s", err, tt.wantErr)
			}
			if n := r.zitadel.calls[tt.call]; n != 1 {
				t.Errorf("%s was called %d times, want 1", tt.call, n)
			}
			if len(r.waits) != 0 || r.output != nil {
				t.Errorf("waits %v, output %v; want none", r.waits, r.output)
			}
		})
	}
}

// A 503 whose body mentions 409 is an outage, not "already exists": the role is created on the
// next attempt rather than taken as there.
func TestRun_RetriesA503ThatMentions409(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	r.zitadel.faults["POST /management/v1/projects/proj-1/roles"] = []fault{{status: 503, body: `{"message":"409 Conflict upstream, already exists"}`}}
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.checkComplete(t)
}

// The login-policy lockdown is never skipped: when it keeps failing the run fails, before anything
// after it is set up and before the output that tells the services to start is written.
func TestRun_FailsWhenTheLoginPolicyLockdownKeepsFailing(t *testing.T) {
	t.Parallel()
	for _, call := range []string{"GET /admin/v1/policies/login", "PUT /admin/v1/policies/login"} {
		t.Run(call, func(t *testing.T) {
			t.Parallel()
			r := newZitadelRun(t)
			faults := make([]fault, 15)
			for i := range faults {
				faults[i] = down
			}
			r.zitadel.faults[call] = faults
			err := r.run(context.Background())
			if err == nil || !strings.Contains(err.Error(), `step "lock down the login policy" failed after 15 attempts`) {
				t.Fatalf("err = %v", err)
			}
			if r.output != nil || len(r.zitadel.projects) != 0 {
				t.Errorf("went on after the lockdown failed: output %v, projects %v", r.output, r.zitadel.projects)
			}
		})
	}
}

// A run that failed at any call, for good, is completed by the next run, which duplicates nothing.
func TestRun_RerunAfterAFailureAtAnyCallCompletes(t *testing.T) {
	t.Parallel()
	for _, call := range everyZitadelCall {
		t.Run(call, func(t *testing.T) {
			t.Parallel()
			r := newZitadelRun(t)
			r.zitadel.faults[call] = []fault{{status: http.StatusForbidden, body: `{"code":7}`}}
			if err := r.run(context.Background()); err == nil {
				t.Fatal("the first run passed")
			}
			if err := r.run(context.Background()); err != nil {
				t.Fatalf("rerun: %v", err)
			}
			r.checkComplete(t)
		})
	}
}

// Running again on a finished setup changes nothing: no new PAT (the stored one, even if changed
// since, is kept while it works), no new user, no login policy update.
func TestRun_RerunOnAFinishedSetupChangesNothing(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The operator replaces the PAT with another working one.
	r.zitadel.mu.Lock()
	r.zitadel.pats = map[string]string{"rotated": "rotated-token"}
	r.zitadel.mu.Unlock()
	if err := os.WriteFile(r.patPath, []byte("rotated-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.checkComplete(t)
	if got, _ := os.ReadFile(r.patPath); string(got) != "rotated-token" {
		t.Errorf("PAT file = %q, the changed PAT was overwritten", got)
	}
	f := r.zitadel
	if f.calls["POST /v2/users/sa-1/pats"] != 1 || f.calls["POST /v2/users/human"] != 1 || f.loginPolicyPuts != 1 || f.calls["POST /management/v1/projects"] != 1 {
		t.Errorf("PATs issued %d, users created %d, policy updates %d, projects created %d; want 1 each over both runs",
			f.calls["POST /v2/users/sa-1/pats"], f.calls["POST /v2/users/human"], f.loginPolicyPuts, f.calls["POST /management/v1/projects"])
	}
}

// A user created before its metadata could be set (the run stopped in between) gets it on the
// next run.
func TestRun_CompletesAUserLeftWithoutMetadata(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	r.zitadel.faults["POST /v2/users/user-1/metadata"] = []fault{{status: http.StatusBadRequest, body: `{"code":3}`}}
	if err := r.run(context.Background()); err == nil {
		t.Fatal("the first run passed")
	}
	if len(r.zitadel.metadata) != 0 {
		t.Fatalf("metadata = %v", r.zitadel.metadata)
	}
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.checkComplete(t)
}

// Zitadel's search may not list an application created a moment ago: the role assertion step
// waits for it rather than failing.
func TestRun_WaitsForANewApplicationToBeListed(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	// The first search after the create, the role assertion step's, misses it.
	r.zitadel.hidden["/management/v1/projects/proj-1/apps/_search"] = 1
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.checkComplete(t)
	if len(r.waits) != 1 {
		t.Errorf("waited %d times, want 1", len(r.waits))
	}
}
