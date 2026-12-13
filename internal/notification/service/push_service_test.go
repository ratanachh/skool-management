package service_test

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

type memPushRepo struct {
	subs  map[string]*domain.PushSubscription
	prefs map[string][]domain.NotificationPreference
}

func newMemPushRepo() *memPushRepo {
	return &memPushRepo{
		subs:  make(map[string]*domain.PushSubscription),
		prefs: make(map[string][]domain.NotificationPreference),
	}
}

func (r *memPushRepo) UpsertSubscription(_ context.Context, sub *domain.PushSubscription) error {
	if existing, ok := r.subs[sub.Endpoint]; ok && existing.SchoolID != sub.SchoolID {
		return domain.ErrPushEndpointConflict
	}
	cp := *sub
	r.subs[sub.Endpoint] = &cp
	return nil
}

func (r *memPushRepo) ListSubscriptions(_ context.Context, schoolID string, userID string) ([]domain.PushSubscription, error) {
	out := make([]domain.PushSubscription, 0)
	for _, s := range r.subs {
		if s.SchoolID == schoolID && s.UserID == userID {
			out = append(out, *s)
		}
	}
	return out, nil
}

func (r *memPushRepo) DeleteSubscription(_ context.Context, schoolID string, userID string, endpoint string) error {
	s, ok := r.subs[endpoint]
	if !ok || s.SchoolID != schoolID || s.UserID != userID {
		return domain.ErrPushSubscriptionMissing
	}
	delete(r.subs, endpoint)
	return nil
}

func (r *memPushRepo) GetPreferences(_ context.Context, schoolID string, userID string) ([]domain.NotificationPreference, error) {
	return r.prefs[schoolID+":"+userID], nil
}

func (r *memPushRepo) SetPreferences(_ context.Context, schoolID string, userID string, prefs []domain.NotificationPreferenceItem) error {
	rows := make([]domain.NotificationPreference, 0, len(prefs))
	for _, p := range prefs {
		rows = append(rows, domain.NotificationPreference{SchoolID: schoolID, UserID: userID, Event: p.Event, Enabled: p.Enabled})
	}
	r.prefs[schoolID+":"+userID] = rows
	return nil
}

func TestPushService_SubscribeAndPreferences(t *testing.T) {
	repo := newMemPushRepo()
	svc := service.NewPushService(repo, config.WebPushConfig{
		PublicKey:  "BPubKeyExample",
		PrivateKey: "SUPER_SECRET_PRIVATE_KEY",
		KeyID:      "kid-1",
		Subject:    "https://example.invalid/push-contact",
	})
	ctx := context.Background()
	p256dh := base64.RawURLEncoding.EncodeToString(make([]byte, 65))
	auth := base64.RawURLEncoding.EncodeToString(make([]byte, 16))

	if svc.VAPIDPublicKey() != "BPubKeyExample" {
		t.Fatalf("unexpected public key %q", svc.VAPIDPublicKey())
	}

	// Teacher cannot subscribe.
	_, err := svc.Subscribe(ctx, "sch-a", "u-1", "TEACHER", service.SubscribePushRequest{
		Endpoint: "https://fcm.googleapis.com/fcm/send/1", P256DH: p256dh, Auth: auth,
	})
	if !errors.Is(err, domain.ErrPushRoleForbidden) {
		t.Fatalf("expected ErrPushRoleForbidden, got %v", err)
	}

	// Parent subscribes in school A.
	sub, err := svc.Subscribe(ctx, "sch-a", "u-1", "PARENT", service.SubscribePushRequest{
		Endpoint: "https://fcm.googleapis.com/fcm/send/1", P256DH: p256dh, Auth: auth, Locale: "km",
	})
	if err != nil {
		t.Fatalf("Subscribe parent: %v", err)
	}
	if sub.Role != "PARENT" || sub.P256DH != "" || sub.Auth != "" {
		t.Fatalf("unexpected subscription return: %+v", sub)
	}

	// Cross-tenant conflict on same endpoint in school B.
	_, err = svc.Subscribe(ctx, "sch-b", "u-2", "STUDENT", service.SubscribePushRequest{
		Endpoint: "https://fcm.googleapis.com/fcm/send/1", P256DH: p256dh, Auth: auth,
	})
	if !errors.Is(err, domain.ErrPushEndpointConflict) {
		t.Fatalf("expected ErrPushEndpointConflict, got %v", err)
	}

	// Preferences defaults & update.
	prefs, err := svc.GetPreferences(ctx, "sch-a", "u-1", "PARENT")
	if err != nil || len(prefs) != 6 {
		t.Fatalf("GetPreferences PARENT: %+v, err=%v", prefs, err)
	}
	if got, _ := svc.GetPreferences(ctx, "sch-a", "u-9", "TEACHER"); len(got) != 0 {
		t.Fatalf("expected 0 prefs for TEACHER, got %d", len(got))
	}
}
