package handler_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/handler"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/middleware"
)

type fakePushRepo struct {
	subs  map[string]*domain.PushSubscription
	prefs map[string][]domain.NotificationPreference
}

func newFakePushRepo() *fakePushRepo {
	return &fakePushRepo{
		subs:  make(map[string]*domain.PushSubscription),
		prefs: make(map[string][]domain.NotificationPreference),
	}
}

func (r *fakePushRepo) UpsertSubscription(_ context.Context, sub *domain.PushSubscription) error {
	if existing, ok := r.subs[sub.Endpoint]; ok && existing.SchoolID != sub.SchoolID {
		return domain.ErrPushEndpointConflict
	}
	cp := *sub
	r.subs[sub.Endpoint] = &cp
	return nil
}

func (r *fakePushRepo) ListSubscriptions(_ context.Context, schoolID string, userID string) ([]domain.PushSubscription, error) {
	out := make([]domain.PushSubscription, 0)
	for _, s := range r.subs {
		if s.SchoolID == schoolID && s.UserID == userID {
			out = append(out, *s)
		}
	}
	return out, nil
}

func (r *fakePushRepo) DeleteSubscription(_ context.Context, schoolID string, userID string, endpoint string) error {
	s, ok := r.subs[endpoint]
	if !ok || s.SchoolID != schoolID || s.UserID != userID {
		return domain.ErrPushSubscriptionMissing
	}
	delete(r.subs, endpoint)
	return nil
}

func (r *fakePushRepo) GetPreferences(_ context.Context, schoolID string, userID string) ([]domain.NotificationPreference, error) {
	return r.prefs[schoolID+":"+userID], nil
}

func (r *fakePushRepo) SetPreferences(_ context.Context, schoolID string, userID string, prefs []domain.NotificationPreferenceItem) error {
	rows := make([]domain.NotificationPreference, 0, len(prefs))
	for _, p := range prefs {
		rows = append(rows, domain.NotificationPreference{SchoolID: schoolID, UserID: userID, Event: p.Event, Enabled: p.Enabled})
	}
	r.prefs[schoolID+":"+userID] = rows
	return nil
}

func newPushTestApp(repo domain.PushRepository) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Test-School", "school-a"))
		c.Locals(middleware.LocalUserID, c.Get("X-Test-User", "user-1"))
		c.Locals(middleware.LocalUserRole, c.Get("X-Test-Role", "PARENT"))
		return c.Next()
	})
	svc := service.NewPushService(repo, config.WebPushConfig{
		PublicKey:  "BTestVapidPublicKey",
		PrivateKey: "SECRET_PRIVATE_KEY_MUST_NOT_LEAK",
		Subject:    "https://example.invalid/push-contact",
	})
	handler.NewPushHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

func TestPushHTTPHandler_EndpointsAndIsolation(t *testing.T) {
	app := newPushTestApp(newFakePushRepo())
	p256dh := base64.RawURLEncoding.EncodeToString(make([]byte, 65))
	auth := base64.RawURLEncoding.EncodeToString(make([]byte, 16))

	// VAPID public key returns public key only, never private key or subject.
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/notification/push/vapid-public-key", nil))
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("GET vapid-public-key: status=%d err=%v", res.StatusCode, err)
	}
	var keyBody bytes.Buffer
	_, _ = keyBody.ReadFrom(res.Body)
	if !strings.Contains(keyBody.String(), "BTestVapidPublicKey") || strings.Contains(keyBody.String(), "SECRET_PRIVATE_KEY") {
		t.Fatalf("unexpected vapid key response: %s", keyBody.String())
	}

	// Invalid endpoint returns 400.
	badBody, _ := json.Marshal(map[string]string{
		"endpoint": "https://evil.example.com/push",
		"p256dh":   p256dh,
		"auth":     auth,
	})
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/notification/push/subscriptions", bytes.NewReader(badBody))
	reqBad.Header.Set("Content-Type", "application/json")
	resBad, _ := app.Test(reqBad)
	if resBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed host, got %d", resBad.StatusCode)
	}

	// Parent subscribes in school A -> 201.
	goodBody, _ := json.Marshal(map[string]string{
		"endpoint": "https://fcm.googleapis.com/fcm/send/dev-1",
		"p256dh":   p256dh,
		"auth":     auth,
	})
	reqGood := httptest.NewRequest(http.MethodPost, "/api/v1/notification/push/subscriptions", bytes.NewReader(goodBody))
	reqGood.Header.Set("Content-Type", "application/json")
	resGood, _ := app.Test(reqGood)
	if resGood.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for valid subscribe, got %d", resGood.StatusCode)
	}

	// Cross-tenant conflict in school B -> 409.
	reqConflict := httptest.NewRequest(http.MethodPost, "/api/v1/notification/push/subscriptions", bytes.NewReader(goodBody))
	reqConflict.Header.Set("Content-Type", "application/json")
	reqConflict.Header.Set("X-Test-School", "school-b")
	resConflict, _ := app.Test(reqConflict)
	if resConflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for cross-tenant endpoint conflict, got %d", resConflict.StatusCode)
	}

	// Teacher gets 403 on subscribe.
	reqTeacher := httptest.NewRequest(http.MethodPost, "/api/v1/notification/push/subscriptions", bytes.NewReader(goodBody))
	reqTeacher.Header.Set("Content-Type", "application/json")
	reqTeacher.Header.Set("X-Test-Role", "TEACHER")
	resTeacher, _ := app.Test(reqTeacher)
	if resTeacher.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for teacher subscribe, got %d", resTeacher.StatusCode)
	}
}
