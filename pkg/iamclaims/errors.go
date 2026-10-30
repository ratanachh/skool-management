package iamclaims

import "errors"

// IdP-neutral credential errors. Identity-provider clients (pkg/zitadel) wrap their provider-
// specific failures in these so callers can branch with errors.Is without importing a provider.
var (
	// ErrInvalidVerificationCode means a password-reset code is wrong, expired, or already used.
	ErrInvalidVerificationCode = errors.New("verification code is invalid or expired")
	// ErrPasswordPolicyViolation means a new password does not meet the IdP's complexity policy.
	ErrPasswordPolicyViolation = errors.New("password does not meet the password policy")
	// ErrInvalidCurrentPassword means the current password supplied for a change is wrong.
	ErrInvalidCurrentPassword = errors.New("current password is incorrect")
)
