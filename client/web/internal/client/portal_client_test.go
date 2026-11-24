package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// TestPortalClient_AllMethods verifies that all 17 portal client methods (api-contract 3.5)
// send the expected HTTP request (method, path, auth header, query params) and correctly
// map 200 (data), 404 (not-found error), and 503 (unavailable error).
func TestPortalClient_AllMethods(t *testing.T) {
	ctx := context.Background()
	testToken := "test-portal-token-xyz"

	t.Run("Parent Methods", func(t *testing.T) {
		t.Run("ListMyChildren", func(t *testing.T) {
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{"id": "std-1", "first_name": "Dara", "last_name": "Sok", "class_name": "Grade 5"},
						{"id": "std-2", "first_name": "Bopha", "last_name": "Sok", "class_name": "Grade 3"},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.ListMyChildren(ctx, testToken)
				},
				assert200: func(t *testing.T, val any) {
					children, ok := val.([]domain.PortalStudent)
					if !ok || len(children) != 2 {
						t.Fatalf("expected 2 children, got: %v", val)
					}
					if children[0].ID != "std-1" || children[0].FullName() != "Dara Sok" {
						t.Errorf("unexpected first child: %+v", children[0])
					}
				},
			})
		})

		t.Run("GetMyChild", func(t *testing.T) {
			studentID := "std-child-001"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children/" + studentID,
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": map[string]any{
						"id":         studentID,
						"first_name": "Dara",
						"last_name":  "Sok",
						"class_name": "Grade 5",
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetMyChild(ctx, testToken, studentID)
				},
				assert200: func(t *testing.T, val any) {
					child, ok := val.(*domain.PortalStudent)
					if !ok || child == nil {
						t.Fatalf("expected *domain.PortalStudent, got: %v", val)
					}
					if child.ID != studentID || child.FirstName != "Dara" {
						t.Errorf("unexpected child: %+v", child)
					}
				},
			})
		})

		t.Run("GetChildAttendance", func(t *testing.T) {
			studentID := "std-child-001"
			filter := domain.AttendanceRange{StartDate: "2026-01-01", EndDate: "2026-01-31"}
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children/" + studentID + "/attendance",
				expectedQuery:  "end_date=2026-01-31&start_date=2026-01-01",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": map[string]any{
						"stats": map[string]any{
							"student_id":            studentID,
							"total_days_recorded":   20,
							"present_days":          18,
							"absent_days":           2,
							"attendance_percentage": 90.0,
						},
						"records": []map[string]any{
							{"id": "att-1", "date": "2026-01-15", "status": "PRESENT"},
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetChildAttendance(ctx, testToken, studentID, filter)
				},
				assert200: func(t *testing.T, val any) {
					view, ok := val.(*domain.PortalAttendanceView)
					if !ok || view == nil || view.Stats == nil {
						t.Fatalf("expected *domain.PortalAttendanceView, got: %v", val)
					}
					if view.Stats.PresentDays != 18 || len(view.Records) != 1 {
						t.Errorf("unexpected view: %+v", view)
					}
				},
			})
		})

		t.Run("ListChildHomework", func(t *testing.T) {
			studentID := "std-child-001"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children/" + studentID + "/homework",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{
							"assignment": map[string]any{
								"id":    "asgn-1",
								"title": "Math Quiz 1",
							},
							"submission": map[string]any{
								"id":     "sub-1",
								"status": "GRADED",
							},
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.ListChildHomework(ctx, testToken, studentID)
				},
				assert200: func(t *testing.T, val any) {
					items, ok := val.([]domain.PortalHomeworkItem)
					if !ok || len(items) != 1 {
						t.Fatalf("expected 1 homework item, got: %v", val)
					}
					if items[0].Assignment == nil || items[0].Assignment.Title != "Math Quiz 1" {
						t.Errorf("unexpected homework item: %+v", items[0])
					}
				},
			})
		})

		t.Run("ListChildExams", func(t *testing.T) {
			studentID := "std-child-001"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children/" + studentID + "/exams",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{
							"id":         "exam-1",
							"name":       "Midterm 2026",
							"exam_type":  "MIDTERM",
							"start_date": "2026-10-01",
							"end_date":   "2026-10-07",
							"status":     "PUBLISHED",
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.ListChildExams(ctx, testToken, studentID)
				},
				assert200: func(t *testing.T, val any) {
					exams, ok := val.([]domain.PortalExam)
					if !ok || len(exams) != 1 {
						t.Fatalf("expected 1 exam, got: %v", val)
					}
					if exams[0].ID != "exam-1" || exams[0].Name != "Midterm 2026" {
						t.Errorf("unexpected exam: %+v", exams[0])
					}
				},
			})
		})

		t.Run("GetChildExamResults", func(t *testing.T) {
			studentID := "std-child-001"
			examID := "exam-midterm-001"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children/" + studentID + "/exams/" + examID + "/results",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{
							"id":             "res-1",
							"exam_id":        examID,
							"student_id":     studentID,
							"subject_name":   "Mathematics",
							"marks_obtained": 95.0,
							"max_marks":      100.0,
							"grade":          "A",
							"is_passed":      true,
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetChildExamResults(ctx, testToken, studentID, examID)
				},
				assert200: func(t *testing.T, val any) {
					results, ok := val.([]domain.PortalExamResult)
					if !ok || len(results) != 1 {
						t.Fatalf("expected 1 result, got: %v", val)
					}
					if results[0].SubjectName != "Mathematics" || results[0].Grade != "A" {
						t.Errorf("unexpected result: %+v", results[0])
					}
				},
			})
		})

		t.Run("GetChildReportCard", func(t *testing.T) {
			studentID := "std-child-001"
			examID := "exam-midterm-001"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children/" + studentID + "/report-cards/" + examID,
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": map[string]any{
						"exam_id":              examID,
						"exam_name":            "Midterm 2026",
						"student_id":           studentID,
						"student_name":         "Dara Sok",
						"total_marks_obtained": 450.0,
						"total_max_marks":      500.0,
						"overall_percentage":   90.0,
						"overall_grade":        "A",
						"subjects": []map[string]any{
							{"subject_name": "Math", "marks_obtained": 95.0, "max_marks": 100.0, "grade": "A"},
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetChildReportCard(ctx, testToken, studentID, examID)
				},
				assert200: func(t *testing.T, val any) {
					card, ok := val.(*domain.PortalReportCard)
					if !ok || card == nil {
						t.Fatalf("expected *domain.PortalReportCard, got: %v", val)
					}
					if card.ExamName != "Midterm 2026" || card.OverallGrade != "A" {
						t.Errorf("unexpected report card: %+v", card)
					}
				},
			})
		})

		t.Run("ListChildInvoices", func(t *testing.T) {
			studentID := "std-child-001"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children/" + studentID + "/invoices",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{
							"id":           "inv-1",
							"period_label": "Term 1 2026",
							"total_amount": 120.0,
							"amount_paid":  50.0,
							"amount_due":   70.0,
							"status":       "PARTIALLY_PAID",
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.ListChildInvoices(ctx, testToken, studentID)
				},
				assert200: func(t *testing.T, val any) {
					invoices, ok := val.([]domain.PortalInvoice)
					if !ok || len(invoices) != 1 {
						t.Fatalf("expected 1 invoice, got: %v", val)
					}
					if invoices[0].ID != "inv-1" || invoices[0].AmountDue != 70.0 {
						t.Errorf("unexpected invoice: %+v", invoices[0])
					}
				},
			})
		})

		t.Run("GetChildInvoice", func(t *testing.T) {
			studentID := "std-child-001"
			invoiceID := "inv-term-001"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/parent/children/" + studentID + "/invoices/" + invoiceID,
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": map[string]any{
						"id":           invoiceID,
						"period_label": "Term 1 2026",
						"total_amount": 120.0,
						"amount_paid":  50.0,
						"amount_due":   70.0,
						"status":       "PARTIALLY_PAID",
						"line_items": []map[string]any{
							{"fee_head_type": "TUITION", "description": "Tuition Fee", "amount": 120.0, "net_amount": 120.0},
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetChildInvoice(ctx, testToken, studentID, invoiceID)
				},
				assert200: func(t *testing.T, val any) {
					inv, ok := val.(*domain.PortalInvoice)
					if !ok || inv == nil {
						t.Fatalf("expected *domain.PortalInvoice, got: %v", val)
					}
					if inv.ID != invoiceID || len(inv.LineItems) != 1 {
						t.Errorf("unexpected invoice: %+v", inv)
					}
				},
			})
		})
	})

	t.Run("Student Methods", func(t *testing.T) {
		t.Run("GetMyStudentProfile", func(t *testing.T) {
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/student/me",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": map[string]any{
						"id":               "std-me-001",
						"admission_number": "ADM-0042",
						"first_name":       "Dara",
						"last_name":        "Sok",
						"class_name":       "Grade 5",
						"status":           "ACTIVE",
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetMyStudentProfile(ctx, testToken)
				},
				assert200: func(t *testing.T, val any) {
					profile, ok := val.(*domain.PortalStudent)
					if !ok || profile == nil {
						t.Fatalf("expected *domain.PortalStudent, got: %v", val)
					}
					if profile.AdmissionNumber != "ADM-0042" || profile.FirstName != "Dara" {
						t.Errorf("unexpected student profile: %+v", profile)
					}
				},
			})
		})

		t.Run("GetMyAttendance", func(t *testing.T) {
			filter := domain.AttendanceRange{StartDate: "2026-02-01", EndDate: "2026-02-28"}
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/student/attendance",
				expectedQuery:  "end_date=2026-02-28&start_date=2026-02-01",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": map[string]any{
						"stats": map[string]any{
							"student_id":            "std-me-001",
							"total_days_recorded":   19,
							"present_days":          19,
							"attendance_percentage": 100.0,
						},
						"records": []map[string]any{
							{"id": "att-2", "date": "2026-02-05", "status": "PRESENT"},
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetMyAttendance(ctx, testToken, filter)
				},
				assert200: func(t *testing.T, val any) {
					view, ok := val.(*domain.PortalAttendanceView)
					if !ok || view == nil || view.Stats == nil {
						t.Fatalf("expected *domain.PortalAttendanceView, got: %v", val)
					}
					if view.Stats.PresentDays != 19 || len(view.Records) != 1 {
						t.Errorf("unexpected view: %+v", view)
					}
				},
			})
		})

		t.Run("ListMyHomework", func(t *testing.T) {
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/student/homework",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{
							"assignment": map[string]any{
								"id":    "asgn-stu-1",
								"title": "Science Lab Report",
							},
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.ListMyHomework(ctx, testToken)
				},
				assert200: func(t *testing.T, val any) {
					items, ok := val.([]domain.PortalHomeworkItem)
					if !ok || len(items) != 1 {
						t.Fatalf("expected 1 homework item, got: %v", val)
					}
					if items[0].Assignment == nil || items[0].Assignment.Title != "Science Lab Report" {
						t.Errorf("unexpected homework item: %+v", items[0])
					}
				},
			})
		})

		t.Run("GetMySubmission", func(t *testing.T) {
			assignmentID := "asgn-stu-1"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/student/homework/" + assignmentID + "/submission",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": map[string]any{
						"id":              "sub-stu-1",
						"assignment_id":   assignmentID,
						"submission_text": "Completed lab report attachment",
						"status":          "SUBMITTED",
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetMySubmission(ctx, testToken, assignmentID)
				},
				assert200: func(t *testing.T, val any) {
					sub, ok := val.(*domain.PortalSubmission)
					if !ok || sub == nil {
						t.Fatalf("expected *domain.PortalSubmission, got: %v", val)
					}
					if sub.AssignmentID != assignmentID || sub.Status != "SUBMITTED" {
						t.Errorf("unexpected submission: %+v", sub)
					}
				},
			})
		})

		t.Run("ListMyExams", func(t *testing.T) {
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/student/exams",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{
							"id":        "exam-stu-1",
							"name":      "Final Term 2026",
							"exam_type": "FINAL",
							"status":    "PUBLISHED",
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.ListMyExams(ctx, testToken)
				},
				assert200: func(t *testing.T, val any) {
					exams, ok := val.([]domain.PortalExam)
					if !ok || len(exams) != 1 {
						t.Fatalf("expected 1 exam, got: %v", val)
					}
					if exams[0].ID != "exam-stu-1" || exams[0].Name != "Final Term 2026" {
						t.Errorf("unexpected exam: %+v", exams[0])
					}
				},
			})
		})

		t.Run("GetMyExamResults", func(t *testing.T) {
			examID := "exam-stu-1"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/student/exams/" + examID + "/results",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{
							"id":             "res-stu-1",
							"exam_id":        examID,
							"subject_name":   "Physics",
							"marks_obtained": 88.0,
							"max_marks":      100.0,
							"grade":          "B+",
							"is_passed":      true,
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetMyExamResults(ctx, testToken, examID)
				},
				assert200: func(t *testing.T, val any) {
					results, ok := val.([]domain.PortalExamResult)
					if !ok || len(results) != 1 {
						t.Fatalf("expected 1 result, got: %v", val)
					}
					if results[0].SubjectName != "Physics" || results[0].Grade != "B+" {
						t.Errorf("unexpected result: %+v", results[0])
					}
				},
			})
		})

		t.Run("GetMyReportCard", func(t *testing.T) {
			examID := "exam-stu-1"
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/student/report-cards/" + examID,
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": map[string]any{
						"exam_id":              examID,
						"exam_name":            "Final Term 2026",
						"student_id":           "std-me-001",
						"student_name":         "Dara Sok",
						"total_marks_obtained": 420.0,
						"total_max_marks":      500.0,
						"overall_percentage":   84.0,
						"overall_grade":        "B+",
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.GetMyReportCard(ctx, testToken, examID)
				},
				assert200: func(t *testing.T, val any) {
					card, ok := val.(*domain.PortalReportCard)
					if !ok || card == nil {
						t.Fatalf("expected *domain.PortalReportCard, got: %v", val)
					}
					if card.ExamName != "Final Term 2026" || card.OverallGrade != "B+" {
						t.Errorf("unexpected report card: %+v", card)
					}
				},
			})
		})

		t.Run("ListMyInvoices", func(t *testing.T) {
			runMethodTest(t, methodTestConfig{
				expectedMethod: http.MethodGet,
				expectedPath:   "/api/v1/student/invoices",
				token:          testToken,
				payload200: map[string]any{
					"success": true,
					"data": []map[string]any{
						{
							"id":           "inv-stu-1",
							"period_label": "Semester 1",
							"total_amount": 200.0,
							"amount_paid":  200.0,
							"amount_due":   0.0,
							"status":       "PAID",
						},
					},
				},
				call: func(c *client.GatewayClient) (any, error) {
					return c.ListMyInvoices(ctx, testToken)
				},
				assert200: func(t *testing.T, val any) {
					invoices, ok := val.([]domain.PortalInvoice)
					if !ok || len(invoices) != 1 {
						t.Fatalf("expected 1 invoice, got: %v", val)
					}
					if invoices[0].ID != "inv-stu-1" || invoices[0].Status != "PAID" {
						t.Errorf("unexpected invoice: %+v", invoices[0])
					}
				},
			})
		})
	})
}

