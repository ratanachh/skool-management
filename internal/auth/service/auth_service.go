package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"github.com/ratanachh/skool-management/pkg/zitadel"
	"go.uber.org/zap"
)

// TxRunner is satisfied by *infrastructure.PostgresUserRepository.RunInTx. Declared here, not
// in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay framework-free.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.UserRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

type LoginRequestDTO struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	TenantID  string `json:"tenant_id,omitempty"`
	Subdomain string `json:"subdomain,omitempty"`
}

type RefreshTokenDTO struct {
	RefreshToken string `json:"refresh_token"`
}

type LogoutRequestDTO struct {
	RefreshToken string `json:"refresh_token"`
}

type GrantPermissionDTO struct {
	Permissions []string `json:"permissions"`
}

type CreateUserDTO struct {
	TenantID    string    `json:"tenant_id"`
	Subdomain   string    `json:"subdomain"`
	Username    string    `json:"username"`
	Email       string    `json:"email"`
	FirstName   string    `json:"first_name"`
	LastName    string    `json:"last_name"`
	Password    string    `json:"password"`
	Role        rbac.Role `json:"role"`
	Permissions []string  `json:"permissions,omitempty"`
}

// AuthResponseDTO deliberately omits a refresh-token-expiry field: Zitadel's /oauth/v2/token
// response never includes one (see iamclaims.TokenResponse's doc comment), so there is no real value to surface here, and reporting a permanent "0" to callers
// would read as a bug rather than as "unknown/not applicable."
type AuthResponseDTO struct {
	AccessToken  string             `json:"access_token"`
	RefreshToken string             `json:"refresh_token"`
	ExpiresIn    int64              `json:"expires_in"`
	TokenType    string             `json:"token_type"`
	User         domain.UserAccount `json:"user"`
	Permissions  []string           `json:"permissions"`
	// Set instead of the fields above when the user must still pass 2FA (see POST /auth/login/mfa).
	MFARequired        bool   `json:"mfa_required,omitempty"`
	EnrollmentRequired bool   `json:"enrollment_required,omitempty"`
	MFAChallenge       string `json:"mfa_challenge,omitempty"`
	// SessionExpiresIn is how many seconds are left before the user must sign in again, when the
	// security policy or role window sets an absolute cap.
	SessionExpiresIn int64 `json:"session_expires_in,omitempty"`
	// SessionExpiresAt is the Unix timestamp of the absolute cap, when one applies.
	SessionExpiresAt int64 `json:"session_expires_at,omitempty"`
}

// IdentityClient abstracts the external IAM provider's operations for loose coupling &
// testability. Satisfied by *zitadel.Client; see pkg/iamclaims for the provider-neutral claim
// types this interface's methods return.
type IdentityClient interface {
	LoginDirectGrant(ctx context.Context, username string, password string) (*iamclaims.TokenResponse, error)
	RefreshToken(ctx context.Context, refreshToken string) (*iamclaims.TokenResponse, error)
	RevokeToken(ctx context.Context, refreshToken string) error
	EnsureUser(ctx context.Context, username string, email string, firstName string, lastName string, password string, role string, attributes map[string]any) (string, error)
	// ListUsers and GetUserMetadata are used together by SyncInitialUsers to discover which
	// application users already exist in the IdP (cmd/bootstrap-service is what actually creates
	// them — this service never does, no passwords are embedded here) and read the
	// tenant_id/tenant_subdomain/role it wrote for each at provisioning time.
	ListUsers(ctx context.Context) ([]map[string]any, error)
	GetUserMetadata(ctx context.Context, userID string) (map[string]string, error)
	// SetCustomPermissions replaces the custom permissions the IdP holds for userID, which is where
	// the gateway reads them from to enforce them.
	SetCustomPermissions(ctx context.Context, userID string, permissions []string) error
	// GetUser returns one IdP user by its ID, shaped like a ListUsers entry. Used to sync a user
	// on first login when they were created after SyncInitialUsers ran at startup.
	GetUser(ctx context.Context, userID string) (map[string]any, error)
	// RequestPasswordReset has the IdP email userID a reset link built from urlTemplate.
	RequestPasswordReset(ctx context.Context, userID string, urlTemplate string) error
	// SetPasswordWithCode and ChangePassword return errors wrapping iamclaims.ErrInvalid*/
	// ErrPasswordPolicyViolation so callers can map them without knowing the provider.
	SetPasswordWithCode(ctx context.Context, userID string, code string, newPassword string) error
	ChangePassword(ctx context.Context, userID string, currentPassword string, newPassword string) error
	// HasTOTP, RegisterTOTP, VerifyTOTPRegistration, CheckTOTP and RemoveTOTP manage the user's
	// authenticator app. A wrong code is an error wrapping iamclaims.ErrInvalidOTP.
	HasTOTP(ctx context.Context, userID string) (bool, error)
	RegisterTOTP(ctx context.Context, userID string) (uri string, secret string, err error)
	VerifyTOTPRegistration(ctx context.Context, userID string, code string) error
	CheckTOTP(ctx context.Context, userID string, code string) error
	RemoveTOTP(ctx context.Context, userID string) error
}

// TokenVerifier checks an access token's signature, issuer, audience and expiry and returns its
// claims. Satisfied by *zitadel.TokenVerifier.
type TokenVerifier interface {
	Verify(ctx context.Context, tokenString string) (*iamclaims.TokenClaims, error)
}

