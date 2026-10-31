package zitadel_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

// Captured from a live Zitadel v4 instance.
const bodyInvalidOTP = `{"code":3,"message":"Invalid code (EVENT-8isk2)","details":[{"@type":"type.googleapis.com/zitadel.v1.ErrorDetail","id":"EVENT-8isk2","message":"Invalid code"}]}`

func TestOTPCodeChecks(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantErr   bool
		wantWrong bool
	}{
		{name: "right code", status: 200, body: `{"sessionId":"s1","sessionToken":"t1"}`},
		{name: "wrong code is marked so it counts towards lockout", status: 400, body: bodyInvalidOTP, wantErr: true, wantWrong: true},
		{name: "an outage isn't a wrong code", status: 500, body: `{"code":13,"message":"internal"}`, wantErr: true},
		{name: "a permission problem isn't a wrong code", status: 403, body: bodyPermissionDeny, wantErr: true},
	}
	calls := map[string]func(ctx context.Context, status int, body string, t *testing.T) error{
		"CheckTOTP": func(ctx context.Context, status int, body string, t *testing.T) error {
			client, _ := newPasswordClient(t, status, body)
			return client.CheckTOTP(ctx, "user-1", "123456")
		},
		"VerifyTOTPRegistration": func(ctx context.Context, status int, body string, t *testing.T) error {
			client, _ := newPasswordClient(t, status, body)
			return client.VerifyTOTPRegistration(ctx, "user-1", "123456")
		},
	}
	for callName, call := range calls {
		for _, tt := range tests {
			t.Run(callName+"/"+tt.name, func(t *testing.T) {
				err := call(context.Background(), tt.status, tt.body, t)
				if (err != nil) != tt.wantErr {
					t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
				}
				if got := errors.Is(err, iamclaims.ErrInvalidOTP); got != tt.wantWrong {
					t.Errorf("marked as a wrong code = %v, want %v (err: %v)", got, tt.wantWrong, err)
				}
			})
		}
	}
}

func TestHasTOTP(t *testing.T) {
	tests := []struct {
		name string
		body string
		want bool
	}{
		{name: "password only", body: `{"authMethodTypes":["AUTHENTICATION_METHOD_TYPE_PASSWORD"]}`},
		{name: "authenticator set up", body: `{"authMethodTypes":["AUTHENTICATION_METHOD_TYPE_TOTP","AUTHENTICATION_METHOD_TYPE_PASSWORD"]}`, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, server := newPasswordClient(t, 200, tt.body)
			got, err := client.HasTOTP(context.Background(), "user-1")
			if err != nil || got != tt.want {
				t.Fatalf("got %v, err = %v, want %v", got, err, tt.want)
			}
			if server.paths[0] != "GET /v2/users/user-1/authentication_methods" {
				t.Errorf("called %s", server.paths[0])
			}
		})
	}
}

func TestHasTOTP_FailureIsNotReadAsNotEnrolled(t *testing.T) {
	client, _ := newPasswordClient(t, 500, `{"code":13}`)
	if _, err := client.HasTOTP(context.Background(), "user-1"); err == nil {
		t.Fatal("expected an error")
	}
}
