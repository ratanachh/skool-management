package domain

// LoginRequest defines credentials and tenant context for the authentication API.
type LoginRequest struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	TenantID  string `json:"tenant_id,omitempty"`
	Subdomain string `json:"subdomain,omitempty"`
}

// UserAccount represents the authenticated user profile returned by the gateway.
type UserAccount struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	FullName  string `json:"full_name"`
	Role      string `json:"role"`
	TenantID  string `json:"tenant_id"`
	Subdomain string `json:"subdomain"`
}

// AuthData represents the payload returned on successful authentication.
//
// There is deliberately no refresh-token-expiry field here: the backend's own AuthResponseDTO
// omits it (see internal/auth/service/auth_service.go's doc comment) since the IAM provider
// never supplies a real value to report.
type AuthData struct {
	AccessToken  string      `json:"access_token"`
	RefreshToken string      `json:"refresh_token"`
	ExpiresIn    int64       `json:"expires_in"`
	TokenType    string      `json:"token_type"`
	User         UserAccount `json:"user"`
	Permissions  []string    `json:"permissions"`
	// Set instead of the tokens when the user must still pass 2FA.
	MFARequired        bool   `json:"mfa_required,omitempty"`
	EnrollmentRequired bool   `json:"enrollment_required,omitempty"`
	MFAChallenge       string `json:"mfa_challenge,omitempty"`
}

// AuthResponse represents the API gateway response wrapper.
type AuthResponse struct {
	Success bool      `json:"success"`
	Data    *AuthData `json:"data,omitempty"`
	Error   string    `json:"error,omitempty"`
}
