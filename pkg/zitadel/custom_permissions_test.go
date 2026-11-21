package zitadel_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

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
