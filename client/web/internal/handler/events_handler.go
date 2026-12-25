package handler

import (
	"cmp"
	"context"
	"log"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
	"github.com/ratanachh/skool-management/client/web/views/pages/events"
)

// Events pages (INC5-07). The admin creates, edits and deletes school events; every role reads a
// month of the events meant for it and downloads its own calendar.ics. The notification service
// checks every role, audience and school itself from the token; these pages never decide who may
// read what, and never pass a school or audience to it.

const (
	eventNewForm    = "event.new"
	eventEditForm   = "event.edit"
	eventDeleteForm = "event.delete"

	eventsPath = "/admin/events"

	eventDateLayout = "2006-01-02"
	eventTimeLayout = "15:04"
)

// eventToasts are the result messages a redirect may ask the admin list to show.
var eventToasts = map[string]string{
	"posted":  "events.posted",
	"saved":   "events.saved",
	"deleted": "events.deleted",
}

// AdminEvents renders the admin's events page for one month.
// @Summary      Admin events
// @Description  Lists the school's events of a month (newest first) with their type and audience, the new-event form and the calendar download
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        month query string false "Month as YYYY-MM (default: this month in the school's time zone)"
// @Success      200 {string} string "Events page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/events [get]
func (h *PageHandler) AdminEvents(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	loc, _ := h.schoolLocation(ctx, req.token) // a failed lookup is logged; the list still renders
	data := admin.EventsData{Month: events.ParseMonth(c.Query("month"), time.Now().In(loc)), Location: loc}
	if notice := c.Query("notice"); notice == "failed" {
		data.Failure = i18n.T(req.page.Lang, "admin.saveFailed")
	} else if key, ok := eventToasts[notice]; ok {
		data.Toast = i18n.T(req.page.Lang, key)
	}
	list, err := h.monthEvents(ctx, req.token, data.Month, loc)
	if err != nil {
		logIfFailed("events", err)
		data.LoadError = true
		return Render(c, admin.AdminEvents(req.page, data))
	}
	userKey := userTokenKey(c)
	data.Events = list
	data.NewToken = formtoken.Issue(userKey, eventNewForm, "")
	data.DeleteTokens = make(map[string]string, len(list))
	for _, ev := range list {
		data.DeleteTokens[ev.ID] = formtoken.Issue(userKey, eventDeleteForm, ev.ID)
	}
	return Render(c, admin.AdminEvents(req.page, data))
}

// AdminCreateEvent adds an event.
// @Summary      Create event
// @Description  Adds an event with title, plain-text description, type, dates, all-day, location and audience, then returns to its month
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        title       formData string true  "Title"
// @Param        description formData string false "Description (plain text)"
// @Param        event_type  formData string true  "ACADEMIC, EXAM, HOLIDAY, MEETING, SPORTS or ACTIVITY"
// @Param        start_date  formData string true  "First day (YYYY-MM-DD)"
// @Param        start_time  formData string false "Start time (HH:MM), required unless all_day"
// @Param        end_date    formData string false "Last day (YYYY-MM-DD, default the first day)"
// @Param        end_time    formData string false "End time (HH:MM), required unless all_day"
// @Param        all_day     formData string false "on for an all-day event"
// @Param        location    formData string false "Location"
// @Param        audience    formData string true  "ALL, PARENTS, STUDENTS or TEACHERS"
// @Param        form_token  formData string true  "One-time form token"
// @Success      200 {string} string "HX-Redirect to the events page, or the form error"
// @Success      303 {string} string "Redirect to the events page"
// @Failure      404 {string} string "Not-found page for any role but school admin"
// @Router       /admin/events [post]
func (h *PageHandler) AdminCreateEvent(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)
	fail := func(message string) error {
		return Render(c, admin.EventFormError("new", message, formtoken.Issue(userKey, eventNewForm, "")))
	}
	if !formtoken.Consume(userKey, eventNewForm, "", c.FormValue("form_token")) {
		return fail(i18n.T(lang, "events.formExpired"))
	}
	loc, err := h.schoolLocation(ctx, token)
	if err != nil {
		return fail(i18n.T(lang, "admin.saveFailed"))
	}
	event, invalid := eventRequest(eventFormValues(c), loc)
	if invalid != "" {
		return fail(i18n.T(lang, invalid))
	}
	if err := h.client.CreateEvent(ctx, token, event); err != nil {
		log.Printf("[admin] create event: %v", err)
		return fail(i18n.T(lang, "admin.saveFailed"))
	}
	return redirectAfterSave(c, eventsPath+"?month="+events.MonthOf(event.StartDateTime, event.IsAllDay, loc)+"&notice=posted")
}

