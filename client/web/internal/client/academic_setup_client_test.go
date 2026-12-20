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

// The edit calls PUT the escaped ID's path with only the fields the contract lists (I3-C2): no
// is_current, school or year field can reach the backend.
func TestAcademicEditsPutTheEscapedPathWithTheEditableFieldsOnly(t *testing.T) {
	t.Parallel()
	day := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name, path, body string
		call             func(ctx context.Context, gc *client.GatewayClient) error
	}{
		{"year with its terms", "/api/v1/academic/years/yr%2F1",
			`{"name":"2027","start_date":"2027-01-04T00:00:00Z","end_date":"2027-01-04T00:00:00Z","terms":[{"id":"tm-1","name":"T1","start_date":"2027-01-04T00:00:00Z","end_date":"2027-01-04T00:00:00Z"}]}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.UpdateAcademicYear(ctx, "tok", "yr/1", domain.UpdateAcademicYearRequest{Name: "2027", StartDate: day, EndDate: day,
					Terms: []domain.UpdateYearTermRequest{{ID: "tm-1", Name: "T1", StartDate: day, EndDate: day}}})
			}},
		{"year without terms", "/api/v1/academic/years/yr-1",
			`{"name":"2027","start_date":"2027-01-04T00:00:00Z","end_date":"2027-01-04T00:00:00Z"}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.UpdateAcademicYear(ctx, "tok", "yr-1", domain.UpdateAcademicYearRequest{Name: "2027", StartDate: day, EndDate: day})
			}},
		{"term", "/api/v1/academic/terms/tm-1",
			`{"name":"T1","start_date":"2027-01-04T00:00:00Z","end_date":"2027-01-04T00:00:00Z"}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.UpdateAcademicTerm(ctx, "tok", "tm-1", domain.UpdateAcademicTermRequest{Name: "T1", StartDate: day, EndDate: day})
			}},
		{"subject", "/api/v1/academic/subjects/sub-1", `{"code":"MTH","name":"Maths"}`,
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
		jsonResponse(w, http.StatusConflict, nil, "academic year dates must contain its terms")
	})
	defer s.Close()
	err := gc.UpdateAcademicYear(context.Background(), "tok", "yr-1", domain.UpdateAcademicYearRequest{Name: "2027"})
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict || apiErr.Message != "academic year dates must contain its terms" {
		t.Fatalf("err = %v", err)
	}
}
