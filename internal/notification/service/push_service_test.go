package service_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

type mockPushRepo struct {
	subs      map[string]*domain.PushSubscription // keyed by endpoint
	prefs     map[string][]domain.NotificationPreferenceRecord
	upsertErr error
}

func newMockPushRepo() *mockPushRepo {
	return &mockPushRepo{
		subs:  make(map[string]*domain.PushSubscription),
		prefs: make(map[string][]domain.NotificationPreferenceRecord),
	}
}

func (m *mockPushRepo) UpsertPushSubscription(_ context.Context, sub *domain.PushSubscription) (domain.UpsertPushSubscriptionOutcome, error) {
	if m.upsertErr != nil {
		return 0, m.upsertErr
	}
	existing, ok := m.subs[sub.Endpoint]
	if !ok {
		cp := *sub
		m.subs[sub.Endpoint] = &cp
		return domain.PushSubscriptionCreated, nil
	}
	if existing.SchoolID != sub.SchoolID {
		return 0, domain.ErrPushEndpointConflict
	}
	if existing.UserID == sub.UserID {
		sub.ID = existing.ID
		sub.CreatedAt = existing.CreatedAt
		cp := *sub
		m.subs[sub.Endpoint] = &cp
		return domain.PushSubscriptionUpdated, nil
	}
	cp := *sub
	m.subs[sub.Endpoint] = &cp
	return domain.PushSubscriptionCreated, nil
}

func (m *mockPushRepo) DeletePushSubscription(_ context.Context, schoolID string, userID string, endpoint string) error {
	existing, ok := m.subs[endpoint]
	if ok && existing.SchoolID == schoolID && existing.UserID == userID {
		delete(m.subs, endpoint)
	}
	return nil
}

func (m *mockPushRepo) ListPushSubscriptions(_ context.Context, schoolID string, userID string) ([]domain.PushSubscriptionSummary, error) {
	out := []domain.PushSubscriptionSummary{}
	for _, s := range m.subs {
		if s.SchoolID == schoolID && s.UserID == userID {
			out = append(out, domain.PushSubscriptionSummary{
				SubscriptionID: s.ID,
				UserAgentLabel: s.UserAgentLabel,
				Locale:         s.Locale,
				CreatedAt:      s.CreatedAt,
				LastSuccessAt:  s.LastSuccessAt,
			})
		}
	}
	return out, nil
}

func (m *mockPushRepo) GetPreferences(_ context.Context, schoolID string, userID string) ([]domain.NotificationPreferenceRecord, error) {
	return m.prefs[schoolID+"|"+userID], nil
}

func (m *mockPushRepo) SetPreferences(_ context.Context, schoolID string, userID string, prefs []domain.NotificationPreferenceRecord) error {
	key := schoolID + "|" + userID
	existing := map[domain.NotificationEvent]domain.NotificationPreferenceRecord{}
	for _, p := range m.prefs[key] {
		existing[p.Event] = p
	}
	for _, p := range prefs {
		existing[p.Event] = p
	}
	merged := make([]domain.NotificationPreferenceRecord, 0, len(existing))
	for _, p := range existing {
		merged = append(merged, p)
	}
	m.prefs[key] = merged
	return nil
}

func testVAPIDConfig(t *testing.T) (config.WebPushConfig, string, string) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubEnc := base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	privEnc := base64.RawURLEncoding.EncodeToString(priv.Bytes())

	subPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p256dh := base64.RawURLEncoding.EncodeToString(subPriv.PublicKey().Bytes())
	authBytes := make([]byte, 16)
	if _, err := rand.Read(authBytes); err != nil {
		t.Fatal(err)
	}
	auth := base64.RawURLEncoding.EncodeToString(authBytes)

	return config.WebPushConfig{
		VAPIDPublicKey:  pubEnc,
		VAPIDPrivateKey: privEnc,
		Subject:         "https://push.school.example/contact",
	}, p256dh, auth
}

