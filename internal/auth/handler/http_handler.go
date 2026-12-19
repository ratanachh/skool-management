package handler

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

type AuthHandler struct {
	svc *service.AuthService
}

func NewAuthHandler(svc *service.AuthService) *AuthHandler {
	return &AuthHandler{svc: svc}
}

func (h *AuthHandler) RegisterRoutes(router fiber.Router) {
	authGroup := router.Group("/auth")

	// Public discovery routes
	authGroup.Post("/login", h.Login)
	authGroup.Post("/login/mfa", h.CompleteMFALogin)
	authGroup.Post("/login/mfa/enroll", h.StartMFAEnrollment)
	authGroup.Post("/parent-registration", h.RequestParentRegistration)
	authGroup.Post("/parent-registration/confirm", h.ConfirmParentRegistration)
	authGroup.Post("/refresh", h.RefreshToken)
	authGroup.Post("/logout", h.Logout)
	authGroup.Post("/forgot-password", h.ForgotPassword)
	authGroup.Post("/reset-password", h.ResetPassword)
	authGroup.Get("/login-hint", h.ResolveLoginHint)

	// Authenticated profile
	authGroup.Get("/me", h.GetCurrentUser)
	authGroup.Post("/me/password", h.ChangePassword)

	// RBAC-Guarded Routes (Declarative Route-Level Middlewares)
	authGroup.Post("/users", middleware.RequirePermission(rbac.PermMemberWrite), h.ProvisionUser)
	authGroup.Post("/users/:id/permissions", middleware.RequirePermission(rbac.PermSettingsWrite), h.GrantPermissions)
	authGroup.Post("/users/:id/password-reset", middleware.RequirePermission(rbac.PermMemberWrite), h.AdminRequestPasswordReset)
	// Removes a second factor, so a custom grant of member:write isn't enough: admins only.
	authGroup.Delete("/users/:id/mfa", middleware.RequireRole(rbac.RoleSchoolAdmin), h.ResetUserMFA)
	authGroup.Get("/audit-logs", middleware.RequirePermission(rbac.PermAuditRead), h.GetAuditLogs)
}

// Login godoc
// @Summary      Password Login
// @Description  Authentication returning signed JWT with tenant claims and RBAC roles
// @Tags         Authentication (Public)
// @Accept       json
// @Produce      json
// @Param        payload body service.LoginRequestDTO true "Login Credentials"
// @Success      200 {object} response.APIResponse{data=service.AuthResponseDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      429 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/login [post]
func (h *AuthHandler) Login(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var req service.LoginRequestDTO
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ipAddress := middleware.ClientIP(c)
	userAgent := c.Get("User-Agent")

	resp, err := h.svc.LoginWithDirectGrant(ctx, req, ipAddress, userAgent)
	switch {
	case err == nil:
		return response.Success(c, resp)
	case errors.Is(err, domain.ErrInvalidInput):
		return response.Error(c, fiber.StatusBadRequest, "Username and password are required")
	case errors.Is(err, domain.ErrInvalidCredentials):
		return response.Error(c, fiber.StatusUnauthorized, domain.ErrInvalidCredentials.Error())
	case errors.Is(err, domain.ErrAccountLocked):
		return response.Error(c, fiber.StatusUnauthorized, domain.ErrAccountLocked.Error())
	case errors.Is(err, domain.ErrSchoolSuspended):
		return response.Error(c, fiber.StatusForbidden, domain.ErrSchoolSuspended.Error())
	default:
		// Not 502/503: the web client's gateway transport answers those from its mock API, which
		// would sign someone in with a mock session during a real login failure.
		return response.Error(c, fiber.StatusInternalServerError, "Sign-in is temporarily unavailable. Please try again shortly.")
	}

}