type AuthService struct {
	cfg            *config.Config
	tokenVerifier  TokenVerifier
	identityClient IdentityClient
	userRepo       domain.UserRepository
	auditRepo      domain.AuditLogRepository
	txs            TxRunner
	outbox         OutboxAppender
	throttle       *resetThrottle
	hints          *LoginHintSigner
	sealer         *tokenSealer
	// Set by UseAccessPolicies. Without policies, no school policy is enforced.
	policies TenantPolicySource
	// Set by UseSchoolStatus.
	schools          SchoolStatusSource
	guardians        GuardianDirectory
	registrationMail RegistrationMailer
	// Set by UseSecurityPolicy.
	security SecurityPolicySource
	// Set by UseFeatureFlags.
	features FeatureFlagSource
	// Set by UseRefreshTokenOwners. Without it, a sign-out that sends an access token is refused.
	tokenOwners domain.RefreshTokenOwnerRepository
}

// RefreshTokenOwnerRetention is how long the owner of a refresh token is remembered. It matches the
// IdP's absolute refresh token lifetime (deployments/docker-compose.yml), after which the token is
// dead anyway.
const RefreshTokenOwnerRetention = 90 * 24 * time.Hour

// UseRefreshTokenOwners connects the store that remembers who each issued refresh token belongs
// to. cmd/auth-service always calls it.
func (s *AuthService) UseRefreshTokenOwners(owners domain.RefreshTokenOwnerRepository) {
	s.tokenOwners = owners
}

// hashRefreshToken is the only form of a refresh token that is stored.
func hashRefreshToken(refreshToken string) string {
	sum := sha256.Sum256([]byte(refreshToken))
	return hex.EncodeToString(sum[:])
}

// rememberRefreshTokenOwner records who a refresh token handed out belongs to. A failure does not
// stop the sign-in: that token can still be revoked by a sign-out without an access token.
func (s *AuthService) rememberRefreshTokenOwner(ctx context.Context, refreshToken string, externalID string) {
	if s.tokenOwners == nil || refreshToken == "" || externalID == "" {
		return
	}
	now := time.Now()
	if err := s.tokenOwners.Record(ctx, hashRefreshToken(refreshToken), externalID, now, now.Add(-RefreshTokenOwnerRetention)); err != nil {
		logger.Warn("Could not record the owner of a refresh token", zap.String("external_id", externalID), zap.Error(err))
	}
}

// checkRefreshTokenOwner fails closed: unless the stored owner of refreshToken is callerID, the
// token must not be revoked on this caller's behalf.
func (s *AuthService) checkRefreshTokenOwner(ctx context.Context, refreshToken string, callerID string) error {
	if s.tokenOwners == nil {
		return domain.ErrRefreshTokenOwnerUnknown
	}
	owner, err := s.tokenOwners.FindOwner(ctx, hashRefreshToken(refreshToken))
	if err != nil {
		return err
	}
	if owner != callerID {
		return domain.ErrPermissionDenied
	}
	return nil
}

// UseAccessPolicies connects the service to what enforcing school policies needs: 2FA for staff and
// parent self-registration. cmd/auth-service always calls it.
func (s *AuthService) UseAccessPolicies(policies TenantPolicySource, guardians GuardianDirectory, registrationMail RegistrationMailer) {
	s.policies = policies
	s.guardians = guardians
	s.registrationMail = registrationMail
}

// SchoolStatusSource reads whether a school may be used. Satisfied by *tenantclient.Client.
type SchoolStatusSource interface {
	GetStatus(ctx context.Context, tenantID string) (*tenantclient.Status, error)
}

// UseSchoolStatus has sign-in, token refresh and password reset refuse the users of a suspended or
// deactivated school.
func (s *AuthService) UseSchoolStatus(schools SchoolStatusSource) {
	s.schools = schools
}

// checkSchoolInService refuses a user whose school is suspended or deactivated. Platform accounts
// belong to no school and are never refused. A status that can't be read refuses the user too: an
// unreachable tenant-service must not let a suspended school back in.
func (s *AuthService) checkSchoolInService(ctx context.Context, user *domain.UserAccount) error {
	if s.schools == nil || user.TenantID == "" || user.TenantID == rbac.PlatformTenantID || user.Role == rbac.RoleSuperAdmin {
		return nil
	}
	status, err := s.schools.GetStatus(ctx, user.TenantID)
	if err != nil {
		return fmt.Errorf("%w: %w", domain.ErrPolicyUnavailable, err)
	}
	if !status.InService {
		return domain.ErrSchoolSuspended
	}
	return nil
}

func NewAuthService(
	cfg *config.Config,
	userRepo domain.UserRepository,
	auditRepo domain.AuditLogRepository,
	txs TxRunner,
	outboxStore OutboxAppender,
) *AuthService {
	tokens := zitadel.NewServiceAccountTokenSource(cfg.Zitadel.URL, cfg.Zitadel.MachineKeyPath, cfg.Zitadel.HostHeader)
	client := zitadel.NewClient(
		cfg.Zitadel.URL,
		cfg.Zitadel.OrgID,
		cfg.Zitadel.ProjectID,
		cfg.Zitadel.ClientID,
		cfg.Zitadel.RedirectURI,
		tokens,
		cfg.Zitadel.HostHeader,
	)
	return &AuthService{
		cfg:            cfg,
		identityClient: client,
		tokenVerifier:  zitadel.NewTokenVerifier(cfg.Zitadel.URL, cfg.Zitadel.Issuer, cfg.Zitadel.ProjectID, cfg.Zitadel.HostHeader),
		userRepo:       userRepo,
		auditRepo:      auditRepo,
		txs:            txs,
		outbox:         outboxStore,
		throttle:       newResetThrottle(DefaultResetEmailCooldown),
		hints:          newLoginHintSignerFromConfig(cfg),
		sealer:         mustNewTokenSealer(cfg),
	}
}