// TestPortalClient_AllowListTypes_DR4 verifies that portal domain types only deserialize
// allow-listed fields and ignore unknown sensitive fields (C-04, C-14, DR-4).
func TestPortalClient_AllowListTypes_DR4(t *testing.T) {
	t.Run("PortalStudent ignores excluded sensitive fields", func(t *testing.T) {
		jsonPayload := `{
			"id": "std-portal-1",
			"admission_number": "ADM-001",
			"first_name": "Sophea",
			"last_name": "Chan",
			"gender": "FEMALE",
			"date_of_birth": "2015-05-10",
			"class_name": "Grade 4",
			"section_name": "B",
			"roll_number": "5",
			"photo_url": "https://school.example/photos/std-1.jpg",
			"status": "ACTIVE",
			"kyc_documents": "https://secret.example/passport.pdf",
			"medical_notes": "Allergic to penicillin",
			"address": "123 Sensitive Street",
			"previous_school": "Old Academy",
			"transfer_certificate_no": "TC-999",
			"withdrawal_reason": "Relocation",
			"user_id": "usr-secret-999",
			"guardian_name": "Parent Name",
			"guardian_email": "parent@example.com",
			"guardian_phone": "+85512999888",
			"school_id": "sch-001"
		}`

		var student domain.PortalStudent
		if err := json.Unmarshal([]byte(jsonPayload), &student); err != nil {
			t.Fatalf("failed to unmarshal PortalStudent: %v", err)
		}

		if student.ID != "std-portal-1" || student.FirstName != "Sophea" || student.RollNumber != "5" {
			t.Errorf("unexpected allow-listed fields: %+v", student)
		}

		// Use reflection to assert that PortalStudent does NOT have sensitive fields
		typ := reflect.TypeOf(domain.PortalStudent{})
		disallowedFields := []string{
			"GuardianPhone", "GuardianEmail", "GuardianName", "MedicalNotes",
			"KYCDocuments", "Address", "PreviousSchool", "TransferCertificateNo",
			"WithdrawalReason", "UserID", "SchoolID", "CreatedAt", "UpdatedAt",
		}
		for _, name := range disallowedFields {
			if _, exists := typ.FieldByName(name); exists {
				t.Errorf("PortalStudent must NOT contain field %q (DR-4 violation)", name)
			}
		}
	})

	t.Run("PortalInvoice ignores excluded sensitive fields", func(t *testing.T) {
		jsonPayload := `{
			"id": "inv-portal-1",
			"period_label": "Term 2 2026",
			"issue_date": "2026-03-01",
			"due_date": "2026-03-15",
			"sub_total": 150.0,
			"discount_total": 10.0,
			"late_fine_total": 0.0,
			"total_amount": 140.0,
			"amount_paid": 40.0,
			"amount_due": 100.0,
			"status": "PARTIALLY_PAID",
			"guardian_name": "Parent Name",
			"guardian_phone": "+85512999888",
			"guardian_email": "parent@example.com",
			"school_id": "sch-001",
			"student_id": "std-other-child",
			"internal_notes": "Urgent reminder sent",
			"payments": [{"id": "pay-1", "amount": 40.0}]
		}`

		var invoice domain.PortalInvoice
		if err := json.Unmarshal([]byte(jsonPayload), &invoice); err != nil {
			t.Fatalf("failed to unmarshal PortalInvoice: %v", err)
		}

		if invoice.ID != "inv-portal-1" || invoice.TotalAmount != 140.0 || invoice.AmountDue != 100.0 {
			t.Errorf("unexpected allow-listed fields: %+v", invoice)
		}

		// Use reflection to assert that PortalInvoice does NOT have sensitive fields
		typ := reflect.TypeOf(domain.PortalInvoice{})
		disallowedFields := []string{
			"GuardianName", "GuardianPhone", "GuardianEmail", "SchoolID",
			"StudentID", "InternalNotes", "Payments", "CreatedAt", "UpdatedAt",
		}
		for _, name := range disallowedFields {
			if _, exists := typ.FieldByName(name); exists {
				t.Errorf("PortalInvoice must NOT contain field %q (DR-4 violation)", name)
			}
		}
	})
}