// RefreshToken godoc
// @Summary      Refresh Access Token
// @Description  Exchanges a Refresh Token for a new Access Token
// @Tags         Authentication (Public)
// @Accept       json
// @Produce      json
// @Param        payload body service.RefreshTokenDTO true "Refresh Token Payload"
// @Success      200 {object} response.APIResponse{data=service.AuthResponseDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      429 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/refresh [post]
func (h *AuthHandler) RefreshToken(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.RefreshTokenDTO
	if err := c.BodyParser(&dto); err != nil || dto.RefreshToken == "" {
		return response.Error(c, fiber.StatusBadRequest, "refresh_token is required")
	}

	resp, err := h.svc.RefreshToken(ctx, dto.RefreshToken)
	if errors.Is(err, domain.ErrSchoolSuspended) {
		// The session is valid; the school isn't. Answered as sign-in answers it.
		return response.Error(c, fiber.StatusForbidden, domain.ErrSchoolSuspended.Error())
	}
	if err != nil {
		return response.FromError(c, fiber.StatusUnauthorized, err)
	}
	return response.Success(c, resp)
}

// Logout godoc
// @Summary      Logout and Revoke Refresh Token
// @Description  Revokes a refresh token at the IdP (RFC 7009). If a Bearer token is also sent, the refresh token must have been issued to that user, or nothing is revoked (403).
// @Tags         Authentication (Public)
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        payload body service.LogoutRequestDTO true "Refresh Token Payload"
// @Success      204 "No Content"
// @Failure      400 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /auth/logout [post]
func (h *AuthHandler) Logout(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.LogoutRequestDTO
	if err := c.BodyParser(&dto); err != nil || strings.TrimSpace(dto.RefreshToken) == "" {
		return response.Error(c, fiber.StatusBadRequest, "refresh_token is required")
	}

	err := h.svc.Logout(ctx, dto.RefreshToken, c.Get("Authorization"), middleware.UserID(c))
	switch {
	case err == nil:
		return c.SendStatus(fiber.StatusNoContent)
	case errors.Is(err, domain.ErrInvalidInput):
		return response.Error(c, fiber.StatusBadRequest, "refresh_token is required")
	case errors.Is(err, domain.ErrPermissionDenied), errors.Is(err, domain.ErrRefreshTokenOwnerUnknown):
		return response.FromError(c, fiber.StatusForbidden, err)
	case errors.Is(err, domain.ErrIdentityProvider):
		return response.FromError(c, fiber.StatusServiceUnavailable, err)
	default:
		return response.FromError(c, fiber.StatusServiceUnavailable, err)
	}
}

// ProvisionUser godoc
// @Summary      Provision a new User
// @Description  Creates user account with password credentials (Super Admin / School Admin)
// @Tags         User Management (School Admin)
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        payload body service.CreateUserDTO true "User Provisioning Payload"
// @Success      201 {object} response.APIResponse{data=domain.UserAccount}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/users [post]
func (h *AuthHandler) ProvisionUser(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	operatorID := middleware.UserID(c)
	if operatorID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required to provision users")
	}

	var dto service.CreateUserDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	// Only a super admin chooses the tenant, a platform role or custom permissions. A school admin
	// creates ordinary users in their own school, whatever the request body says. Anyone else
	// holding this route's permission through a custom grant can't create a school admin, which
	// would hand them more authority than they were granted.
	if operatorRole := middleware.UserRole(c); operatorRole != rbac.RoleSuperAdmin {
		tenantID := middleware.TenantID(c)
		if tenantID == "" || dto.Role == rbac.RoleSuperAdmin || (dto.Role == rbac.RoleSchoolAdmin && operatorRole != rbac.RoleSchoolAdmin) {
			return response.Error(c, fiber.StatusForbidden, "Forbidden: insufficient privileges to provision users")
		}
		dto.TenantID = tenantID
		dto.Subdomain = middleware.TenantSubdomain(c)
		dto.Permissions = nil
	}

	user, err := h.svc.ProvisionUser(ctx, dto, operatorID)
	if err != nil {
		if errors.Is(err, domain.ErrPermissionDenied) {
			return response.Error(c, fiber.StatusForbidden, "Forbidden: insufficient privileges to provision users")
		}
		if errors.Is(err, domain.ErrUserAlreadyExists) || errors.Is(err, domain.ErrEmailAlreadyExists) {
			return response.FromError(c, fiber.StatusConflict, err)
		}
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, user)
}