// AdminEventEdit renders the edit form of one event.
// @Summary      Edit event form
// @Description  Shows an event's fields for editing
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id path string true "Event ID"
// @Success      200 {string} string "Edit page"
// @Failure      404 {string} string "Not-found page"
// @Failure      502 {string} string "Event unavailable"
// @Router       /admin/events/{id} [get]
func (h *PageHandler) AdminEventEdit(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	event, err := h.client.GetEvent(ctx, req.token, c.Params("id"))
	if err != nil {
		return h.adminDetailError(c, req, "events", err)
	}
	loc, err := h.schoolLocation(ctx, req.token)
	if err != nil {
		return h.adminDetailError(c, req, "events", err)
	}
	return Render(c, admin.AdminEventEdit(req.page, admin.EventEditData{
		Event:  *event,
		Values: admin.EventValuesOf(*event, loc),
		Token:  formtoken.Issue(userTokenKey(c), eventEditForm, event.ID),
	}))
}

// AdminUpdateEvent saves the edit form.
// @Summary      Update event
// @Description  Changes an event's title, description, type, dates, all-day, location and audience
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id          path     string true  "Event ID"
// @Param        title       formData string true  "Title"
// @Param        description formData string false "Description (plain text)"
// @Param        event_type  formData string true  "ACADEMIC, EXAM, HOLIDAY, MEETING, SPORTS or ACTIVITY"
// @Param        start_date  formData string true  "First day (YYYY-MM-DD)"
// @Param        start_time  formData string false "Start time (HH:MM), required unless all_day"
// @Param        end_date    formData string false "Last day (YYYY-MM-DD, default the first day)"
// @Param        end_time    formData string false "End time (HH:MM), required unless all_day"
// @Param        all_day     formData string false "on for an all-day event"
// @Param        location    formData string false "Location"
// @Param        audience    formData string true  "ALL, PARENTS, STUDENTS or TEACHERS"
// @Param        form_token  formData string true  "One-time form token"
// @Success      200 {string} string "HX-Redirect to the events page, or the form error"
// @Success      303 {string} string "Redirect to the events page"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/events/{id} [post]
func (h *PageHandler) AdminUpdateEvent(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)
	id := c.Params("id")
	fail := func(message string) error {
		return Render(c, admin.EventFormError("edit", message, formtoken.Issue(userKey, eventEditForm, id)))
	}
	if !formtoken.Consume(userKey, eventEditForm, id, c.FormValue("form_token")) {
		return fail(i18n.T(lang, "events.formExpired"))
	}
	loc, err := h.schoolLocation(ctx, token)
	if err != nil {
		return fail(i18n.T(lang, "admin.saveFailed"))
	}
	event, invalid := eventRequest(eventFormValues(c), loc)
	if invalid != "" {
		return fail(i18n.T(lang, invalid))
	}
	if err := h.client.UpdateEvent(ctx, token, id, event); err != nil {
		log.Printf("[admin] update event: %v", err)
		return fail(i18n.T(lang, "admin.saveFailed"))
	}
	return redirectAfterSave(c, eventsPath+"?month="+events.MonthOf(event.StartDateTime, event.IsAllDay, loc)+"&notice=saved")
}

