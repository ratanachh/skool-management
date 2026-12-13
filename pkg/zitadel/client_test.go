package zitadel_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

// fakeTokenSource satisfies zitadel.TokenSource with a fixed token, standing in for
// *zitadel.ServiceAccountTokenSource (which needs a real machine key file) in these tests.
type fakeTokenSource struct{ token string }

func (f fakeTokenSource) Token(context.Context) (string, error) { return f.token, nil }

// fakeZitadel stands in for the handful of Zitadel v2 endpoints pkg/zitadel.Client calls,
// implementing the documented request/response contract confirmed in this session's research
// (session create/patch, auth-request finalize, token exchange, user create/metadata).
type fakeZitadel struct {
	mux *http.ServeMux

	wantPassword      string              // "wrong" to simulate a failed password check
	existingUsernames map[string]string   // username -> userId, for GetUserByUsername/EnsureUser
	emails            map[string][]string // lower-cased email -> userIds, for the email search
}

func newFakeZitadel(t *testing.T) *httptest.Server {
	t.Helper()
	f := &fakeZitadel{mux: http.NewServeMux(), wantPassword: "correct-password", existingUsernames: map[string]string{}}
	f.register()
	return httptest.NewServer(f.mux)
}

// newFakeZitadelWithExistingUser is newFakeZitadel plus one pre-existing user, for exercising
// EnsureUser/GetUserByUsername's "already exists, skip create" branch.
func newFakeZitadelWithExistingUser(t *testing.T, username, userID string) *httptest.Server {
	t.Helper()
	f := &fakeZitadel{
		mux:               http.NewServeMux(),
		wantPassword:      "correct-password",
		existingUsernames: map[string]string{username: userID},
	}
	f.register()
	return httptest.NewServer(f.mux)
}

