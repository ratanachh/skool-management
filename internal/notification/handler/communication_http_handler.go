package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

type CommunicationHTTPHandler struct {
	svc *service.CommunicationService
}

func NewCommunicationHTTPHandler(svc *service.CommunicationService) *CommunicationHTTPHandler {
	return &CommunicationHTTPHandler{svc: svc}
}

func (h *CommunicationHTTPHandler) RegisterRoutes(router fiber.Router) {
	// 1. Announcements
	ann := router.Group("/announcements")
	ann.Post("", h.CreateAnnouncement)
	ann.Get("", h.ListAnnouncements)
	ann.Get("/:id", h.GetAnnouncement)
	ann.Put("/:id", h.UpdateAnnouncement)
	ann.Delete("/:id", h.DeleteAnnouncement)

	// 2. Events & Academic Calendar
	events := router.Group("/events")
	events.Post("", h.CreateCalendarEvent)
	events.Get("", h.ListCalendarEvents)
	events.Get("/calendar.ics", h.ExportICalFeed)
	events.Get("/:id", h.GetCalendarEvent)
	events.Put("/:id", h.UpdateCalendarEvent)
	events.Delete("/:id", h.DeleteCalendarEvent)

	// 3. Direct Messaging (Teacher <-> Parent)
	msg := router.Group("/messages")
	msg.Post("", h.SendDirectMessage)
	msg.Get("/conversations/:otherUserId", h.ListConversation)
	msg.Get("/inbox", h.ListUserInbox)
	msg.Put("/:id/read", h.MarkMessageAsRead)

	// 4. Class Stream Posts
	stream := router.Group("/class-streams")
	stream.Post("", h.CreateStreamPost)
	stream.Get("", h.ListStreamPosts)
	stream.Get("/:id", h.GetStreamPost)
	stream.Delete("/:id", h.DeleteStreamPost)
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
// @Failure      500 {object} response.APIResponse
// @Router       /announcements [post]
func (h *CommunicationHTTPHandler) CreateAnnouncement(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)

	var dto service.CreateAnnouncementDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	if dto.PublishedByUserID == "" {
		dto.PublishedByUserID = userID
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	ann, err := h.svc.CreateAnnouncement(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /announcements/{id} [get]
func (h *CommunicationHTTPHandler) GetAnnouncement(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	ann, err := h.svc.GetAnnouncement(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /announcements [get]
func (h *CommunicationHTTPHandler) ListAnnouncements(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	audience := c.Query("audience")
	classID := c.Query("class_id")
	priority := c.Query("priority")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListAnnouncements(ctx, schoolID, audience, classID, priority)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /announcements/{id} [put]
func (h *CommunicationHTTPHandler) UpdateAnnouncement(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	var dto service.UpdateAnnouncementDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	ann, err := h.svc.UpdateAnnouncement(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /announcements/{id} [delete]
func (h *CommunicationHTTPHandler) DeleteAnnouncement(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteAnnouncement(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /events [post]
func (h *CommunicationHTTPHandler) CreateCalendarEvent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)

	var dto service.CreateCalendarEventDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	if dto.CreatedByUserID == "" {
		dto.CreatedByUserID = userID
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	event, err := h.svc.CreateCalendarEvent(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /events/{id} [get]
func (h *CommunicationHTTPHandler) GetCalendarEvent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	event, err := h.svc.GetCalendarEvent(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /events [get]
func (h *CommunicationHTTPHandler) ListCalendarEvents(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	eventType := c.Query("event_type")
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListCalendarEvents(ctx, schoolID, eventType, startDate, endDate)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /events/{id} [put]
func (h *CommunicationHTTPHandler) UpdateCalendarEvent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	var dto service.UpdateCalendarEventDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	event, err := h.svc.UpdateCalendarEvent(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /events/{id} [delete]
func (h *CommunicationHTTPHandler) DeleteCalendarEvent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteCalendarEvent(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Calendar event deleted successfully"})
}

// ExportICalFeed godoc
// @Summary      Export syncable iCal calendar feed
// @Description  Returns standard RFC 5545 iCalendar (.ics) stream for Apple/Google Calendar
// @Tags         events
// @Produce      text/calendar
// @Failure      500 {object} response.APIResponse
// @Router       /events/calendar.ics [get]
func (h *CommunicationHTTPHandler) ExportICalFeed(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	feed, err := h.svc.ExportICalFeed(ctx, schoolID, "Skool Academy")
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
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
// @Description  1-to-1 in-app communication between Teacher and Parent
// @Tags         messages
// @Accept       json
// @Produce      json
// @Param        request body service.SendDirectMessageDTO true "Message payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /messages [post]
func (h *CommunicationHTTPHandler) SendDirectMessage(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	senderID := middleware.UserID(c)
	senderRole := string(middleware.UserRole(c))
	if senderID == "" || senderRole == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Authentication required")
	}

	var dto service.SendDirectMessageDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	msg, err := h.svc.SendDirectMessage(ctx, schoolID, senderID, "Staff Member", senderRole, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /messages/conversations/{otherUserId} [get]
func (h *CommunicationHTTPHandler) ListConversation(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)
	otherUserID := c.Params("otherUserId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	conv, err := h.svc.ListConversation(ctx, schoolID, userID, otherUserID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, conv)
}

// ListUserInbox godoc
// @Summary      List user message inbox
// @Tags         messages
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /messages/inbox [get]
func (h *CommunicationHTTPHandler) ListUserInbox(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	inbox, err := h.svc.ListUserInbox(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /messages/{id}/read [put]
func (h *CommunicationHTTPHandler) MarkMessageAsRead(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.MarkMessageAsRead(ctx, schoolID, id, userID); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /class-streams [post]
func (h *CommunicationHTTPHandler) CreateStreamPost(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := middleware.UserID(c)

	var dto service.CreateStreamPostDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	if dto.TeacherID == "" {
		dto.TeacherID = teacherID
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	post, err := h.svc.CreateStreamPost(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /class-streams/{id} [get]
func (h *CommunicationHTTPHandler) GetStreamPost(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	post, err := h.svc.GetStreamPost(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /class-streams [get]
func (h *CommunicationHTTPHandler) ListStreamPosts(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListStreamPosts(ctx, schoolID, classID, sectionID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /class-streams/{id} [delete]
func (h *CommunicationHTTPHandler) DeleteStreamPost(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteStreamPost(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Stream post deleted successfully"})
}
