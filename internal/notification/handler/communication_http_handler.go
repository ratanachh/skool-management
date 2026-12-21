package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

type CommunicationHTTPHandler struct {
	svc *service.CommunicationAccess
}

// NewCommunicationHTTPHandler serves the communication routes through svc, which applies the
// role, ownership and audience rules to the verified caller.
func NewCommunicationHTTPHandler(svc *service.CommunicationAccess) *CommunicationHTTPHandler {
	return &CommunicationHTTPHandler{svc: svc}
}

// RegisterRoutes mounts the routes. Writes are also guarded by role here (admins for
// announcements and events, teachers and admins for class streams); the service applies the
// ownership and audience rules.
func (h *CommunicationHTTPHandler) RegisterRoutes(router fiber.Router) {
	admin := middleware.RequireRole(rbac.RoleSchoolAdmin)
	staff := middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin)

	// 1. Announcements
	ann := router.Group("/announcements")
	ann.Post("", admin, h.CreateAnnouncement)
	ann.Get("", h.ListAnnouncements)
	ann.Get("/:id", h.GetAnnouncement)
	ann.Put("/:id", admin, h.UpdateAnnouncement)
	ann.Delete("/:id", admin, h.DeleteAnnouncement)

	// 2. Events & Academic Calendar
	events := router.Group("/events")
	events.Post("", admin, h.CreateCalendarEvent)
	events.Get("", h.ListCalendarEvents)
	events.Get("/calendar.ics", h.ExportICalFeed)
	events.Get("/:id", h.GetCalendarEvent)
	events.Put("/:id", admin, h.UpdateCalendarEvent)
	events.Delete("/:id", admin, h.DeleteCalendarEvent)

	// 3. Direct Messaging
	msg := router.Group("/messages")
	msg.Post("", h.SendDirectMessage)
	msg.Get("/conversations/:otherUserId", h.ListConversation)
	msg.Get("/inbox", h.ListUserInbox)
	msg.Put("/:id/read", h.MarkMessageAsRead)

	// 4. Class Stream Posts
	stream := router.Group("/class-streams")
	stream.Post("", staff, h.CreateStreamPost)
	stream.Get("", h.ListStreamPosts)
	stream.Get("/:id", h.GetStreamPost)
	stream.Delete("/:id", staff, h.DeleteStreamPost)
}

// callerOf is the verified identity of the request, from the identity middleware's locals.
func callerOf(c *fiber.Ctx) service.Caller {
	return service.Caller{SchoolID: middleware.TenantID(c), UserID: middleware.UserID(c), Role: middleware.UserRole(c)}
}

// failureStatus picks the status for a failed request: a record that does not exist in the
// caller's school, or that the caller may not read, is 404; an action the caller's role or
// relationship does not allow is 403; unreadable class or family links are 503 (fail closed).
// Anything else keeps fallback.
func failureStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, domain.ErrAccessUnavailable):
		return fiber.StatusServiceUnavailable
	case errors.Is(err, domain.ErrForbidden), errors.Is(err, domain.ErrRecipientNotAllowed):
		return fiber.StatusForbidden
	case errors.Is(err, domain.ErrAnnouncementNotFound), errors.Is(err, domain.ErrEventNotFound),
		errors.Is(err, domain.ErrDirectMessageNotFound), errors.Is(err, domain.ErrStreamPostNotFound),
		errors.Is(err, domain.ErrRecipientNotFound):
		return fiber.StatusNotFound
	default:
		return fallback
	}
}

// fail answers err with failureStatus(err, fallback).
func fail(c *fiber.Ctx, err error, fallback int) error {
	return response.FromError(c, failureStatus(err, fallback), err)
}

// -------------------------------------------------------------
// Announcements Handlers
// -------------------------------------------------------------

// CreateAnnouncement godoc
// @Summary      Create school announcement
// @Description  Broadcast bulletin notice with priority and audience filters
// @Tags         announcements
// @Accept       json
// @Produce      json
// @Param        request body service.CreateAnnouncementDTO true "Announcement payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /announcements [post]
func (h *CommunicationHTTPHandler) CreateAnnouncement(c *fiber.Ctx) error {
	var dto service.CreateAnnouncementDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	ann, err := h.svc.CreateAnnouncement(ctx, callerOf(c), dto)
	if err != nil {
		return fail(c, err, fiber.StatusBadRequest)
	}
	return response.Created(c, ann)
}

// GetAnnouncement godoc
// @Summary      Get announcement by ID
// @Tags         announcements
// @Produce      json
// @Param        id path string true "Announcement ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /announcements/{id} [get]
func (h *CommunicationHTTPHandler) GetAnnouncement(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	ann, err := h.svc.GetAnnouncement(ctx, caller, id)
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, ann)
}

