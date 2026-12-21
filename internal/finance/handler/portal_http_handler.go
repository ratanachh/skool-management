package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// PortalHTTPHandler exposes self-scoped Student & Parent Portal endpoints so a fee payer can see
// their own (or their linked child's) invoices and payment history. Ownership is verified via
// member-service's internal identity resolver, exactly as in the assessment-service portal.
type PortalHTTPHandler struct {
	invoiceSvc   *service.InvoiceService
	paymentSvc   *service.PaymentService
	memberClient *memberclient.Client
}

func NewPortalHTTPHandler(invoiceSvc *service.InvoiceService, paymentSvc *service.PaymentService, memberClient *memberclient.Client) *PortalHTTPHandler {
	return &PortalHTTPHandler{invoiceSvc: invoiceSvc, paymentSvc: paymentSvc, memberClient: memberClient}
}

func (h *PortalHTTPHandler) RegisterRoutes(router fiber.Router) {
	router.Get("/student/invoices", middleware.RequireRole(rbac.RoleStudent), h.ListMyInvoices)
	router.Get("/student/invoices/:invoiceId", middleware.RequireRole(rbac.RoleStudent), h.GetMyInvoice)

	router.Get("/parent/children/:studentId/invoices", middleware.RequireRole(rbac.RoleParent), h.ListChildInvoices)
	router.Get("/parent/children/:studentId/invoices/:invoiceId", middleware.RequireRole(rbac.RoleParent), h.GetChildInvoice)
}

func callerContext(c *fiber.Ctx) (schoolID string, userID string) {
	schoolID = middleware.TenantID(c)
	userID = middleware.UserID(c)
	return schoolID, userID
}

func accessErrorStatus(err error) int {
	switch {
	case errors.Is(err, memberclient.ErrAccessDenied):
		return fiber.StatusForbidden
	case errors.Is(err, memberclient.ErrUnavailable):
		return fiber.StatusServiceUnavailable
	default:
		return fiber.StatusBadGateway
	}
}

// -------------------------------------------------------------
// Student Portal
// -------------------------------------------------------------

// ListMyInvoices godoc
// @Summary      List my invoices
// @Description  Lists the authenticated STUDENT's own fee invoices as portal invoice DTOs (money fields only)
// @Tags         student-portal
// @Produce      json
// @Param        status query string false "Filter by status"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.PortalInvoice}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/invoices [get]
func (h *PortalHTTPHandler) ListMyInvoices(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	list, err := h.invoiceSvc.ListInvoices(ctx, schoolID, studentID, "", c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, domain.ToPortalInvoices(list))
}

// GetMyInvoice godoc
// @Summary      Get one of my invoices
// @Description  Returns one of the authenticated STUDENT's own invoices as the portal invoice DTO (money fields only)
// @Tags         student-portal
// @Produce      json
// @Param        invoiceId path string true "Invoice ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.PortalInvoice}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/invoices/{invoiceId} [get]
func (h *PortalHTTPHandler) GetMyInvoice(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	return h.respondInvoiceIfOwnedBy(c, ctx, schoolID, studentID)
}

// -------------------------------------------------------------
// Parent Portal
// -------------------------------------------------------------

// ListChildInvoices godoc
// @Summary      List a child's invoices
// @Description  Lists a linked child's invoices for the authenticated PARENT as portal invoice DTOs (money fields only)
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        status query string false "Filter by status"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.PortalInvoice}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/invoices [get]
func (h *PortalHTTPHandler) ListChildInvoices(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID := c.Params("studentId")
	if err := h.verifyChildAccess(ctx, schoolID, userID, studentID); err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	list, err := h.invoiceSvc.ListInvoices(ctx, schoolID, studentID, "", c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, domain.ToPortalInvoices(list))
}

// GetChildInvoice godoc
// @Summary      Get a linked child's invoice
// @Description  Returns one invoice of a linked child for the authenticated PARENT as the portal invoice DTO (money fields only)
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        invoiceId path string true "Invoice ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.PortalInvoice}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/invoices/{invoiceId} [get]
func (h *PortalHTTPHandler) GetChildInvoice(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID := c.Params("studentId")
	if err := h.verifyChildAccess(ctx, schoolID, userID, studentID); err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	return h.respondInvoiceIfOwnedBy(c, ctx, schoolID, studentID)
}

// -------------------------------------------------------------
// Shared helpers
// -------------------------------------------------------------

func (h *PortalHTTPHandler) resolveOwnStudentID(ctx context.Context, schoolID string, userID string) (string, error) {
	authorized, err := h.memberClient.GetAuthorizedStudents(ctx, schoolID, userID)
	if err != nil {
		return "", err
	}
	if authorized.Role != string(rbac.RoleStudent) || len(authorized.StudentIDs) == 0 {
		return "", memberclient.ErrAccessDenied
	}
	return authorized.StudentIDs[0], nil
}

func (h *PortalHTTPHandler) verifyChildAccess(ctx context.Context, schoolID string, userID string, studentID string) error {
	_, err := h.memberClient.VerifyStudentAccess(ctx, schoolID, userID, studentID)
	return err
}

// respondInvoiceIfOwnedBy fetches an invoice and confirms it actually belongs to studentID before
// returning it — an invoice ID alone must never leak another student's billing details.
func (h *PortalHTTPHandler) respondInvoiceIfOwnedBy(c *fiber.Ctx, ctx context.Context, schoolID string, studentID string) error {
	inv, err := h.invoiceSvc.GetInvoice(ctx, schoolID, c.Params("invoiceId"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	if inv.StudentID != studentID {
		return response.Error(c, fiber.StatusForbidden, "invoice does not belong to this student")
	}
	return response.Success(c, domain.ToPortalInvoice(inv))
}
