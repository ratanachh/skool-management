package infrastructure_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

// sendHTTP is what cmd/bootstrap-service sends ZitadelAdmin's requests with.
var sendHTTP = infrastructure.NewHTTPSend("")

func TestNewHTTPSend(t *testing.T) {
	type seen struct {
		method, path, body, contentType, auth, host string
	}
	tests := []struct {
		name       string
		hostHeader string
		method     string
		reqBody    string
		status     int
		respBody   string
		wantHost   string // empty: the server's own address
	}{
		{name: "2xx returns status and body", method: http.MethodPost, reqBody: `{"a":1}`, status: http.StatusOK, respBody: `{"id":"x"}`},
		{name: "4xx is a response, not an error", method: http.MethodPut, reqBody: `{}`, status: http.StatusConflict, respBody: `{"code":6}`},
		{name: "5xx is a response, not an error", method: http.MethodGet, status: http.StatusInternalServerError, respBody: `boom`},
		{name: "host header overrides Host", hostHeader: "zitadel.local:8080", method: http.MethodPost, reqBody: `{}`, status: http.StatusCreated, respBody: `{}`, wantHost: "zitadel.local:8080"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got seen
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got = seen{r.Method, r.URL.Path, string(b), r.Header.Get("Content-Type"), r.Header.Get("Authorization"), r.Host}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.respBody))
			}))
			defer srv.Close()

			status, body, err := infrastructure.NewHTTPSend(tt.hostHeader)(context.Background(), tt.method, srv.URL+"/admin/v1/x", "tok-1", []byte(tt.reqBody))
			if err != nil {
				t.Fatalf("send: %v", err)
			}
			if status != tt.status || string(body) != tt.respBody {
				t.Errorf("got %d %q, want %d %q", status, body, tt.status, tt.respBody)
			}
			wantHost := tt.wantHost
			if wantHost == "" {
				wantHost = strings.TrimPrefix(srv.URL, "http://")
			}
			want := seen{tt.method, "/admin/v1/x", tt.reqBody, "application/json", "Bearer tok-1", wantHost}
			if got != want {
				t.Errorf("server saw %+v, want %+v", got, want)
			}
		})
	}
}

func TestNewHTTPSendErrors(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	shortBody := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("short"))
	}))
	defer shortBody.Close()

	release := make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer hanging.Close()
	defer close(release)

	tests := []struct {
		name string
		url  string
		ctx  func() (context.Context, context.CancelFunc)
	}{
		{name: "transport error", url: closedURL, ctx: func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }},
		{name: "body read error", url: shortBody.URL, ctx: func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }},
		{name: "ctx cancel stops the call", url: hanging.URL, ctx: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 50*time.Millisecond)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := tt.ctx()
			defer cancel()
			start := time.Now()
			_, _, err := infrastructure.NewHTTPSend("")(ctx, http.MethodGet, tt.url, "tok", nil)
			if err == nil {
				t.Fatal("want an error, got nil")
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Errorf("call took %v, want it stopped early", elapsed)
			}
		})
	}
}

func TestNewHTTPSendBoundsTheBody(t *testing.T) {
	serve := func(status int, body string, declared int) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if declared > 0 {
				w.Header().Set("Content-Length", fmt.Sprint(declared))
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	okJSON := `{"id":"x"}`
	big := okJSON + strings.Repeat(" ", zitadel.MaxAPIResponseBytes+1-len(okJSON))

	tests := []struct {
		name     string
		srv      *httptest.Server
		wantErr  error
		wantBody string
	}{
		{name: "a normal body", srv: serve(http.StatusOK, okJSON, 0), wantBody: okJSON},
		{name: "a body over the limit", srv: serve(http.StatusOK, big, 0), wantErr: zitadel.ErrResponseTooLarge},
		{name: "a body cut mid-read", srv: serve(http.StatusOK, okJSON, 4096), wantErr: io.ErrUnexpectedEOF},
		{name: "an error body cut mid-read", srv: serve(http.StatusConflict, `{"code":6}`, 4096), wantErr: io.ErrUnexpectedEOF},
		{name: "a long error body is truncated", srv: serve(http.StatusInternalServerError, strings.Repeat("x", 64*zitadel.MaxErrorBodyBytes), 0),
			wantBody: strings.Repeat("x", zitadel.MaxErrorBodyBytes) + "…(truncated)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, body, err := sendHTTP(context.Background(), http.MethodGet, tt.srv.URL, "tok", nil)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || body != nil {
					t.Fatalf("got %d bytes, %v; want no body and %v", len(body), err, tt.wantErr)
				}
				return
			}
			if err != nil || string(body) != tt.wantBody {
				t.Fatalf("got %d bytes, %v; want %d bytes", len(body), err, len(tt.wantBody))
			}
		})
	}
}