func (f *fakeZitadel) register() {
	f.mux.HandleFunc("/oauth/v2/authorize", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://login.example.com/login?authRequest=V2_areq-1", http.StatusFound)
	})

	f.mux.HandleFunc("/v2/sessions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// Like Zitadel, a loginName check matches usernames only: an email is not found
		// (QUERY-Dfbg2), and a userId check must name a known user.
		var body struct {
			Checks struct {
				User struct {
					LoginName string `json:"loginName"`
					UserID    string `json:"userId"`
				} `json:"user"`
			} `json:"checks"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		known := body.Checks.User.UserID != "" || !strings.Contains(body.Checks.User.LoginName, "@")
		if body.Checks.User.UserID != "" && !f.knownUserID(body.Checks.User.UserID) {
			known = false
		}
		if !known {
			writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "User could not be found (QUERY-Dfbg2)", "details": []map[string]any{{"id": "QUERY-Dfbg2"}}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"sessionId":    "sess-1",
			"sessionToken": "sess-token-1",
		})
	})

	f.mux.HandleFunc("/v2/sessions/sess-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Checks struct {
				Password struct {
					Password string `json:"password"`
				} `json:"password"`
			} `json:"checks"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Checks.Password.Password != f.wantPassword {
			writeJSON(w, http.StatusBadRequest, map[string]any{"code": 3, "message": "Password is invalid (COMMAND-3M0fs)", "details": []map[string]any{{"id": "COMMAND-3M0fs"}}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sessionToken": "sess-token-2"})
	})

	f.mux.HandleFunc("/v2/oidc/auth_requests/V2_areq-1", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"callbackUrl": "https://callback.example.com/cb?code=auth-code-1&state=xyz",
		})
	})

	f.mux.HandleFunc("/oauth/v2/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.FormValue("grant_type") {
		case "authorization_code":
			if r.FormValue("code") != "auth-code-1" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
				return
			}
		case "refresh_token":
			if r.FormValue("refresh_token") != "refresh-1" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
				return
			}
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token":  "access-1",
			"refresh_token": "refresh-1",
			"expires_in":    3600,
			"token_type":    "Bearer",
		})
	})

	// Path confirmed empirically against a live instance: ListUsers is POST /v2/users, not
	// "/v2/users/_search" (that path 405s — see GetUserByUsername's doc comment). Keyed by a
	// mutable f.existingUsernames set so tests can exercise both the "not found, create" and
	// "found, skip create" branches of EnsureUser against the same fake server.
	f.mux.HandleFunc("/v2/users", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Queries []struct {
				UserNameQuery struct {
					UserName string `json:"userName"`
				} `json:"userNameQuery"`
				EmailQuery struct {
					EmailAddress string `json:"emailAddress"`
					Method       string `json:"method"`
				} `json:"emailQuery"`
			} `json:"queries"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Queries) > 0 && body.Queries[0].EmailQuery.EmailAddress != "" {
			q := body.Queries[0].EmailQuery
			if q.Method != "TEXT_QUERY_METHOD_EQUALS_IGNORE_CASE" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"message": "unexpected method " + q.Method})
				return
			}
			found := []map[string]any{}
			for _, id := range f.emails[strings.ToLower(q.EmailAddress)] {
				found = append(found, map[string]any{"userId": id})
			}
			writeJSON(w, http.StatusOK, map[string]any{"result": found})
			return
		}
		username := ""
		if len(body.Queries) > 0 {
			username = body.Queries[0].UserNameQuery.UserName
		}
		if existingID, ok := f.existingUsernames[username]; ok {
			writeJSON(w, http.StatusOK, map[string]any{"result": []map[string]any{
				{"userId": existingID, "username": username},
			}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": []map[string]any{}})
	})

	f.mux.HandleFunc("/v2/users/human", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["username"] == "" || body["username"] == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "username required"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"userId": "user-1"})
	})

	f.mux.HandleFunc("/v2/users/user-1/metadata", func(w http.ResponseWriter, r *http.Request) {
		// Request body shape confirmed empirically against a live instance: a flat array of
		// {key, value} entries — see setUserMetadata's doc comment.
		var body struct {
			Metadata []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"metadata"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var tenantIDValue string
		for _, entry := range body.Metadata {
			if entry.Key == "tenant_id" {
				tenantIDValue = entry.Value
			}
		}
		decoded, err := base64.StdEncoding.DecodeString(tenantIDValue)
		if err != nil || string(decoded) != "tenant-1" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad metadata encoding"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"setDate": "2026-01-01T00:00:00Z"})
	})

	// EnsureUser grants the role on the project; grant_test.go covers the grant logic itself.
	f.mux.HandleFunc("POST /management/v1/users/grants/_search", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{})
	})
	f.mux.HandleFunc("POST /management/v1/users/{userID}/grants", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"userGrantId": "grant-1"})
	})

	f.mux.HandleFunc("/v2/users/user-1/metadata/search", func(w http.ResponseWriter, r *http.Request) {
		// Response shape confirmed empirically against a live instance: entries live under
		// "metadata", not "result" — see GetUserMetadata's doc comment.
		writeJSON(w, http.StatusOK, map[string]any{
			"pagination": map[string]any{"totalResult": "2"},
			"metadata": []map[string]string{
				{"key": "tenant_id", "value": base64.StdEncoding.EncodeToString([]byte("tenant-1"))},
				{"key": "tenant_subdomain", "value": base64.StdEncoding.EncodeToString([]byte("greenwood"))},
			},
		})
	})
}

func (f *fakeZitadel) knownUserID(userID string) bool {
	for _, ids := range f.emails {
		if slices.Contains(ids, userID) {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func TestClient_LoginDirectGrant(t *testing.T) {
	// Deliberately not parallel: both subtests share one httptest.Server closed via defer when
	// this function returns, and a parallel subtest resumes only after its parent returns —
	// making the server close before the subtest's request would land.
	server := newFakeZitadel(t)
	defer server.Close()

	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")

	t.Run("happy path returns tokens", func(t *testing.T) {
		resp, err := client.LoginDirectGrant(context.Background(), "ann", "correct-password")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.AccessToken != "access-1" || resp.RefreshToken != "refresh-1" {
			t.Errorf("unexpected token response: %+v", resp)
		}
	})

	t.Run("wrong password surfaces an error without a token", func(t *testing.T) {
		_, err := client.LoginDirectGrant(context.Background(), "ann", "wrong-password")
		if err == nil {
			t.Fatal("expected error for wrong password, got nil")
		}
	})
}

// TestClient_LoginDirectGrant_ByEmail covers signing in with an email in the username field: Zitadel's
// session API only resolves usernames, so the client looks the email up and signs in by user ID.
func TestClient_LoginDirectGrant_ByEmail(t *testing.T) {
	f := &fakeZitadel{
		mux:               http.NewServeMux(),
		wantPassword:      "correct-password",
		existingUsernames: map[string]string{},
		emails: map[string][]string{
			"sarah.jenkins@greenwood.edu": {"user-sarah"},
			"shared@family.com":           {"user-a", "user-b"},
		},
	}
	f.register()
	server := httptest.NewServer(f.mux)
	defer server.Close()
	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")

	tests := []struct {
		name     string
		login    string
		password string
		wantErr  bool
	}{
		{name: "username still signs in", login: "sarah.teacher", password: "correct-password"},
		{name: "email signs in", login: "sarah.jenkins@greenwood.edu", password: "correct-password"},
		{name: "email is matched ignoring case", login: "Sarah.Jenkins@Greenwood.edu", password: "correct-password"},
		{name: "email with the wrong password fails", login: "sarah.jenkins@greenwood.edu", password: "wrong", wantErr: true},
		{name: "unknown email fails", login: "nobody@greenwood.edu", password: "correct-password", wantErr: true},
		{name: "email shared by two accounts fails rather than guessing", login: "shared@family.com", password: "correct-password", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := client.LoginDirectGrant(context.Background(), tt.login, tt.password)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && resp.AccessToken != "access-1" {
				t.Errorf("unexpected token response: %+v", resp)
			}
		})
	}
}

func TestClient_RefreshToken(t *testing.T) {
	t.Parallel()

	server := newFakeZitadel(t)
	defer server.Close()
	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")

	resp, err := client.RefreshToken(context.Background(), "refresh-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.AccessToken != "access-1" {
		t.Errorf("unexpected token response: %+v", resp)
	}

	if _, err := client.RefreshToken(context.Background(), "not-a-real-refresh-token"); err == nil {
		t.Fatal("expected error for invalid refresh token, got nil")
	}
}

func TestClient_EnsureUser(t *testing.T) {
	t.Parallel()

	server := newFakeZitadel(t)
	defer server.Close()
	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")

	userID, err := client.EnsureUser(context.Background(), "ann", "ann@greenwood.edu", "Ann", "Teacher", "Secr3t!", "TEACHER", map[string]any{
		"tenant_id":        "tenant-1",
		"tenant_subdomain": "greenwood",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if userID != "user-1" {
		t.Errorf("userID = %q, want %q", userID, "user-1")
	}
}

// TestClient_EnsureUser_SkipsCreateWhenAlreadyExists guards the idempotency bug found this
// session: GetUserByUsername's endpoint path was wrong ("/v2/users/_search" 405s on a real
// instance; the correct path is "/v2/users"), so EnsureUser's pre-create existence check always
// failed and every already-provisioned user hit a 409 on create instead of being found and
// skipped. A fake server built with the same wrong assumption couldn't have caught this — it had
// to be confirmed against a live instance (see client.go's doc comment) — but once the real path
// is known, this test pins it down so a regression here fails loudly instead of as a swallowed
// startup warning.
func TestClient_EnsureUser_SkipsCreateWhenAlreadyExists(t *testing.T) {
	t.Parallel()

	server := newFakeZitadelWithExistingUser(t, "ann", "existing-user-1")
	defer server.Close()
	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")

	userID, err := client.EnsureUser(context.Background(), "ann", "ann@greenwood.edu", "Ann", "Teacher", "Secr3t!", "TEACHER", map[string]any{
		"tenant_id":        "tenant-1",
		"tenant_subdomain": "greenwood",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if userID != "existing-user-1" {
		t.Errorf("userID = %q, want %q (expected to find the existing user, not create a new one)", userID, "existing-user-1")
	}
}

func TestClient_GetUserByUsername_NotFound(t *testing.T) {
	t.Parallel()

	server := newFakeZitadel(t)
	defer server.Close()
	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")

	if _, err := client.GetUserByUsername(context.Background(), "", "nobody"); err == nil {
		t.Fatal("expected not-found error, got nil")
	}
}

func TestClient_GetUserMetadata(t *testing.T) {
	t.Parallel()

	server := newFakeZitadel(t)
	defer server.Close()
	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "pat"}, "")

	metadata, err := client.GetUserMetadata(context.Background(), "user-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if metadata["tenant_id"] != "tenant-1" || metadata["tenant_subdomain"] != "greenwood" {
		t.Errorf("unexpected metadata: %+v", metadata)
	}
}

// ensure the httptest server's base URL round-trips without a trailing slash, matching
// NewClient's TrimRight behavior (regression guard for a subtle double-slash bug class).
func TestNewClient_TrimsTrailingSlash(t *testing.T) {
	t.Parallel()
	server := newFakeZitadel(t)
	defer server.Close()

	client := zitadel.NewClient(server.URL+"/", "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "pat"}, "")
	if _, err := client.RefreshToken(context.Background(), "refresh-1"); err != nil {
		t.Fatalf("unexpected error with trailing-slash base URL: %v", err)
	}
}

// Confirms ListUsers calls the correct Users v2 endpoint (POST /v2/users — same path
// GetUserByUsername uses, just without a filtering query) and returns every item in the
// response's "result" array unfiltered, including mixed human/machine users — callers (e.g.
// internal/auth/service.SyncInitialUsers) are responsible for filtering, not this method.
func TestClient_ListUsers(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/users", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"result": []map[string]any{
				{"userId": "u1", "username": "ann", "human": map[string]any{}},
				{"userId": "u2", "username": "service-account", "machine": map[string]any{}},
			},
		})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "pat"}, "")
	users, err := client.ListUsers(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("got %d users, want 2", len(users))
	}
	if users[0]["username"] != "ann" || users[1]["username"] != "service-account" {
		t.Errorf("unexpected users: %+v", users)
	}
}

// TestClient_LoginDirectGrant_ClassifiesFailures pins which failures count as rejected credentials.
// Only those may count towards a user's lockout, so an outage or a misconfiguration must stay
// unmarked. The error bodies are the ones a live v4.19.4 instance returns.
func TestClient_LoginDirectGrant_ClassifiesFailures(t *testing.T) {
	type failure struct {
		status int
		body   string
	}
	const appNotFound = `{"error":"invalid_request","error_description":"Errors.App.NotFound"}`

	tests := []struct {
		name            string
		login           string
		password        string
		fail            map[string]failure // request path -> forced response
		wantCredentials bool
	}{
		{name: "wrong password", login: "ann", password: "wrong", wantCredentials: true},
		{name: "wrong password by email", login: "ann@greenwood.edu", password: "wrong", wantCredentials: true},
		{name: "unknown email", login: "nobody@greenwood.edu", password: "correct-password", wantCredentials: true},
		{name: "email shared by two accounts", login: "shared@family.com", password: "correct-password", wantCredentials: true},
		{name: "unknown username", login: "ghost", password: "correct-password", wantCredentials: true,
			fail: map[string]failure{"/v2/sessions": {404, `{"code":5,"message":"not found","details":[{"id":"QUERY-Dfbg2"}]}`}}},
		{name: "stale client ID", login: "ann", password: "correct-password",
			fail: map[string]failure{"/oauth/v2/authorize": {400, appNotFound}}},
		{name: "session API outage", login: "ann", password: "correct-password",
			fail: map[string]failure{"/v2/sessions": {500, `{"code":13,"message":"internal"}`}}},
		{name: "404 that isn't Zitadel's user-not-found", login: "ann", password: "correct-password",
			fail: map[string]failure{"/v2/sessions": {404, `not found`}}},
		{name: "password check outage", login: "ann", password: "correct-password",
			fail: map[string]failure{"/v2/sessions/sess-1": {500, `{"code":13,"message":"internal"}`}}},
		{name: "email lookup outage", login: "ann@greenwood.edu", password: "correct-password",
			fail: map[string]failure{"/v2/users": {500, `{"code":13,"message":"internal"}`}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeZitadel{
				mux:               http.NewServeMux(),
				wantPassword:      "correct-password",
				existingUsernames: map[string]string{},
				emails: map[string][]string{
					"ann@greenwood.edu": {"user-ann"},
					"shared@family.com": {"user-a", "user-b"},
				},
			}
			f.register()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if failed, ok := tt.fail[r.URL.Path]; ok {
					w.WriteHeader(failed.status)
					_, _ = w.Write([]byte(failed.body))
					return
				}
				f.mux.ServeHTTP(w, r)
			}))
			defer server.Close()
			client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")

			_, err := client.LoginDirectGrant(context.Background(), tt.login, tt.password)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := errors.Is(err, iamclaims.ErrInvalidCredentials); got != tt.wantCredentials {
				t.Errorf("errors.Is(ErrInvalidCredentials) = %v, want %v (err: %v)", got, tt.wantCredentials, err)
			}
		})
	}

	t.Run("unreachable Zitadel", func(t *testing.T) {
		server := httptest.NewServer(http.NotFoundHandler())
		server.Close()
		client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")
		_, err := client.LoginDirectGrant(context.Background(), "ann", "correct-password")
		if err == nil || errors.Is(err, iamclaims.ErrInvalidCredentials) {
			t.Errorf("err = %v, want a failure that isn't rejected credentials", err)
		}
	})
}

func answering(t *testing.T, status int, body string) *zitadel.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v2/users" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"result":[]}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return zitadel.NewClient(srv.URL, "org-1", "proj-1", "client-1", "https://x/cb", fakeTokenSource{token: "t"}, "")
}

func TestClient_RefreshToken_ClassifiesRejection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		status       int
		body         string
		wantRejected bool
	}{
		// Exactly what a live Zitadel v4.19.4 answers to a bad refresh token.
		{name: "zitadel's own rejection", status: 400, body: `{"error":"invalid_request","error_description":"Errors.User.RefreshToken.Invalid"}`, wantRejected: true},
		{name: "the OAuth spec's rejection", status: 400, body: `{"error":"invalid_grant"}`, wantRejected: true},
		// Exactly what it answers when this application is misconfigured: not the user's doing.
		{name: "a misconfigured client", status: 400, body: `{"error":"invalid_client","error_description":"no active client not found"}`},
		{name: "another invalid request", status: 400, body: `{"error":"invalid_request","error_description":"grant_type missing"}`},
		{name: "zitadel failing", status: 500, body: `{"error":"server_error"}`},
		{name: "an unreadable answer", status: 502, body: `<html>bad gateway</html>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := answering(t, tt.status, tt.body).RefreshToken(context.Background(), "old")
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := errors.Is(err, iamclaims.ErrInvalidRefreshToken); got != tt.wantRejected {
				t.Errorf("rejected = %v, want %v (err: %v)", got, tt.wantRejected, err)
			}
		})
	}
	t.Run("zitadel being unreachable isn't a rejection", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		client := zitadel.NewClient(url, "org-1", "proj-1", "client-1", "https://x/cb", fakeTokenSource{token: "t"}, "")
		if _, err := client.RefreshToken(context.Background(), "old"); err == nil || errors.Is(err, iamclaims.ErrInvalidRefreshToken) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestClient_EnsureUser_ClassifiesRejection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		want    error
		wantNot []error
	}{
		// IDs and shapes from a live Zitadel v4.19.4.
		{name: "weak password", status: 400, body: `{"code":3,"message":"Password is too short (COMMA-HuJf6)","details":[{"id":"COMMA-HuJf6"}]}`, want: iamclaims.ErrPasswordPolicyViolation},
		{name: "malformed email has no ID", status: 400, body: `{"code":3,"message":"validation error"}`, want: iamclaims.ErrInvalidUserDetails},
		{name: "already exists", status: 409, body: `{"code":6,"message":"User already exists","details":[{"id":"COMMAND-CtA2h"}]}`, want: iamclaims.ErrUserAlreadyExists},
		{name: "zitadel failing is none of these", status: 500, body: `{"code":13,"message":"internal"}`, wantNot: []error{iamclaims.ErrPasswordPolicyViolation, iamclaims.ErrInvalidUserDetails, iamclaims.ErrUserAlreadyExists}},
		{name: "our own bad permissions are none of these", status: 403, body: `{"code":7,"message":"No matching permissions found"}`, wantNot: []error{iamclaims.ErrPasswordPolicyViolation, iamclaims.ErrInvalidUserDetails, iamclaims.ErrUserAlreadyExists}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := answering(t, tt.status, tt.body).EnsureUser(context.Background(), "ann", "a@b.c", "A", "B", "pw", "TEACHER", map[string]any{"tenant_id": "t", "tenant_subdomain": "s"})
			if err == nil {
				t.Fatal("expected an error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			for _, not := range tt.wantNot {
				if errors.Is(err, not) {
					t.Errorf("err = %v must not be %v", err, not)
				}
			}
		})
	}
}

