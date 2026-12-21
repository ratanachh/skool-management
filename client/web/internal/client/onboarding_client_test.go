package client_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestOnboardingClient_CreateAcademicYear(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	tests := []struct {
		name       string
		statusCode int
		response   any
		wantErr    bool
	}{
		{
			name:       "success",
			statusCode: http.StatusCreated,
			response: map[string]any{
				"success": true,
				"data": domain.AcademicYear{
					ID:        "year-123",
					Name:      "2026-2027",
					StartDate: now,
					EndDate:   now.AddDate(1, 0, 0),
					IsCurrent: true,
				},
			},
			wantErr: false,
		},
		{
			name:       "validation error 400",
			statusCode: http.StatusBadRequest,
			response: map[string]any{
				"success": false,
				"error":   "invalid dates",
			},
			wantErr: true,
		},
		{
			name:       "server error 500",
			statusCode: http.StatusInternalServerError,
			response: map[string]any{
				"success": false,
				"error":   "internal database failure",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/academic/years" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tt.statusCode)
				_ = json.NewEncoder(w).Encode(tt.response)
			}))
			defer server.Close()

			gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
			res, err := gc.CreateAcademicYear(context.Background(), "test-token", domain.CreateAcademicYearRequest{
				Name:      "2026-2027",
				StartDate: now,
				EndDate:   now.AddDate(1, 0, 0),
				IsCurrent: true,
			})

			if (err != nil) != tt.wantErr {
				t.Fatalf("CreateAcademicYear() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && (res == nil || res.ID != "year-123") {
				t.Errorf("CreateAcademicYear() got %+v, want year-123", res)
			}
		})
	}
}

func TestOnboardingClient_SetActiveAcademicYear(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		response   any
		wantErr    bool
	}{
		{
			name:       "success",
			statusCode: http.StatusOK,
			response: map[string]any{
				"success": true,
				"data":    map[string]string{"message": "activated"},
			},
			wantErr: false,
		},
		{
			name:       "not found 404",
			statusCode: http.StatusNotFound,
			response: map[string]any{
				"success": false,
				"error":   "academic year not found",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/academic/years/year-123/set-active" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tt.statusCode)
				_ = json.NewEncoder(w).Encode(tt.response)
			}))
			defer server.Close()

			gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
			err := gc.SetActiveAcademicYear(context.Background(), "test-token", "year-123")

			if (err != nil) != tt.wantErr {
				t.Fatalf("SetActiveAcademicYear() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// UpdateAcademicYear sends the name and dates only, in a PUT to the year's path, and returns the stored
// year; a refusal comes back as the backend's message.
func TestOnboardingClient_UpdateAcademicYear(t *testing.T) {
	start, end := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		statusCode int
		response   any
		wantErr    string
	}{
		{name: "saved", statusCode: http.StatusOK, response: map[string]any{"success": true,
			"data": domain.AcademicYear{ID: "year 1", Name: "2026-2027", StartDate: start, EndDate: end}}},
		{name: "refused", statusCode: http.StatusConflict, response: map[string]any{"success": false,
			"error": "academic year dates must contain its terms"}, wantErr: "academic year dates must contain its terms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut || r.URL.EscapedPath() != "/api/v1/academic/years/year%201" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.EscapedPath())
				}
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if len(body) != 3 || body["name"] != "2026-2027" || body["start_date"] != "2026-09-01T00:00:00Z" {
					t.Errorf("body = %v, want only the name and dates", body)
				}
				w.WriteHeader(tt.statusCode)
				_ = json.NewEncoder(w).Encode(tt.response)
			}))
			defer server.Close()

			gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
			year, err := gc.UpdateAcademicYear(context.Background(), "test-token", "year 1",
				domain.UpdateAcademicYearRequest{Name: "2026-2027", StartDate: start, EndDate: end})
			if tt.wantErr != "" {
				if msg, ok := client.ValidationMessage(err); !ok || msg != tt.wantErr {
					t.Fatalf("error = %v, want the message %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || year.ID != "year 1" || !year.EndDate.Equal(end) {
				t.Fatalf("UpdateAcademicYear() = %+v, %v", year, err)
			}
		})
	}
}

