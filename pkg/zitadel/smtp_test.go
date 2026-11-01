package zitadel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/pkg/zitadel"
)

const fingerprintTestKey = "fingerprint-test-key"

type emailCall struct {
	method, path string
	body         map[string]any
}

// emailServer answers like a live Zitadel v4.19.4. It has no route for updating a provider: updating
// one with a password is what breaks a real instance, so a test doing it should fail.
type emailServer struct {
	mu        sync.Mutex
	providers []map[string]any
	calls     []emailCall
	failOn    string
}

func (s *emailServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.URL.Path == "/admin/v1/email/_search" {
		writeJSON(w, http.StatusOK, map[string]any{"details": map[string]any{}, "result": s.providers})
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	call := r.Method + " " + r.URL.Path
	s.calls = append(s.calls, emailCall{r.Method, r.URL.Path, body})
	switch {
	case s.failOn != "" && strings.Contains(call, s.failOn):
		writeJSON(w, http.StatusInternalServerError, map[string]any{"code": 13, "message": "boom"})
	case r.Method == http.MethodPost && r.URL.Path == "/admin/v1/email/smtp":
		writeJSON(w, http.StatusOK, map[string]any{"id": "new-1", "details": map[string]any{}})
	case r.Method == http.MethodPut:
		t := "a provider must never be updated: on v4.19.4 it silently breaks it"
		writeJSON(w, http.StatusTeapot, map[string]any{"message": t})
	case strings.HasSuffix(r.URL.Path, "/_deactivate") && strings.Contains(r.URL.Path, "already"):
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 9, "message": "SMTP configuration already deactivated (COMMAND-km8g3)", "details": []map[string]any{{"id": "COMMAND-km8g3"}}})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"details": map[string]any{}})
	}
}

func (s *emailServer) client(t *testing.T) *zitadel.Client {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return zitadel.NewClient(srv.URL, "", "", "", "", fakeTokenSource{token: "t"}, "")
}

func (s *emailServer) callList() []string {
	got := make([]string, len(s.calls))
	for i, call := range s.calls {
		got[i] = call.method + " " + call.path
	}
	return got
}

var testProvider = zitadel.SMTPProvider{Host: "smtp.x.io:587", SenderAddress: "a@x.io", SenderName: "X", User: "u", Password: "p", TLS: true}

// descriptionFor learns what Zitadel would store for provider, by syncing it to an empty fake.
func descriptionFor(t *testing.T, provider zitadel.SMTPProvider) string {
	t.Helper()
	s := &emailServer{}
	if err := s.client(t).SyncSMTPProvider(context.Background(), provider, fingerprintTestKey); err != nil {
		t.Fatal(err)
	}
	description, _ := s.calls[0].body["description"].(string)
	return description
}

func TestSyncSMTPProvider(t *testing.T) {
	t.Parallel()
	current := descriptionFor(t, testProvider)
	old := map[string]any{"id": "old-1", "state": "EMAIL_PROVIDER_ACTIVE", "description": "Skool mailpit:1025"}

	tests := []struct {
		name      string
		existing  []map[string]any
		wantCalls []string
	}{
		{name: "nothing yet creates and activates", wantCalls: []string{"POST /admin/v1/email/smtp", "POST /admin/v1/email/new-1/_activate"}},
		{name: "changed settings replace the old provider, removing it last", existing: []map[string]any{old}, wantCalls: []string{"POST /admin/v1/email/smtp", "POST /admin/v1/email/new-1/_activate", "DELETE /admin/v1/email/old-1"}},
		{name: "matching settings change nothing", existing: []map[string]any{{"id": "same", "state": "EMAIL_PROVIDER_ACTIVE", "description": current}}},
		{name: "matching but inactive is just activated", existing: []map[string]any{{"id": "same", "state": "EMAIL_PROVIDER_INACTIVE", "description": current}}, wantCalls: []string{"POST /admin/v1/email/same/_activate"}},
		{name: "matching, with a leftover beside it, removes the leftover", existing: []map[string]any{{"id": "same", "state": "EMAIL_PROVIDER_ACTIVE", "description": current}, {"id": "left", "state": "EMAIL_PROVIDER_INACTIVE", "description": "other"}}, wantCalls: []string{"DELETE /admin/v1/email/left"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := &emailServer{providers: tt.existing}
			if err := s.client(t).SyncSMTPProvider(context.Background(), testProvider, fingerprintTestKey); err != nil {
				t.Fatal(err)
			}
			if got := s.callList(); strings.Join(got, ",") != strings.Join(tt.wantCalls, ",") {
				t.Errorf("calls = %v, want %v", got, tt.wantCalls)
			}
		})
	}
}

