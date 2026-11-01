package auth_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

type permissionWrite struct {
	userID      string
	permissions []string
}

// permissionRecorder records every write to the IdP and can be made to fail them.
type permissionRecorder struct {
	writes []permissionWrite
	err    error
}

func (r *permissionRecorder) SetCustomPermissions(_ context.Context, userID string, permissions []string) error {
	r.writes = append(r.writes, permissionWrite{userID: userID, permissions: permissions})
	return r.err
}

type recordingIdP struct {
	*mockIdentityClient
	permissionRecorder
}

func (r *recordingIdP) SetCustomPermissions(ctx context.Context, userID string, permissions []string) error {
	return r.permissionRecorder.SetCustomPermissions(ctx, userID, permissions)
}

// failingUpdateRepo fails the database half of a grant.
type failingUpdateRepo struct {
	domain.UserRepository
}

func (failingUpdateRepo) Update(context.Context, *domain.UserAccount) error {
	return errors.New("database down")
}

const grantTarget = "usr-greenwood-student-004"
const grantTargetExternalID = "kc-student-uuid-004"

func TestGrantCustomPermissions_WritesToTheIdP(t *testing.T) {
	tests := []struct {
		name        string
		permissions []string
		wantErr     error
		wantWrites  int
	}{
		{name: "grant", permissions: []string{rbac.PermAttendanceWrite}, wantWrites: 1},
		{name: "revoke everything", permissions: []string{}, wantWrites: 1},
		{name: "unknown permission never reaches the IdP", permissions: []string{rbac.PermAuditRead, "wizard:fly"}, wantErr: domain.ErrInvalidInput},
		{name: "a permission no route checks never reaches the IdP", permissions: []string{rbac.PermGradesWrite}, wantErr: domain.ErrInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
			svc := newAuthServiceForTest(&config.Config{}, idp, newMockUserRepository(), newMockAuditLogRepository())

			_, err := svc.GrantCustomPermissions(context.Background(), grantTarget, tt.permissions, "usr-admin")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if len(idp.writes) != tt.wantWrites {
				t.Fatalf("IdP writes = %d, want %d", len(idp.writes), tt.wantWrites)
			}
			if tt.wantWrites == 1 && (idp.writes[0].userID != grantTargetExternalID || !slices.Equal(idp.writes[0].permissions, tt.permissions)) {
				t.Errorf("IdP write = %+v", idp.writes[0])
			}
		})
	}
}

// A failed revocation must not look successful while the old permissions are still enforced.
func TestGrantCustomPermissions_IdPFailureChangesNothing(t *testing.T) {
	ctx := context.Background()
	idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
	repo := newMockUserRepository()
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())
	if _, err := svc.GrantCustomPermissions(ctx, grantTarget, []string{rbac.PermAttendanceWrite}, "usr-admin"); err != nil {
		t.Fatalf("setup grant: %v", err)
	}

	idp.err = errors.New("zitadel down")
	if _, err := svc.GrantCustomPermissions(ctx, grantTarget, nil, "usr-admin"); err == nil {
		t.Fatal("expected the IdP failure to be returned")
	}

	user, err := repo.FindByID(ctx, grantTarget)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(user.CustomPermissions, []string{rbac.PermAttendanceWrite}) {
		t.Errorf("database permissions = %v, want them unchanged", user.CustomPermissions)
	}
}

func TestGrantCustomPermissions_DatabaseFailureRestoresTheIdP(t *testing.T) {
	ctx := context.Background()
	idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
	repo := newMockUserRepository()
	user, err := repo.FindByID(ctx, grantTarget)
	if err != nil {
		t.Fatal(err)
	}
	previous := []string{rbac.PermGradesWrite}
	user.CustomPermissions = previous
	svc := newAuthServiceForTest(&config.Config{}, idp, failingUpdateRepo{repo}, newMockAuditLogRepository())

	if _, err := svc.GrantCustomPermissions(ctx, grantTarget, []string{rbac.PermAttendanceWrite}, "usr-admin"); err == nil {
		t.Fatal("expected the database failure to be returned")
	}
	if len(idp.writes) != 2 || !slices.Equal(idp.writes[1].permissions, previous) {
		t.Errorf("IdP writes = %+v, want the new list and then the previous one", idp.writes)
	}
}

