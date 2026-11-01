package domain_test

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestCookieLifetimes(t *testing.T) {
	tests := []struct {
		name        string
		data        domain.AuthData
		wantAccess  time.Duration
		wantRefresh time.Duration
	}{
		{name: "defaults", wantAccess: 24 * time.Hour, wantRefresh: 7 * 24 * time.Hour},
		{name: "token lifetime", data: domain.AuthData{ExpiresIn: 3600}, wantAccess: time.Hour, wantRefresh: 7 * 24 * time.Hour},
		{name: "session limit caps both", data: domain.AuthData{ExpiresIn: 43200, SessionExpiresIn: 1800}, wantAccess: 30 * time.Minute, wantRefresh: 30 * time.Minute},
		{name: "shorter token stays shorter", data: domain.AuthData{ExpiresIn: 60, SessionExpiresIn: 1800}, wantAccess: time.Minute, wantRefresh: 30 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			access, refresh := tt.data.CookieLifetimes()
			if access != tt.wantAccess || refresh != tt.wantRefresh {
				t.Errorf("access = %v, refresh = %v, want %v, %v", access, refresh, tt.wantAccess, tt.wantRefresh)
			}
		})
	}
}

// Each flag is either backed by a feature or labelled as not doing anything. A new flag has to be put
// on one side, and a flag whose feature ships has to be moved.
func TestFeatureFlagLabels(t *testing.T) {
	for name, wantNotActive := range map[string]bool{
		"enable_parent_portal_app":    false,
		"enable_ai_grading_assistant": true,
		"enable_digital_id_cards":     true,
		"enable_khqr_payments":        true,
		"enable_online_examinations":  true,
		"enable_sms_broadcasts":       true,
	} {
		if got := domain.FeatureFlagNotActive(name); got != wantNotActive {
			t.Errorf("%s: not active = %v, want %v", name, got, wantNotActive)
		}
	}
}
