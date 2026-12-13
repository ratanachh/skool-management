package domain_test

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestCookieLifetimes(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	tests := []struct {
		name        string
		data        domain.AuthData
		wantAccess  time.Duration
		wantRefresh time.Duration
	}{
		{name: "defaults", wantAccess: day, wantRefresh: 7 * day},
		{name: "token lifetime", data: domain.AuthData{ExpiresIn: 3600}, wantAccess: time.Hour, wantRefresh: 7 * day},
		{name: "parent rolling 30d idle within 90d cap", data: domain.AuthData{User: domain.UserAccount{Role: "PARENT"}, ExpiresIn: 900, SessionExpiresIn: int64((90 * day).Seconds())}, wantAccess: 15 * time.Minute, wantRefresh: 30 * day},
		{name: "student rolling 30d idle within 90d cap", data: domain.AuthData{User: domain.UserAccount{Role: "STUDENT"}, ExpiresIn: 900, SessionExpiresIn: int64((90 * day).Seconds())}, wantAccess: 15 * time.Minute, wantRefresh: 30 * day},
		{name: "parent day 89 active caps refresh cookie to 1d", data: domain.AuthData{User: domain.UserAccount{Role: "PARENT"}, ExpiresIn: 900, SessionExpiresIn: int64(day.Seconds())}, wantAccess: 15 * time.Minute, wantRefresh: day},
		{name: "teacher rolling 7d idle within 30d cap", data: domain.AuthData{User: domain.UserAccount{Role: "TEACHER"}, ExpiresIn: 900, SessionExpiresIn: int64((30 * day).Seconds())}, wantAccess: 15 * time.Minute, wantRefresh: 7 * day},
		{name: "teacher day 29 active caps refresh cookie to 1d", data: domain.AuthData{User: domain.UserAccount{Role: "TEACHER"}, ExpiresIn: 900, SessionExpiresIn: int64(day.Seconds())}, wantAccess: 15 * time.Minute, wantRefresh: day},
		{name: "school admin unchanged 7d", data: domain.AuthData{User: domain.UserAccount{Role: "SCHOOL_ADMIN"}, ExpiresIn: 900}, wantAccess: 15 * time.Minute, wantRefresh: 7 * day},
		{name: "super admin unchanged 7d", data: domain.AuthData{User: domain.UserAccount{Role: "SUPER_ADMIN"}, ExpiresIn: 900}, wantAccess: 15 * time.Minute, wantRefresh: 7 * day},
		{name: "session limit caps both", data: domain.AuthData{User: domain.UserAccount{Role: "PARENT"}, ExpiresIn: 43200, SessionExpiresIn: 1800}, wantAccess: 30 * time.Minute, wantRefresh: 30 * time.Minute},
		{name: "shorter token stays shorter", data: domain.AuthData{ExpiresIn: 60, SessionExpiresIn: 1800}, wantAccess: time.Minute, wantRefresh: 30 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			access, refresh := tt.data.CookieLifetimes()
			if access != tt.wantAccess || refresh != tt.wantRefresh {
				t.Errorf("access = %v, refresh = %v, want %v, %v", access, refresh, tt.wantAccess, tt.wantRefresh)
			}
			// Refresh cookie must never outlive the 30-day IdP idle setting.
			if refresh > 30*day {
				t.Errorf("refresh cookie lifetime %v exceeds 30d IdP idle", refresh)
			}
		})
	}
}

func TestCookieLifetimes_IdleBoundaryAndAbsoluteFallback(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour

	_, parentRefresh := (&domain.AuthData{User: domain.UserAccount{Role: "PARENT"}}).CookieLifetimes()
	if 29*day >= parentRefresh {
		t.Errorf("parent day 29 idle should be inside refresh cookie Max-Age %v", parentRefresh)
	}
	if 31*day <= parentRefresh {
		t.Errorf("parent day 31 idle should exceed refresh cookie Max-Age %v", parentRefresh)
	}

	_, teacherRefresh := (&domain.AuthData{User: domain.UserAccount{Role: "TEACHER"}}).CookieLifetimes()
	if 6*day >= teacherRefresh {
		t.Errorf("teacher day 6 idle should be inside refresh cookie Max-Age %v", teacherRefresh)
	}
	if 8*day <= teacherRefresh {
		t.Errorf("teacher day 8 idle should exceed refresh cookie Max-Age %v", teacherRefresh)
	}

	_, fallbackRefresh := (&domain.AuthData{
		User:             domain.UserAccount{Role: "PARENT"},
		SessionExpiresAt: time.Now().Add(day).Unix(),
	}).CookieLifetimes()
	if fallbackRefresh > day || fallbackRefresh < day-time.Minute {
		t.Errorf("SessionExpiresAt fallback refresh = %v, want about 24h", fallbackRefresh)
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
