package iamclaims_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

func TestCustomPermissionsMetadata(t *testing.T) {
	t.Parallel()

	t.Run("encoding", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name        string
			permissions []string
			want        string
		}{
			{name: "a list", permissions: []string{"grades:write", "audit:read"}, want: `["grades:write","audit:read"]`},
			{name: "nil still overwrites the previous list", want: `[]`},
			{name: "empty still overwrites the previous list", permissions: []string{}, want: `[]`},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				got, err := iamclaims.EncodeCustomPermissions(tt.permissions)
				if err != nil || got != tt.want {
					t.Errorf("got %q err=%v, want %q", got, err, tt.want)
				}
			})
		}
	})

	t.Run("decoding", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name  string
			value string
			want  []string
		}{
			{name: "a list", value: `["grades:write"]`, want: []string{"grades:write"}},
			{name: "absent grants nothing", value: ""},
			{name: "revoked grants nothing", value: "[]"},
			{name: "malformed grants nothing", value: "grades:write"},
			{name: "wrong shape grants nothing", value: `{"grades:write":true}`},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				if got := iamclaims.DecodeCustomPermissions(tt.value); !slices.Equal(got, tt.want) {
					t.Errorf("got %v, want %v", got, tt.want)
				}
			})
		}
	})
}

// The token is signed by the IdP but its contents aren't where grants live: a claim in it must not
// be read as one, and the field must never end up in a token this codebase serializes.
func TestTokenClaims_CustomPermissionsAreNotAClaim(t *testing.T) {
	t.Parallel()

	var claims iamclaims.TokenClaims
	body := `{"sub":"u1","CustomPermissions":["tenant:delete"],"custom_permissions":["tenant:delete"]}`
	if err := json.Unmarshal([]byte(body), &claims); err != nil {
		t.Fatal(err)
	}
	if len(claims.CustomPermissions) != 0 {
		t.Errorf("read grants from the token: %v", claims.CustomPermissions)
	}

	encoded, err := json.Marshal(iamclaims.TokenClaims{UserID: "u1", CustomPermissions: []string{"tenant:delete"}})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["CustomPermissions"]; ok {
		t.Error("grants were serialized into the claims")
	}
}