func TestClient_SetCustomPermissions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		permissions []string
		wantValue   string
	}{
		{name: "a list", permissions: []string{"grades:write", "audit:read"}, wantValue: `["grades:write","audit:read"]`},
		{name: "revoking overwrites with an empty list", wantValue: `[]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var gotPath string
			var body struct {
				Metadata []struct {
					Key   string `json:"key"`
					Value string `json:"value"`
				} `json:"metadata"`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode body: %v", err)
				}
				writeJSON(w, http.StatusOK, map[string]any{"setDate": "2026-11-01T00:00:00Z"})
			}))
			defer srv.Close()
			client := zitadel.NewClient(srv.URL, "", "", "", "", fakeTokenSource{token: "t"}, "")

			if err := client.SetCustomPermissions(context.Background(), "user-1", tt.permissions); err != nil {
				t.Fatalf("SetCustomPermissions: %v", err)
			}
			if gotPath != "/v2/users/user-1/metadata" {
				t.Errorf("path = %q", gotPath)
			}
			if len(body.Metadata) != 1 || body.Metadata[0].Key != iamclaims.MetadataKeyCustomPermissions {
				t.Fatalf("metadata = %+v, want only the custom permissions key", body.Metadata)
			}
			decoded, err := base64.StdEncoding.DecodeString(body.Metadata[0].Value)
			if err != nil || string(decoded) != tt.wantValue {
				t.Errorf("value = %q err=%v, want %q", decoded, err, tt.wantValue)
			}
		})
	}
}

func TestClient_SetCustomPermissions_ReturnsFailures(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"message": "boom"})
	}))
	defer srv.Close()
	client := zitadel.NewClient(srv.URL, "", "", "", "", fakeTokenSource{token: "t"}, "")

	if err := client.SetCustomPermissions(context.Background(), "user-1", []string{"grades:write"}); err == nil {
		t.Fatal("expected the failure to be returned")
	}
}

// grantServer fakes Zitadel's management user-grant endpoints, holding at most one grant for
// user-1 on proj-1. Request shapes match a live v4.19.4 instance.
type grantServer struct {
	mu       sync.Mutex
	roleKeys []string // nil: no grant yet
	creates  int
	updates  int
	failWith int // non-zero: every call fails with this status
}

func (g *grantServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /management/v1/users/grants/_search", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.failWith != 0 {
			writeJSON(w, g.failWith, map[string]any{"code": 13, "message": "boom"})
			return
		}
		var body struct {
			Queries []map[string]map[string]string `json:"queries"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var userID, projectID string
		for _, q := range body.Queries {
			if v, ok := q["userIdQuery"]; ok {
				userID = v["userId"]
			}
			if v, ok := q["projectIdQuery"]; ok {
				projectID = v["projectId"]
			}
		}
		if userID != "user-1" || projectID != "proj-1" || g.roleKeys == nil {
			writeJSON(w, http.StatusOK, map[string]any{"details": map[string]any{}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": []map[string]any{
			{"id": "grant-1", "userId": "user-1", "projectId": "proj-1", "roleKeys": g.roleKeys},
		}})
	})
	mux.HandleFunc("POST /management/v1/users/user-1/grants", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ProjectID string   `json:"projectId"`
			RoleKeys  []string `json:"roleKeys"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.ProjectID != "proj-1" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "wrong project"})
			return
		}
		g.mu.Lock()
		g.roleKeys, g.creates = body.RoleKeys, g.creates+1
		g.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"userGrantId": "grant-1"})
	})
	mux.HandleFunc("PUT /management/v1/users/user-1/grants/grant-1", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RoleKeys []string `json:"roleKeys"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		g.mu.Lock()
		g.roleKeys, g.updates = body.RoleKeys, g.updates+1
		g.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{})
	})
	return mux
}