// GetCurrentUser godoc
// @Summary      Get Current Authenticated User Profile & Effective Permissions
// @Description  Returns the signed-in user's profile. A user created in the IdP after auth-service started is synced into the local database on this first call.
// @Tags         Authentication
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.APIResponse{data=domain.UserAccount}
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /auth/me [get]
func (h *AuthHandler) GetCurrentUser(c *fiber.Ctx) error {
	userID := middleware.UserID(c)
	if userID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required: missing or invalid token")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	user, err := h.svc.GetCurrentUser(ctx, userID)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, "User identity not found")
	}
	return response.Success(c, user)
}

// GrantPermissions godoc
// @Summary      Grant Granular Permissions to a User
// @Description  Replaces a user's custom permissions, held on top of their role. Changes apply at the gateway within about a minute. Callers other than a super admin may only grant permissions they hold, to users of their own school.
// @Tags         RBAC & User Management (School Admin)
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id path string true "User ID"
// @Param        payload body service.GrantPermissionDTO true "Permissions List"
// @Success      200 {object} response.APIResponse{data=domain.UserAccount}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/users/{id}/permissions [post]
func (h *AuthHandler) GrantPermissions(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	operatorID := middleware.UserID(c)
	if operatorID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required to grant permissions")
	}

	id := c.Params("id")
	var dto service.GrantPermissionDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid payload")
	}

	// Anyone but a super admin may only grant what they hold themselves, to users of their own school.
	if middleware.UserRole(c) != rbac.RoleSuperAdmin {
		target, err := h.svc.GetUserByID(ctx, id)
		if err != nil || target.TenantID == "" || target.TenantID != middleware.TenantID(c) {
			return response.Error(c, fiber.StatusNotFound, "User not found")
		}
		for _, permission := range dto.Permissions {
			if !middleware.HasPermission(c, permission) {
				return response.Error(c, fiber.StatusForbidden, "Forbidden: insufficient privileges to grant custom permissions")
			}
		}
	}

	updated, err := h.svc.GrantCustomPermissions(ctx, id, dto.Permissions, operatorID)
	if err != nil {
		if errors.Is(err, domain.ErrPermissionDenied) {
			return response.Error(c, fiber.StatusForbidden, "Forbidden: insufficient privileges to grant custom permissions")
		}
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, updated)
}

// GetAuditLogs godoc
// @Summary      Query Security Audit Trails
// @Description  Retrieves paginated audit logs for logins, role escalations, and sensitive mutations
// @Tags         Audit & Security (Super Admin / School Admin)
// @Security     BearerAuth
// @Produce      json
// @Param        page query int false "Page number"
// @Param        page_size query int false "Page size"
// @Param        tenant_id query string false "Tenant ID (Super Admin only)"
// @Success      200 {object} response.APIResponse{data=[]domain.AuditLog}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/audit-logs [get]
func (h *AuthHandler) GetAuditLogs(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	userID := middleware.UserID(c)
	if userID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required to query audit trails")
	}

	tenantID := middleware.TenantID(c)
	userRole := string(middleware.UserRole(c))

	// Prevent other user beside superadmin role to access another tenant
	if rbac.Role(userRole) == rbac.RoleSuperAdmin {
		if queryTenant := c.Query("tenant_id"); queryTenant != "" && queryTenant != "all" {
			tenantID = queryTenant
		} else {
			tenantID = ""
		}
	} else if tenantID == "" {
		return response.Error(c, fiber.StatusForbidden, "Tenant context is required to query audit trails")
	}

	page, _ := strconv.Atoi(c.Query("page", "1"))
	pageSize, _ := strconv.Atoi(c.Query("page_size", "20"))

	logs, total, err := h.svc.GetAuditLogs(ctx, tenantID, page, pageSize)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}

	return response.Paginated(c, logs, total, page, pageSize)
}