// AdminDeleteEvent deletes an event after the danger confirmation.
// @Summary      Delete event
// @Description  Deletes an event for every reader
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path     string true "Event ID"
// @Param        form_token formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the events page"
// @Success      303 {string} string "Redirect to the events page"
// @Failure      404 {string} string "Not-found page"
// @Router       /admin/events/{id}/delete [post]
func (h *PageHandler) AdminDeleteEvent(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	token, _ := c.Locals("token").(string)
	id := c.Params("id")
	if !formtoken.Consume(userTokenKey(c), eventDeleteForm, id, c.FormValue("form_token")) {
		return redirectAfterSave(c, eventsPath+"?notice=failed")
	}
	if err := h.client.DeleteEvent(ctx, token, id); err != nil {
		log.Printf("[admin] delete event: %v", err)
		return redirectAfterSave(c, eventsPath+"?notice=failed")
	}
	return redirectAfterSave(c, eventsPath+"?notice=deleted")
}

// eventReader renders the read-only events page of role (parent, student or teacher).
func (h *PageHandler) eventReader(role string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		return h.EventReader(c, role)
	}
}

// EventReader renders a month of the events the signed-in parent, student or teacher may read.
// @Summary      Events
// @Description  Lists a month of the events of the caller's own audience and school, newest first; the description is shown as plain text
// @Tags         Portal
// @Produce      text/html
// @Security     BearerAuth
// @Param        month query string false "Month as YYYY-MM (default: this month in the school's time zone)"
// @Success      200 {string} string "Events page"
// @Failure      404 {string} string "Not-found page for other roles"
// @Router       /parent/events [get]
// @Router       /student/events [get]
// @Router       /teacher/events [get]
func (h *PageHandler) EventReader(c *fiber.Ctx, role string) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	loc, _ := h.schoolLocation(ctx, token) // a failed lookup is logged; the page still renders
	props := events.ReaderProps{
		Role: role, Lang: lang, UserName: userName, SchoolName: schoolName, Location: loc,
		Month: events.ParseMonth(c.Query("month"), time.Now().In(loc)),
	}
	list, err := h.monthEvents(ctx, token, props.Month, loc)
	if err != nil {
		log.Printf("[%s] fetch events: %v", role, err)
		props.Failed = true
		return Render(c, events.Reader(props))
	}
	props.Events = list
	return Render(c, events.Reader(props))
}