func TestClient_EnsureUserGrant(t *testing.T) {
	tests := []struct {
		name        string
		projectID   string
		existing    []string
		role        string
		failWith    int
		wantRoles   []string
		wantCreates int
		wantUpdates int
		wantErr     bool
	}{
		{name: "no grant creates one", projectID: "proj-1", role: "TEACHER", wantRoles: []string{"TEACHER"}, wantCreates: 1},
		{name: "matching grant is left alone", projectID: "proj-1", existing: []string{"TEACHER"}, role: "TEACHER", wantRoles: []string{"TEACHER"}},
		{name: "different role is replaced", projectID: "proj-1", existing: []string{"STUDENT"}, role: "TEACHER", wantRoles: []string{"TEACHER"}, wantUpdates: 1},
		{name: "extra roles are reduced to the one role", projectID: "proj-1", existing: []string{"TEACHER", "SCHOOL_ADMIN"}, role: "TEACHER", wantRoles: []string{"TEACHER"}, wantUpdates: 1},
		{name: "no project configured does nothing", role: "TEACHER"},
		{name: "empty role does nothing", projectID: "proj-1"},
		{name: "zitadel error is returned", projectID: "proj-1", role: "TEACHER", failWith: http.StatusInternalServerError, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &grantServer{roleKeys: tt.existing, failWith: tt.failWith}
			srv := httptest.NewServer(g.handler())
			defer srv.Close()
			client := zitadel.NewClient(srv.URL, "", tt.projectID, "", "", fakeTokenSource{token: "t"}, "")

			err := client.EnsureUserGrant(context.Background(), "user-1", tt.role)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			g.mu.Lock()
			defer g.mu.Unlock()
			if !slices.Equal(g.roleKeys, tt.wantRoles) && !(len(g.roleKeys) == 0 && len(tt.wantRoles) == 0) {
				t.Errorf("roles = %v, want %v", g.roleKeys, tt.wantRoles)
			}
			if g.creates != tt.wantCreates || g.updates != tt.wantUpdates {
				t.Errorf("creates=%d updates=%d, want %d/%d", g.creates, g.updates, tt.wantCreates, tt.wantUpdates)
			}
		})
	}
}

