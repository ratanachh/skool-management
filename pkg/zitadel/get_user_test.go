package zitadel_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/pkg/zitadel"
)

func TestClient_GetUser(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v2/users/{id}", func(w http.ResponseWriter, r *http.Request) {
		// A GET must carry no body (not the JSON literal "null") and no JSON content type.
		if body, _ := io.ReadAll(r.Body); len(body) != 0 || r.Header.Get("Content-Type") != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "unexpected body"})
			return
		}
		switch r.PathValue("id") {
		case "user-1":
			// Response shape of a live v4.19.4 GET /v2/users/{id}.
			writeJSON(w, http.StatusOK, map[string]any{
				"details": map[string]any{"sequence": "3"},
				"user": map[string]any{
					"userId": "user-1", "username": "ann", "state": "USER_STATE_ACTIVE",
					"human": map[string]any{"profile": map[string]any{"displayName": "Ann"}},
				},
			})
		case "empty":
			writeJSON(w, http.StatusOK, map[string]any{"details": map[string]any{}})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "User could not be found"})
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := zitadel.NewClient(srv.URL, "", "", "", "", fakeTokenSource{token: "t"}, "")

	tests := []struct {
		name         string
		userID       string
		wantUsername string
		wantStatus   int // non-zero: expect an *APIError with this status
		wantErr      bool
	}{
		{name: "existing user", userID: "user-1", wantUsername: "ann"},
		{name: "unknown user is a 404 APIError", userID: "ghost", wantStatus: http.StatusNotFound, wantErr: true},
		{name: "response without user", userID: "empty", wantErr: true},
		{name: "empty id", userID: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user, err := client.GetUser(context.Background(), tt.userID)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantStatus != 0 {
				var apiErr *zitadel.APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.wantStatus {
					t.Errorf("err = %v, want APIError with status %d", err, tt.wantStatus)
				}
			}
			if !tt.wantErr && user["username"] != tt.wantUsername {
				t.Errorf("user = %v", user)
			}
		})
	}
}
