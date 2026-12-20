package handler_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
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
	"github.com/ratanachh/skool-management/pkg/rbac"
)

type stubPushRepo struct {
	subs  map[string]*domain.PushSubscription
	prefs map[string][]domain.NotificationPreferenceRecord
}

func newStubPushRepo() *stubPushRepo {
	return &stubPushRepo{
		subs:  make(map[string]*domain.PushSubscription),
		prefs: make(map[string][]domain.NotificationPreferenceRecord),
	}
}

func (r *stubPushRepo) UpsertPushSubscription(_ context.Context, sub *domain.PushSubscription) (domain.UpsertPushSubscriptionOutcome, error) {
	existing, ok := r.subs[sub.Endpoint]
	if !ok {
		cp := *sub
		r.subs[sub.Endpoint] = &cp
		return domain.PushSubscriptionCreated, nil
	}
	if existing.SchoolID != sub.SchoolID {
		return 0, domain.ErrPushEndpointConflict
	}
	if existing.UserID == sub.UserID {
		sub.ID = existing.ID
		sub.CreatedAt = existing.CreatedAt
		cp := *sub
		r.subs[sub.Endpoint] = &cp
		return domain.PushSubscriptionUpdated, nil
	}
	cp := *sub
	r.subs[sub.Endpoint] = &cp
	return domain.PushSubscriptionCreated, nil
}

func (r *stubPushRepo) DeletePushSubscription(_ context.Context, schoolID string, userID string, endpoint string) error {
	if existing, ok := r.subs[endpoint]; ok && existing.SchoolID == schoolID && existing.UserID == userID {
		delete(r.subs, endpoint)
	}
	return nil
}

func (r *stubPushRepo) ListPushSubscriptions(_ context.Context, schoolID string, userID string) ([]domain.PushSubscriptionSummary, error) {
	out := []domain.PushSubscriptionSummary{}
	for _, s := range r.subs {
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

func (r *stubPushRepo) GetPreferences(_ context.Context, schoolID string, userID string) ([]domain.NotificationPreferenceRecord, error) {
	return r.prefs[schoolID+"|"+userID], nil
}

func (r *stubPushRepo) SetPreferences(_ context.Context, schoolID string, userID string, prefs []domain.NotificationPreferenceRecord) error {
	key := schoolID + "|" + userID
	r.prefs[key] = append([]domain.NotificationPreferenceRecord(nil), prefs...)
	return nil
}

func makeTestPushApp(repo domain.PushRepository, cfg config.WebPushConfig) *fiber.App {
	app := fiber.New(fiber.Config{Immutable: true})
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Test-School", "school-a"))
		c.Locals(middleware.LocalUserID, c.Get("X-Test-User", "user-1"))
		c.Locals(middleware.LocalUserRole, c.Get("X-Test-Role", string(rbac.RoleParent)))
		return c.Next()
	})
	svc := service.NewPushService(repo, cfg, log.New(io.Discard, "", 0))
	h := handler.NewPushHTTPHandler(svc)
	h.RegisterRoutes(app.Group("/api/v1"))
	return app
}

func validVAPIDAndKeys(t *testing.T) (config.WebPushConfig, string, string) {
	t.Helper()
	vapidPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	subPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authBytes := make([]byte, 16)
	if _, err := rand.Read(authBytes); err != nil {
		t.Fatal(err)
	}
	return config.WebPushConfig{
			VAPIDPublicKey:  base64.RawURLEncoding.EncodeToString(vapidPriv.PublicKey().Bytes()),
			VAPIDPrivateKey: base64.RawURLEncoding.EncodeToString(vapidPriv.Bytes()),
			Subject:         "https://push.school.example/contact",
		},
		base64.RawURLEncoding.EncodeToString(subPriv.PublicKey().Bytes()),
		base64.RawURLEncoding.EncodeToString(authBytes)
}