// Error bodies captured from a live Zitadel v4.19.4 instance.
const (
	bodyInvalidCode    = `{"code":3,"message":"Code is invalid (CODE-woT0xc)","details":[{"@type":"type.googleapis.com/zitadel.v1.ErrorDetail","id":"CODE-woT0xc","message":"Code is invalid"}]}`
	bodyCodeNotFound   = `{"code":9,"message":"Code not found (COMMAND-2M9fs)","details":[{"@type":"type.googleapis.com/zitadel.v1.ErrorDetail","id":"COMMAND-2M9fs","message":"Code not found"}]}`
	bodyTooShort       = `{"code":3,"message":"Password is too short (DOMAIN-HuJf6)","details":[{"@type":"type.googleapis.com/zitadel.v1.ErrorDetail","id":"DOMAIN-HuJf6","message":"Password is too short"}]}`
	bodyWrongPassword  = `{"code":3,"message":"Password is invalid (COMMAND-3M0fs)","details":[{"@type":"type.googleapis.com/zitadel.v1.CredentialsCheckError","id":"COMMAND-3M0fs","message":"Password is invalid","failedAttempts":1}]}`
	bodyPermissionDeny = `{"code":7,"message":"No matching permissions found (AUTH-5mWD2)","details":[{"id":"AUTH-5mWD2"}]}`
)

// passwordServer records the last request body per path and answers with status/body.
type passwordServer struct {
	status int
	body   string
	paths  []string
	bodies []map[string]any
	auth   []string
}

func (p *passwordServer) handler(w http.ResponseWriter, r *http.Request) {
	var decoded map[string]any
	_ = json.NewDecoder(r.Body).Decode(&decoded)
	p.paths = append(p.paths, r.Method+" "+r.URL.Path)
	p.bodies = append(p.bodies, decoded)
	p.auth = append(p.auth, r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(p.status)
	_, _ = w.Write([]byte(p.body))
}

func newPasswordClient(t *testing.T, status int, body string) (*zitadel.Client, *passwordServer) {
	t.Helper()
	ps := &passwordServer{status: status, body: body}
	srv := httptest.NewServer(http.HandlerFunc(ps.handler))
	t.Cleanup(srv.Close)
	client := zitadel.NewClient(srv.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "service-user-pat"}, "")
	return client, ps
}

func TestRequestPasswordReset_SendsLinkWithTemplate(t *testing.T) {
	client, ps := newPasswordClient(t, http.StatusOK, `{"details":{"sequence":"6"}}`)
	template := "http://localhost:3000/reset-password?subdomain=greenwood&user_id={{.UserID}}&code={{.Code}}"

	if err := client.RequestPasswordReset(context.Background(), "user-1", template); err != nil {
		t.Fatal(err)
	}
	if ps.paths[0] != "POST /v2/users/user-1/password_reset" {
		t.Errorf("path = %s", ps.paths[0])
	}
	if ps.auth[0] != "Bearer service-user-pat" {
		t.Errorf("auth header = %q", ps.auth[0])
	}
	sendLink, _ := ps.bodies[0]["sendLink"].(map[string]any)
	if sendLink["urlTemplate"] != template || sendLink["notificationType"] != "NOTIFICATION_TYPE_Email" {
		t.Errorf("sendLink = %+v", sendLink)
	}
	if _, returnsCode := ps.bodies[0]["returnCode"]; returnsCode {
		t.Error("must never ask Zitadel to return the code to us")
	}
}