// ListAnnouncements godoc
// @Summary      List announcements
// @Description  Filter noticeboard by audience, class ID, or priority
// @Tags         announcements
// @Produce      json
// @Param        audience query string false "Audience filter (ALL, TEACHERS, PARENTS, STUDENTS)"
// @Param        class_id query string false "Class ID filter"
// @Param        priority query string false "Priority filter (NORMAL, IMPORTANT, URGENT)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /announcements [get]
func (h *CommunicationHTTPHandler) ListAnnouncements(c *fiber.Ctx) error {
	caller := callerOf(c)
	audience := c.Query("audience")
	classID := c.Query("class_id")
	priority := c.Query("priority")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListAnnouncements(ctx, caller, audience, classID, priority)
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, list)
}

// UpdateAnnouncement godoc
// @Summary      Update announcement
// @Tags         announcements
// @Accept       json
// @Produce      json
// @Param        id path string true "Announcement ID"
// @Param        request body service.UpdateAnnouncementDTO true "Update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /announcements/{id} [put]
func (h *CommunicationHTTPHandler) UpdateAnnouncement(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	var dto service.UpdateAnnouncementDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	ann, err := h.svc.UpdateAnnouncement(ctx, caller, id, dto)
	if err != nil {
		return fail(c, err, fiber.StatusBadRequest)
	}
	return response.Success(c, ann)
}

// DeleteAnnouncement godoc
// @Summary      Delete announcement
// @Tags         announcements
// @Produce      json
// @Param        id path string true "Announcement ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /announcements/{id} [delete]
func (h *CommunicationHTTPHandler) DeleteAnnouncement(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteAnnouncement(ctx, caller, id); err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, fiber.Map{"message": "Announcement deleted successfully"})
}

// -------------------------------------------------------------
// Events & Calendar Handlers
// -------------------------------------------------------------

// CreateCalendarEvent godoc
// @Summary      Create calendar event
// @Description  Add holiday, exam schedule, sports day, or meeting to academic calendar
// @Tags         events
// @Accept       json
// @Produce      json
// @Param        request body service.CreateCalendarEventDTO true "Event payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /events [post]
func (h *CommunicationHTTPHandler) CreateCalendarEvent(c *fiber.Ctx) error {
	var dto service.CreateCalendarEventDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	event, err := h.svc.CreateCalendarEvent(ctx, callerOf(c), dto)
	if err != nil {
		return fail(c, err, fiber.StatusBadRequest)
	}
	return response.Created(c, event)
}

// GetCalendarEvent godoc
// @Summary      Get calendar event by ID
// @Tags         events
// @Produce      json
// @Param        id path string true "Event ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /events/{id} [get]
func (h *CommunicationHTTPHandler) GetCalendarEvent(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	event, err := h.svc.GetCalendarEvent(ctx, caller, id)
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, event)
}

// ListCalendarEvents godoc
// @Summary      List calendar events
// @Description  Query academic and extracurricular events
// @Tags         events
// @Produce      json
// @Param        event_type query string false "Event type (HOLIDAY, ACADEMIC, SPORTS, MEETING, EXAM)"
// @Param        start_date query string false "Start datetime filter (RFC3339)"
// @Param        end_date query string false "End datetime filter (RFC3339)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /events [get]
func (h *CommunicationHTTPHandler) ListCalendarEvents(c *fiber.Ctx) error {
	caller := callerOf(c)
	eventType := c.Query("event_type")
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListCalendarEvents(ctx, caller, eventType, startDate, endDate)
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, list)
}

// UpdateCalendarEvent godoc
// @Summary      Update calendar event
// @Tags         events
// @Accept       json
// @Produce      json
// @Param        id path string true "Event ID"
// @Param        request body service.UpdateCalendarEventDTO true "Update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /events/{id} [put]
func (h *CommunicationHTTPHandler) UpdateCalendarEvent(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	var dto service.UpdateCalendarEventDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	event, err := h.svc.UpdateCalendarEvent(ctx, caller, id, dto)
	if err != nil {
		return fail(c, err, fiber.StatusBadRequest)
	}
	return response.Success(c, event)
}

// DeleteCalendarEvent godoc
// @Summary      Delete calendar event
// @Tags         events
// @Produce      json
// @Param        id path string true "Event ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /events/{id} [delete]
func (h *CommunicationHTTPHandler) DeleteCalendarEvent(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteCalendarEvent(ctx, caller, id); err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, fiber.Map{"message": "Calendar event deleted successfully"})
}

