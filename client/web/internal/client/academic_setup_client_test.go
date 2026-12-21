package client_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// The term and subject edit calls PUT the escaped ID's path with only the fields the contract lists
// (I3-C2): no is_current, school or year field can reach the backend.
func TestAcademicEditsPutTheEscapedPathWithTheEditableFieldsOnly(t *testing.T) {
	t.Parallel()
	day := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name, path, body string
		call             func(ctx context.Context, gc *client.GatewayClient) error
	}{
		{"term", "/api/v1/academic/terms/tm-1",
			`{"name":"T1","start_date":"2027-01-04T00:00:00Z","end_date":"2027-01-04T00:00:00Z"}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.UpdateAcademicTerm(ctx, "tok", "tm-1", domain.UpdateAcademicTermRequest{Name: "T1", StartDate: day, EndDate: day})
			}},
		{"subject", "/api/v1/academic/subjects/sub-1", `{"code":"MTH","name":"Maths","name_km":""}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.UpdateSubject(ctx, "tok", "sub-1", domain.UpdateSubjectRequest{Code: "MTH", Name: "Maths"})
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.Method != http.MethodPut || r.URL.EscapedPath() != tt.path {
					t.Errorf("request = %s %s, want PUT %s", r.Method, r.URL.EscapedPath(), tt.path)
				}
				if got := strings.TrimSpace(string(body)); got != tt.body {
					t.Errorf("body = %s, want %s", got, tt.body)
				}
				jsonResponse(w, http.StatusOK, map[string]string{"id": "x"}, "")
			})
			defer s.Close()
			if err := tt.call(context.Background(), gc); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestAcademicEditRefusalKeepsTheBackendStatusAndMessage(t *testing.T) {
	t.Parallel()
	gc, s := newTestGatewayClient(func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, http.StatusConflict, nil, "academic term dates must fall within its year")
	})
	defer s.Close()
	err := gc.UpdateAcademicTerm(context.Background(), "tok", "tm-1", domain.UpdateAcademicTermRequest{Name: "T1"})
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict || apiErr.Message != "academic term dates must fall within its year" {
		t.Fatalf("err = %v", err)
	}
}

// Archive and restore POST the escaped ID's path with no body; a refusal keeps the backend's status
// and message for the page to map.
func TestSubjectArchiveAndRestorePostTheEscapedPathWithoutABody(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, path string
		call       func(ctx context.Context, gc *client.GatewayClient) error
	}{
		{"archive", "/api/v1/academic/subjects/sub%2F1/archive", func(ctx context.Context, gc *client.GatewayClient) error {
			return gc.ArchiveSubject(ctx, "tok", "sub/1")
		}},
		{"restore", "/api/v1/academic/subjects/sub%2F1/restore", func(ctx context.Context, gc *client.GatewayClient) error {
			return gc.RestoreSubject(ctx, "tok", "sub/1")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.Method != http.MethodPost || r.URL.EscapedPath() != tt.path {
					t.Errorf("request = %s %s, want POST %s", r.Method, r.URL.EscapedPath(), tt.path)
				}
				if got := strings.TrimSpace(string(body)); got != "" && got != "null" {
					t.Errorf("body = %s, want none", got)
				}
				jsonResponse(w, http.StatusOK, map[string]any{"id": "sub/1", "archived_at": nil}, "")
			})
			defer s.Close()
			if err := tt.call(context.Background(), gc); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	gc, s := newTestGatewayClient(func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, http.StatusNotFound, nil, "subject not found")
	})
	defer s.Close()
	var apiErr *client.APIError
	if err := gc.ArchiveSubject(context.Background(), "tok", "sub-x"); !errors.As(err, &apiErr) ||
		apiErr.Status != http.StatusNotFound || apiErr.Message != "subject not found" {
		t.Fatalf("err = %v", err)
	}
}

// The setup page's list asks for archived subjects too and reads when each was archived.
func TestListSubjectsWithArchivedAsksForArchivedSubjects(t *testing.T) {
	t.Parallel()
	gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/academic/subjects" || r.URL.Query().Get("archived") != "include" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		jsonResponse(w, http.StatusOK, []map[string]any{
			{"id": "sub-1", "code": "MTH", "name": "Maths", "name_km": "", "archived_at": nil},
			{"id": "sub-2", "code": "GEO", "name": "Geography", "name_km": "", "archived_at": "2026-09-01T08:00:00Z"},
		}, "")
	})
	defer s.Close()
	subjects, err := gc.ListSubjectsWithArchived(context.Background(), "tok")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(subjects) != 2 || subjects[0].ArchivedAt != nil || subjects[1].ArchivedAt == nil ||
		!subjects[1].ArchivedAt.Equal(time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("subjects = %+v", subjects)
	}
}
