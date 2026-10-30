package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	authDomain "github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

type MemberHTTPHandler struct {
	svc *service.MemberService
}

func NewMemberHTTPHandler(svc *service.MemberService) *MemberHTTPHandler {
	return &MemberHTTPHandler{svc: svc}
}

func (h *MemberHTTPHandler) RegisterRoutes(router fiber.Router) {
	// Directory reads are open to teachers and school admins (member:read); every change, and
	// performance reviews, are school-admin only (member:write). Students and parents use the
	// portal routes instead (see PortalHTTPHandler).
	read := middleware.RequirePermission(authDomain.PermMemberRead)
	write := middleware.RequirePermission(authDomain.PermMemberWrite)
	// Staff submit their own leave and see its history.
	staff := middleware.RequireRole(authDomain.RoleTeacher, authDomain.RoleSchoolAdmin)

	// Staff Management
	router.Get("/staff", read, h.ListStaff)
	router.Get("/staff/:id", read, h.GetStaff)
	router.Post("/staff", write, h.CreateStaff)
	router.Put("/staff/:id", write, h.UpdateStaff)
	router.Delete("/staff/:id", write, h.DeleteStaff)
	router.Get("/staff/:id/workload", read, h.GetStaffWorkload)

	// Staff Leaves
	router.Post("/staff/:id/leaves", staff, h.ApplyLeave)
	router.Get("/staff/:id/leaves", staff, h.ListLeaves)
	router.Patch("/staff/leaves/:leaveId", write, h.ReviewLeave)

	// Performance Reviews
	router.Post("/staff/:id/reviews", write, h.CreateReview)
	router.Get("/staff/:id/reviews", write, h.ListReviews)

	// Student Admissions & Directory
	router.Get("/students", read, h.ListStudents)
	router.Get("/students/:id", read, h.GetStudent)
	router.Put("/students/:id", write, h.UpdateStudent)
	router.Post("/admissions", write, h.AdmitStudent)

	// Student Guardians & Sibling Associations
	router.Get("/students/:id/guardians", read, h.ListStudentGuardians)
	router.Post("/students/:id/guardians", write, h.LinkGuardian)
	router.Get("/students/:id/siblings", read, h.GetStudentSiblings)
	router.Post("/guardians", write, h.CreateGuardian)
	router.Get("/guardians", read, h.ListGuardians)
	router.Get("/guardians/:id", read, h.GetGuardian)

	// Student Progression & Promotions
	router.Post("/students/:id/promote", write, h.PromoteStudent)
	router.Post("/students/batch-promote", write, h.BatchPromoteStudents)
	router.Post("/students/:id/retain", write, h.RetainStudent)
	router.Post("/students/:id/withdraw", write, h.WithdrawStudent)
	router.Get("/students/:id/progressions", read, h.ListStudentProgressions)
}

// RegisterInternalRoutes mounts the student reads other services make through pkg/memberclient.
// router must already require a service token (middleware.RequireServiceToken), which also
// supplies the tenant.
func (h *MemberHTTPHandler) RegisterInternalRoutes(router fiber.Router) {
	router.Get("/students", h.ListStudents)
	router.Get("/students/:id", h.GetStudent)
}

// -------------------------------------------------------------
// Staff Handlers
// -------------------------------------------------------------

// ListStaff godoc
// @Summary      List faculty and staff members
// @Description  Get directory of school teachers and administrative staff with optional filtering
// @Tags         staff
// @Produce      json
// @Param        department query string false "Department filter (e.g. Science, Mathematics)"
// @Param        designation query string false "Designation filter (e.g. Head of Department, Senior Teacher)"
// @Param        role query string false "Role filter (e.g. TEACHER, SCHOOL_ADMIN)"
// @Param        status query string false "Status filter (e.g. ACTIVE, ON_LEAVE, TERMINATED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff [get]
func (h *MemberHTTPHandler) ListStaff(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	dept := c.Query("department")
	desig := c.Query("designation")
	role := c.Query("role")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListStaff(ctx, schoolID, dept, desig, role, status)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, list)
}

// GetStaff godoc
// @Summary      Get staff member profile
// @Description  Retrieve detailed employee profile and qualifications
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /staff/{id} [get]
func (h *MemberHTTPHandler) GetStaff(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.GetStaff(ctx, schoolID, id)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, err.Error())
	}
	return response.Success(c, staff)
}

