package zitadel_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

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
