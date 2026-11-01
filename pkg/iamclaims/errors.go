package iamclaims

import "errors"

// IdP-neutral credential errors. Identity-provider clients (pkg/zitadel) wrap their provider-
// specific failures in these so callers can branch with errors.Is without importing a provider.
var (
	// ErrInvalidCredentials means the IdP rejected the login itself: an unknown user or a wrong
	// password. Any other login failure (the IdP down or misconfigured) says nothing about the
	// user's credentials and must not count towards their lockout.
	ErrInvalidCredentials = errors.New("invalid username or password")
	// ErrInvalidVerificationCode means a password-reset code is wrong, expired, or already used.
	ErrInvalidVerificationCode = errors.New("verification code is invalid or expired")
	// ErrPasswordPolicyViolation means a new password does not meet the IdP's complexity policy.
	ErrPasswordPolicyViolation = errors.New("password does not meet the password policy")
	// ErrInvalidCurrentPassword means the current password supplied for a change is wrong.
	ErrInvalidCurrentPassword = errors.New("current password is incorrect")
	// ErrInvalidRefreshToken means the IdP rejected a refresh token: it's expired, revoked or unknown,
	// so the user has to sign in again. An IdP outage or misconfiguration is a different error.
	ErrInvalidRefreshToken = errors.New("refresh token is invalid or expired")
	// ErrInvalidUserDetails means the IdP rejected the details of a new user, such as a malformed
	// email address or a missing name.
	ErrInvalidUserDetails = errors.New("user details are invalid")
	// ErrUserAlreadyExists means the IdP already has a user with these details.
	ErrUserAlreadyExists = errors.New("user already exists")
	// ErrInvalidOTP means a code from the user's authenticator app is wrong.
	ErrInvalidOTP = errors.New("authenticator code is incorrect")
)