// CreateStaff godoc
// @Summary      Onboard new staff member
// @Description  Register a new teacher or administrative officer with qualifications and contact info
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        request body service.CreateStaffDTO true "Staff onboarding payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /staff [post]
func (h *MemberHTTPHandler) CreateStaff(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	var dto service.CreateStaffDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.CreateStaff(ctx, schoolID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Created(c, staff)
}

// UpdateStaff godoc
// @Summary      Update staff profile
// @Description  Modify employee profile, designation, emergency contacts, or status
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.UpdateStaffDTO true "Staff update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /staff/{id} [put]
func (h *MemberHTTPHandler) UpdateStaff(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	id := c.Params("id")
	var dto service.UpdateStaffDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.UpdateStaff(ctx, schoolID, id, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, staff)
}

// DeleteStaff godoc
// @Summary      Deactivate staff member
// @Description  Remove or archive a faculty staff member
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /staff/{id} [delete]
func (h *MemberHTTPHandler) DeleteStaff(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteStaff(ctx, schoolID, id); err != nil {
		return response.Error(c, fiber.StatusNotFound, err.Error())
	}
	return response.Success(c, fiber.Map{"message": "Staff member deleted successfully"})
}

// GetStaffWorkload godoc
// @Summary      Get teacher workload summary
// @Description  Retrieve teaching hours and assigned subjects for a faculty teacher
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /staff/{id}/workload [get]
func (h *MemberHTTPHandler) GetStaffWorkload(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	workload, err := h.svc.GetStaffWorkload(ctx, schoolID, id)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, err.Error())
	}
	return response.Success(c, workload)
}

// -------------------------------------------------------------
// Staff Leaves Handlers
// -------------------------------------------------------------

// ApplyLeave godoc
// @Summary      Submit a staff leave request
// @Description  Employee applies for annual, sick, or casual time off
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.ApplyLeaveDTO true "Leave request payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /staff/{id}/leaves [post]
func (h *MemberHTTPHandler) ApplyLeave(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	staffID := c.Params("id")
	var dto service.ApplyLeaveDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	leave, err := h.svc.ApplyLeave(ctx, schoolID, staffID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Created(c, leave)
}

// ListLeaves godoc
// @Summary      List staff leave requests
// @Description  Get leave request history for a staff member
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        status query string false "Filter by status (PENDING, APPROVED, REJECTED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /staff/{id}/leaves [get]
func (h *MemberHTTPHandler) ListLeaves(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	staffID := c.Params("id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	leaves, err := h.svc.ListLeaves(ctx, schoolID, staffID, status)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, leaves)
}

// ReviewLeave godoc
// @Summary      Approve or reject a staff leave request
// @Description  Administrative officer reviews and approves/rejects a pending leave request
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        leaveId path string true "Leave Request ID"
// @Param        request body service.ReviewLeaveDTO true "Review payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /staff/leaves/{leaveId} [patch]
func (h *MemberHTTPHandler) ReviewLeave(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	leaveID := c.Params("leaveId")
	var dto service.ReviewLeaveDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	leave, err := h.svc.ReviewLeave(ctx, schoolID, leaveID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, leave)
}

// -------------------------------------------------------------
// Performance Reviews Handlers
// -------------------------------------------------------------

// CreateReview godoc
// @Summary      Record staff performance appraisal
// @Description  Add an annual/periodic performance evaluation with 1-5 rating and goals
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.CreateReviewDTO true "Performance review payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /staff/{id}/reviews [post]
func (h *MemberHTTPHandler) CreateReview(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	staffID := c.Params("id")
	var dto service.CreateReviewDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	review, err := h.svc.CreateReview(ctx, schoolID, staffID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Created(c, review)
}

// ListReviews godoc
// @Summary      List staff performance reviews
// @Description  Get historical evaluations and ratings for a staff member
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /staff/{id}/reviews [get]
func (h *MemberHTTPHandler) ListReviews(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	staffID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	reviews, err := h.svc.ListReviews(ctx, schoolID, staffID)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, reviews)
}

// -------------------------------------------------------------
// Student Admissions & Directory Handlers
// -------------------------------------------------------------

// ListStudents godoc
// @Summary      List enrolled students
// @Description  Retrieve student directory filtered by class, section, or status
// @Tags         students
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        status query string false "Enrollment status filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /students [get]
func (h *MemberHTTPHandler) ListStudents(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	students, err := h.svc.ListStudents(ctx, schoolID, classID, sectionID, status)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, students)
}

// GetStudent godoc
// @Summary      Get student by ID
// @Description  Retrieve complete profile and guardian details for a student
// @Tags         students
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /students/{id} [get]
func (h *MemberHTTPHandler) GetStudent(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	student, err := h.svc.GetStudent(ctx, schoolID, id)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, err.Error())
	}
	return response.Success(c, student)
}

// UpdateStudent godoc
// @Summary      Update student profile
// @Description  Modify student demographics, address, medical notes, or status
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.UpdateStudentDTO true "Student update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /students/{id} [put]
func (h *MemberHTTPHandler) UpdateStudent(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	id := c.Params("id")
	var dto service.UpdateStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	student, err := h.svc.UpdateStudent(ctx, schoolID, id, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, student)
}