// NewAuthServiceWithClient creates an AuthService with a custom IdentityClient (for unit tests or custom IAM providers)
func NewAuthServiceWithClient(
	cfg *config.Config,
	identityClient IdentityClient,
	tokenVerifier TokenVerifier,
	userRepo domain.UserRepository,
	auditRepo domain.AuditLogRepository,
	txs TxRunner,
	outboxStore OutboxAppender,
) *AuthService {
	return &AuthService{
		cfg:            cfg,
		identityClient: identityClient,
		tokenVerifier:  tokenVerifier,
		userRepo:       userRepo,
		auditRepo:      auditRepo,
		txs:            txs,
		outbox:         outboxStore,
		throttle:       newResetThrottle(DefaultResetEmailCooldown),
		hints:          newLoginHintSignerFromConfig(cfg),
		sealer:         mustNewTokenSealer(cfg),
	}
}

// publish builds an event and appends it to the outbox within tx.
func (s *AuthService) publish(ctx context.Context, tx pgx.Tx, eventType string, tenantID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, tenantID, "auth-service", payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return s.outbox.Append(ctx, tx, evt)
}

// LoginWithDirectGrant executes direct password credentials flow with IdP identity linkage
// findUserByIdentifier resolves a local user by username OR email, since the login endpoint's
// "username" field accepts either (the web client's field is labeled "Username or Email").
func (s *AuthService) findUserByIdentifier(ctx context.Context, identifier string) (*domain.UserAccount, error) {
	if user, err := s.userRepo.FindByUsername(ctx, identifier); err == nil && user != nil {
		return user, nil
	}
	return s.userRepo.FindByEmail(ctx, identifier)
}

func (s *AuthService) LoginWithDirectGrant(ctx context.Context, req LoginRequestDTO, ipAddress string, userAgent string) (*AuthResponseDTO, error) {
	if req.Username == "" || req.Password == "" {
		return nil, fmt.Errorf("%w: username and password are required", domain.ErrInvalidInput)
	}

	// 1. Upfront Account Lockout Guard
	if existingUser, err := s.findUserByIdentifier(ctx, req.Username); err == nil && existingUser != nil {
		if s.clearExpiredLock(ctx, existingUser) {
			return nil, domain.ErrAccountLocked
		}
	}

	// 2. Authenticate with the IdP (headless login flow)
	tokenResp, err := s.identityClient.LoginDirectGrant(ctx, req.Username, req.Password)
	if err != nil {
		// Only a rejected login counts towards lockout: an IdP outage or misconfiguration must not
		// lock out everyone who tries to sign in while it lasts.
		if !errors.Is(err, iamclaims.ErrInvalidCredentials) {
			logger.Error("Login failed: identity provider request failed", zap.Error(err))
			return nil, fmt.Errorf("%w: %w", domain.ErrIdentityProvider, err)
		}

		// Track failed login attempts and trigger lockout at threshold (>= 5)
		if existingUser, findErr := s.findUserByIdentifier(ctx, req.Username); findErr == nil && existingUser != nil {
			s.recordFailedLogin(ctx, existingUser, ipAddress, userAgent)
		}
		return nil, fmt.Errorf("%w: %w", domain.ErrInvalidCredentials, err)
	}

	// 3. Verify the IdP's JWT access token and read its claims
	claims, err := s.tokenVerifier.Verify(ctx, tokenResp.AccessToken)
	if err != nil {
		logger.Error("Login failed: the IdP's access token did not verify", zap.Error(err))
		return nil, fmt.Errorf("%w: access token did not verify: %w", domain.ErrIdentityProvider, err)
	}

	// 4. Find the local user (by username OR email — the caller may have logged in with either),
	// or sync them from the IdP if this is their first login since auth-service started.
	user, err := s.findUserByIdentifier(ctx, req.Username)
	if err != nil {
		user, err = s.findOrSyncByExternalID(ctx, claims.UserID)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve local account for authenticated user: %w", err)
		}
	} else if user.ExternalID == "" || (claims.UserID != "" && user.ExternalID != claims.UserID) {
		user.ExternalID = claims.UserID
		if err := s.userRepo.Update(ctx, user); err != nil {
			return nil, fmt.Errorf("failed to link user %s to IdP account: %w", user.ID, err)
		}
	}

	// Guard against concurrent lockout
	if s.clearExpiredLock(ctx, user) {
		return nil, domain.ErrAccountLocked
	}

	// Only someone who knows the password learns that the school is suspended.
	if err := s.checkSchoolInService(ctx, user); err != nil {
		return nil, err
	}

	// 5. A school requiring 2FA gets a challenge instead of the tokens, which stay sealed until the
	// user's code is verified.
	mfaRequired, err := s.requiresMFA(ctx, user)
	if err != nil {
		return nil, err
	}
	if mfaRequired {
		return s.beginMFAChallenge(ctx, user, tokenResp)
	}

	return s.finishLogin(ctx, user, tokenResp, ipAddress, userAgent), nil
}