func TestGrantCustomPermissions_RefusesAUserWithoutAnIdPAccount(t *testing.T) {
	ctx := context.Background()
	idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
	repo := newMockUserRepository()
	if err := repo.Save(ctx, &domain.UserAccount{ID: "usr-local", TenantID: "t1", Username: "local", Email: "local@x.edu", Role: rbac.RoleTeacher}); err != nil {
		t.Fatal(err)
	}
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

	if _, err := svc.GrantCustomPermissions(ctx, "usr-local", []string{rbac.PermAuditRead}, "usr-admin"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
	if len(idp.writes) != 0 {
		t.Errorf("IdP writes = %+v, want none", idp.writes)
	}
}

func TestProvisionUser_CustomPermissions(t *testing.T) {
	tests := []struct {
		name        string
		permissions []string
		idpErr      error
		wantErr     bool
		wantWrites  int
		wantSaved   bool
	}{
		{name: "permissions are stored with the IdP", permissions: []string{rbac.PermAuditRead}, wantWrites: 1, wantSaved: true},
		{name: "no permissions means no write", wantSaved: true},
		{name: "unknown permission is rejected", permissions: []string{"wizard:fly"}, wantErr: true},
		{name: "a permission no route checks is rejected", permissions: []string{rbac.PermGradesWrite}, wantErr: true},
		{name: "IdP failure saves no row", permissions: []string{rbac.PermAuditRead}, idpErr: errors.New("zitadel down"), wantErr: true, wantWrites: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
			idp.err = tt.idpErr
			repo := newMockUserRepository()
			svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

			_, err := svc.ProvisionUser(ctx, service.CreateUserDTO{
				TenantID: "t1", Username: "new.user", Email: "new.user@x.edu", FirstName: "New", LastName: "User",
				Role: rbac.RoleTeacher, Permissions: tt.permissions,
			}, "usr-admin")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if len(idp.writes) != tt.wantWrites {
				t.Errorf("IdP writes = %d, want %d", len(idp.writes), tt.wantWrites)
			}
			user, _ := repo.FindByUsername(ctx, "new.user")
			if saved := user != nil; saved != tt.wantSaved {
				t.Errorf("row saved = %v, want %v", saved, tt.wantSaved)
			}
		})
	}
}

type recordingListUsersIdP struct {
	*fakeListUsersClient
	permissionRecorder
}

func (r *recordingListUsersIdP) SetCustomPermissions(ctx context.Context, userID string, permissions []string) error {
	return r.permissionRecorder.SetCustomPermissions(ctx, userID, permissions)
}

func TestSyncInitialUsers_ReconcilesCustomPermissions(t *testing.T) {
	const externalID = "zid-1"
	tests := []struct {
		name        string
		localExists bool
		local       []string
		idpValue    string
		wantWrite   bool
		wantWritten []string
		wantLocal   []string
	}{
		{name: "the database's grants are restored after an IdP reset", localExists: true, local: []string{rbac.PermGradesWrite}, wantWrite: true, wantWritten: []string{rbac.PermGradesWrite}, wantLocal: []string{rbac.PermGradesWrite}},
		{name: "permissions the database doesn't record are removed", localExists: true, idpValue: `["grades:write"]`, wantWrite: true},
		{name: "matching lists aren't rewritten, whatever their order", localExists: true, local: []string{rbac.PermGradesWrite, rbac.PermAuditRead}, idpValue: `["audit:read","grades:write"]`, wantLocal: []string{rbac.PermGradesWrite, rbac.PermAuditRead}},
		{name: "a revoked list and no list at all match", localExists: true, idpValue: `[]`},
		{name: "a recreated row keeps the IdP's grants", idpValue: `["grades:write"]`, wantLocal: []string{rbac.PermGradesWrite}},
		{name: "a malformed value is repaired", localExists: true, local: []string{rbac.PermGradesRead}, idpValue: `not json`, wantWrite: true, wantWritten: []string{rbac.PermGradesRead}, wantLocal: []string{rbac.PermGradesRead}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			metadata := map[string]string{"tenant_id": "t1", "role": "TEACHER"}
			if tt.idpValue != "" {
				metadata["custom_permissions"] = tt.idpValue
			}
			idp := &recordingListUsersIdP{fakeListUsersClient: &fakeListUsersClient{
				users: []map[string]any{{
					"userId": externalID, "username": "nina",
					"human": map[string]any{"email": map[string]any{"email": "nina@x.edu"}},
				}},
				metadataByUserID: map[string]map[string]string{externalID: metadata},
			}}
			repo := &mockUserRepository{users: make(map[string]*domain.UserAccount)}
			if tt.localExists {
				if err := repo.Save(ctx, &domain.UserAccount{ID: "usr-1", ExternalID: externalID, TenantID: "t1", Username: "nina", Email: "nina@x.edu", Role: rbac.RoleTeacher, CustomPermissions: tt.local}); err != nil {
					t.Fatal(err)
				}
			}
			svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

			svc.SyncInitialUsers(ctx)

			if tt.wantWrite {
				if len(idp.writes) != 1 || idp.writes[0].userID != externalID || !slices.Equal(idp.writes[0].permissions, tt.wantWritten) {
					t.Errorf("IdP writes = %+v, want one write of %v", idp.writes, tt.wantWritten)
				}
			} else if len(idp.writes) != 0 {
				t.Errorf("IdP writes = %+v, want none", idp.writes)
			}
			user, err := repo.FindByUsername(ctx, "nina")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(user.CustomPermissions, tt.wantLocal) {
				t.Errorf("local permissions = %v, want %v", user.CustomPermissions, tt.wantLocal)
			}
		})
	}
}
