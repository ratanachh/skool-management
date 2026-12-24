package client_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Every guardian write goes to the escaped path with the method and body the member contract names.
func TestGuardianWritesSendTheirMethodPathAndBody(t *testing.T) {
	t.Parallel()
	details := domain.GuardianDetails{FirstName: "Mai", LastName: "Lim", Relationship: "MOTHER", Phone: "+855-1"}
	detailsJSON := `{"first_name":"Mai","last_name":"Lim","relationship":"MOTHER","phone":"+855-1","emergency_contact":false}`
	tests := []struct {
		name, method, path, body string
		call                     func(ctx context.Context, gc *client.GatewayClient) error
	}{
		{"create", http.MethodPost, "/api/v1/guardians", detailsJSON, func(ctx context.Context, gc *client.GatewayClient) error {
			_, err := gc.CreateGuardian(ctx, "tok", details)
			return err
		}},
		{"edit", http.MethodPut, "/api/v1/guardians/g%2F1", detailsJSON, func(ctx context.Context, gc *client.GatewayClient) error {
			return gc.UpdateGuardian(ctx, "tok", "g/1", details)
		}},
		{"link", http.MethodPost, "/api/v1/students/s-1/guardians", `{"guardian_id":"g-1","relationship":"FATHER","is_primary":true}`, func(ctx context.Context, gc *client.GatewayClient) error {
			return gc.LinkGuardian(ctx, "tok", "s-1", domain.LinkGuardianRequest{GuardianID: "g-1", Relationship: "FATHER", IsPrimary: true})
		}},
		{"unlink", http.MethodDelete, "/api/v1/students/s-1/guardians/g%2F1", "", func(ctx context.Context, gc *client.GatewayClient) error {
			return gc.UnlinkGuardian(ctx, "tok", "s-1", "g/1")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.Method != tt.method || r.URL.EscapedPath() != tt.path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.EscapedPath(), tt.method, tt.path)
				}
				if got := strings.TrimSpace(string(body)); got != tt.body {
					t.Errorf("body = %s, want %s", got, tt.body)
				}
				jsonResponse(w, http.StatusOK, map[string]string{"id": "g-1"}, "")
			})
			defer s.Close()
			if err := tt.call(context.Background(), gc); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestStudentGuardiansAndSiblingsAreRead(t *testing.T) {
	t.Parallel()
	gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/students/s-1/guardians":
			jsonResponse(w, http.StatusOK, []map[string]any{{"id": "g-1", "first_name": "Mai", "last_name": "Lim", "user_id": "kc-1", "is_primary": true}}, "")
		case "/api/v1/students/s-1/siblings":
			jsonResponse(w, http.StatusOK, []map[string]any{{"id": "s-2", "first_name": "Bo", "last_name": "Lim"}}, "")
		default:
			t.Errorf("unexpected call %s", r.URL.Path)
		}
	})
	defer s.Close()
	guardians, err := gc.ListStudentGuardians(context.Background(), "tok", "s-1")
	if err != nil || len(guardians) != 1 || !guardians[0].HasLogin() || !guardians[0].IsPrimary || guardians[0].FullName() != "Mai Lim" {
		t.Fatalf("guardians = %+v, %v", guardians, err)
	}
	siblings, err := gc.ListStudentSiblings(context.Background(), "tok", "s-1")
	if err != nil || len(siblings) != 1 || siblings[0].ID != "s-2" {
		t.Fatalf("siblings = %+v, %v", siblings, err)
	}
}

func TestGuardianRefusalKeepsTheBackendStatusAndMessage(t *testing.T) {
	t.Parallel()
	gc, s := newTestGatewayClient(func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, http.StatusNotFound, nil, "guardian profile not found")
	})
	defer s.Close()
	err := gc.UnlinkGuardian(context.Background(), "tok", "s-1", "g-9")
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound || apiErr.Message != "guardian profile not found" {
		t.Fatalf("err = %v, want the 404 with its message", err)
	}
}