// finishLogin records a completed sign-in and builds the response carrying the user's tokens.
func (s *AuthService) finishLogin(ctx context.Context, user *domain.UserAccount, tokenResp *iamclaims.TokenResponse, ipAddress string, userAgent string) *AuthResponseDTO {
	// Reset Failed Attempts and Update Last Login
	user.FailedLoginAttempts = 0
	user.LastLoginAt = time.Now()
	_ = s.userRepo.Update(ctx, user)

	// Emit Security Audit Trail
	s.writeAudit(ctx, &domain.AuditLog{
		ID:        uuid.New().String(),
		TenantID:  user.TenantID,
		UserID:    user.ID,
		Username:  user.Username,
		Action:    "USER_LOGIN",
		Resource:  "auth/login",
		IPAddress: ipAddress,
		UserAgent: userAgent,
		Details:   map[string]any{"external_id": user.ExternalID},
		Timestamp: time.Now(),
	})

	logger.Info("User authenticated successfully via Direct Grant",
		zap.String("username", user.Username),
		zap.String("external_id", user.ExternalID),
		zap.String("role", string(user.Role)),
		zap.String("tenant_id", user.TenantID),
	)

	// Resolve Effective Permissions
	effectivePerms := rbac.DefaultRolePermissions[user.Role]
	effectivePerms = append(effectivePerms, user.CustomPermissions...)

	s.rememberRefreshTokenOwner(ctx, tokenResp.RefreshToken, user.ExternalID)

	sessionLeft := s.sessionSecondsLeft(ctx, user, user.LastLoginAt)
	var sessionExpiresAt int64
	if sessionLeft > 0 {
		sessionExpiresAt = time.Now().Add(time.Duration(sessionLeft) * time.Second).Unix()
	}

	return &AuthResponseDTO{
		AccessToken:  tokenResp.AccessToken,
		RefreshToken: tokenResp.RefreshToken,
		ExpiresIn:    tokenResp.ExpiresIn,
		TokenType:    tokenResp.TokenType,
		User:         *user,
		Permissions:  effectivePerms,

		SessionExpiresIn: sessionLeft,
		SessionExpiresAt: sessionExpiresAt,
	}
}

// ProvisionUser provisions user identity with the IdP and saves database reference
func (s *AuthService) ProvisionUser(ctx context.Context, dto CreateUserDTO, operatorUserID string) (*domain.UserAccount, error) {
	dto.Username = strings.TrimSpace(dto.Username)
	dto.Email = strings.ToLower(strings.TrimSpace(dto.Email))
	if dto.Username == "" || dto.Email == "" {
		return nil, apperr.New("username and email are required")
	}
	if !dto.Role.IsValid() {
		return nil, apperr.Newf("invalid role: %s", dto.Role)
	}
	if err := validatePermissions(dto.Permissions); err != nil {
		return nil, err
	}

	if dto.Password != "" {
		if err := s.checkPassword(ctx, dto.TenantID, dto.Password); err != nil {
			return nil, err
		}
	}

	// A user invited without a password gets an unguessable one, replaced through a reset email.
	if dto.Password == "" {
		generated, err := generateInitialPassword()
		if err != nil {
			return nil, fmt.Errorf("failed to generate an initial password: %w", err)
		}
		dto.Password = generated
	}

	// 1. Pre-flight Validation: Check for existing username or email in database before calling the IdP
	if existingUser, err := s.userRepo.FindByUsername(ctx, dto.Username); err == nil && existingUser != nil {
		return nil, domain.ErrUserAlreadyExists
	}
	if existingUser, err := s.userRepo.FindByEmail(ctx, dto.Email); err == nil && existingUser != nil {
		return nil, domain.ErrEmailAlreadyExists
	}

	// 3. Provision or ensure user exists with the IdP
	userAttrs := map[string]any{
		"tenant_id":        dto.TenantID,
		"tenant_subdomain": dto.Subdomain,
		"role":             string(dto.Role),
	}

	externalID, err := s.identityClient.EnsureUser(
		ctx,
		dto.Username,
		dto.Email,
		dto.FirstName,
		dto.LastName,
		dto.Password,
		string(dto.Role),
		userAttrs,
	)
	if err != nil {
		return nil, provisioningError(err)
	}

	// 4. Validate that returned externalID is not bound to a different database identity
	if existingUser, err := s.userRepo.FindByExternalID(ctx, externalID); err == nil && existingUser != nil && !strings.EqualFold(existingUser.Username, dto.Username) {
		return nil, fmt.Errorf("external identity (%s) is already mapped to user '%s': %w", externalID, existingUser.Username, domain.ErrUserAlreadyExists)
	}

	fullName := strings.TrimSpace(dto.FirstName + " " + dto.LastName)
	if fullName == "" {
		fullName = dto.Username
	}

	if len(dto.Permissions) > 0 {
		if err := s.identityClient.SetCustomPermissions(ctx, externalID, dto.Permissions); err != nil {
			return nil, fmt.Errorf("failed to store custom permissions with the IdP: %w", err)
		}
	}

	// 5. Persist User Account in PostgreSQL with ExternalID foreign reference
	user := &domain.UserAccount{
		ID:                uuid.New().String(),
		ExternalID:        externalID,
		TenantID:          dto.TenantID,
		Subdomain:         dto.Subdomain,
		Username:          dto.Username,
		Email:             dto.Email,
		FullName:          fullName,
		Role:              dto.Role,
		CustomPermissions: dto.Permissions,
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.UserRepository, tx pgx.Tx) error {
		if err := txRepo.Save(ctx, user); err != nil {
			return fmt.Errorf("failed to save user in database: %w", err)
		}
		return s.publish(ctx, tx, domain.EventUserProvisioned, dto.TenantID, domain.UserProvisionedPayload{
			UserID: user.ID, TenantID: dto.TenantID, Username: user.Username, Email: user.Email,
			Role: string(user.Role), ExternalID: user.ExternalID,
		})
	})
	if err != nil {
		return nil, err
	}

	// 6. Emit Audit Log for Account Creation
	s.writeAudit(ctx, &domain.AuditLog{
		ID:        uuid.New().String(),
		TenantID:  dto.TenantID,
		UserID:    operatorUserID,
		Username:  dto.Username,
		Action:    "USER_PROVISIONED",
		Resource:  "users/" + user.ID,
		Details:   map[string]any{"external_id": externalID, "role": string(dto.Role)},
		Timestamp: time.Now(),
	})

	return user, nil
}