// CalendarFeed sends the signed-in user's calendar.ics: the notification service builds it from the
// token alone, so it holds only the events of the user's own audience and school.
// @Summary      Download calendar
// @Description  The iCalendar file of the events the signed-in user may read, for a calendar app
// @Tags         Portal
// @Produce      text/calendar
// @Security     BearerAuth
// @Success      200 {string} string "iCalendar file"
// @Failure      404 {string} string "Not-found page for roles outside a school"
// @Failure      502 {string} string "Calendar unavailable"
// @Router       /events/calendar.ics [get]
func (h *PageHandler) CalendarFeed(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	token, _ := c.Locals("token").(string)
	feed, err := h.client.CalendarFeed(ctx, token)
	if err != nil {
		log.Printf("[events] calendar feed: %v", err)
		lang, _, _ := h.getLangAndUser(c)
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.Status(fiber.StatusBadGateway).SendString(i18n.T(lang, "events.feedFailed"))
	}
	c.Set(fiber.HeaderContentType, "text/calendar; charset=utf-8")
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="school-events.ics"`)
	c.Set(fiber.HeaderCacheControl, "private, no-store")
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
	return c.Send(feed)
}

// schoolLocation is the school's time zone as the token's school reports it, or Asia/Phnom_Penh.
// Every events page uses it, admin and reader alike, because it is the only zone source all school
// roles may read; the school record can report another default. On an error the location is only good
// for showing times: a form must not be filled or saved with it, or the event would move.
func (h *PageHandler) schoolLocation(ctx context.Context, token string) (*time.Location, error) {
	zone, err := h.client.GetSchoolTimezone(ctx, token)
	if err != nil {
		log.Printf("[events] fetch school time zone: %v", err)
	}
	return noticeLocation(zone), err
}

// monthEvents returns the events of month that the token may read, newest first. The service is
// asked for a day more on each side, because an all-day event's dates are midnight UTC; the page
// keeps the events whose days (in loc for a timed event) fall in the month.
func (h *PageHandler) monthEvents(ctx context.Context, token string, month time.Time, loc *time.Location) ([]domain.CalendarEvent, error) {
	first := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, loc)
	next := first.AddDate(0, 1, 0)
	list, err := h.client.ListEvents(ctx, token, first.AddDate(0, 0, -1), next.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	monthFirst := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	monthLast := monthFirst.AddDate(0, 1, -1)
	kept := make([]domain.CalendarEvent, 0, len(list))
	for _, ev := range list {
		start, end := ev.Days(loc)
		if !start.After(monthLast) && !end.Before(monthFirst) {
			kept = append(kept, ev)
		}
	}
	slices.SortStableFunc(kept, func(a domain.CalendarEvent, b domain.CalendarEvent) int {
		return cmp.Or(b.StartDateTime.Compare(a.StartDateTime), strings.Compare(a.ID, b.ID))
	})
	return kept, nil
}

// eventFormValues reads an event form as typed.
func eventFormValues(c *fiber.Ctx) admin.EventFormValues {
	return admin.EventFormValues{
		Title:       strings.TrimSpace(c.FormValue("title")),
		Description: strings.TrimSpace(strings.ReplaceAll(c.FormValue("description"), "\r\n", "\n")),
		EventType:   c.FormValue("event_type"),
		StartDate:   strings.TrimSpace(c.FormValue("start_date")),
		StartTime:   strings.TrimSpace(c.FormValue("start_time")),
		EndDate:     strings.TrimSpace(c.FormValue("end_date")),
		EndTime:     strings.TrimSpace(c.FormValue("end_time")),
		AllDay:      c.FormValue("all_day") == "on",
		Location:    strings.TrimSpace(c.FormValue("location")),
		Audience:    c.FormValue("audience"),
	}
}

// eventRequest checks the form and builds the event. Times are read in loc; an all-day event's days are
// kept at midnight UTC, as the notification service's calendar feed reads them. invalid is the i18n
// key of the first problem.
func eventRequest(f admin.EventFormValues, loc *time.Location) (domain.SaveEventRequest, string) {
	req := domain.SaveEventRequest{
		Title: f.Title, Description: f.Description, EventType: f.EventType, Location: f.Location,
		IsAllDay: f.AllDay, TargetAudience: f.Audience,
	}
	switch {
	case f.Title == "" || f.StartDate == "":
		return req, "events.required"
	case utf8.RuneCountInString(f.Title) > domain.EventTitleMaxLength ||
		utf8.RuneCountInString(f.Location) > domain.EventLocationMaxLength ||
		utf8.RuneCountInString(f.Description) > domain.EventDescriptionMaxLength:
		return req, "events.tooLong"
	case !slices.Contains(domain.EventTypes, f.EventType):
		return req, "events.type.required"
	case !slices.Contains(domain.EventAudiences, f.Audience):
		return req, "events.audience.required"
	case !f.AllDay && (f.StartTime == "" || f.EndTime == ""):
		return req, "events.time.required"
	}
	endDate := f.EndDate
	if endDate == "" {
		endDate = f.StartDate
	}
	var startErr, endErr error
	if f.AllDay {
		req.StartDateTime, startErr = time.Parse(eventDateLayout, f.StartDate)
		req.EndDateTime, endErr = time.Parse(eventDateLayout, endDate)
	} else {
		req.StartDateTime, startErr = time.ParseInLocation(eventDateLayout+" "+eventTimeLayout, f.StartDate+" "+f.StartTime, loc)
		req.EndDateTime, endErr = time.ParseInLocation(eventDateLayout+" "+eventTimeLayout, endDate+" "+f.EndTime, loc)
	}
	switch {
	case startErr != nil || endErr != nil:
		return req, "events.date.invalid"
	case req.EndDateTime.Before(req.StartDateTime):
		return req, "events.date.endBeforeStart"
	}
	req.StartDateTime, req.EndDateTime = req.StartDateTime.UTC(), req.EndDateTime.UTC()
	return req, ""
}