func TestSetPassword_RequestShapes(t *testing.T) {
	t.Run("with code", func(t *testing.T) {
		client, ps := newPasswordClient(t, http.StatusOK, `{}`)
		if err := client.SetPasswordWithCode(context.Background(), "user-1", "ABC123", "N3w-Passw0rd!"); err != nil {
			t.Fatal(err)
		}
		if ps.paths[0] != "POST /v2/users/user-1/password" || ps.bodies[0]["verificationCode"] != "ABC123" {
			t.Errorf("request = %s %+v", ps.paths[0], ps.bodies[0])
		}
		newPassword, _ := ps.bodies[0]["newPassword"].(map[string]any)
		if newPassword["password"] != "N3w-Passw0rd!" || newPassword["changeRequired"] != false {
			t.Errorf("newPassword = %+v", newPassword)
		}
	})

	t.Run("with current password", func(t *testing.T) {
		client, ps := newPasswordClient(t, http.StatusOK, `{}`)
		if err := client.ChangePassword(context.Background(), "user-1", "old-pass", "N3w-Passw0rd!"); err != nil {
			t.Fatal(err)
		}
		if ps.bodies[0]["currentPassword"] != "old-pass" {
			t.Errorf("body = %+v", ps.bodies[0])
		}
		if _, hasCode := ps.bodies[0]["verificationCode"]; hasCode {
			t.Error("change-password must not send a verification code")
		}
	})
}

func TestSetPassword_ClassifiesZitadelErrors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		want    error
		wantNot []error
	}{
		{name: "wrong code", status: http.StatusBadRequest, body: bodyInvalidCode, want: iamclaims.ErrInvalidVerificationCode},
		{name: "used or expired code", status: http.StatusNotFound, body: bodyCodeNotFound, want: iamclaims.ErrInvalidVerificationCode},
		{name: "password too short", status: http.StatusBadRequest, body: bodyTooShort, want: iamclaims.ErrPasswordPolicyViolation},
		{name: "wrong current password", status: http.StatusBadRequest, body: bodyWrongPassword, want: iamclaims.ErrInvalidCurrentPassword},
		{
			name: "unrelated error stays unclassified", status: http.StatusForbidden, body: bodyPermissionDeny,
			wantNot: []error{iamclaims.ErrInvalidVerificationCode, iamclaims.ErrPasswordPolicyViolation, iamclaims.ErrInvalidCurrentPassword},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, _ := newPasswordClient(t, tt.status, tt.body)
			err := client.SetPasswordWithCode(context.Background(), "user-1", "ABC123", "N3w-Passw0rd!")
			if err == nil {
				t.Fatal("expected an error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want it to wrap %v", err, tt.want)
			}
			for _, notWant := range tt.wantNot {
				if errors.Is(err, notWant) {
					t.Errorf("err wrongly classified as %v", notWant)
				}
			}
			var apiErr *zitadel.APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.status || apiErr.ID == "" {
				t.Errorf("APIError not preserved in chain: %+v", apiErr)
			}
		})
	}
}

func TestClient_GetUser(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v2/users/{id}", func(w http.ResponseWriter, r *http.Request) {
		// A GET must carry no body (not the JSON literal "null") and no JSON content type.
		if body, _ := io.ReadAll(r.Body); len(body) != 0 || r.Header.Get("Content-Type") != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "unexpected body"})
			return
		}
		switch r.PathValue("id") {
		case "user-1":
			// Response shape of a live v4.19.4 GET /v2/users/{id}.
			writeJSON(w, http.StatusOK, map[string]any{
				"details": map[string]any{"sequence": "3"},
				"user": map[string]any{
					"userId": "user-1", "username": "ann", "state": "USER_STATE_ACTIVE",
					"human": map[string]any{"profile": map[string]any{"displayName": "Ann"}},
				},
			})
		case "empty":
			writeJSON(w, http.StatusOK, map[string]any{"details": map[string]any{}})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "User could not be found"})
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := zitadel.NewClient(srv.URL, "", "", "", "", fakeTokenSource{token: "t"}, "")

	tests := []struct {
		name         string
		userID       string
		wantUsername string
		wantStatus   int // non-zero: expect an *APIError with this status
		wantErr      bool
	}{
		{name: "existing user", userID: "user-1", wantUsername: "ann"},
		{name: "unknown user is a 404 APIError", userID: "ghost", wantStatus: http.StatusNotFound, wantErr: true},
		{name: "response without user", userID: "empty", wantErr: true},
		{name: "empty id", userID: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user, err := client.GetUser(context.Background(), tt.userID)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantStatus != 0 {
				var apiErr *zitadel.APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.wantStatus {
					t.Errorf("err = %v, want APIError with status %d", err, tt.wantStatus)
				}
			}
			if !tt.wantErr && user["username"] != tt.wantUsername {
				t.Errorf("user = %v", user)
			}
		})
	}
}

// failingReader hands out its data, then fails the way a connection cut mid-body does.
type failingReader struct {
	data []byte
	err  error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if len(f.data) == 0 {
		return 0, f.err
	}
	n := copy(p, f.data)
	f.data = f.data[n:]
	return n, nil
}

var errConnectionCut = errors.New("connection cut")

func TestReadResponseBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		reader  io.Reader
		limit   int64
		want    string
		wantErr error
	}{
		{name: "a normal body", reader: strings.NewReader(`{"a":1}`), limit: 64, want: `{"a":1}`},
		{name: "a body of exactly the limit", reader: strings.NewReader("12345"), limit: 5, want: "12345"},
		{name: "an empty body", reader: strings.NewReader(""), limit: 5, want: ""},
		{name: "a body one byte over the limit", reader: strings.NewReader("123456"), limit: 5, wantErr: zitadel.ErrResponseTooLarge},
		{name: "a body that fails mid-read", reader: &failingReader{data: []byte(`{"a":`), err: errConnectionCut}, limit: 64, wantErr: errConnectionCut},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := zitadel.ReadResponseBody(tt.reader, tt.limit)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || got != nil {
					t.Fatalf("got %q, %v; want no body and %v", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || string(got) != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

// countingReader serves size bytes of 'x' and counts how many were read.
type countingReader struct {
	size, read int
}

func (c *countingReader) Read(p []byte) (int, error) {
	if c.read >= c.size {
		return 0, io.EOF
	}
	n := min(len(p), c.size-c.read)
	for i := range p[:n] {
		p[i] = 'x'
	}
	c.read += n
	return n, nil
}

func TestReadResponseBody_StopsReadingPastTheLimit(t *testing.T) {
	t.Parallel()
	r := &countingReader{size: 1 << 20}
	if _, err := zitadel.ReadResponseBody(r, 1024); !errors.Is(err, zitadel.ErrResponseTooLarge) {
		t.Fatalf("err = %v", err)
	}
	if r.read > 1025 {
		t.Fatalf("read %d bytes, want at most 1025", r.read)
	}
}

func TestReadErrorBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		reader  io.Reader
		want    string
		wantErr error
	}{
		{name: "a short body is whole", reader: strings.NewReader(`{"code":5}`), want: `{"code":5}`},
		{name: "a body of exactly the limit is whole", reader: strings.NewReader(strings.Repeat("x", zitadel.MaxErrorBodyBytes)), want: strings.Repeat("x", zitadel.MaxErrorBodyBytes)},
		{name: "a long body is cut to the limit and marked", reader: strings.NewReader(strings.Repeat("x", 10*zitadel.MaxErrorBodyBytes)), want: strings.Repeat("x", zitadel.MaxErrorBodyBytes) + "…(truncated)"},
		{name: "a body that fails mid-read is an error", reader: &failingReader{data: []byte("bo"), err: errConnectionCut}, wantErr: errConnectionCut},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := zitadel.ReadErrorBody(tt.reader)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || got != "" {
					t.Fatalf("got %q, %v; want %v", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %d bytes, %v; want %d bytes", len(got), err, len(tt.want))
			}
		})
	}
	t.Run("it stops reading past the limit", func(t *testing.T) {
		t.Parallel()
		r := &countingReader{size: 1 << 20}
		if _, err := zitadel.ReadErrorBody(r); err != nil {
			t.Fatal(err)
		}
		if r.read > zitadel.MaxErrorBodyBytes+1 {
			t.Fatalf("read %d bytes, want at most %d", r.read, zitadel.MaxErrorBodyBytes+1)
		}
	})
}

// padded is valid JSON followed by whitespace up to size bytes: it would parse if the size were
// not checked, so a test using it fails when the limit is removed.
func padded(json string, size int) string {
	return json + strings.Repeat(" ", size-len(json))
}

// shortBodyServer answers with status and a body that is valid JSON on its own but shorter than
// its Content-Length, so the client's read of it fails with io.ErrUnexpectedEOF.
func shortBodyServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func clientFor(srv *httptest.Server) *zitadel.Client {
	return zitadel.NewClient(srv.URL, "org-1", "proj-1", "client-1", "https://x/cb", fakeTokenSource{token: "t"}, "")
}