// provisioningError turns the IdP refusing a new user's details into errors the caller can act on.
// Anything else is the IdP failing, which stays an internal error.
func provisioningError(err error) error {
	switch {
	case errors.Is(err, iamclaims.ErrPasswordPolicyViolation):
		return fmt.Errorf("%w: %w", domain.ErrWeakPassword, err)
	case errors.Is(err, iamclaims.ErrInvalidUserDetails):
		return fmt.Errorf("%w: %w", domain.ErrInvalidUserDetails, err)
	case errors.Is(err, iamclaims.ErrUserAlreadyExists):
		return fmt.Errorf("%w: %w", domain.ErrUserAlreadyExists, err)
	default:
		return fmt.Errorf("failed to provision user with the IdP: %w", err)
	}
}

// generateInitialPassword returns a random password nobody is told, satisfying the IdP's complexity
// policy with its fixed suffix.
func generateInitialPassword() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(random) + "aA1!", nil
}

// SyncInitialUsers discovers application users directly from Zitadel (no local list to maintain)
// and ensures each one has a local DB row. "Application user" means: has a "human" profile (not
// a machine/service account, like skool-bootstrap-sa) and has tenant_id metadata set (not one of
// Zitadel's own built-in accounts, like the console admin start-from-init auto-creates — those
// are never touched by EnsureUser, so they never get tenant_id/tenant_subdomain/role metadata,
// unlike every user cmd/bootstrap-service provisions). This service never creates IdP users
// itself (no passwords are embedded here) — it only syncs rows for users that already exist.
func (s *AuthService) SyncInitialUsers(ctx context.Context) {
	zUsers, err := s.identityClient.ListUsers(ctx)
	if err != nil {
		logger.Warn("Notice: failed to list users from IdP during sync (has cmd/bootstrap-service run yet?)", zap.Error(err))
		return
	}

	for _, zUser := range zUsers {
		idpUser, err := s.accountFromIdPUser(ctx, zUser)
		if err != nil {
			if !errors.Is(err, errNotApplicationUser) {
				logger.Warn("Notice: failed to read user from IdP during sync", zap.Error(err))
			}
			continue
		}
		user, err := s.upsertIdPUser(ctx, idpUser)
		if err != nil {
			logger.Warn("Notice: failed to save user synced from IdP",
				zap.String("username", idpUser.Username),
				zap.Error(err),
			)
			continue
		}
		s.reconcileCustomPermissions(ctx, user, idpUser.CustomPermissions)
	}
}

// reconcileCustomPermissions makes the IdP, which enforcement reads from, match the database, which
// records what was granted. They differ after the IdP's data is reset, after a failed rollback in
// GrantCustomPermissions, and for grants made before enforcement read from the IdP.
func (s *AuthService) reconcileCustomPermissions(ctx context.Context, user *domain.UserAccount, idpPermissions []string) {
	if samePermissions(user.CustomPermissions, idpPermissions) {
		return
	}
	if err := s.identityClient.SetCustomPermissions(ctx, user.ExternalID, user.CustomPermissions); err != nil {
		logger.Warn("Notice: failed to restore custom permissions with the IdP",
			zap.String("username", user.Username),
			zap.Error(err),
		)
		return
	}
	logger.Info("Restored custom permissions with the IdP from the database",
		zap.String("username", user.Username),
		zap.Strings("permissions", user.CustomPermissions),
	)
}

