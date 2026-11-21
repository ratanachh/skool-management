package domain

// Event type names published by auth-service. Framework-free, no eventbus/pgx imports, per the
// domain-purity rule.
//
// Scope decision: ProvisionUser and GrantCustomPermissions are genuine state changes other
// services may want to react to (e.g. notification-service welcoming a new user), so they get
// events. A successful login is NOT a state change in the usual sense — it's a very
// high-frequency action, and the audit trail (domain.AuditLog, "USER_LOGIN") already exists
// specifically to record it. Publishing a bus event per login would flood every stream for
// comparatively little benefit (nothing in this codebase currently needs to react to logins in
// real time), so EventUserLoggedIn is deliberately NOT added here. If a real consumer need shows
// up later (e.g. security alerting on logins from a new location), add it the same way.
const (
	EventUserProvisioned        = "auth.user.provisioned.v1"
	EventUserPermissionsGranted = "auth.user.permissions_granted.v1"
	EventUserPasswordChanged    = "auth.user.password_changed.v1"
)

// UserProvisionedPayload backs EventUserProvisioned.
type UserProvisionedPayload struct {
	UserID     string `json:"user_id"`
	TenantID   string `json:"tenant_id,omitempty"`
	Username   string `json:"username"`
	Email      string `json:"email"`
	Role       string `json:"role"`
	ExternalID string `json:"external_id,omitempty"`
}

// UserPermissionsGrantedPayload backs EventUserPermissionsGranted. The API gateway drops its cached
// copy of the user's permissions when it sees one, keyed by ExternalID (the Zitadel user ID).
type UserPermissionsGrantedPayload struct {
	UserID             string   `json:"user_id"`
	ExternalID         string   `json:"external_id,omitempty"`
	TenantID           string   `json:"tenant_id,omitempty"`
	GrantedPermissions []string `json:"granted_permissions"`
	OperatorUserID     string   `json:"operator_user_id,omitempty"`
}

// Password change methods carried by UserPasswordChangedPayload.Method.
const (
	PasswordChangeMethodReset  = "reset"
	PasswordChangeMethodChange = "change"
)

// UserPasswordChangedPayload backs EventUserPasswordChanged, published after a reset (which also
// clears any login lockout) or a signed-in change. notification-service emails the user from it,
// so it carries the contact details and school; it never carries a reset code or password.
type UserPasswordChangedPayload struct {
	UserID    string `json:"user_id"`
	TenantID  string `json:"tenant_id,omitempty"`
	Subdomain string `json:"subdomain,omitempty"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	FullName  string `json:"full_name,omitempty"`
	Method    string `json:"method"`
	Unlocked  bool   `json:"unlocked"`
	// LoginHint is a signed, expiring token the email's sign-in link carries; the sign-in page
	// resolves it to the user's current email. Not a credential: it can't sign anyone in.
	LoginHint string `json:"login_hint,omitempty"`
}