// -------------------------------------------------------------
// Test Helpers
// -------------------------------------------------------------

type methodTestConfig struct {
	expectedMethod string
	expectedPath   string
	expectedQuery  string
	token          string
	payload200     map[string]any
	call           func(c *client.GatewayClient) (any, error)
	assert200      func(t *testing.T, val any)
}

func runMethodTest(t *testing.T, tc methodTestConfig) {
	t.Helper()

	// 1. Happy path (200 OK)
	t.Run("200 OK", func(t *testing.T) {
		var receivedMethod, receivedPath, receivedAuth, receivedQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedMethod = r.Method
			receivedPath = r.URL.Path
			receivedAuth = r.Header.Get("Authorization")
			receivedQuery = r.URL.RawQuery

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(tc.payload200)
		}))
		defer srv.Close()

		c := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())
		val, err := tc.call(c)
		if err != nil {
			t.Fatalf("expected nil error on 200 OK, got: %v", err)
		}

		if receivedMethod != tc.expectedMethod {
			t.Errorf("expected method %s, got %s", tc.expectedMethod, receivedMethod)
		}
		if receivedPath != tc.expectedPath {
			t.Errorf("expected path %s, got %s", tc.expectedPath, receivedPath)
		}
		if receivedAuth != "Bearer "+tc.token {
			t.Errorf("expected auth Bearer %s, got %s", tc.token, receivedAuth)
		}
		if tc.expectedQuery != "" && receivedQuery != tc.expectedQuery {
			t.Errorf("expected query %s, got %s", tc.expectedQuery, receivedQuery)
		}

		tc.assert200(t, val)
	})

	// 2. 404 Not Found mapping
	t.Run("404 Not Found", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"error":   "resource not found",
			})
		}))
		defer srv.Close()

		c := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())
		val, err := tc.call(c)
		if err == nil {
			t.Fatal("expected error on 404, got nil")
		}
		if !client.IsNotFound(err) {
			t.Errorf("expected client.IsNotFound(err) == true, got false for: %v", err)
		}
		if !errors.Is(err, client.ErrNotFound) {
			t.Errorf("expected errors.Is(err, client.ErrNotFound) == true, got false for: %v", err)
		}
		// Ensure no mock data returned
		if val != nil && !isNilOrEmptySlice(val) {
			t.Errorf("expected no data on 404, got: %v", val)
		}
	})

	// 3. 503 Service Unavailable mapping
	t.Run("503 Service Unavailable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"error":   "upstream service down",
			})
		}))
		defer srv.Close()

		c := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())
		val, err := tc.call(c)
		if err == nil {
			t.Fatal("expected error on 503, got nil")
		}
		if !client.IsUnavailable(err) {
			t.Errorf("expected client.IsUnavailable(err) == true, got false for: %v", err)
		}
		if !errors.Is(err, client.ErrUnavailable) {
			t.Errorf("expected errors.Is(err, client.ErrUnavailable) == true, got false for: %v", err)
		}
		// Ensure no mock data returned
		if val != nil && !isNilOrEmptySlice(val) {
			t.Errorf("expected no data on 503, got: %v", val)
		}
	})
}