func TestSyncSMTPProvider_CreatesWithEverySetting(t *testing.T) {
	t.Parallel()
	s := &emailServer{}
	if err := s.client(t).SyncSMTPProvider(context.Background(), testProvider, fingerprintTestKey); err != nil {
		t.Fatal(err)
	}
	body := s.calls[0].body
	if body["host"] != "smtp.x.io:587" || body["senderAddress"] != "a@x.io" || body["senderName"] != "X" || body["user"] != "u" || body["password"] != "p" || body["tls"] != true {
		t.Errorf("body = %v", body)
	}
}

func TestSyncSMTPProvider_FingerprintNoticesEveryField(t *testing.T) {
	t.Parallel()
	base := descriptionFor(t, testProvider)
	if strings.Contains(base, testProvider.Password) && len(testProvider.Password) > 3 {
		t.Errorf("description reveals the password: %q", base)
	}
	changes := map[string]func(p *zitadel.SMTPProvider){
		"host":     func(p *zitadel.SMTPProvider) { p.Host = "other:25" },
		"sender":   func(p *zitadel.SMTPProvider) { p.SenderAddress = "b@x.io" },
		"name":     func(p *zitadel.SMTPProvider) { p.SenderName = "Y" },
		"user":     func(p *zitadel.SMTPProvider) { p.User = "v" },
		"password": func(p *zitadel.SMTPProvider) { p.Password = "q" },
		"tls":      func(p *zitadel.SMTPProvider) { p.TLS = false },
	}
	for name, change := range changes {
		changed := testProvider
		change(&changed)
		if descriptionFor(t, changed) == base {
			t.Errorf("changing %s went unnoticed, so it would never reach Zitadel", name)
		}
	}
	// Moving text between fields must count as a change.
	a, b := testProvider, testProvider
	a.User, a.Password = "ab", "c"
	b.User, b.Password = "a", "bc"
	if descriptionFor(t, a) == descriptionFor(t, b) {
		t.Error("fields must be delimited")
	}

	s := &emailServer{}
	if err := s.client(t).SyncSMTPProvider(context.Background(), testProvider, "another-key"); err != nil {
		t.Fatal(err)
	}
	if s.calls[0].body["description"] == base {
		t.Error("the fingerprint must depend on the key, or a provider list could be used to test password guesses")
	}
}

func TestSyncSMTPProvider_FailuresKeepTheOldProvider(t *testing.T) {
	t.Parallel()
	old := []map[string]any{{"id": "old-1", "state": "EMAIL_PROVIDER_ACTIVE", "description": "Skool mailpit:1025"}}
	for _, failOn := range []string{"/admin/v1/email/smtp", "_activate"} {
		s := &emailServer{providers: old, failOn: failOn}
		if err := s.client(t).SyncSMTPProvider(context.Background(), testProvider, fingerprintTestKey); err == nil {
			t.Errorf("failing %s: expected an error", failOn)
		}
		for _, call := range s.callList() {
			if strings.HasPrefix(call, "DELETE") {
				t.Errorf("failing %s still removed the working provider", failOn)
			}
		}
	}
}

func TestDisableSMTP(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		existing  []map[string]any
		failOn    string
		wantCalls int
		wantErr   bool
	}{
		{name: "deactivates the active one", existing: []map[string]any{{"id": "a", "state": "EMAIL_PROVIDER_ACTIVE"}, {"id": "b", "state": "EMAIL_PROVIDER_INACTIVE"}}, wantCalls: 1},
		{name: "nothing active is fine", existing: []map[string]any{{"id": "b", "state": "EMAIL_PROVIDER_INACTIVE"}}},
		{name: "no providers is fine"},
		{name: "already deactivated, as a stale read can report, is fine", existing: []map[string]any{{"id": "already", "state": "EMAIL_PROVIDER_ACTIVE"}}, wantCalls: 1},
		{name: "a real failure is returned", existing: []map[string]any{{"id": "a", "state": "EMAIL_PROVIDER_ACTIVE"}}, failOn: "_deactivate", wantCalls: 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := &emailServer{providers: tt.existing, failOn: tt.failOn}
			err := s.client(t).DisableSMTP(context.Background())
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if len(s.calls) != tt.wantCalls {
				t.Errorf("calls = %+v, want %d", s.calls, tt.wantCalls)
			}
		})
	}
}
