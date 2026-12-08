package infrastructure_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
)

// sendHTTP is what cmd/bootstrap-service sends ZitadelAdmin's requests with.
func sendHTTP(ctx context.Context, method string, url string, token string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	return resp.StatusCode, respBody, err
}

// fakeZitadelPAT accepts "live-pat" on /auth/v1/users/me and issues "new-pat" on /v2/users/{id}/pats.
func fakeZitadelPAT(t *testing.T, meStatus int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var issued atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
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
			issued.Add(1)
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
	}{
		{name: "no file issues a PAT", wantToken: "new-pat", wantIssued: 1},
		{name: "valid PAT is kept", existing: new("live-pat\n"), wantToken: "live-pat\n", wantIssued: 0},
		{name: "PAT from a previous Zitadel instance is replaced", existing: new("stale-pat"), wantToken: "new-pat", wantIssued: 1},
		{name: "empty file is replaced", existing: new(""), wantToken: "new-pat", wantIssued: 1},
		{name: "Zitadel unavailable keeps the file and fails", existing: new("live-pat"), meStatus: http.StatusServiceUnavailable, wantToken: "live-pat", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, issued := fakeZitadelPAT(t, tt.meStatus)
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
