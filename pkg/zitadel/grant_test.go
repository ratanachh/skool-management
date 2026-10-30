package zitadel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/pkg/zitadel"
)

// grantServer fakes Zitadel's management user-grant endpoints, holding at most one grant for
// user-1 on proj-1. Request shapes match a live v4.19.4 instance.
type grantServer struct {
	mu       sync.Mutex
	roleKeys []string // nil: no grant yet
	creates  int
	updates  int
	failWith int // non-zero: every call fails with this status
}

func (g *grantServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /management/v1/users/grants/_search", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.failWith != 0 {
			writeJSON(w, g.failWith, map[string]any{"code": 13, "message": "boom"})
			return
		}
		var body struct {
			Queries []map[string]map[string]string `json:"queries"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var userID, projectID string
		for _, q := range body.Queries {
			if v, ok := q["userIdQuery"]; ok {
				userID = v["userId"]
			}
			if v, ok := q["projectIdQuery"]; ok {
				projectID = v["projectId"]
			}
		}
		if userID != "user-1" || projectID != "proj-1" || g.roleKeys == nil {
			writeJSON(w, http.StatusOK, map[string]any{"details": map[string]any{}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": []map[string]any{
			{"id": "grant-1", "userId": "user-1", "projectId": "proj-1", "roleKeys": g.roleKeys},
		}})
	})
	mux.HandleFunc("POST /management/v1/users/user-1/grants", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ProjectID string   `json:"projectId"`
			RoleKeys  []string `json:"roleKeys"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.ProjectID != "proj-1" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "wrong project"})
			return
		}
		g.mu.Lock()
		g.roleKeys, g.creates = body.RoleKeys, g.creates+1
		g.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"userGrantId": "grant-1"})
	})
	mux.HandleFunc("PUT /management/v1/users/user-1/grants/grant-1", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RoleKeys []string `json:"roleKeys"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		g.mu.Lock()
		g.roleKeys, g.updates = body.RoleKeys, g.updates+1
		g.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{})
	})
	return mux
}

func TestClient_EnsureUserGrant(t *testing.T) {
	tests := []struct {
		name        string
		projectID   string
		existing    []string
		role        string
		failWith    int
		wantRoles   []string
		wantCreates int
		wantUpdates int
		wantErr     bool
	}{
		{name: "no grant creates one", projectID: "proj-1", role: "TEACHER", wantRoles: []string{"TEACHER"}, wantCreates: 1},
		{name: "matching grant is left alone", projectID: "proj-1", existing: []string{"TEACHER"}, role: "TEACHER", wantRoles: []string{"TEACHER"}},
		{name: "different role is replaced", projectID: "proj-1", existing: []string{"STUDENT"}, role: "TEACHER", wantRoles: []string{"TEACHER"}, wantUpdates: 1},
		{name: "extra roles are reduced to the one role", projectID: "proj-1", existing: []string{"TEACHER", "SCHOOL_ADMIN"}, role: "TEACHER", wantRoles: []string{"TEACHER"}, wantUpdates: 1},
		{name: "no project configured does nothing", role: "TEACHER"},
		{name: "empty role does nothing", projectID: "proj-1"},
		{name: "zitadel error is returned", projectID: "proj-1", role: "TEACHER", failWith: http.StatusInternalServerError, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &grantServer{roleKeys: tt.existing, failWith: tt.failWith}
			srv := httptest.NewServer(g.handler())
			defer srv.Close()
			client := zitadel.NewClient(srv.URL, "", tt.projectID, "", "", fakeTokenSource{token: "t"}, "")

			err := client.EnsureUserGrant(context.Background(), "user-1", tt.role)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			g.mu.Lock()
			defer g.mu.Unlock()
			if !slices.Equal(g.roleKeys, tt.wantRoles) && !(len(g.roleKeys) == 0 && len(tt.wantRoles) == 0) {
				t.Errorf("roles = %v, want %v", g.roleKeys, tt.wantRoles)
			}
			if g.creates != tt.wantCreates || g.updates != tt.wantUpdates {
				t.Errorf("creates=%d updates=%d, want %d/%d", g.creates, g.updates, tt.wantCreates, tt.wantUpdates)
			}
		})
	}
}
