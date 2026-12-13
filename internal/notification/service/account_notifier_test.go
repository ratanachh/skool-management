package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

type recordingMailer struct {
	mu      sync.Mutex
	sent    []mailer.Message
	tenants []string
	err     error
}

func (m *recordingMailer) SendForTenant(ctx context.Context, tenantID string, msg mailer.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, msg)
	m.tenants = append(m.tenants, tenantID)
	return nil
}

func passwordChangedEvent(t *testing.T, payload map[string]any) eventbus.Event {
	t.Helper()
	evt, err := eventbus.NewEvent(service.EventAuthPasswordChanged, "tenant-greenwood-uuid-001", "auth-service", payload)
	if err != nil {
		t.Fatal(err)
	}
	return evt
}

func TestAccountNotifier_LoginURL(t *testing.T) {
	tests := []struct {
		name      string
		base      string
		hint      string
		subdomain string
		want      string
	}{
		{name: "hint and school", base: "http://localhost:3001", hint: "eyJ1Ijoi.c2ln", subdomain: "greenwood", want: "http://localhost:3001/login?hint=eyJ1Ijoi.c2ln&tenant=greenwood"},
		{name: "trailing slash on base", base: "http://localhost:3001/", hint: "abc.def", subdomain: "greenwood", want: "http://localhost:3001/login?hint=abc.def&tenant=greenwood"},
		{name: "values are query-escaped", base: "https://app.skoolsaas.com", hint: "a&b=c", subdomain: "green wood", want: "https://app.skoolsaas.com/login?hint=a%26b%3Dc&tenant=green+wood"},
		{name: "no hint", base: "http://localhost:3001", subdomain: "greenwood", want: "http://localhost:3001/login?tenant=greenwood"},
		{name: "nothing", base: "http://localhost:3001", want: "http://localhost:3001/login"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := service.NewAccountNotifier(&recordingMailer{}, tt.base).LoginURL(tt.hint, tt.subdomain)
			if got != tt.want {
				t.Errorf("LoginURL = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAccountNotifier_PasswordChangedEmail(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		unlocked   bool
		wantPhrase []string
		dontWant   []string
	}{
		{name: "reset that unlocked the account", method: "reset", unlocked: true, wantPhrase: []string{"was reset", "has been unlocked"}},
		{name: "signed-in change", method: "change", wantPhrase: []string{"was changed"}, dontWant: []string{"unlocked"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &recordingMailer{}
			n := service.NewAccountNotifier(m, "http://localhost:3001")
			err := n.HandleAuthEvent(context.Background(), passwordChangedEvent(t, map[string]any{
				"user_id": "u1", "tenant_id": "tenant-greenwood-uuid-001", "subdomain": "greenwood",
				"username": "parent.mary", "email": "mary.morgan@gmail.com", "full_name": "Mary <b>Morgan</b>",
				"method": tt.method, "unlocked": tt.unlocked, "login_hint": "abc.def",
			}))
			if err != nil {
				t.Fatal(err)
			}
			if len(m.sent) != 1 {
				t.Fatalf("sent %d emails, want 1", len(m.sent))
			}
			if m.tenants[0] != "tenant-greenwood-uuid-001" {
				t.Errorf("sent with the settings of tenant %q, want the user's school", m.tenants[0])
			}
			msg := m.sent[0]
			if msg.To != "mary.morgan@gmail.com" || msg.Subject == "" {
				t.Errorf("message = %+v", msg)
			}
			if !strings.Contains(msg.HTMLBody, `href="http://localhost:3001/login?hint=abc.def&amp;tenant=greenwood"`) {
				t.Errorf("HTML sign-in button doesn't point at the web client login:\n%s", msg.HTMLBody)
			}
			if strings.Contains(msg.HTMLBody, "/ui/console") || strings.Contains(msg.TextBody, "/ui/console") {
				t.Error("email links to the Zitadel console")
			}
			if !strings.Contains(msg.TextBody, "http://localhost:3001/login?hint=abc.def&amp;tenant=greenwood") &&
				!strings.Contains(msg.TextBody, "http://localhost:3001/login?hint=abc.def&tenant=greenwood") {
				t.Errorf("text body missing login link:\n%s", msg.TextBody)
			}
			if strings.Contains(msg.HTMLBody, "login_hint=") || strings.Contains(msg.HTMLBody, "parent.mary&") {
				t.Error("the link must carry only the signed hint, not the username")
			}
			if strings.Contains(msg.HTMLBody, "<b>Morgan</b>") {
				t.Error("user's name isn't HTML-escaped")
			}
			for _, phrase := range tt.wantPhrase {
				if !strings.Contains(msg.TextBody, phrase) || !strings.Contains(msg.HTMLBody, phrase) {
					t.Errorf("missing %q", phrase)
				}
			}
			for _, phrase := range tt.dontWant {
				if strings.Contains(msg.TextBody, phrase) {
					t.Errorf("unexpected %q", phrase)
				}
			}
		})
	}
}

func TestAccountNotifier_FailureHandling(t *testing.T) {
	t.Run("other event types are ignored", func(t *testing.T) {
		m := &recordingMailer{}
		evt, _ := eventbus.NewEvent("auth.user.provisioned.v1", "t", "auth-service", map[string]string{"email": "a@b.c"})
		if err := service.NewAccountNotifier(m, "http://x").HandleAuthEvent(context.Background(), evt); err != nil || len(m.sent) != 0 {
			t.Errorf("err=%v sent=%d", err, len(m.sent))
		}
	})

	t.Run("malformed payload is a permanent failure, so it is dropped rather than retried", func(t *testing.T) {
		m := &recordingMailer{}
		evt := eventbus.Event{ID: "e1", Type: service.EventAuthPasswordChanged, Payload: json.RawMessage(`{not json`)}
		err := service.NewAccountNotifier(m, "http://x").HandleAuthEvent(context.Background(), evt)
		if !errors.Is(err, eventbus.ErrPermanent) {
			t.Errorf("err = %v, want a permanent failure", err)
		}
		if len(m.sent) != 0 {
			t.Errorf("sent %d emails", len(m.sent))
		}
	})

	t.Run("missing email sends nothing", func(t *testing.T) {
		m := &recordingMailer{}
		evt := passwordChangedEvent(t, map[string]any{"user_id": "u1", "username": "x", "method": "reset"})
		if err := service.NewAccountNotifier(m, "http://x").HandleAuthEvent(context.Background(), evt); err != nil || len(m.sent) != 0 {
			t.Errorf("err=%v sent=%d", err, len(m.sent))
		}
	})

	t.Run("email being turned off is acknowledged, not retried", func(t *testing.T) {
		m := &recordingMailer{err: fmt.Errorf("send: %w", mailer.ErrDisabled)}
		if err := service.NewAccountNotifier(m, "http://localhost:3000").HandleAuthEvent(context.Background(), passwordChangedEventForDisabledTest(t)); err != nil {
			t.Errorf("err = %v, want nil so the event doesn't use up its redeliveries", err)
		}
	})
	t.Run("SMTP failure is returned so the bus retries it with backoff", func(t *testing.T) {
		m := &recordingMailer{err: errors.New("connection refused")}
		evt := passwordChangedEvent(t, map[string]any{"user_id": "u1", "username": "x", "email": "a@b.c", "method": "reset"})
		err := service.NewAccountNotifier(m, "http://x").HandleAuthEvent(context.Background(), evt)
		if err == nil {
			t.Fatal("want an error so the email is retried, got nil")
		}
		if errors.Is(err, eventbus.ErrPermanent) {
			t.Errorf("err = %v: a send failure is transient and must not be permanent", err)
		}
	})
}

func passwordChangedEventForDisabledTest(t *testing.T) eventbus.Event {
	t.Helper()
	evt, err := eventbus.NewEvent(service.EventAuthPasswordChanged, "t1", "auth-service", map[string]string{"user_id": "u1", "email": "a@b.c", "username": "a"})
	if err != nil {
		t.Fatal(err)
	}
	return evt
}

type fakePlatformInfo struct {
	name string
	err  error
}

func (f fakePlatformInfo) GetPublicInfo(context.Context) (*platformclient.PublicInfo, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &platformclient.PublicInfo{PlatformName: f.name}, nil
}

func TestAccountNotifier_UsesThePlatformName(t *testing.T) {
	tests := []struct {
		name        string
		source      service.PlatformInfoSource
		wantSubject string
		wantBody    string
	}{
		{name: "configured", source: fakePlatformInfo{name: "Acme Schools"}, wantSubject: "Your Acme Schools password was changed", wantBody: "your Acme Schools account"},
		{name: "not set", source: fakePlatformInfo{name: "  "}, wantSubject: "Your Skool password was changed", wantBody: "your Skool account"},
		{name: "unreadable still sends", source: fakePlatformInfo{err: errors.New("down")}, wantSubject: "Your Skool password was changed", wantBody: "your Skool account"},
		{name: "no line breaks in the subject", source: fakePlatformInfo{name: "Acme\r\nBcc: x@evil.io"}, wantSubject: "Your Acme  Bcc: x@evil.io password was changed", wantBody: "your Acme"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &recordingMailer{}
			n := service.NewAccountNotifier(m, "http://localhost:3001")
			n.UsePlatformName(tt.source)
			if err := n.HandleAuthEvent(context.Background(), passwordChangedEvent(t, map[string]any{
				"user_id": "u1", "tenant_id": "t", "username": "u", "email": "u@x.io", "method": "change",
			})); err != nil {
				t.Fatal(err)
			}
			if len(m.sent) != 1 {
				t.Fatalf("sent %d emails", len(m.sent))
			}
			if m.sent[0].Subject != tt.wantSubject {
				t.Errorf("subject = %q, want %q", m.sent[0].Subject, tt.wantSubject)
			}
			if !strings.Contains(m.sent[0].TextBody, tt.wantBody) || !strings.Contains(m.sent[0].HTMLBody, tt.wantBody) {
				t.Errorf("bodies don't contain %q", tt.wantBody)
			}
		})
	}
}

func TestAccountNotifier_PausedForSchoolsOutOfService(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		status   string
		wantSent bool
	}{
		{name: "an active school's user is emailed", status: "ACTIVE", wantSent: true},
		{name: "a suspended school's user is not emailed", status: "SUSPENDED"},
		{name: "a deactivated school's user is not emailed", status: "DEACTIVATED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := &recordingMailer{}
			gate := tenantclient.NewGate(schoolStatuses{"tenant-greenwood-uuid-001": tt.status}, time.Minute)
			handle := gate.Events("notification-test", service.NewAccountNotifier(m, "http://x").HandleAuthEvent)
			evt := passwordChangedEvent(t, map[string]any{
				"user_id": "u1", "tenant_id": "tenant-greenwood-uuid-001", "subdomain": "greenwood",
				"username": "dara", "email": "dara@example.com", "full_name": "Dara", "method": "self",
			})

			if err := handle(context.Background(), evt); err != nil {
				t.Fatalf("err = %v, want the event acknowledged", err)
			}
			if got := len(m.sent) == 1; got != tt.wantSent {
				t.Fatalf("emails sent = %d, want sent %v", len(m.sent), tt.wantSent)
			}
		})
	}
}