func doPushReq(t *testing.T, app *fiber.App, method string, path string, school string, user string, role string, body any) (*http.Response, string) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-School", school)
	req.Header.Set("X-Test-User", user)
	req.Header.Set("X-Test-Role", role)
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(raw)
}

func TestPushHTTPHandler_PublicKeyAndDisabledMode(t *testing.T) {
	t.Parallel()
	cfg, _, _ := validVAPIDAndKeys(t)
	enabledApp := makeTestPushApp(newStubPushRepo(), cfg)

	resp, body := doPushReq(t, enabledApp, http.MethodGet, "/api/v1/notification/push/public-key", "school-a", "p1", string(rbac.RoleParent), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET public-key status = %d, want 200: %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, cfg.VAPIDPublicKey) || strings.Contains(body, cfg.VAPIDPrivateKey) || strings.Contains(body, cfg.Subject) {
		t.Fatalf("unexpected public-key body: %s", body)
	}

	// Teacher and admin are 403.
	for _, role := range []rbac.Role{rbac.RoleTeacher, rbac.RoleSchoolAdmin} {
		resp, _ = doPushReq(t, enabledApp, http.MethodGet, "/api/v1/notification/push/public-key", "school-a", "u1", string(role), nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("GET public-key role %s status = %d, want 403", role, resp.StatusCode)
		}
	}

	// Disabled mode returns 503 on GET public-key, POST/GET subscriptions, GET/PUT preferences, and 204 on DELETE.
	disabledApp := makeTestPushApp(newStubPushRepo(), config.WebPushConfig{})
	for _, tc := range []struct {
		method string
		path   string
		body   any
		want   int
	}{
		{http.MethodGet, "/api/v1/notification/push/public-key", nil, http.StatusServiceUnavailable},
		{http.MethodPost, "/api/v1/notification/push/subscriptions", map[string]any{}, http.StatusServiceUnavailable},
		{http.MethodGet, "/api/v1/notification/push/subscriptions", nil, http.StatusServiceUnavailable},
		{http.MethodGet, "/api/v1/notification/preferences", nil, http.StatusServiceUnavailable},
		{http.MethodPut, "/api/v1/notification/preferences", map[string]any{}, http.StatusServiceUnavailable},
		{http.MethodDelete, "/api/v1/notification/push/subscriptions", map[string]any{"endpoint": "https://fcm.googleapis.com/x"}, http.StatusNoContent},
	} {
		resp, _ := doPushReq(t, disabledApp, tc.method, tc.path, "school-a", "p1", string(rbac.RoleParent), tc.body)
		if resp.StatusCode != tc.want {
			t.Fatalf("disabled %s %s status = %d, want %d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}
}

func TestPushHTTPHandler_SubscriptionsLifecycleAndValidation(t *testing.T) {
	t.Parallel()
	cfg, p256dh, auth := validVAPIDAndKeys(t)
	repo := newStubPushRepo()
	app := makeTestPushApp(repo, cfg)

	endpoint := "https://fcm.googleapis.com/fcm/send/dev-1"
	payload := map[string]any{
		"endpoint":         endpoint,
		"keys":             map[string]string{"p256dh": p256dh, "auth": auth},
		"locale":           "km",
		"user_agent_label": "Chrome on Android",
		// Attempted spoofing in body must be ignored; middleware locals win.
		"school_id": "school-spoofed",
		"user_id":   "user-spoofed",
		"role":      "TEACHER",
	}

	resp, body := doPushReq(t, app, http.MethodPost, "/api/v1/notification/push/subscriptions", "school-a", "parent-1", string(rbac.RoleParent), payload)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST subscribe status = %d, want 201: %s", resp.StatusCode, body)
	}
	if repo.subs[endpoint].SchoolID != "school-a" || repo.subs[endpoint].UserID != "parent-1" || repo.subs[endpoint].Role != rbac.RoleParent {
		t.Fatalf("stored sub used spoofed identity: %+v", repo.subs[endpoint])
	}

	// Re-post by same caller -> 200.
	resp, _ = doPushReq(t, app, http.MethodPost, "/api/v1/notification/push/subscriptions", "school-a", "parent-1", string(rbac.RoleParent), payload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-POST same caller status = %d, want 200", resp.StatusCode)
	}

	// Cross-school conflict -> 409.
	resp, _ = doPushReq(t, app, http.MethodPost, "/api/v1/notification/push/subscriptions", "school-b", "parent-2", string(rbac.RoleParent), payload)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("cross-school conflict status = %d, want 409", resp.StatusCode)
	}

	// List in school-a returns summary without endpoint or keys; list in school-b returns empty.
	resp, body = doPushReq(t, app, http.MethodGet, "/api/v1/notification/push/subscriptions", "school-a", "parent-1", string(rbac.RoleParent), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET subscriptions status = %d, want 200", resp.StatusCode)
	}
	if strings.Contains(body, endpoint) || strings.Contains(body, p256dh) || strings.Contains(body, auth) {
		t.Fatalf("GET subscriptions leaked endpoint or keys: %s", body)
	}
	resp, body = doPushReq(t, app, http.MethodGet, "/api/v1/notification/push/subscriptions", "school-b", "parent-1", string(rbac.RoleParent), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "[]") {
		t.Fatalf("GET subscriptions school-b status=%d body=%s, want empty list", resp.StatusCode, body)
	}

	// Validation 400 cases.
	badCases := []map[string]any{
		{"endpoint": "http://fcm.googleapis.com/x", "keys": map[string]string{"p256dh": p256dh, "auth": auth}},
		{"endpoint": "https://127.0.0.1/x", "keys": map[string]string{"p256dh": p256dh, "auth": auth}},
		{"endpoint": "https://evil.example/x", "keys": map[string]string{"p256dh": p256dh, "auth": auth}},
		{"endpoint": endpoint, "keys": map[string]string{"p256dh": "short", "auth": auth}},
		{"endpoint": endpoint, "keys": map[string]string{"p256dh": p256dh, "auth": auth}, "locale": "fr"},
		{"endpoint": endpoint, "keys": map[string]string{"p256dh": p256dh, "auth": auth}, "user_agent_label": strings.Repeat("a", 65)},
	}
	for i, bad := range badCases {
		resp, _ = doPushReq(t, app, http.MethodPost, "/api/v1/notification/push/subscriptions", "school-a", "parent-1", string(rbac.RoleParent), bad)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("badCase %d status = %d, want 400", i, resp.StatusCode)
		}
	}

	// DELETE idempotency.
	resp, _ = doPushReq(t, app, http.MethodDelete, "/api/v1/notification/push/subscriptions", "school-a", "parent-1", string(rbac.RoleParent), map[string]string{"endpoint": endpoint})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", resp.StatusCode)
	}
}

func TestPushHTTPHandler_Preferences(t *testing.T) {
	t.Parallel()
	cfg, _, _ := validVAPIDAndKeys(t)
	app := makeTestPushApp(newStubPushRepo(), cfg)

	resp, body := doPushReq(t, app, http.MethodGet, "/api/v1/notification/preferences", "school-a", "student-1", string(rbac.RoleStudent), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "exam.published") || strings.Contains(body, "attendance.absent") {
		t.Fatalf("student GET preferences status=%d body=%s", resp.StatusCode, body)
	}

	resp, _ = doPushReq(t, app, http.MethodPut, "/api/v1/notification/preferences", "school-a", "student-1", string(rbac.RoleStudent), map[string]any{
		"events": []map[string]any{{"event": "attendance.absent", "enabled": true}},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("student PUT parent-only event status = %d, want 400", resp.StatusCode)
	}

	resp, body = doPushReq(t, app, http.MethodPut, "/api/v1/notification/preferences", "school-a", "student-1", string(rbac.RoleStudent), map[string]any{
		"events": []map[string]any{{"event": "notice.posted", "enabled": false}},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"enabled":false`) {
		t.Fatalf("student PUT notice.posted status=%d body=%s", resp.StatusCode, body)
	}
}