func samePermissions(a []string, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// validatePermissions rejects anything that can't be granted, so a typo or a permission no route checks
// fails at grant time instead of quietly granting nothing.
func validatePermissions(permissions []string) error {
	for _, permission := range permissions {
		if !rbac.IsGrantable(permission) {
			return apperr.WithDetail(domain.ErrInvalidInput, fmt.Sprintf("permission %q can't be granted", permission))
		}
	}
	return nil
}

// errNotApplicationUser marks an IdP account this service deliberately doesn't sync: a machine
// account, a human without tenant_id metadata (e.g. Zitadel's own console admin), or one without a
// valid role, who must get no access rather than a guessed role.
var errNotApplicationUser = errors.New("not an application user")

// SyncUserFromIdP fetches one user from the IdP by its ID and creates (or links) their local row.
// It covers users created in the IdP after SyncInitialUsers ran at startup. Returns an error
// wrapping domain.ErrUserNotFound if the IdP has no such application user.
func (s *AuthService) SyncUserFromIdP(ctx context.Context, externalID string) (*domain.UserAccount, error) {
	if externalID == "" {
		return nil, fmt.Errorf("IdP user id is empty: %w", domain.ErrUserNotFound)
	}
	zUser, err := s.identityClient.GetUser(ctx, externalID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch IdP user %s: %w", externalID, err)
	}
	idpUser, err := s.accountFromIdPUser(ctx, zUser)
	if err != nil {
		if errors.Is(err, errNotApplicationUser) {
			return nil, fmt.Errorf("IdP user %s is not an application user: %w", externalID, domain.ErrUserNotFound)
		}
		return nil, err
	}
	user, err := s.upsertIdPUser(ctx, idpUser)
	if err != nil {
		return nil, err
	}
	logger.Info("Synced user from IdP on first use",
		zap.String("username", user.Username),
		zap.String("external_id", user.ExternalID),
		zap.String("tenant_id", user.TenantID),
	)
	return user, nil
}

// findOrSyncByExternalID returns the local user linked to externalID, syncing them from the IdP
// if there is no such row yet.
func (s *AuthService) findOrSyncByExternalID(ctx context.Context, externalID string) (*domain.UserAccount, error) {
	if externalID != "" {
		if user, err := s.userRepo.FindByExternalID(ctx, externalID); err == nil && user != nil {
			return user, nil
		}
	}
	return s.SyncUserFromIdP(ctx, externalID)
}

// accountFromIdPUser builds an unsaved local account from an IdP user (ListUsers/GetUser shape)
// and its tenant_id/tenant_subdomain/role metadata. Returns errNotApplicationUser for accounts
// that should not be synced.
func (s *AuthService) accountFromIdPUser(ctx context.Context, zUser map[string]any) (*domain.UserAccount, error) {
	if _, isHuman := zUser["human"].(map[string]any); !isHuman {
		return nil, errNotApplicationUser // machine/service account, e.g. skool-bootstrap-sa
	}
	username, _ := zUser["username"].(string)
	externalID, _ := zUser["userId"].(string)
	if username == "" || externalID == "" {
		return nil, errNotApplicationUser
	}

	metadata, err := s.identityClient.GetUserMetadata(ctx, externalID)
	if err != nil {
		return nil, fmt.Errorf("failed to read IdP metadata for %s: %w", username, err)
	}
	tenantID := metadata["tenant_id"]
	if tenantID == "" {
		return nil, errNotApplicationUser // e.g. Zitadel's own built-in console admin account
	}

	role := rbac.Role(metadata["role"])
	if !role.IsValid() {
		logger.Warn("IdP user has no valid role metadata; not syncing them",
			zap.String("username", username),
			zap.String("role", metadata["role"]),
		)
		return nil, errNotApplicationUser
	}

	email, fullName := humanProfileFromZitadelUser(zUser)
	if fullName == "" {
		fullName = username
	}
	return &domain.UserAccount{
		ExternalID: externalID,
		TenantID:   tenantID,
		Subdomain:  metadata["tenant_subdomain"],
		Username:   username,
		Email:      email,
		FullName:   fullName,
		Role:       role,
		// Keeps grants when this user's local row has to be recreated.
		CustomPermissions: iamclaims.DecodeCustomPermissions(metadata[iamclaims.MetadataKeyCustomPermissions]),
	}, nil
}

// upsertIdPUser makes sure idpUser has a local row: an existing row linked to its external ID is
// returned as is, a row with the same username is relinked to the external ID (e.g. after
// Zitadel's database was reset), and otherwise a new row is created.
func (s *AuthService) upsertIdPUser(ctx context.Context, idpUser *domain.UserAccount) (*domain.UserAccount, error) {
	if user, err := s.userRepo.FindByExternalID(ctx, idpUser.ExternalID); err == nil && user != nil {
		return user, nil
	}
	if user, err := s.userRepo.FindByUsername(ctx, idpUser.Username); err == nil && user != nil {
		if user.ExternalID == idpUser.ExternalID {
			return user, nil // linked by a concurrent request since the lookup above
		}
		user.ExternalID = idpUser.ExternalID
		if err := s.userRepo.Update(ctx, user); err != nil {
			return nil, fmt.Errorf("failed to relink user %s to IdP account: %w", user.Username, err)
		}
		return user, nil
	}

	now := time.Now()
	user := *idpUser
	user.ID = uuid.New().String()
	user.CreatedAt = now
	user.UpdatedAt = now
	if err := s.userRepo.Save(ctx, &user); err != nil {
		// Two first requests for the same user can race; the loser's insert hits the unique
		// external_id/username constraint, and the winner's row is the one to use.
		if existing, findErr := s.userRepo.FindByExternalID(ctx, idpUser.ExternalID); findErr == nil && existing != nil {
			return existing, nil
		}
		return nil, fmt.Errorf("failed to save user %s synced from IdP: %w", idpUser.Username, err)
	}
	return &user, nil
}

// GetCurrentUser resolves the signed-in user's profile like GetUserProfile, syncing them from the
// IdP when there is no local row yet (their first request after being created in Zitadel).
func (s *AuthService) GetCurrentUser(ctx context.Context, identifier string) (*domain.UserAccount, error) {
	user, err := s.GetUserProfile(ctx, identifier)
	if err == nil {
		return user, nil
	}
	if !errors.Is(err, domain.ErrUserNotFound) {
		return nil, err
	}
	user, err = s.SyncUserFromIdP(ctx, identifier)
	if err != nil {
		logger.Warn("Could not sync signed-in user from IdP", zap.String("identifier", identifier), zap.Error(err))
		return nil, fmt.Errorf("user %s not found locally or in IdP: %w", identifier, domain.ErrUserNotFound)
	}
	return user, nil
}

// humanProfileFromZitadelUser reads email/display-name out of a Users v2 GetUserByUsername
// result — a raw map[string]interface{} (see pkg/zitadel.Client.GetUserByUsername), shaped like
// {"userId":..., "human":{"profile":{"displayName":...}, "email":{"email":...}}, ...}. Returns
// zero values if the shape doesn't match (e.g. a machine user, which has no "human" field).
func humanProfileFromZitadelUser(zUser map[string]any) (email, fullName string) {
	human, _ := zUser["human"].(map[string]any)
	if human == nil {
		return "", ""
	}
	if em, ok := human["email"].(map[string]any); ok {
		email, _ = em["email"].(string)
	}
	if profile, ok := human["profile"].(map[string]any); ok {
		fullName, _ = profile["displayName"].(string)
	}
	return email, fullName
}

// RefreshToken exchanges an OAuth2 refresh token for a fresh access token and user profile
func (s *AuthService) RefreshToken(ctx context.Context, refreshToken string) (*AuthResponseDTO, error) {
	if refreshToken == "" {
		return nil, apperr.New("refresh_token is required")
	}

	tokenResp, err := s.identityClient.RefreshToken(ctx, refreshToken)
	if err != nil {
		if errors.Is(err, iamclaims.ErrInvalidRefreshToken) {
			return nil, fmt.Errorf("%w: %w", domain.ErrInvalidRefreshToken, err)
		}
		return nil, fmt.Errorf("token refresh failed: %w", err)
	}

	// 1. Verify the refreshed access token and read its claims
	claims, err := s.tokenVerifier.Verify(ctx, tokenResp.AccessToken)
	if err != nil {
		return nil, fmt.Errorf("refreshed access token did not verify: %w", err)
	}

	// 2. Resolve User Account Profile, syncing it from the IdP if it has no local row yet
	user, err := s.GetUserProfile(ctx, claims.UserID)
	if err != nil && claims.Username != "" {
		user, err = s.GetUserProfile(ctx, claims.Username)
	}
	if err != nil {
		user, err = s.findOrSyncByExternalID(ctx, claims.UserID)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve local account for refreshed token: %w", err)
		}
	}

	if err := s.checkSchoolInService(ctx, user); err != nil {
		return nil, err
	}

	// 3. The session limit counts from the original sign-in (auth_time or LastLoginAt), however
	// often the tokens are refreshed. When the absolute cap has passed, revoke the token and refuse.
	var authTime time.Time
	if claims.AuthTime > 0 {
		authTime = time.Unix(claims.AuthTime, 0)
	}
	sessionLeft := s.sessionSecondsLeft(ctx, user, authTime)
	if sessionLeft < 0 {
		tokenToRevoke := tokenResp.RefreshToken
		if tokenToRevoke == "" {
			tokenToRevoke = refreshToken
		}
		if err := s.identityClient.RevokeToken(ctx, tokenToRevoke); err != nil {
			logger.Warn("Could not revoke expired refresh token", zap.String("user_id", user.ID), zap.Error(err))
		}
		return nil, domain.ErrInvalidRefreshToken
	}

	s.rememberRefreshTokenOwner(ctx, tokenResp.RefreshToken, claims.UserID)

	// 4. Resolve Effective Permissions
	effectivePerms := rbac.DefaultRolePermissions[user.Role]
	effectivePerms = append(effectivePerms, user.CustomPermissions...)

	var sessionExpiresAt int64
	if sessionLeft > 0 {
		sessionExpiresAt = time.Now().Add(time.Duration(sessionLeft) * time.Second).Unix()
	}

	return &AuthResponseDTO{
		AccessToken:  tokenResp.AccessToken,
		RefreshToken: tokenResp.RefreshToken,
		ExpiresIn:    tokenResp.ExpiresIn,
		TokenType:    tokenResp.TokenType,
		User:         *user,
		Permissions:  effectivePerms,

		SessionExpiresIn: sessionLeft,
		SessionExpiresAt: sessionExpiresAt,
	}, nil
}

