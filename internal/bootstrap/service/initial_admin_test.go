package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/bootstrap/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestInitialAdminFromEnv(t *testing.T) {
	t.Parallel()

	full := map[string]string{"INITIAL_ADMIN_USERNAME": "root", "INITIAL_ADMIN_EMAIL": "root@x.io", "INITIAL_ADMIN_PASSWORD": "S3cret!pass"}
	without := func(key string) map[string]string {
		env := map[string]string{}
		for k, v := range full {
			if k != key {
				env[k] = v
			}
		}
		return env
	}
	tests := []struct {
		name    string
		env     map[string]string
		wantNil bool
		wantErr bool
	}{
		{name: "nothing set creates nobody", env: map[string]string{}, wantNil: true},
		{name: "everything set", env: full},
		{name: "no username", env: without("INITIAL_ADMIN_USERNAME"), wantErr: true},
		{name: "no email", env: without("INITIAL_ADMIN_EMAIL"), wantErr: true},
		{name: "no password", env: without("INITIAL_ADMIN_PASSWORD"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			admin, err := service.InitialAdminFromEnv(func(key string) string { return tt.env[key] })
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if (admin == nil) != tt.wantNil {
				t.Fatalf("admin = %+v, wantNil %v", admin, tt.wantNil)
			}
			if admin != nil && (admin.FirstName == "" || admin.LastName == "") {
				t.Errorf("names need defaults, the IdP requires them: %+v", admin)
			}
		})
	}
}

type recordingEnsurer struct {
	username, password, role string
	attributes               map[string]any
	err                      error
}

func (r *recordingEnsurer) EnsureUser(_ context.Context, username, _, _, _, password string, role string, attributes map[string]any) (string, error) {
	r.username, r.password, r.role, r.attributes = username, password, role, attributes
	return "id-1", r.err
}

func TestEnsureInitialAdmin(t *testing.T) {
	t.Parallel()
	admin := service.InitialAdmin{Username: "root", Email: "root@x.io", Password: "S3cret!pass", FirstName: "P", LastName: "A"}

	t.Run("a super admin outside any school", func(t *testing.T) {
		t.Parallel()
		users := &recordingEnsurer{}
		if err := service.EnsureInitialAdmin(context.Background(), users, admin); err != nil {
			t.Fatal(err)
		}
		if users.role != "SUPER_ADMIN" || users.username != "root" || users.password != admin.Password {
			t.Errorf("created %+v", users)
		}
		// auth-service won't sync a user without tenant_id metadata, so they couldn't sign in.
		if users.attributes["tenant_id"] != rbac.PlatformTenantID || users.attributes["role"] != "SUPER_ADMIN" {
			t.Errorf("attributes = %v", users.attributes)
		}
	})
	t.Run("a failure is reported without the password", func(t *testing.T) {
		t.Parallel()
		err := service.EnsureInitialAdmin(context.Background(), &recordingEnsurer{err: errors.New("zitadel down")}, admin)
		if err == nil || strings.Contains(err.Error(), admin.Password) {
			t.Errorf("err = %v", err)
		}
	})
}