// ExportICalFeed godoc
// @Summary      Export syncable iCal calendar feed
// @Description  Returns standard RFC 5545 iCalendar (.ics) stream for Apple/Google Calendar
// @Tags         events
// @Produce      text/calendar
// @Security     BearerAuth
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /events/calendar.ics [get]
func (h *CommunicationHTTPHandler) ExportICalFeed(c *fiber.Ctx) error {
	caller := callerOf(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	feed, err := h.svc.ExportICalFeed(ctx, caller, "Skool Academy")
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}

	c.Set("Content-Type", "text/calendar; charset=utf-8")
	c.Set("Content-Disposition", "inline; filename=\"academic_calendar.ics\"")
	return c.SendString(feed)
}

// -------------------------------------------------------------
// Direct Messaging Handlers
// -------------------------------------------------------------

// SendDirectMessage godoc
// @Summary      Send direct message
// @Description  1-to-1 in-app message. Admins and teachers message anyone in the school; a parent the teachers of their children's classes and the admins; a student their own teachers and the admins. The recipient's role and name are looked up by the server.
// @Tags         messages
// @Accept       json
// @Produce      json
// @Param        request body service.SendDirectMessageDTO true "Message payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /messages [post]
func (h *CommunicationHTTPHandler) SendDirectMessage(c *fiber.Ctx) error {
	if middleware.UserID(c) == "" || middleware.UserRole(c) == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required")
	}

	var dto service.SendDirectMessageDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	msg, err := h.svc.SendDirectMessage(ctx, callerOf(c), dto)
	if err != nil {
		return fail(c, err, fiber.StatusBadRequest)
	}
	return response.Created(c, msg)
}

// ListConversation godoc
// @Summary      List messages in conversation
// @Description  Get chronological chat history with another user
// @Tags         messages
// @Produce      json
// @Param        otherUserId path string true "Other User ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /messages/conversations/{otherUserId} [get]
func (h *CommunicationHTTPHandler) ListConversation(c *fiber.Ctx) error {
	caller := callerOf(c)
	otherUserID := c.Params("otherUserId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	conv, err := h.svc.ListConversation(ctx, caller, otherUserID)
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, conv)
}

// ListUserInbox godoc
// @Summary      List user message inbox
// @Tags         messages
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /messages/inbox [get]
func (h *CommunicationHTTPHandler) ListUserInbox(c *fiber.Ctx) error {
	caller := callerOf(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	inbox, err := h.svc.ListUserInbox(ctx, caller)
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, inbox)
}

// MarkMessageAsRead godoc
// @Summary      Mark direct message as read
// @Tags         messages
// @Produce      json
// @Param        id path string true "Message ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /messages/{id}/read [put]
func (h *CommunicationHTTPHandler) MarkMessageAsRead(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.MarkMessageAsRead(ctx, caller, id); err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, fiber.Map{"message": "Message marked as read"})
}

// -------------------------------------------------------------
// Class Stream Handlers
// -------------------------------------------------------------

// CreateStreamPost godoc
// @Summary      Post announcement to class stream
// @Description  Teacher publishes reminders and homework notices to class stream
// @Tags         class-streams
// @Accept       json
// @Produce      json
// @Param        request body service.CreateStreamPostDTO true "Class stream payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /class-streams [post]
func (h *CommunicationHTTPHandler) CreateStreamPost(c *fiber.Ctx) error {
	var dto service.CreateStreamPostDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	post, err := h.svc.CreateStreamPost(ctx, callerOf(c), dto)
	if err != nil {
		return fail(c, err, fiber.StatusBadRequest)
	}
	return response.Created(c, post)
}

// GetStreamPost godoc
// @Summary      Get class stream post by ID
// @Tags         class-streams
// @Produce      json
// @Param        id path string true "Stream post ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /class-streams/{id} [get]
func (h *CommunicationHTTPHandler) GetStreamPost(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	post, err := h.svc.GetStreamPost(ctx, caller, id)
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, post)
}

// ListStreamPosts godoc
// @Summary      List class stream posts
// @Description  Retrieve stream feed for a class/section
// @Tags         class-streams
// @Produce      json
// @Param        class_id query string true "Class ID"
// @Param        section_id query string false "Section ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /class-streams [get]
func (h *CommunicationHTTPHandler) ListStreamPosts(c *fiber.Ctx) error {
	caller := callerOf(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListStreamPosts(ctx, caller, classID, sectionID)
	if err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, list)
}

// DeleteStreamPost godoc
// @Summary      Delete class stream post
// @Tags         class-streams
// @Produce      json
// @Param        id path string true "Stream post ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /class-streams/{id} [delete]
func (h *CommunicationHTTPHandler) DeleteStreamPost(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteStreamPost(ctx, caller, id); err != nil {
		return fail(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, fiber.Map{"message": "Stream post deleted successfully"})
}