// Logout revokes the given refresh token at the IdP (RFC 7009). If a valid Bearer token is also
// supplied (either via bearerToken or authenticatedUserID), the refresh token must be recorded as
// that user's own: ErrPermissionDenied if it belongs to someone else, ErrRefreshTokenOwnerUnknown
// if its owner isn't known. Either way nothing is revoked. The IdP is not asked who owns the token:
// Zitadel refuses introspection from this public client.
func (s *AuthService) Logout(ctx context.Context, refreshToken string, bearerToken string, authenticatedUserID string) error {
	cleanToken := strings.TrimSpace(refreshToken)
	if cleanToken == "" {
		return domain.ErrInvalidInput
	}

	bearerUserID := ""
	if cleanBearer := strings.TrimSpace(bearerToken); cleanBearer != "" {
		if claims, err := s.tokenVerifier.Verify(ctx, cleanBearer); err == nil && claims != nil {
			bearerUserID = claims.UserID
		}
	} else if authenticatedUserID != "" {
		bearerUserID = authenticatedUserID
	}

	if bearerUserID != "" {
		if err := s.checkRefreshTokenOwner(ctx, cleanToken, bearerUserID); err != nil {
			return err
		}
	}

	if err := s.identityClient.RevokeToken(ctx, cleanToken); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrIdentityProvider, err)
	}
	return nil
}

