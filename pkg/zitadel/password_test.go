package zitadel_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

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