func isNilOrEmptySlice(v any) bool {
	if v == nil {
		return true
	}
	val := reflect.ValueOf(v)
	switch val.Kind() {
	case reflect.Pointer, reflect.Interface:
		return val.IsNil()
	case reflect.Slice:
		return val.Len() == 0
	default:
		return false
	}
}

// TestPortalClient_502BadGateway verifies that 502 Bad Gateway is mapped to ErrUnavailable.
func TestPortalClient_502BadGateway(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"error":   "bad gateway",
		})
	}))
	defer srv.Close()

	c := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())
	child, err := c.GetMyChild(ctx, "token", "std-1")
	if err == nil {
		t.Fatal("expected error on 502 Bad Gateway, got nil")
	}
	if !client.IsUnavailable(err) {
		t.Errorf("expected client.IsUnavailable(err) == true, got false for: %v", err)
	}
	if !errors.Is(err, client.ErrUnavailable) {
		t.Errorf("expected errors.Is(err, client.ErrUnavailable) == true, got false for: %v", err)
	}
	if child != nil {
		t.Errorf("expected nil child on 502, got: %+v", child)
	}
}

// TestPortalClient_AllowList_EndToEndGatewayCall verifies that extra sensitive fields
// returned in real gateway responses are ignored and not deserialized into portal domain structs.
func TestPortalClient_AllowList_EndToEndGatewayCall(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		switch r.URL.Path {
		case "/api/v1/parent/children/std-secret-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"id":             "std-secret-1",
					"first_name":     "Dara",
					"last_name":      "Sok",
					"class_name":     "Grade 5",
					"guardian_phone": "+85512345678",
					"medical_notes":  "Asthma condition",
					"user_id":        "usr-secret-999",
					"address":        "Confidential street",
				},
			})
		case "/api/v1/parent/children/std-secret-1/invoices/inv-secret-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"id":             "inv-secret-1",
					"period_label":   "Term 1 2026",
					"total_amount":   500.0,
					"amount_due":     200.0,
					"guardian_phone": "+85512345678",
					"guardian_name":  "Secret Guardian",
					"payments":       []map[string]any{{"id": "pay-1", "amount": 300.0}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())

	// Verify GetMyChild ignores sensitive fields
	child, err := c.GetMyChild(ctx, "token", "std-secret-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if child.ID != "std-secret-1" || child.FullName() != "Dara Sok" {
		t.Errorf("unexpected child data: %+v", child)
	}

	// Verify GetChildInvoice ignores sensitive fields
	inv, err := c.GetChildInvoice(ctx, "token", "std-secret-1", "inv-secret-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if inv.ID != "inv-secret-1" || inv.TotalAmount != 500.0 || inv.AmountDue != 200.0 {
		t.Errorf("unexpected invoice data: %+v", inv)
	}
}