// fakeZitadelPAT accepts "live-pat" on /auth/v1/users/me and issues "new-pat" on /v2/users/{id}/pats.
// The service account starts with the PATs in pats (ID to expiry); issued ones are added, and the
// list and remove calls work on them.
func fakeZitadelPAT(t *testing.T, meStatus int, pats map[string]string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var issued atomic.Int32
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/management/v1/users/sa-1/pats/_search":
			result := []map[string]any{}
			for id, expiry := range pats {
				result = append(result, map[string]any{"id": id, "expirationDate": expiry})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/management/v1/users/sa-1/pats/"):
			id := strings.TrimPrefix(r.URL.Path, "/management/v1/users/sa-1/pats/")
			if _, ok := pats[id]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(pats, id)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/auth/v1/users/me":
			if meStatus != 0 {
				w.WriteHeader(meStatus)
				return
			}
			if r.Header.Get("Authorization") != "Bearer live-pat" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":16,"message":"Errors.Token.Invalid (AUTH-7fs1e)"}`))
				return
			}
			_, _ = w.Write([]byte(`{"user":{"id":"sa-1"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/users/sa-1/pats":
			if r.Header.Get("Authorization") != "Bearer admin-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			n := issued.Add(1)
			pats[fmt.Sprintf("issued-%d", n)] = "2099-01-01T00:00:00Z"
			_, _ = w.Write([]byte(`{"token":"new-pat"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &issued
}

func TestEnsureLoginClientPAT(t *testing.T) {
	tests := []struct {
		name       string
		existing   *string // nil: no file
		meStatus   int     // forced /users/me status; 0: check the token
		wantToken  string
		wantIssued int32
		wantErr    bool
		pats       map[string]string // the service account's PATs before the call, ID to expiry
		wantPATs   []string          // its PATs after the call; nil: not checked
	}{
		{name: "no file issues a PAT", wantToken: "new-pat", wantIssued: 1},
		{name: "valid PAT is kept", existing: new("live-pat\n"), wantToken: "live-pat\n", wantIssued: 0},
		{name: "PAT from a previous Zitadel instance is replaced", existing: new("stale-pat"), wantToken: "new-pat", wantIssued: 1},
		{name: "empty file is replaced", existing: new(""), wantToken: "new-pat", wantIssued: 1},
		{name: "Zitadel unavailable keeps the file and fails", existing: new("live-pat"), meStatus: http.StatusServiceUnavailable, wantToken: "live-pat", wantErr: true},
		{
			name: "a PAT issued by an attempt whose answer was lost is removed before the next is issued",
			pats: map[string]string{"lost-1": "2099-01-01T00:00:00Z", "lost-2": "2099-01-01T00:00:00.000Z", "other": "2030-01-01T00:00:00Z"},
			// Only the PAT issued now is left of this program's, and the other one is not touched.
			wantToken: "new-pat", wantIssued: 1, wantPATs: []string{"issued-1", "other"},
		},
		{
			name:      "a valid PAT keeps every PAT",
			existing:  new("live-pat"),
			pats:      map[string]string{"in-use": "2099-01-01T00:00:00Z"},
			wantToken: "live-pat", wantPATs: []string{"in-use"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pats := tt.pats
			if pats == nil {
				pats = map[string]string{}
			}
			srv, issued := fakeZitadelPAT(t, tt.meStatus, pats)
			path := filepath.Join(t.TempDir(), "login-client.pat")
			if tt.existing != nil {
				if err := os.WriteFile(path, []byte(*tt.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			err := infrastructure.NewZitadelAdmin(srv.URL, sendHTTP).EnsureLoginClientPAT(context.Background(), "admin-token", "sa-1", path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != tt.wantToken {
				t.Errorf("file = %q, want %q", got, tt.wantToken)
			}
			if issued.Load() != tt.wantIssued {
				t.Errorf("issued %d PATs, want %d", issued.Load(), tt.wantIssued)
			}
			if tt.wantErr && !strings.Contains(err.Error(), "503") {
				t.Errorf("error doesn't carry the cause: %v", err)
			}
			if tt.wantPATs != nil {
				left := slices.Sorted(maps.Keys(pats))
				if !slices.Equal(left, tt.wantPATs) {
					t.Errorf("PATs left = %v, want %v", left, tt.wantPATs)
				}
			}
		})
	}
}

// fakeAssertionZitadel serves the project and app endpoints the role-assertion setup reads and
// writes, recording each PUT body.
type fakeAssertionZitadel struct {
	mu          sync.Mutex
	project     map[string]any
	oidcConfig  map[string]any
	projectPuts []map[string]any
	appPuts     []map[string]any
}

func (f *fakeAssertionZitadel) server(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /management/v1/projects/proj-1", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"project": f.project})
	})
	mux.HandleFunc("PUT /management/v1/projects/proj-1", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.projectPuts = append(f.projectPuts, body)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("POST /management/v1/projects/proj-1/apps/_search", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"result": []map[string]any{{"id": "app-1", "oidcConfig": f.oidcConfig}}})
	})
	mux.HandleFunc("PUT /management/v1/projects/proj-1/apps/app-1/oidc_config", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.appPuts = append(f.appPuts, body)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestEnsureProjectRoleAssertion(t *testing.T) {
	tests := []struct {
		name     string
		project  map[string]any
		wantPuts int
	}{
		{name: "enables it and keeps the project's name and checks", project: map[string]any{"id": "proj-1", "name": "skool-management", "projectRoleCheck": true}, wantPuts: 1},
		{name: "already enabled is left alone", project: map[string]any{"id": "proj-1", "name": "skool-management", "projectRoleAssertion": true}, wantPuts: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAssertionZitadel{project: tt.project}
			srv := f.server(t)
			if err := infrastructure.NewZitadelAdmin(srv.URL, sendHTTP).EnsureProjectRoleAssertion(context.Background(), "admin-token", "proj-1"); err != nil {
				t.Fatal(err)
			}
			if len(f.projectPuts) != tt.wantPuts {
				t.Fatalf("PUTs = %d, want %d", len(f.projectPuts), tt.wantPuts)
			}
			if tt.wantPuts == 0 {
				return
			}
			put := f.projectPuts[0]
			if put["projectRoleAssertion"] != true || put["name"] != "skool-management" || put["projectRoleCheck"] != true {
				t.Errorf("update = %v", put)
			}
			if _, ok := put["id"]; ok {
				t.Errorf("update carries read-only field id: %v", put)
			}
		})
	}
}

func TestEnsureAccessTokenRoleAssertion(t *testing.T) {
	liveConfig := func(asserted bool) map[string]any {
		return map[string]any{
			"redirectUris":             []any{"http://auth-service:8081/internal/zitadel/callback"},
			"responseTypes":            []any{"OIDC_RESPONSE_TYPE_CODE"},
			"grantTypes":               []any{"OIDC_GRANT_TYPE_AUTHORIZATION_CODE", "OIDC_GRANT_TYPE_REFRESH_TOKEN"},
			"clientId":                 "397233647180120072",
			"authMethodType":           "OIDC_AUTH_METHOD_TYPE_NONE",
			"devMode":                  true,
			"accessTokenType":          "OIDC_TOKEN_TYPE_JWT",
			"accessTokenRoleAssertion": asserted,
			"clockSkew":                "0s",
			"allowedOrigins":           []any{"http://auth-service:8081"},
		}
	}
	tests := []struct {
		name     string
		config   map[string]any
		wantPuts int
	}{
		{name: "enables it and keeps the app's settings", config: liveConfig(false), wantPuts: 1},
		{name: "already enabled is left alone", config: liveConfig(true), wantPuts: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAssertionZitadel{oidcConfig: tt.config}
			srv := f.server(t)
			if err := infrastructure.NewZitadelAdmin(srv.URL, sendHTTP).EnsureAccessTokenRoleAssertion(context.Background(), "admin-token", "proj-1", "skool-backend"); err != nil {
				t.Fatal(err)
			}
			if len(f.appPuts) != tt.wantPuts {
				t.Fatalf("PUTs = %d, want %d", len(f.appPuts), tt.wantPuts)
			}
			if tt.wantPuts == 0 {
				return
			}
			put := f.appPuts[0]
			if put["accessTokenRoleAssertion"] != true || put["accessTokenType"] != "OIDC_TOKEN_TYPE_JWT" || put["devMode"] != true || put["authMethodType"] != "OIDC_AUTH_METHOD_TYPE_NONE" {
				t.Errorf("update lost settings: %v", put)
			}
			if uris, _ := put["redirectUris"].([]any); len(uris) != 1 {
				t.Errorf("redirect URIs not carried over: %v", put["redirectUris"])
			}
			for _, readOnly := range []string{"clientId", "allowedOrigins"} {
				if _, ok := put[readOnly]; ok {
					t.Errorf("update carries read-only field %s", readOnly)
				}
			}
		})
	}
}
