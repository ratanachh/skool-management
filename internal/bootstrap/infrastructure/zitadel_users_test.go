package infrastructure_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
)

// usersSend answers the user calls: the user search with searchStatus (and the user u-1 when it is
// 200 and exists), and everything else with 200. It records each call.
type usersSend struct {
	mu           sync.Mutex
	searchStatus int
	exists       bool
	grants       string // the grant search's answer
	calls        []string
	bodies       map[string]string
}

func (s *usersSend) send(_ context.Context, method string, url string, _ string, body []byte) (int, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	call := method + " " + strings.TrimPrefix(url, "http://zitadel")
	s.calls = append(s.calls, call)
	if s.bodies == nil {
		s.bodies = map[string]string{}
	}
	s.bodies[call] = string(body)
	switch call {
	case "POST /v2/users":
		if s.searchStatus != http.StatusOK {
			return s.searchStatus, []byte(`{"message":"unavailable"}`), nil
		}
		if s.exists {
			return http.StatusOK, []byte(`{"result":[{"userId":"u-1"}]}`), nil
		}
		return http.StatusOK, []byte(`{"result":[]}`), nil
	case "POST /v2/users/human":
		return http.StatusOK, []byte(`{"userId":"u-1"}`), nil
	case "POST /management/v1/users/grants/_search":
		return http.StatusOK, []byte(s.grants), nil
	}
	return http.StatusOK, []byte(`{}`), nil
}

func ensureUser(t *testing.T, s *usersSend) (string, error) {
	t.Helper()
	users := infrastructure.NewZitadelAdmin("http://zitadel", s.send).Users("svc-token", "proj-1")
	return users.EnsureUser(context.Background(), "root", "root@x.io", "Root", "Admin", "S3cret!pass", "SUPER_ADMIN",
		map[string]any{"tenant_id": "platform", "tenant_subdomain": "admin"})
}

// A user search Zitadel could not answer stops the call as a transient error, rather than going on
// to create a user that may exist.
func TestEnsureUser_DoesNotCreateWhenTheSearchFails(t *testing.T) {
	t.Parallel()
	s := &usersSend{searchStatus: http.StatusServiceUnavailable}
	_, err := ensureUser(t, s)
	if err == nil || !domain.IsTransient(err) {
		t.Fatalf("err = %v, want a transient error", err)
	}
	if len(s.calls) != 1 {
		t.Errorf("calls = %v, want only the search", s.calls)
	}
	if strings.Contains(err.Error(), "S3cret!pass") {
		t.Errorf("the error shows the password: %v", err)
	}
}

// A user who exists (left by an earlier run that stopped after creating them) gets their metadata
// set and their grant put right, without being created again or their password touched.
func TestEnsureUser_CompletesAUserWhoExists(t *testing.T) {
	t.Parallel()
	s := &usersSend{searchStatus: http.StatusOK, exists: true, grants: `{"result":[{"id":"g-1","roleKeys":["TEACHER"]}]}`}
	id, err := ensureUser(t, s)
	if err != nil || id != "u-1" {
		t.Fatalf("id, err = %q, %v", id, err)
	}
	want := []string{
		"POST /v2/users",
		"POST /v2/users/u-1/metadata",
		"POST /management/v1/users/grants/_search",
		"PUT /management/v1/users/u-1/grants/g-1",
	}
	if strings.Join(s.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls = %v\nwant    %v", s.calls, want)
	}
	if body := s.bodies["POST /v2/users/u-1/metadata"]; !strings.Contains(body, `"key":"tenant_id"`) || !strings.Contains(body, `"key":"role"`) {
		t.Errorf("metadata body = %s", body)
	}
}