// TestPortalClient_HelperErrorChecks verifies IsNotFound and IsUnavailable helper behavior.
func TestPortalClient_HelperErrorChecks(t *testing.T) {
	if client.IsNotFound(nil) {
		t.Error("IsNotFound(nil) should be false")
	}
	if client.IsNotFound(errors.New("generic error")) {
		t.Error("IsNotFound(generic error) should be false")
	}
	if client.IsUnavailable(nil) {
		t.Error("IsUnavailable(nil) should be false")
	}
	if client.IsUnavailable(errors.New("generic error")) {
		t.Error("IsUnavailable(generic error) should be false")
	}
}

// TestPortalStudent_FullName verifies student FullName resolution.
func TestPortalStudent_FullName(t *testing.T) {
	tests := []struct {
		name     string
		student  domain.PortalStudent
		expected string
	}{
		{"both names", domain.PortalStudent{FirstName: "Dara", LastName: "Sok"}, "Dara Sok"},
		{"first name only", domain.PortalStudent{FirstName: "Dara"}, "Dara"},
		{"last name only", domain.PortalStudent{LastName: "Sok"}, "Sok"},
		{"empty names", domain.PortalStudent{}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.student.FullName(); got != tc.expected {
				t.Errorf("expected %q, got %q", tc.expected, got)
			}
		})
	}
}
