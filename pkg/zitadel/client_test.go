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

	"github.com/golang-jwt/jwt/v5"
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

func TestJWTValidator_ValidateToken(t *testing.T) {
	t.Parallel()

	iss := newTestIssuer(t)
	v := zitadel.NewJWTValidator(iss.verifier(), nil)
	ctx := context.Background()

	if _, err := v.ValidateToken(ctx, ""); err == nil {
		t.Fatal("expected error for empty token, got nil")
	}
	if _, err := v.ValidateToken(ctx, "not-a-jwt"); err == nil {
		t.Fatal("expected error for malformed token, got nil")
	}
	// A well-formed token that isn't signed by the issuer is rejected.
	if _, err := v.ValidateToken(ctx, signHS256Token(t, iamclaims.TokenClaims{UserID: "user-1"})); err == nil {
		t.Fatal("expected error for a token not signed by the issuer, got nil")
	}
	if _, err := zitadel.NewJWTValidator(nil, nil).ValidateToken(ctx, iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})); err == nil {
		t.Fatal("expected error without a verifier, got nil")
	}
	claims, err := v.ValidateToken(ctx, iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"}))
	if err != nil || claims.UserID != "user-1" {
		t.Fatalf("valid token: claims = %+v, err = %v", claims, err)
	}
}

// fakeMetadataSource satisfies zitadel.MetadataSource without a real Zitadel instance, and
// counts calls so tests can assert the cache actually avoids repeat lookups.
type fakeMetadataSource struct {
	mu       sync.Mutex
	metadata map[string]string
	err      error
	calls    int
}

func (f *fakeMetadataSource) GetUserMetadata(context.Context, string) (map[string]string, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return f.metadata, nil
}

func (f *fakeMetadataSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// signHS256Token signs claims with a shared secret: a well-formed token Zitadel never issued.
func signHS256Token(t *testing.T, claims iamclaims.TokenClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte("test-signing-key-123456789012345"))
	if err != nil {
		t.Fatalf("failed to sign test token: %v", err)
	}
	return signed
}

func TestJWTValidator_ValidateToken_EnrichesClaimsFromMetadata(t *testing.T) {
	t.Parallel()

	source := &fakeMetadataSource{metadata: map[string]string{
		"tenant_id":        "tenant-1",
		"tenant_subdomain": "greenwood",
		"role":             "TEACHER",
	}}
	iss := newTestIssuer(t)
	v := zitadel.NewJWTValidator(iss.verifier(), source)
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1", Username: "ann"})

	claims, err := v.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if claims.TenantID != "tenant-1" || claims.TenantSubdomain != "greenwood" {
		t.Errorf("tenant claims not enriched: %+v", claims)
	}
	if len(claims.Roles) != 1 || claims.Roles[0] != "TEACHER" {
		t.Errorf("role claim not enriched: %+v", claims.Roles)
	}
}

func TestJWTValidator_ValidateToken_CachesMetadataLookups(t *testing.T) {
	t.Parallel()

	source := &fakeMetadataSource{metadata: map[string]string{"tenant_id": "tenant-1"}}
	iss := newTestIssuer(t)
	v := zitadel.NewJWTValidator(iss.verifier(), source)
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})

	for i := range 3 {
		if _, err := v.ValidateToken(context.Background(), token); err != nil {
			t.Fatalf("unexpected error on call %d: %v", i, err)
		}
	}
	if got := source.callCount(); got != 1 {
		t.Errorf("GetUserMetadata called %d times, want 1 (cache should have served the rest)", got)
	}
}

