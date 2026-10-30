package notification_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/handler"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

func setupTestCommunicationApp(repo domain.CommunicationRepository) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = "tenant-greenwood-uuid-001"
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", "usr-staff-01")
		c.Locals("user_role", "TEACHER")
		return c.Next()
	})

	cfg := &config.Config{}
	svc := newCommunicationServiceForTest(cfg, repo)
	h := handler.NewCommunicationHTTPHandler(svc)

	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	return app
}

func TestCommunicationHTTPHandler_EndpointsFlow(t *testing.T) {
	repo := newMockCommunicationRepository()
	app := setupTestCommunicationApp(repo)

	// 1. POST /api/v1/announcements
	annPayload := service.CreateAnnouncementDTO{
		Title:          "Holiday Notice: Labor Day",
		Content:        "School will be closed next Monday in observance of Labor Day.",
		Priority:       domain.PriorityNormal,
		TargetAudience: domain.AudienceAll,
	}
	body, _ := json.Marshal(annPayload)
	req := httptest.NewRequest("POST", "/api/v1/announcements", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /announcements failed with status %d (err: %v)", resp.StatusCode, err)
	}

	// 2. GET /api/v1/announcements
	getReq := httptest.NewRequest("GET", "/api/v1/announcements?priority=NORMAL", nil)
	getResp, err := app.Test(getReq)
	if err != nil || getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /announcements failed with status %d (err: %v)", getResp.StatusCode, err)
	}

	// 3. POST /api/v1/events
	eventPayload := service.CreateCalendarEventDTO{
		Title:         "Mid-Term Exam Week",
		Description:   "First semester mid-term exams",
		EventType:     domain.EventTypeExam,
		StartDateTime: time.Now().AddDate(0, 1, 0),
		EndDateTime:   time.Now().AddDate(0, 1, 7),
	}
	eBody, _ := json.Marshal(eventPayload)
	eReq := httptest.NewRequest("POST", "/api/v1/events", bytes.NewReader(eBody))
	eReq.Header.Set("Content-Type", "application/json")
	eResp, err := app.Test(eReq)
	if err != nil || eResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /events failed with status %d (err: %v)", eResp.StatusCode, err)
	}

	// 4. GET /api/v1/events/calendar.ics
	icalReq := httptest.NewRequest("GET", "/api/v1/events/calendar.ics", nil)
	icalResp, err := app.Test(icalReq)
	if err != nil || icalResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /events/calendar.ics failed with status %d (err: %v)", icalResp.StatusCode, err)
	}

	// 5. POST /api/v1/messages
	msgPayload := service.SendDirectMessageDTO{
		RecipientID:   "parent-jane",
		RecipientName: "Jane Doe",
		RecipientRole: "PARENT",
		Content:       "Hello Jane, Alex did great in today's class.",
	}
	mBody, _ := json.Marshal(msgPayload)
	mReq := httptest.NewRequest("POST", "/api/v1/messages", bytes.NewReader(mBody))
	mReq.Header.Set("Content-Type", "application/json")
	mResp, err := app.Test(mReq)
	if err != nil || mResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /messages failed with status %d (err: %v)", mResp.StatusCode, err)
	}

	// 6. POST /api/v1/class-streams
	streamPayload := service.CreateStreamPostDTO{
		ClassID:   "cls-10",
		SectionID: "sec-10a",
		Title:     "Homework 4 is now posted",
		Content:   "Please check the assignments tab for submission details.",
	}
	sBody, _ := json.Marshal(streamPayload)
	sReq := httptest.NewRequest("POST", "/api/v1/class-streams", bytes.NewReader(sBody))
	sReq.Header.Set("Content-Type", "application/json")
	sResp, err := app.Test(sReq)
	if err != nil || sResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /class-streams failed with status %d (err: %v)", sResp.StatusCode, err)
	}
}
