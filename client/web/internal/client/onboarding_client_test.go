package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
