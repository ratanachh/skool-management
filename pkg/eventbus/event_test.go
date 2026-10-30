package eventbus_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/eventbus"
)

type samplePayload struct {
	StaffID string `json:"staff_id"`
	Status  string `json:"status"`
}

func TestNewEvent_MarshalsPayloadAndAssignsID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		eventType   string
		tenantID    string
		source      string
		payload     any
		expectError bool
	}{
		{
			name:      "staff leave approved",
			eventType: "member.staff.leave.approved.v1",
			tenantID:  "school-1",
			source:    "member-service",
			payload:   samplePayload{StaffID: "st-1", Status: "APPROVED"},
		},
		{
			name:      "nil payload still marshals",
			eventType: "member.student.enrolled.v1",
			tenantID:  "school-2",
			source:    "member-service",
			payload:   nil,
		},
		{
			name:        "unmarshalable payload fails",
			eventType:   "member.staff.leave.approved.v1",
			tenantID:    "school-1",
			source:      "member-service",
			payload:     make(chan int),
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			before := time.Now().UTC()
			evt, err := eventbus.NewEvent(tt.eventType, tt.tenantID, tt.source, tt.payload)

			if tt.expectError {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if evt.ID == "" {
				t.Error("expected a generated ID")
			}
			if evt.Type != tt.eventType {
				t.Errorf("Type = %q, want %q", evt.Type, tt.eventType)
			}
			if evt.TenantID != tt.tenantID {
				t.Errorf("TenantID = %q, want %q", evt.TenantID, tt.tenantID)
			}
			if evt.Source != tt.source {
				t.Errorf("Source = %q, want %q", evt.Source, tt.source)
			}
			if evt.OccurredAt.Before(before) {
				t.Error("OccurredAt should be set at creation time")
			}

			if tt.payload != nil {
				var got samplePayload
				if err := json.Unmarshal(evt.Payload, &got); err != nil {
					t.Fatalf("payload did not round-trip: %v", err)
				}
			}
		})
	}
}

func TestNewEvent_DistinctCallsGetDistinctIDs(t *testing.T) {
	t.Parallel()
	a, err := eventbus.NewEvent("member.staff.leave.approved.v1", "school-1", "member-service", samplePayload{StaffID: "st-1"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := eventbus.NewEvent("member.staff.leave.approved.v1", "school-1", "member-service", samplePayload{StaffID: "st-1"})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID {
		t.Error("expected distinct IDs for distinct events")
	}
}

func TestEvent_Subject(t *testing.T) {
	t.Parallel()
	tests := []struct {
		eventType string
		want      string
	}{
		{"member.staff.leave.approved.v1", "skool.member.staff.leave.approved.v1"},
		{"member.student.enrolled.v1", "skool.member.student.enrolled.v1"},
		{"skool.already.prefixed.v1", "skool.already.prefixed.v1"},
	}
	for _, tt := range tests {
		evt := eventbus.Event{Type: tt.eventType}
		if got := evt.Subject(); got != tt.want {
			t.Errorf("Subject() for Type %q = %q, want %q", tt.eventType, got, tt.want)
		}
	}
}
