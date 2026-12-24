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

// Each mapping write uses its method and the escaped ID's path, and a create sends only the form's
// fields: no school or ID field can reach the backend. A whole-class mapping sends no section.
func TestClassSubjectMappingWritesUseTheirRouteAndSendOnlyTheFormFields(t *testing.T) {
	t.Parallel()
	section := "sec-a"
	tests := []struct {
		name, method, path, body string
		call                     func(ctx context.Context, gc *client.GatewayClient) error
	}{
		{"create for a section", http.MethodPost, "/api/v1/academic/curriculum/mappings",
			`{"class_id":"cls-7","section_id":"sec-a","subject_id":"sub-math","teacher_id":"stf-1"}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.CreateClassSubjectMapping(ctx, "tok", domain.ClassSubjectMappingRequest{
					ClassID: "cls-7", SectionID: &section, SubjectID: "sub-math", TeacherID: "stf-1"})
			}},
		{"create for the whole class", http.MethodPost, "/api/v1/academic/curriculum/mappings",
			`{"class_id":"cls-7","subject_id":"sub-math","teacher_id":"stf-1"}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.CreateClassSubjectMapping(ctx, "tok", domain.ClassSubjectMappingRequest{
					ClassID: "cls-7", SubjectID: "sub-math", TeacherID: "stf-1"})
			}},
		{"delete", http.MethodDelete, "/api/v1/academic/curriculum/mappings/m%2F1", "",
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.DeleteClassSubjectMapping(ctx, "tok", "m/1")
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				got, _ := io.ReadAll(r.Body)
				if r.Method != tt.method || r.URL.EscapedPath() != tt.path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.EscapedPath(), tt.method, tt.path)
				}
				if strings.TrimSpace(string(got)) != tt.body {
					t.Errorf("body = %s, want %s", got, tt.body)
				}
				if r.Header.Get("Authorization") != "Bearer tok" {
					t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
				}
				jsonResponse(w, http.StatusOK, map[string]string{"id": "m-1"}, "")
			})
			defer s.Close()
			if err := tt.call(context.Background(), gc); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// The list sends only the filter fields that are set, and reads the mappings.
func TestListClassSubjectMappingsSendsTheFilterAndReadsTheMappings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		filter    domain.ClassSubjectMappingFilter
		wantQuery string
	}{
		{"no filter", domain.ClassSubjectMappingFilter{}, ""},
		{"class", domain.ClassSubjectMappingFilter{ClassID: "cls 7"}, "class_id=cls+7"},
		{"class and section", domain.ClassSubjectMappingFilter{ClassID: "cls-7", SectionID: "sec-a"}, "class_id=cls-7&section_id=sec-a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/academic/curriculum/mappings" || r.URL.RawQuery != tt.wantQuery {
					t.Errorf("request = %s %s?%s, want query %q", r.Method, r.URL.Path, r.URL.RawQuery, tt.wantQuery)
				}
				jsonResponse(w, http.StatusOK, []map[string]any{
					{"id": "m-1", "class_id": "cls-7", "class_name": "Grade 7", "section_id": "sec-a", "section_name": "A",
						"subject_id": "sub-math", "subject_name": "Mathematics", "subject_name_km": "គណិតវិទ្យា", "teacher_id": "stf-1"},
				}, "")
			})
			defer s.Close()
			mappings, err := gc.ListClassSubjectMappings(context.Background(), "tok", tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			if len(mappings) != 1 {
				t.Fatalf("mappings = %+v", mappings)
			}
			got := mappings[0]
			if got.ID != "m-1" || got.ClassName != "Grade 7" || got.SectionID == nil || *got.SectionID != "sec-a" ||
				got.SubjectNameKm != "គណិតវិទ្យា" || got.TeacherID == nil || *got.TeacherID != "stf-1" {
				t.Errorf("mapping = %+v", got)
			}
		})
	}
}

// A refusal keeps the backend's status and message, for the page to show.
func TestClassSubjectMappingRefusalKeepsTheBackendStatusAndMessage(t *testing.T) {
	t.Parallel()
	gc, s := newTestGatewayClient(func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, http.StatusBadRequest, nil, "subject is archived")
	})
	defer s.Close()
	err := gc.CreateClassSubjectMapping(context.Background(), "tok", domain.ClassSubjectMappingRequest{ClassID: "c", SubjectID: "s", TeacherID: "t"})
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Message != "subject is archived" {
		t.Fatalf("err = %v", err)
	}
}