func TestJWTValidator_ValidateToken_FailsClosedOnMetadataError(t *testing.T) {
	t.Parallel()

	source := &fakeMetadataSource{err: errors.New("zitadel unreachable")}
	iss := newTestIssuer(t)
	v := zitadel.NewJWTValidator(iss.verifier(), source)
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})

	if _, err := v.ValidateToken(context.Background(), token); err == nil {
		t.Fatal("expected validation to fail closed when metadata lookup errors, got nil")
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

// Regression guard for the "Instance not found" bug found this session: Zitadel resolves which
// instance a request belongs to by matching the HTTP Host header against the instance's
// registered ExternalDomain, not by whatever hostname the request URL actually dials — so a
// non-empty hostHeader must override the Host header Go would otherwise send (which always
// matches the request URL by default), on every outgoing request, not just some of them.
func TestNewClient_HostHeaderOverride(t *testing.T) {
	t.Parallel()

	var gotHost string
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/v2/token", func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": "access-1", "refresh_token": "refresh-1", "expires_in": 3600, "token_type": "Bearer",
		})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "pat"}, "localhost")
	if _, err := client.RefreshToken(context.Background(), "refresh-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotHost != "localhost" {
		t.Errorf("Host header = %q, want %q (hostHeader override was not applied)", gotHost, "localhost")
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

func TestJWTValidator_ValidateToken_ReadsCustomPermissionsFromMetadata(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		set   bool
		want  []string
	}{
		{name: "a list", value: `["grades:write"]`, set: true, want: []string{"grades:write"}},
		{name: "no metadata entry", want: nil},
		{name: "a revoked list", value: `[]`, set: true},
		{name: "a malformed value grants nothing and doesn't lock the user out", value: `oops`, set: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			metadata := map[string]string{"tenant_id": "tenant-1", "role": "TEACHER"}
			if tt.set {
				metadata[iamclaims.MetadataKeyCustomPermissions] = tt.value
			}
			iss := newTestIssuer(t)
			v := zitadel.NewJWTValidator(iss.verifier(), &fakeMetadataSource{metadata: metadata})

			claims, err := v.ValidateToken(context.Background(), iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"}))
			if err != nil {
				t.Fatalf("ValidateToken: %v", err)
			}
			if !slices.Equal(claims.CustomPermissions, tt.want) {
				t.Errorf("permissions = %v, want %v", claims.CustomPermissions, tt.want)
			}
		})
	}
}

func TestJWTValidator_ForgetReloadsPermissions(t *testing.T) {
	iss := newTestIssuer(t)
	source := &fakeMetadataSource{metadata: map[string]string{
		iamclaims.MetadataKeyCustomPermissions: `["grades:write"]`,
	}}
	v := zitadel.NewJWTValidator(iss.verifier(), source)
	tokenFor := func(userID string) string { return iss.sign(t, iamclaims.TokenClaims{UserID: userID}) }
	permissions := func(userID string) []string {
		t.Helper()
		claims, err := v.ValidateToken(context.Background(), tokenFor(userID))
		if err != nil {
			t.Fatalf("ValidateToken: %v", err)
		}
		return claims.CustomPermissions
	}

	if got := permissions("user-1"); !slices.Equal(got, []string{"grades:write"}) {
		t.Fatalf("permissions = %v, want [grades:write]", got)
	}
	// The permission is revoked in Zitadel.
	source.mu.Lock()
	source.metadata = map[string]string{}
	source.mu.Unlock()

	if got := permissions("user-1"); len(got) != 1 {
		t.Fatalf("permissions before Forget = %v, want the cached [grades:write]", got)
	}
	v.Forget("user-2") // someone else
	if got := permissions("user-1"); len(got) != 1 {
		t.Fatalf("forgetting another user dropped this one: %v", got)
	}
	v.Forget("user-1")
	if got := permissions("user-1"); len(got) != 0 {
		t.Errorf("permissions after Forget = %v, want none", got)
	}

	permissions("user-3")
	calls := source.calls
	v.ForgetAll()
	permissions("user-1")
	permissions("user-3")
	if source.calls != calls+2 {
		t.Errorf("metadata reads after ForgetAll = %d, want 2", source.calls-calls)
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
