package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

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

			err := ensureLoginClientPAT(context.Background(), srv.URL, "admin-token", "sa-1", path)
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

//go:fix inline
func ptr(s string) *string { return new(s) }
