package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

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
			if err := ensureProjectRoleAssertion(context.Background(), srv.URL, "admin-token", "proj-1"); err != nil {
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
			if err := ensureAccessTokenRoleAssertion(context.Background(), srv.URL, "admin-token", "proj-1", "skool-backend"); err != nil {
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