// passwordResetAcceptedMessage is returned whether or not the email has an account, so the
// endpoint can't be used to discover registered emails.
const passwordResetAcceptedMessage = "If an account with that email exists at this school, a password reset link has been sent."

// ForgotPassword godoc
// @Summary      Request a Password Reset Email
// @Description  Emails a reset link to the account with this email at the requesting school (resolved from the subdomain / X-Tenant-ID). Always returns 202, whether or not the account exists.
// @Tags         Authentication (Public)
// @Accept       json
// @Produce      json
// @Param        payload body service.ForgotPasswordDTO true "Account email"
// @Success      202 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      429 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/forgot-password [post]
func (h *AuthHandler) ForgotPassword(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.ForgotPasswordDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	tenantID := middleware.TenantID(c)
	subdomain := middleware.TenantSubdomain(c)
	if err := h.svc.RequestPasswordReset(ctx, tenantID, subdomain, dto.Email, middleware.ClientIP(c), c.Get("User-Agent")); err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Accepted(c, fiber.Map{"message": passwordResetAcceptedMessage})
}

// ResetPassword godoc
// @Summary      Reset Password with Emailed Code
// @Description  Sets a new password using the user_id and code from a reset email, and unlocks the account if it was locked after failed logins
// @Tags         Authentication (Public)
// @Accept       json
// @Produce      json
// @Param        payload body service.ResetPasswordDTO true "Reset code and new password"
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      429 {object} response.APIResponse
// @Router       /auth/reset-password [post]
func (h *AuthHandler) ResetPassword(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.ResetPasswordDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	tenantID := middleware.TenantID(c)
	subdomain := middleware.TenantSubdomain(c)
	if err := h.svc.ResetPassword(ctx, tenantID, subdomain, dto, middleware.ClientIP(c), c.Get("User-Agent")); err != nil {
		return passwordErrorResponse(c, err)
	}
	return response.Success(c, fiber.Map{"message": "Your password has been reset. You can now sign in."})
}

// ChangePassword godoc
// @Summary      Change Own Password
// @Description  Changes the signed-in user's password after verifying the current one
// @Tags         Authentication
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        payload body service.ChangePasswordDTO true "Current and new password"
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Router       /auth/me/password [post]
func (h *AuthHandler) ChangePassword(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	userID := middleware.UserID(c)
	if userID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required to change password")
	}

	var dto service.ChangePasswordDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	if err := h.svc.ChangePassword(ctx, userID, dto, middleware.ClientIP(c), c.Get("User-Agent")); err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			return response.Error(c, fiber.StatusUnauthorized, "Authentication required to change password")
		}
		return passwordErrorResponse(c, err)
	}
	return response.Success(c, fiber.Map{"message": "Your password has been changed."})
}

// AdminRequestPasswordReset godoc
// @Summary      Send a Password Reset Email to a User
// @Description  Emails a reset link to a user in the administrator's school (Super Admins: any school)
// @Tags         User Management (School Admin)
// @Security     BearerAuth
// @Produce      json
// @Param        id path string true "User ID"
// @Success      202 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/users/{id}/password-reset [post]
func (h *AuthHandler) AdminRequestPasswordReset(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	operatorID := middleware.UserID(c)
	if operatorID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required to reset passwords")
	}
	operatorTenantID := middleware.TenantID(c)
	operatorRole := string(middleware.UserRole(c))

	err := h.svc.AdminRequestPasswordReset(ctx, operatorID, operatorTenantID, rbac.Role(operatorRole), c.Params("id"), middleware.ClientIP(c), c.Get("User-Agent"))
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			return response.Error(c, fiber.StatusNotFound, "User not found")
		}
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Accepted(c, fiber.Map{"message": "A password reset link has been emailed to the user."})
}