// GrantCustomPermissions assigns granular permission overrides to a user
func (s *AuthService) GrantCustomPermissions(ctx context.Context, userID string, perms []string, operatorUserID string) (*domain.UserAccount, error) {
	if err := validatePermissions(perms); err != nil {
		return nil, err
	}
	user, err := s.userRepo.FindByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to find user: %w", err)
	}
	if user.ExternalID == "" {
		return nil, fmt.Errorf("user %s has no IdP account to enforce permissions on: %w", userID, domain.ErrInvalidInput)
	}

	// The IdP first: if it fails nothing has changed, so a failed revocation can't look successful
	// in the database while the old permissions are still being enforced.
	previous := user.CustomPermissions
	if err := s.identityClient.SetCustomPermissions(ctx, user.ExternalID, perms); err != nil {
		return nil, fmt.Errorf("failed to store custom permissions with the IdP: %w", err)
	}

	user.CustomPermissions = perms
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.UserRepository, tx pgx.Tx) error {
		if err := txRepo.Update(ctx, user); err != nil {
			return fmt.Errorf("failed to update user permissions: %w", err)
		}
		return s.publish(ctx, tx, domain.EventUserPermissionsGranted, user.TenantID, domain.UserPermissionsGrantedPayload{
			UserID: user.ID, ExternalID: user.ExternalID, TenantID: user.TenantID, GrantedPermissions: perms, OperatorUserID: operatorUserID,
		})
	})
	if err != nil {
		if restoreErr := s.identityClient.SetCustomPermissions(ctx, user.ExternalID, previous); restoreErr != nil {
			logger.Error("Failed to restore custom permissions after a failed update; the next auth-service start repairs them",
				zap.String("user_id", userID),
				zap.Error(restoreErr),
			)
		}
		return nil, err
	}

	s.writeAudit(ctx, &domain.AuditLog{
		ID:        uuid.New().String(),
		TenantID:  user.TenantID,
		UserID:    operatorUserID,
		Action:    "PERMISSIONS_UPDATED",
		Resource:  "users/" + userID + "/permissions",
		Details:   map[string]any{"granted_permissions": perms},
		Timestamp: time.Now(),
	})

	return user, nil
}

// GetAuditLogs retrieves paginated audit trails for a tenant
func (s *AuthService) GetAuditLogs(ctx context.Context, tenantID string, page int, pageSize int) ([]*domain.AuditLog, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	offset := (page - 1) * pageSize
	return s.auditRepo.ListByTenant(ctx, tenantID, offset, pageSize)
}

// GetUserByID retrieves user profile by internal database ID
func (s *AuthService) GetUserByID(ctx context.Context, id string) (*domain.UserAccount, error) {
	return s.userRepo.FindByID(ctx, id)
}

// GetUserByExternalID retrieves user profile by external IdP subject UUID
func (s *AuthService) GetUserByExternalID(ctx context.Context, externalID string) (*domain.UserAccount, error) {
	return s.userRepo.FindByExternalID(ctx, externalID)
}

// GetUserProfile retrieves user profile by internal ID, external IdP UUID, or username
func (s *AuthService) GetUserProfile(ctx context.Context, identifier string) (*domain.UserAccount, error) {
	if identifier == "" {
		return nil, domain.ErrUserNotFound
	}
	// 1. Try by internal database UUID
	user, err := s.userRepo.FindByID(ctx, identifier)
	if err == nil && user != nil {
		return user, nil
	}
	// 2. Try by external IdP UUID (sub claim)
	user, err = s.userRepo.FindByExternalID(ctx, identifier)
	if err == nil && user != nil {
		return user, nil
	}
	// 3. Try by username
	user, err = s.userRepo.FindByUsername(ctx, identifier)
	if err == nil && user != nil {
		return user, nil
	}
	return nil, domain.ErrUserNotFound
}

// mustNewTokenSealer keys sealed tokens with auth-service's own sealing key (AUTH_SEALING_KEY), which
// its replicas share and no other service holds. It only fails if the OS RNG does, in which case
// nothing else here would be safe either.
func mustNewTokenSealer(cfg *config.Config) *tokenSealer {
	sealer, err := newTokenSealer(cfg.Auth.SealingKey)
	if err != nil {
		panic(err)
	}
	return sealer
}

// newLoginHintSignerFromConfig builds the signer for account-email sign-in links. A nil result
// (only if the OS RNG fails) just means those links won't pre-fill the form.
func newLoginHintSignerFromConfig(cfg *config.Config) *LoginHintSigner {
	if cfg.Auth.LoginHintSecret == "" {
		logger.Warn("AUTH_LOGIN_HINT_SECRET is not set: using a random secret, so sign-in links in account emails stop pre-filling after a restart")
	}
	signer, err := NewLoginHintSigner(cfg.Auth.LoginHintSecret, DefaultLoginHintTTL, nil)
	if err != nil {
		logger.Error("Failed to create login hint signer", zap.Error(err))
		return nil
	}
	return signer
}
