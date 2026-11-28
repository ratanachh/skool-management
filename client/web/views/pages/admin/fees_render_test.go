package admin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/layouts"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

func TestFees_Render(t *testing.T) {
	pageCtx := layouts.AdminContext{
		Lang:       "en",
		UserName:   "Admin User",
		SchoolName: "Riverside Academy",
		Currency:   "USD",
	}

	t.Run("renders fee structures list", func(t *testing.T) {
		data := admin.FeesData{
			ActiveTab: "structures",
			Structures: []domain.FeeStructure{
				{
					ID:           "fs-1",
					Name:         "Tuition Term 1",
					Amount:       150.0,
					FeeHeadType:  domain.FeeHeadTuition,
					Cycle:        domain.FeeCycleTermly,
					DueDayOffset: 14,
					IsActive:     true,
				},
			},
			Classes: []domain.GradeClass{
				{ID: "c1", Name: "Grade 9"},
			},
		}

		var buf bytes.Buffer
		err := admin.Fees(pageCtx, data).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render: %v", err)
		}
		html := buf.String()

		if !strings.Contains(html, "Tuition Term 1") {
			t.Errorf("expected structure name in html: %s", html)
		}
		if !strings.Contains(html, "$150.00") {
			t.Errorf("expected formatted money $150.00 in html: %s", html)
		}
		if !strings.Contains(html, "Per term") {
			t.Errorf("expected cycle label in html: %s", html)
		}
	})

	t.Run("renders discounts list", func(t *testing.T) {
		data := admin.FeesData{
			ActiveTab: "discounts",
			Discounts: []domain.StudentDiscount{
				{
					ID:        "d-1",
					StudentID: "s-1",
					Name:      "Merit Concession",
					Type:      domain.DiscountTypePercentage,
					Value:     20.0,
					Reason:    domain.DiscountReasonMerit,
					IsActive:  true,
				},
			},
			Students: []domain.Student{
				{ID: "s-1", FirstName: "Sok", LastName: "San"},
			},
		}

		var buf bytes.Buffer
		err := admin.Fees(pageCtx, data).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render: %v", err)
		}
		html := buf.String()

		if !strings.Contains(html, "Merit Concession") {
			t.Errorf("expected discount name in html: %s", html)
		}
		if !strings.Contains(html, "Sok San") {
			t.Errorf("expected student name in html: %s", html)
		}
		if !strings.Contains(html, "20%") {
			t.Errorf("expected 20%% in html: %s", html)
		}
	})

	t.Run("renders empty structures state", func(t *testing.T) {
		data := admin.FeesData{
			ActiveTab:  "structures",
			Structures: []domain.FeeStructure{},
		}

		var buf bytes.Buffer
		err := admin.Fees(pageCtx, data).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render: %v", err)
		}
		html := buf.String()

		if !strings.Contains(html, "data-testid=\"list-empty\"") {
			t.Errorf("expected list-empty testid in html: %s", html)
		}
		if !strings.Contains(html, "No fee structures yet") {
			t.Errorf("expected empty message in html: %s", html)
		}
	})

	t.Run("renders empty discounts state", func(t *testing.T) {
		data := admin.FeesData{
			ActiveTab: "discounts",
			Discounts: []domain.StudentDiscount{},
		}

		var buf bytes.Buffer
		err := admin.Fees(pageCtx, data).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render: %v", err)
		}
		html := buf.String()

		if !strings.Contains(html, "data-testid=\"list-empty\"") {
			t.Errorf("expected list-empty testid in html: %s", html)
		}
		if !strings.Contains(html, "No discounts yet") {
			t.Errorf("expected empty message in html: %s", html)
		}
	})

	t.Run("renders error state", func(t *testing.T) {
		data := admin.FeesData{
			ActiveTab:     "structures",
			StructuresErr: true,
		}

		var buf bytes.Buffer
		err := admin.Fees(pageCtx, data).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render: %v", err)
		}
		html := buf.String()

		if !strings.Contains(html, "data-testid=\"list-error\"") {
			t.Errorf("expected list-error testid in html: %s", html)
		}
	})

	t.Run("renders delete modals with /delete action routes and localized messages", func(t *testing.T) {
		data := admin.FeesData{
			ActiveTab: "structures",
			FormToken: "tok-test-123",
		}

		// English render
		var buf bytes.Buffer
		err := admin.Fees(pageCtx, data).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render en: %v", err)
		}
		htmlEn := buf.String()

		if !strings.Contains(htmlEn, ":action=\"'/admin/fees/structures/' + deleteStructureID + '/delete'\"") {
			t.Errorf("expected fee structure delete action to end in /delete, got html: %s", htmlEn)
		}
		if !strings.Contains(htmlEn, ":action=\"'/admin/fees/discounts/' + deleteDiscountID + '/delete'\"") {
			t.Errorf("expected discount delete action to end in /delete, got html: %s", htmlEn)
		}
		if !strings.Contains(htmlEn, "Delete fee structure") {
			t.Errorf("expected English delete fee structure confirmation text in html: %s", htmlEn)
		}
		if !strings.Contains(htmlEn, "Delete discount") {
			t.Errorf("expected English delete discount confirmation text in html: %s", htmlEn)
		}

		// Khmer render
		kmPageCtx := layouts.AdminContext{
			Lang:       "km",
			UserName:   "Admin User",
			SchoolName: "Riverside Academy",
			Currency:   "KHR",
		}
		var bufKm bytes.Buffer
		err = admin.Fees(kmPageCtx, data).Render(context.Background(), &bufKm)
		if err != nil {
			t.Fatalf("failed to render km: %v", err)
		}
		htmlKm := bufKm.String()

		if !strings.Contains(htmlKm, "លុបរចនាសម្ព័ន្ធថ្លៃ") {
			t.Errorf("expected Khmer delete structure confirmation in html: %s", htmlKm)
		}
		if !strings.Contains(htmlKm, "លុបការបញ្ចុះតម្លៃ") {
			t.Errorf("expected Khmer delete discount confirmation in html: %s", htmlKm)
		}
	})
}