// CompleteMFALogin godoc
// @Summary      Finish signing in with an authenticator code
// @Description  Exchanges the challenge from POST /auth/login and a code from the user's authenticator app for their tokens. A user still enrolling activates their authenticator with the same code. Wrong codes count towards account lockout.
// @Tags         Authentication (Public)
// @Accept       json
// @Produce      json
// @Param        payload body service.MFALoginDTO true "Challenge and code"
// @Success      200 {object} response.APIResponse{data=service.AuthResponseDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/login/mfa [post]
func (h *AuthHandler) CompleteMFALogin(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.MFALoginDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	resp, err := h.svc.CompleteMFALogin(ctx, dto, middleware.ClientIP(c), c.Get("User-Agent"))
	if err != nil {
		return mfaErrorResponse(c, err)
	}
	return response.Success(c, resp)
}

// StartMFAEnrollment godoc
// @Summary      Start adding an authenticator app during sign-in
// @Description  Returns the otpauth URI and secret for a user who passed their password but has no authenticator yet. Refused once one is set up.
// @Tags         Authentication (Public)
// @Accept       json
// @Produce      json
// @Param        payload body service.MFAEnrollDTO true "Challenge from POST /auth/login"
// @Success      200 {object} response.APIResponse{data=service.MFAEnrollment}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/login/mfa/enroll [post]
func (h *AuthHandler) StartMFAEnrollment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.MFAEnrollDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	enrollment, err := h.svc.StartMFAEnrollment(ctx, dto)
	if err != nil {
		return mfaErrorResponse(c, err)
	}
	return response.Success(c, enrollment)
}

func mfaErrorResponse(c *fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, domain.ErrInvalidMFACode):
		return response.Error(c, fiber.StatusUnauthorized, domain.ErrInvalidMFACode.Error())
	case errors.Is(err, domain.ErrMFAChallengeInvalid):
		return response.Error(c, fiber.StatusUnauthorized, domain.ErrMFAChallengeInvalid.Error())
	case errors.Is(err, domain.ErrAccountLocked):
		return response.Error(c, fiber.StatusUnauthorized, domain.ErrAccountLocked.Error())
	case errors.Is(err, domain.ErrMFAAlreadyEnrolled):
		return response.Error(c, fiber.StatusConflict, domain.ErrMFAAlreadyEnrolled.Error())
	case errors.Is(err, domain.ErrSchoolSuspended):
		return response.Error(c, fiber.StatusForbidden, domain.ErrSchoolSuspended.Error())
	default:
		// Not 502/503, for the same reason as Login.
		return response.Error(c, fiber.StatusInternalServerError, "Sign-in is temporarily unavailable. Please try again shortly.")
	}
}

// ResetUserMFA godoc
// @Summary      Reset a user's authenticator app
// @Description  Removes the user's authenticator so they enroll a new one at next sign-in, for someone who lost theirs
// @Tags         User Management (School Admin)
// @Security     BearerAuth
// @Produce      json
// @Param        id path string true "User ID"
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/users/{id}/mfa [delete]
func (h *AuthHandler) ResetUserMFA(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	err := h.svc.ResetUserMFA(ctx, middleware.UserID(c), middleware.TenantID(c), middleware.UserRole(c), c.Params("id"), middleware.ClientIP(c), c.Get("User-Agent"))
	if errors.Is(err, domain.ErrUserNotFound) {
		return response.Error(c, fiber.StatusNotFound, "User not found")
	}
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, "Could not reset the authenticator, please try again later")
	}
	return response.Success(c, fiber.Map{"message": "The user will set up a new authenticator at next sign-in."})
}

// hasJSONBody reports whether the request says its body is JSON. A request that doesn't say is refused.
func hasJSONBody(c *fiber.Ctx) bool {
	mediaType, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType))
	return (err == nil || errors.Is(err, mime.ErrInvalidMediaParameter)) && mediaType == fiber.MIMEApplicationJSON
}