func TestPushService_DisabledModeLogsNoSecrets(t *testing.T) {
	t.Parallel()
	cfg, _, _ := testVAPIDConfig(t)
	cfg.VAPIDPrivateKey = ""

	var logBuf bytes.Buffer
	logger := log.New(&logBuf, "", 0)
	svc := service.NewPushService(newMockPushRepo(), cfg, logger)

	caller := service.Caller{SchoolID: "school-a", UserID: "parent-1", Role: rbac.RoleParent}
	if _, err := svc.PublicKey(caller); !errors.Is(err, domain.ErrPushDisabled) {
		t.Fatalf("PublicKey err = %v, want ErrPushDisabled", err)
	}
	if _, err := svc.ListSubscriptions(context.Background(), caller); !errors.Is(err, domain.ErrPushDisabled) {
		t.Fatalf("ListSubscriptions err = %v, want ErrPushDisabled", err)
	}
	if _, err := svc.GetPreferences(context.Background(), caller); !errors.Is(err, domain.ErrPushDisabled) {
		t.Fatalf("GetPreferences err = %v, want ErrPushDisabled", err)
	}
	if err := svc.Unsubscribe(context.Background(), caller, "https://fcm.googleapis.com/x"); err != nil {
		t.Fatalf("Unsubscribe when disabled should succeed, got %v", err)
	}
	if strings.Contains(logBuf.String(), cfg.Subject) || strings.Contains(logBuf.String(), cfg.VAPIDPublicKey) {
		t.Fatalf("log leaked VAPID config values: %s", logBuf.String())
	}
}

func TestPushService_SubscribeConflictLogsWithoutEndpointOrKeys(t *testing.T) {
	t.Parallel()
	cfg, p256dh, auth := testVAPIDConfig(t)
	repo := newMockPushRepo()
	var logBuf bytes.Buffer
	svc := service.NewPushService(repo, cfg, log.New(&logBuf, "", 0))

	endpoint := "https://fcm.googleapis.com/fcm/send/secret-device-token"
	req := service.SubscribePushRequest{
		Endpoint:       endpoint,
		Keys:           service.PushKeys{P256dh: p256dh, Auth: auth},
		Locale:         "km",
		UserAgentLabel: "Chrome on Android",
	}

	parentA := service.Caller{SchoolID: "school-a", UserID: "parent-1", Role: rbac.RoleParent}
	res, err := svc.Subscribe(context.Background(), parentA, req)
	if err != nil {
		t.Fatalf("Subscribe school-a err = %v", err)
	}
	if !res.Created {
		t.Fatalf("expected Created=true on first subscribe")
	}

	parentB := service.Caller{SchoolID: "school-b", UserID: "parent-2", Role: rbac.RoleParent}
	_, err = svc.Subscribe(context.Background(), parentB, req)
	if !errors.Is(err, domain.ErrPushEndpointConflict) {
		t.Fatalf("Subscribe school-b err = %v, want ErrPushEndpointConflict", err)
	}

	logged := logBuf.String()
	if logged == "" {
		t.Fatal("expected conflict log line")
	}
	for _, secret := range []string{endpoint, p256dh, auth, cfg.VAPIDPrivateKey, cfg.Subject} {
		if strings.Contains(logged, secret) {
			t.Fatalf("conflict log leaked sensitive value %q in %q", secret, logged)
		}
	}
}

func TestPushService_PreferencesDefaultsAndRoleValidation(t *testing.T) {
	t.Parallel()
	cfg, _, _ := testVAPIDConfig(t)
	svc := service.NewPushService(newMockPushRepo(), cfg, log.New(&bytes.Buffer{}, "", 0))
	ctx := context.Background()

	parent := service.Caller{SchoolID: "school-a", UserID: "parent-1", Role: rbac.RoleParent}
	gotParent, err := svc.GetPreferences(ctx, parent)
	if err != nil {
		t.Fatalf("GetPreferences parent err = %v", err)
	}
	if len(gotParent.Events) != 6 {
		t.Fatalf("parent events len = %d, want 6", len(gotParent.Events))
	}

	updated, err := svc.UpdatePreferences(ctx, parent, service.UpdatePreferencesRequest{
		Events: []service.PreferenceUpdate{{Event: domain.EventAttendanceLate, Enabled: true}},
	})
	if err != nil {
		t.Fatalf("UpdatePreferences parent err = %v", err)
	}
	var found bool
	for _, ev := range updated.Events {
		if ev.Event == domain.EventAttendanceLate {
			found = true
			if !ev.Enabled || ev.Default {
				t.Fatalf("updated attendance.late = %+v, want enabled=true default=false", ev)
			}
		}
	}
	if !found {
		t.Fatal("attendance.late missing from parent preferences")
	}

	student := service.Caller{SchoolID: "school-a", UserID: "student-1", Role: rbac.RoleStudent}
	if _, err := svc.UpdatePreferences(ctx, student, service.UpdatePreferencesRequest{
		Events: []service.PreferenceUpdate{{Event: domain.EventAttendanceAbsent, Enabled: true}},
	}); !errors.Is(err, domain.ErrInvalidPreferenceEvent) {
		t.Fatalf("student setting attendance.absent err = %v, want ErrInvalidPreferenceEvent", err)
	}
}