// AdmitStudent godoc
// @Summary      Admit new student
// @Description  Process student admission with guardians and KYC documents
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        request body service.AdmitStudentDTO true "Student admission payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /admissions [post]
func (h *MemberHTTPHandler) AdmitStudent(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	var dto service.AdmitStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	student, err := h.svc.AdmitStudent(ctx, schoolID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Created(c, student)
}

// -------------------------------------------------------------
// Student Guardians & Siblings Handlers
// -------------------------------------------------------------

// ListStudentGuardians godoc
// @Summary      List guardians for a student
// @Description  Retrieve parent and guardian profiles mapped to a specific student
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /students/{id}/guardians [get]
func (h *MemberHTTPHandler) ListStudentGuardians(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	guardians, err := h.svc.ListStudentGuardians(ctx, schoolID, studentID)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, guardians)
}

// LinkGuardian godoc
// @Summary      Link guardian to student
// @Description  Associate an existing parent/guardian profile with a student
// @Tags         guardians
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.LinkGuardianDTO true "Link guardian payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /students/{id}/guardians [post]
func (h *MemberHTTPHandler) LinkGuardian(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	studentID := c.Params("id")
	var dto service.LinkGuardianDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	if err := h.svc.LinkGuardianToStudent(ctx, schoolID, studentID, dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, fiber.Map{"message": "Guardian linked successfully"})
}

// GetStudentSiblings godoc
// @Summary      Get student siblings
// @Description  Find sibling pupils sharing parents/guardians with the student
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /students/{id}/siblings [get]
func (h *MemberHTTPHandler) GetStudentSiblings(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	siblings, err := h.svc.GetStudentSiblings(ctx, schoolID, studentID)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, siblings)
}

// CreateGuardian godoc
// @Summary      Create guardian profile
// @Description  Register a parent/guardian in the school directory
// @Tags         guardians
// @Accept       json
// @Produce      json
// @Param        request body service.CreateGuardianDTO true "Guardian creation payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /guardians [post]
func (h *MemberHTTPHandler) CreateGuardian(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	var dto service.CreateGuardianDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	guardian, err := h.svc.CreateGuardian(ctx, schoolID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Created(c, guardian)
}

// ListGuardians godoc
// @Summary      List guardians
// @Description  Search and list parents and guardians registered in the school
// @Tags         guardians
// @Produce      json
// @Param        search query string false "Search query (name, email, phone)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /guardians [get]
func (h *MemberHTTPHandler) ListGuardians(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	search := c.Query("search")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	guardians, err := h.svc.ListGuardians(ctx, schoolID, search)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, guardians)
}

// GetGuardian godoc
// @Summary      Get guardian by ID
// @Description  Retrieve guardian profile details
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Guardian ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /guardians/{id} [get]
func (h *MemberHTTPHandler) GetGuardian(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	guardian, err := h.svc.GetGuardian(ctx, schoolID, id)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, err.Error())
	}
	return response.Success(c, guardian)
}

// -------------------------------------------------------------
// Student Progression & Promotions Handlers
// -------------------------------------------------------------

// PromoteStudent godoc
// @Summary      Promote student to next class
// @Description  Advance student to next academic year and target class/section
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.PromoteStudentDTO true "Promotion payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /students/{id}/promote [post]
func (h *MemberHTTPHandler) PromoteStudent(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	studentID := c.Params("id")
	var dto service.PromoteStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	student, err := h.svc.PromoteStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, student)
}

// BatchPromoteStudents godoc
// @Summary      Batch promote entire class or section
// @Description  End-of-year batch promotion tool to advance students from source class/section to target class/section
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        request body service.BatchPromoteDTO true "Batch promotion payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /students/batch-promote [post]
func (h *MemberHTTPHandler) BatchPromoteStudents(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	var dto service.BatchPromoteDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	count, err := h.svc.BatchPromoteStudents(ctx, schoolID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, fiber.Map{"promoted_count": count})
}

// RetainStudent godoc
// @Summary      Retain student in current grade
// @Description  Mark student to repeat grade for next academic year
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.RetainStudentDTO true "Retention payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /students/{id}/retain [post]
func (h *MemberHTTPHandler) RetainStudent(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	studentID := c.Params("id")
	var dto service.RetainStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	student, err := h.svc.RetainStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, student)
}

// WithdrawStudent godoc
// @Summary      Withdraw student and generate Transfer Certificate
// @Description  Process student withdrawal and assign Transfer Certificate number
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.WithdrawStudentDTO true "Withdrawal payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /students/{id}/withdraw [post]
func (h *MemberHTTPHandler) WithdrawStudent(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	studentID := c.Params("id")
	var dto service.WithdrawStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	student, err := h.svc.WithdrawStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, student)
}

// ListStudentProgressions godoc
// @Summary      Get student academic progression trail
// @Description  Retrieve history of promotions, retentions, and transfers
// @Tags         students
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /students/{id}/progressions [get]
func (h *MemberHTTPHandler) ListStudentProgressions(c *fiber.Ctx) error {
	schoolID, _ := c.Locals("tenant_id").(string)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	progressions, err := h.svc.ListStudentProgressions(ctx, schoolID, studentID)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, progressions)
}