// RequestParentRegistration godoc
// @Summary      Request a parent account
// @Description  Emails a registration link when the admission number, date of birth and guardian email match a student of the school. The answer is the same whether or not they match. Only for schools with parent self-registration on.
// @Tags         Authentication (Public)
// @Accept       json
// @Produce      json
// @Param        payload body service.RequestParentRegistrationDTO true "Child's details and guardian email"
// @Success      202 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      415 {object} response.APIResponse
// @Failure      429 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /auth/parent-registration [post]
func (h *AuthHandler) RequestParentRegistration(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.RequestParentRegistrationDTO
	if !hasJSONBody(c) || json.Unmarshal(c.Body(), &dto) != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	err := h.svc.RequestParentRegistration(ctx, middleware.TenantID(c), middleware.TenantSubdomain(c), dto)
	switch {
	case err == nil:
		return response.Accepted(c, fiber.Map{"message": "If these details match our records, a registration link has been emailed."})
	case errors.Is(err, domain.ErrRegistrationDisabled):
		return response.Error(c, fiber.StatusNotFound, domain.ErrRegistrationDisabled.Error())
	case errors.Is(err, domain.ErrInvalidInput):
		return response.FromError(c, fiber.StatusBadRequest, err)
	default:
		return response.Error(c, fiber.StatusInternalServerError, "Could not process the request, please try again later")
	}
}

// ConfirmParentRegistration godoc
// @Summary      Create a parent account from a registration link
// @Description  Creates the account and links it to the child named in the emailed link. The link can't be reused.
// @Tags         Authentication (Public)
// @Accept       json
// @Produce      json
// @Param        payload body service.ConfirmParentRegistrationDTO true "Link token, name and password"
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      415 {object} response.APIResponse
// @Failure      429 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Router       /auth/parent-registration/confirm [post]
func (h *AuthHandler) ConfirmParentRegistration(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 15*time.Second)
	defer cancel()

	var dto service.ConfirmParentRegistrationDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	err := h.svc.ConfirmParentRegistration(ctx, middleware.TenantID(c), dto)
	switch {
	case err == nil:
		return response.Created(c, fiber.Map{"message": "Your account has been created."})
	case errors.Is(err, domain.ErrRegistrationDisabled):
		return response.Error(c, fiber.StatusNotFound, domain.ErrRegistrationDisabled.Error())
	case errors.Is(err, domain.ErrInvalidInput), errors.Is(err, domain.ErrInvalidUserDetails), errors.Is(err, domain.ErrInvalidRegistrationLink), errors.Is(err, domain.ErrWeakPassword), errors.Is(err, domain.ErrGuardianLinkFailed):
		return response.FromError(c, fiber.StatusBadRequest, err)
	default:
		return response.Error(c, fiber.StatusInternalServerError, "Could not create the account, please try again later")
	}
}

func passwordErrorResponse(c *fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, domain.ErrInvalidInput), errors.Is(err, domain.ErrInvalidResetCode),
		errors.Is(err, domain.ErrWeakPassword), errors.Is(err, domain.ErrInvalidPassword):
		return response.FromError(c, fiber.StatusBadRequest, err)
	case errors.Is(err, domain.ErrSchoolSuspended):
		return response.FromError(c, fiber.StatusForbidden, err)
	default:
		return response.Error(c, fiber.StatusInternalServerError, "Could not update the password, please try again later")
	}
}

// ResolveLoginHint godoc
// @Summary      Resolve a Sign-in Link's Login Hint
// @Description  Turns the signed hint token from an account email's sign-in link into the account's current email, so the sign-in form can be pre-filled. The token expires after 7 days and must belong to the requesting school.
// @Tags         Authentication (Public)
// @Produce      json
// @Param        token query string true "Login hint token from the email link"
// @Success      200 {object} response.APIResponse{data=service.LoginHintDTO}
// @Failure      404 {object} response.APIResponse
// @Router       /auth/login-hint [get]
func (h *AuthHandler) ResolveLoginHint(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	subdomain := middleware.TenantSubdomain(c)
	hint, err := h.svc.ResolveLoginHint(ctx, tenantID, subdomain, c.Query("token"))
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, service.ErrInvalidLoginHint.Error())
	}
	return response.Success(c, hint)
}
