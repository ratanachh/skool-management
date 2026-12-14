package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

type recordedCall struct {
	method string
	path   string
	auth   string
	body   map[string]any
}

func notificationGateway(t *testing.T, status int, data any) (*client.GatewayClient, func() []recordedCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []recordedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := recordedCall{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")}
		_ = json.NewDecoder(r.Body).Decode(&call.body)
		mu.Lock()
		calls = append(calls, call)
		mu.Unlock()
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status >= 300 {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "push is turned off"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	}))
	t.Cleanup(srv.Close)
	gc := client.NewGatewayClient(&config.Config{GatewayURL: srv.URL}, nil)
	return gc, func() []recordedCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedCall(nil), calls...)
	}
}

func TestGatewayClient_SubscribePushSendsTheSubscription(t *testing.T) {
	t.Parallel()
	gc, calls := notificationGateway(t, http.StatusCreated, map[string]string{"subscription_id": "ps1"})
	sub := domain.PushSubscription{
		Endpoint:       "https://fcm.googleapis.com/fcm/send/abc",
		Keys:           domain.PushKeys{P256dh: "p", Auth: "a"},
		Locale:         "km",
		UserAgentLabel: "Chrome on Android",
	}
	if err := gc.SubscribePush(context.Background(), "tok", sub); err != nil {
		t.Fatalf("SubscribePush: %v", err)
	}
	got := calls()
	if len(got) != 1 || got[0].method != http.MethodPost || got[0].path != "/api/v1/notification/push/subscriptions" {
		t.Fatalf("calls = %+v", got)
	}
	body := got[0].body
	keys, _ := body["keys"].(map[string]any)
	if body["endpoint"] != sub.Endpoint || body["locale"] != "km" || body["user_agent_label"] != "Chrome on Android" || keys["p256dh"] != "p" || keys["auth"] != "a" {
		t.Errorf("body = %v", body)
	}
}

func TestGatewayClient_UnsubscribePush(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{name: "deleted, no body", status: http.StatusNoContent},
		{name: "gateway down", status: http.StatusBadGateway, wantErr: true},
		{name: "server error", status: http.StatusInternalServerError, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, calls := notificationGateway(t, tt.status, nil)
			err := gc.UnsubscribePush(context.Background(), "tok", "https://fcm.googleapis.com/fcm/send/abc")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			got := calls()
			if len(got) != 1 || got[0].method != http.MethodDelete || got[0].path != "/api/v1/notification/push/subscriptions" ||
				got[0].auth != "Bearer tok" || got[0].body["endpoint"] != "https://fcm.googleapis.com/fcm/send/abc" {
				t.Errorf("calls = %+v", got)
			}
		})
	}
}

func TestGatewayClient_NotificationPreferences(t *testing.T) {
	t.Parallel()
	events := []map[string]any{
		{"event": "attendance.absent", "enabled": true, "default": true},
		{"event": "attendance.late", "enabled": true, "default": false},
	}
	gc, calls := notificationGateway(t, http.StatusOK, map[string]any{"events": events})

	prefs, err := gc.GetNotificationPreferences(context.Background(), "tok")
	if err != nil {
		t.Fatalf("GetNotificationPreferences: %v", err)
	}
	if len(prefs) != 2 || prefs[1] != (domain.NotificationPreference{Event: "attendance.late", Enabled: true, Default: false}) {
		t.Errorf("prefs = %+v", prefs)
	}

	saved, err := gc.UpdateNotificationPreference(context.Background(), "tok", "attendance.late", true)
	if err != nil {
		t.Fatalf("UpdateNotificationPreference: %v", err)
	}
	if len(saved) != 2 {
		t.Errorf("saved = %+v", saved)
	}
	got := calls()
	if len(got) != 2 || got[1].method != http.MethodPut || got[1].path != "/api/v1/notification/preferences" {
		t.Fatalf("calls = %+v", got)
	}
	sent, _ := got[1].body["events"].([]any)
	if len(sent) != 1 {
		t.Fatalf("sent events = %v", got[1].body)
	}
	first, _ := sent[0].(map[string]any)
	if first["event"] != "attendance.late" || first["enabled"] != true {
		t.Errorf("sent = %v", first)
	}
}