// A year edit that lists terms sends each by ID with its name and dates, and still no is_current.
func TestOnboardingClient_UpdateAcademicYearSendsListedTerms(t *testing.T) {
	day := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	want := `{"name":"2027","start_date":"2027-01-04T00:00:00Z","end_date":"2027-01-04T00:00:00Z","terms":[{"id":"tm-1","name":"T1","start_date":"2027-01-04T00:00:00Z","end_date":"2027-01-04T00:00:00Z"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPut || r.URL.EscapedPath() != "/api/v1/academic/years/yr%2F1" {
			t.Errorf("request = %s %s", r.Method, r.URL.EscapedPath())
		}
		if got := strings.TrimSpace(string(body)); got != want {
			t.Errorf("body = %s, want %s", got, want)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.AcademicYear{ID: "yr/1"}})
	}))
	defer server.Close()

	gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
	if _, err := gc.UpdateAcademicYear(context.Background(), "tok", "yr/1", domain.UpdateAcademicYearRequest{
		Name: "2027", StartDate: day, EndDate: day,
		Terms: []domain.UpdateYearTermRequest{{ID: "tm-1", Name: "T1", StartDate: day, EndDate: day}},
	}); err != nil {
		t.Fatalf("UpdateAcademicYear() error = %v", err)
	}
}

func TestOnboardingClient_CreateAcademicTerm(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	tests := []struct {
		name       string
		statusCode int
		response   any
		wantErr    bool
	}{
		{
			name:       "success",
			statusCode: http.StatusCreated,
			response: map[string]any{
				"success": true,
				"data": domain.AcademicTerm{
					ID:        "term-456",
					Name:      "Semester 1",
					StartDate: now,
					EndDate:   now.AddDate(0, 5, 0),
					IsCurrent: true,
				},
			},
			wantErr: false,
		},
		{
			name:       "validation error 400",
			statusCode: http.StatusBadRequest,
			response: map[string]any{
				"success": false,
				"error":   "term dates outside academic year",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/academic/terms" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tt.statusCode)
				_ = json.NewEncoder(w).Encode(tt.response)
			}))
			defer server.Close()

			gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
			res, err := gc.CreateAcademicTerm(context.Background(), "test-token", domain.CreateAcademicTermRequest{
				AcademicYearID: "year-123",
				Name:           "Semester 1",
				StartDate:      now,
				EndDate:        now.AddDate(0, 5, 0),
				IsCurrent:      true,
			})

			if (err != nil) != tt.wantErr {
				t.Fatalf("CreateAcademicTerm() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && (res == nil || res.ID != "term-456") {
				t.Errorf("CreateAcademicTerm() got %+v, want term-456", res)
			}
		})
	}
}

func TestOnboardingClient_CompleteOnboardingStep(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		response   any
		wantErr    bool
		wantStatus string
		wantStep   int
	}{
		{
			name:       "step 1 success",
			statusCode: http.StatusOK,
			response: map[string]any{
				"success": true,
				"data": domain.SchoolTenant{
					ID:             "tenant-1",
					Status:         "TRIAL",
					OnboardingStep: 1,
				},
			},
			wantErr:    false,
			wantStatus: "TRIAL",
			wantStep:   1,
		},
		{
			name:       "step 5 completion activates trial",
			statusCode: http.StatusOK,
			response: map[string]any{
				"success": true,
				"data": domain.SchoolTenant{
					ID:             "tenant-1",
					Status:         "ACTIVE",
					OnboardingStep: 5,
				},
			},
			wantErr:    false,
			wantStatus: "ACTIVE",
			wantStep:   5,
		},
		{
			name:       "step out of order 400",
			statusCode: http.StatusBadRequest,
			response: map[string]any{
				"success": false,
				"error":   "complete the previous onboarding step first",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/tenants/tenant-1/onboarding" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tt.statusCode)
				_ = json.NewEncoder(w).Encode(tt.response)
			}))
			defer server.Close()

			gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
			res, err := gc.CompleteOnboardingStep(context.Background(), "test-token", "tenant-1", tt.wantStep)

			if (err != nil) != tt.wantErr {
				t.Fatalf("CompleteOnboardingStep() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr {
				if res == nil || res.Status != tt.wantStatus || res.OnboardingStep != tt.wantStep {
					t.Errorf("CompleteOnboardingStep() got %+v, want status %s step %d", res, tt.wantStatus, tt.wantStep)
				}
			}
		})
	}
}