func TestClient_ResponseReadsAreBoundedAndChecked(t *testing.T) {
	t.Parallel()

	tokenJSON := `{"access_token":"a","refresh_token":"r","expires_in":60}`
	metadataJSON := `{"metadata":[{"key":"tenant_id","value":"dDE="}]}`
	refresh := func(c *zitadel.Client) error {
		_, err := c.RefreshToken(context.Background(), "old")
		return err
	}
	metadata := func(c *zitadel.Client) error {
		_, err := c.GetUserMetadata(context.Background(), "u1")
		return err
	}
	tests := []struct {
		name    string
		call    func(*zitadel.Client) error
		srv     func(t *testing.T) *httptest.Server
		wantErr error // nil: the call must succeed
	}{
		{name: "token: a normal body", call: refresh, srv: func(t *testing.T) *httptest.Server {
			return answeringServer(t, http.StatusOK, tokenJSON)
		}},
		{name: "token: a body over the limit", call: refresh, wantErr: zitadel.ErrResponseTooLarge, srv: func(t *testing.T) *httptest.Server {
			return answeringServer(t, http.StatusOK, padded(tokenJSON, zitadel.MaxTokenResponseBytes+1))
		}},
		{name: "token: a body cut mid-read", call: refresh, wantErr: io.ErrUnexpectedEOF, srv: func(t *testing.T) *httptest.Server {
			return shortBodyServer(t, http.StatusOK, tokenJSON)
		}},
		{name: "token: an error body cut mid-read", call: refresh, wantErr: io.ErrUnexpectedEOF, srv: func(t *testing.T) *httptest.Server {
			return shortBodyServer(t, http.StatusBadRequest, `{"error":"invalid_grant"}`)
		}},
		{name: "api: a normal body", call: metadata, srv: func(t *testing.T) *httptest.Server {
			return answeringServer(t, http.StatusOK, metadataJSON)
		}},
		{name: "api: a body over the limit", call: metadata, wantErr: zitadel.ErrResponseTooLarge, srv: func(t *testing.T) *httptest.Server {
			return answeringServer(t, http.StatusOK, padded(metadataJSON, zitadel.MaxAPIResponseBytes+1))
		}},
		{name: "api: a body cut mid-read", call: metadata, wantErr: io.ErrUnexpectedEOF, srv: func(t *testing.T) *httptest.Server {
			return shortBodyServer(t, http.StatusOK, metadataJSON)
		}},
		{name: "api: an error body cut mid-read", call: metadata, wantErr: io.ErrUnexpectedEOF, srv: func(t *testing.T) *httptest.Server {
			return shortBodyServer(t, http.StatusNotFound, `{"code":5}`)
		}},
		{name: "authorize: an error body cut mid-read", wantErr: io.ErrUnexpectedEOF, call: func(c *zitadel.Client) error {
			_, err := c.LoginDirectGrant(context.Background(), "u", "p")
			return err
		}, srv: func(t *testing.T) *httptest.Server {
			return shortBodyServer(t, http.StatusOK, `ok`)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(clientFor(tt.srv(t)))
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestClient_ErrorBodyIsTruncatedInTheMessage(t *testing.T) {
	t.Parallel()

	huge := strings.Repeat("x", 64*zitadel.MaxErrorBodyBytes)
	calls := map[string]func(*zitadel.Client) error{
		"authorize": func(c *zitadel.Client) error {
			_, err := c.LoginDirectGrant(context.Background(), "u", "p")
			return err
		},
		"api": func(c *zitadel.Client) error {
			_, err := c.GetUserMetadata(context.Background(), "u1")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := call(clientFor(answeringServer(t, http.StatusInternalServerError, huge)))
			if err == nil {
				t.Fatal("want an error")
			}
			msg := err.Error()
			if !strings.Contains(msg, "…(truncated)") || len(msg) > zitadel.MaxErrorBodyBytes+512 {
				t.Fatalf("message is %d bytes, want it cut near %d and marked", len(msg), zitadel.MaxErrorBodyBytes)
			}
		})
	}
	t.Run("a cut api error body is not parsed", func(t *testing.T) {
		t.Parallel()
		body := padded(`{"code":5,"details":[{"id":"COMMAND-x"}]}`, zitadel.MaxErrorBodyBytes+1)
		_, err := clientFor(answeringServer(t, http.StatusNotFound, body)).GetUserMetadata(context.Background(), "u1")
		var apiErr *zitadel.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
			t.Fatalf("err = %v, want a 404 APIError", err)
		}
		if apiErr.Code != 0 || apiErr.ID != "" {
			t.Fatalf("code %d, id %q parsed from a cut body", apiErr.Code, apiErr.ID)
		}
	})
	t.Run("a cut token error body is not parsed", func(t *testing.T) {
		t.Parallel()
		// Valid JSON naming invalid_grant, padded past the limit: parsing the cut part could
		// only fail, and the classification must not come from a body that was not read whole.
		body := padded(`{"error":"invalid_grant"}`, zitadel.MaxErrorBodyBytes+1)
		_, err := clientFor(answeringServer(t, http.StatusBadRequest, body)).RefreshToken(context.Background(), "old")
		if err == nil || errors.Is(err, iamclaims.ErrInvalidRefreshToken) {
			t.Fatalf("err = %v, want a failure that is not a token rejection", err)
		}
	})
}

// answeringServer answers every request with status and body.
func answeringServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestClient_RevokeToken(t *testing.T) {
	t.Parallel()

	t.Run("sends RFC 7009 form payload to /oauth/v2/revoke", func(t *testing.T) {
		t.Parallel()
		var gotPath, gotContentType, gotClientID, gotToken, gotHint string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotContentType = r.Header.Get("Content-Type")
			_ = r.ParseForm()
			gotClientID = r.FormValue("client_id")
			gotToken = r.FormValue("token")
			gotHint = r.FormValue("token_type_hint")
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		c := zitadel.NewClient(srv.URL, "org-1", "proj-1", "client-123", "", nil, "")
		if err := c.RevokeToken(context.Background(), "rt-secret-value"); err != nil {
			t.Fatalf("RevokeToken() = %v, want nil", err)
		}
		if gotPath != "/oauth/v2/revoke" {
			t.Errorf("path = %q, want /oauth/v2/revoke", gotPath)
		}
		if gotContentType != "application/x-www-form-urlencoded" {
			t.Errorf("Content-Type = %q, want application/x-www-form-urlencoded", gotContentType)
		}
		if gotClientID != "client-123" || gotToken != "rt-secret-value" || gotHint != "refresh_token" {
			t.Errorf("form = (client_id=%q, token=%q, hint=%q)", gotClientID, gotToken, gotHint)
		}
	})

	t.Run("accepts 204 No Content", func(t *testing.T) {
		t.Parallel()
		err := clientFor(answeringServer(t, http.StatusNoContent, "")).RevokeToken(context.Background(), "rt-1")
		if err != nil {
			t.Fatalf("RevokeToken() = %v, want nil", err)
		}
	})

	t.Run("returns error on 503 without leaking token", func(t *testing.T) {
		t.Parallel()
		const secret = "rt-super-secret-token"
		err := clientFor(answeringServer(t, http.StatusServiceUnavailable, "unavailable")).RevokeToken(context.Background(), secret)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error leaked token: %v", err)
		}
	})
}

func TestClient_IntrospectToken(t *testing.T) {
	t.Parallel()

	t.Run("returns subject and active status", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/oauth/v2/introspect" {
				t.Errorf("path = %q, want /oauth/v2/introspect", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"active":true,"sub":"user-42"}`))
		}))
		defer srv.Close()

		sub, active, err := clientFor(srv).IntrospectToken(context.Background(), "rt-42")
		if err != nil || !active || sub != "user-42" {
			t.Fatalf("IntrospectToken = (%q, %v, %v), want (user-42, true, nil)", sub, active, err)
		}
	})

	t.Run("inactive token returns false", func(t *testing.T) {
		t.Parallel()
		sub, active, err := clientFor(answeringServer(t, http.StatusOK, `{"active":false}`)).IntrospectToken(context.Background(), "rt-old")
		if err != nil || active || sub != "" {
			t.Fatalf("IntrospectToken = (%q, %v, %v), want ('', false, nil)", sub, active, err)
		}
	})

	t.Run("error status returns error", func(t *testing.T) {
		t.Parallel()
		_, _, err := clientFor(answeringServer(t, http.StatusInternalServerError, "boom")).IntrospectToken(context.Background(), "rt-1")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

func TestClient_RevokeThenRefreshFails(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	active := map[string]string{"rt-live": "user-1"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/oauth/v2/revoke":
			delete(active, r.FormValue("token"))
			w.WriteHeader(http.StatusOK)
		case "/oauth/v2/token":
			if _, ok := active[r.FormValue("refresh_token")]; !ok {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Errors.User.RefreshToken.Invalid"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"at-new","refresh_token":"rt-live","expires_in":3600}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := zitadel.NewClient(srv.URL, "org-1", "proj-1", "client-123", "", nil, "")
	if _, err := c.RefreshToken(context.Background(), "rt-live"); err != nil {
		t.Fatalf("initial RefreshToken failed: %v", err)
	}
	if err := c.RevokeToken(context.Background(), "rt-live"); err != nil {
		t.Fatalf("RevokeToken failed: %v", err)
	}
	if _, err := c.RefreshToken(context.Background(), "rt-live"); !errors.Is(err, iamclaims.ErrInvalidRefreshToken) {
		t.Fatalf("RefreshToken after revoke = %v, want ErrInvalidRefreshToken", err)
	}
}
