package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func portalWriteCounts(t *testing.T, ctx context.Context, pool *pgxpool.Pool) (leaves, ptms, outbox int) {
	t.Helper()
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM student_leave_requests`).Scan(&leaves); err != nil {
		t.Fatalf("count student_leave_requests: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ptm_appointments`).Scan(&ptms); err != nil {
		t.Fatalf("count ptm_appointments: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&outbox); err != nil {
		t.Fatalf("count outbox_events: %v", err)
	}
	return leaves, ptms, outbox
}

func assertPortalWriteEnvelope(t *testing.T, raw []byte, wantSuccess bool, wantData bool) map[string]json.RawMessage {
	t.Helper()
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal response %q: %v", raw, err)
	}
	var gotSuccess bool
	if err := json.Unmarshal(env["success"], &gotSuccess); err != nil {
		t.Fatalf("decode success field in %q: %v", raw, err)
	}
	if gotSuccess != wantSuccess {
		t.Errorf("success = %v, want %v (body=%s)", gotSuccess, wantSuccess, raw)
	}
	data, hasData := env["data"]
	hasData = hasData && string(data) != "null"
	if hasData != wantData {
		t.Errorf("data present = %v, want %v (body=%s)", hasData, wantData, raw)
	}
	return env
}

// TestPortalWrites_WithTestcontainers verifies portal write status mapping (SEC-INC1-30-01) end-to-end against real PostgreSQL:
// parent POST leave-requests / ptm-appointments (403/404 with no data and no row written on
// unauthorized/cross-school/no-guardian, 400 on invalid body, 201 on own child) and staff PATCH
// review/respond (404 cross-school/nonexistent, 400 invalid status, 200 own school).
func TestPortalWrites_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	app, repo, svc := sec30MemberApp(t, pool)
	f := sec30SeedMemberFixture(t, ctx, repo, svc)

	const (
		validLeaveBody    = `{"start_date":"2026-12-01T00:00:00Z","end_date":"2026-12-02T00:00:00Z","reason":"Portal family event"}`
		invalidLeaveBody  = `{"start_date":"2026-12-01T00:00:00Z","end_date":"2026-12-02T00:00:00Z"}`
		badRangeLeaveBody = `{"start_date":"2026-12-05T00:00:00Z","end_date":"2026-12-02T00:00:00Z","reason":"backwards"}`
		malformedJSON     = `{"start_date":`
	)
	validPTMBody := `{"staff_id":"` + f.staffA.ID + `","requested_at":"2026-12-05T09:00:00Z","duration_minutes":15,"agenda":"Portal math progress"}`
	otherSchoolStaffPTM := `{"staff_id":"` + f.staffB.ID + `","requested_at":"2026-12-05T09:00:00Z","agenda":"Portal cross school staff"}`
	invalidPTMBody := `{"staff_id":"` + f.staffA.ID + `"}`

	t.Run("parent POST leave-requests", func(t *testing.T) {
		beforeL, beforeP, beforeO := portalWriteCounts(t, ctx, pool)

		negCases := []struct {
			name       string
			tenantID   string
			userID     string
			body       string
			wantStatus int
		}{
			{"other family -> 403", f.schoolA, f.guardianA2.UserID, validLeaveBody, http.StatusForbidden},
			{"other school -> 403", f.schoolB, f.guardianB1.UserID, validLeaveBody, http.StatusForbidden},
			{"no guardian -> 403", f.schoolA, "usr-no-guardian", validLeaveBody, http.StatusForbidden},
			{"other family with invalid body -> 403 before validation", f.schoolA, f.guardianA2.UserID, invalidLeaveBody, http.StatusForbidden},
			{"own child missing reason -> 400", f.schoolA, f.guardianA1.UserID, invalidLeaveBody, http.StatusBadRequest},
			{"own child end before start -> 400", f.schoolA, f.guardianA1.UserID, badRangeLeaveBody, http.StatusBadRequest},
			{"own child malformed JSON -> 400", f.schoolA, f.guardianA1.UserID, malformedJSON, http.StatusBadRequest},
		}
		for _, tc := range negCases {
			st, raw := sec30MemberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/leave-requests", tc.tenantID, tc.userID, "PARENT", tc.body)
			if st != tc.wantStatus {
				t.Errorf("%s: status = %d, want %d (body=%s)", tc.name, st, tc.wantStatus, raw)
			}
			assertPortalWriteEnvelope(t, raw, false, false)
			if strings.Contains(string(raw), "Dara") || strings.Contains(string(raw), f.childA1.ID) {
				t.Errorf("%s: leaked child info: %s", tc.name, raw)
			}
		}

		afterNegL, afterNegP, afterNegO := portalWriteCounts(t, ctx, pool)
		if afterNegL != beforeL || afterNegP != beforeP || afterNegO != beforeO {
			t.Fatalf("rejected leave POSTs mutated DB: leaves %d->%d ptms %d->%d outbox %d->%d", beforeL, afterNegL, beforeP, afterNegP, beforeO, afterNegO)
		}

		// Positive control: own child -> 201 and 1 row written.
		st, raw := sec30MemberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/leave-requests", f.schoolA, f.guardianA1.UserID, "PARENT", validLeaveBody)
		if st != http.StatusCreated {
			t.Fatalf("own child POST leave-requests: status = %d, want 201 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, true, true)
		afterPosL, _, afterPosO := portalWriteCounts(t, ctx, pool)
		if afterPosL != beforeL+1 || afterPosO != beforeO+1 {
			t.Fatalf("own child POST leave-requests: leaves=%d want %d, outbox=%d want %d", afterPosL, beforeL+1, afterPosO, beforeO+1)
		}
	})

	t.Run("parent POST ptm-appointments", func(t *testing.T) {
		beforeL, beforeP, beforeO := portalWriteCounts(t, ctx, pool)

		negCases := []struct {
			name       string
			tenantID   string
			userID     string
			body       string
			wantStatus int
		}{
			{"other family -> 403", f.schoolA, f.guardianA2.UserID, validPTMBody, http.StatusForbidden},
			{"other school -> 403", f.schoolB, f.guardianB1.UserID, validPTMBody, http.StatusForbidden},
			{"no guardian -> 403", f.schoolA, "usr-no-guardian", validPTMBody, http.StatusForbidden},
			{"own child staff in another school -> 404", f.schoolA, f.guardianA1.UserID, otherSchoolStaffPTM, http.StatusNotFound},
			{"own child missing requested_at -> 400", f.schoolA, f.guardianA1.UserID, invalidPTMBody, http.StatusBadRequest},
			{"own child malformed JSON -> 400", f.schoolA, f.guardianA1.UserID, malformedJSON, http.StatusBadRequest},
		}
		for _, tc := range negCases {
			st, raw := sec30MemberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/ptm-appointments", tc.tenantID, tc.userID, "PARENT", tc.body)
			if st != tc.wantStatus {
				t.Errorf("%s: status = %d, want %d (body=%s)", tc.name, st, tc.wantStatus, raw)
			}
			assertPortalWriteEnvelope(t, raw, false, false)
			if strings.Contains(string(raw), "Dara") || strings.Contains(string(raw), f.childA1.ID) {
				t.Errorf("%s: leaked child info: %s", tc.name, raw)
			}
		}

		afterNegL, afterNegP, afterNegO := portalWriteCounts(t, ctx, pool)
		if afterNegL != beforeL || afterNegP != beforeP || afterNegO != beforeO {
			t.Fatalf("rejected PTM POSTs mutated DB: leaves %d->%d ptms %d->%d outbox %d->%d", beforeL, afterNegL, beforeP, afterNegP, beforeO, afterNegO)
		}

		// Positive control: own child -> 201 and 1 row written.
		st, raw := sec30MemberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/ptm-appointments", f.schoolA, f.guardianA1.UserID, "PARENT", validPTMBody)
		if st != http.StatusCreated {
			t.Fatalf("own child POST ptm-appointments: status = %d, want 201 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, true, true)
		_, afterPosP, afterPosO := portalWriteCounts(t, ctx, pool)
		if afterPosP != beforeP+1 || afterPosO != beforeO+1 {
			t.Fatalf("own child POST ptm-appointments: ptms=%d want %d, outbox=%d want %d", afterPosP, beforeP+1, afterPosO, beforeO+1)
		}
	})

	t.Run("staff PATCH leave-requests and ptm-appointments cross-school", func(t *testing.T) {
		var leaveID, ptmID string
		if err := pool.QueryRow(ctx, `SELECT id FROM student_leave_requests WHERE school_id = $1 LIMIT 1`, f.schoolA).Scan(&leaveID); err != nil {
			t.Fatalf("select leave id: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT id FROM ptm_appointments WHERE school_id = $1 LIMIT 1`, f.schoolA).Scan(&ptmID); err != nil {
			t.Fatalf("select ptm id: %v", err)
		}

		_, _, beforeO := portalWriteCounts(t, ctx, pool)

		// Cross-school teacher/admin PATCH must answer 404 with no data and leave status untouched.
		st, raw := sec30MemberCall(t, app, http.MethodPatch, "/api/v1/leave-requests/"+leaveID+"/status", f.schoolB, "usr-teacher-b", "TEACHER", `{"status":"APPROVED"}`)
		if st != http.StatusNotFound {
			t.Errorf("cross-school PATCH leave-requests: status = %d, want 404 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, false, false)

		st, raw = sec30MemberCall(t, app, http.MethodPatch, "/api/v1/leave-requests/nonexistent-id/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"APPROVED"}`)
		if st != http.StatusNotFound {
			t.Errorf("nonexistent PATCH leave-requests: status = %d, want 404 (body=%s)", st, raw)
		}

		st, raw = sec30MemberCall(t, app, http.MethodPatch, "/api/v1/leave-requests/"+leaveID+"/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"BOGUS"}`)
		if st != http.StatusBadRequest {
			t.Errorf("invalid status PATCH leave-requests: status = %d, want 400 (body=%s)", st, raw)
		}

		st, raw = sec30MemberCall(t, app, http.MethodPatch, "/api/v1/ptm-appointments/"+ptmID+"/status", f.schoolB, "usr-teacher-b", "TEACHER", `{"status":"CONFIRMED"}`)
		if st != http.StatusNotFound {
			t.Errorf("cross-school PATCH ptm-appointments: status = %d, want 404 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, false, false)

		st, raw = sec30MemberCall(t, app, http.MethodPatch, "/api/v1/ptm-appointments/nonexistent-id/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"CONFIRMED"}`)
		if st != http.StatusNotFound {
			t.Errorf("nonexistent PATCH ptm-appointments: status = %d, want 404 (body=%s)", st, raw)
		}

		st, raw = sec30MemberCall(t, app, http.MethodPatch, "/api/v1/ptm-appointments/"+ptmID+"/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"BOGUS"}`)
		if st != http.StatusBadRequest {
			t.Errorf("invalid status PATCH ptm-appointments: status = %d, want 400 (body=%s)", st, raw)
		}

		var leaveStatus, ptmStatus string
		if err := pool.QueryRow(ctx, `SELECT status FROM student_leave_requests WHERE id = $1`, leaveID).Scan(&leaveStatus); err != nil {
			t.Fatalf("check leave status: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT status FROM ptm_appointments WHERE id = $1`, ptmID).Scan(&ptmStatus); err != nil {
			t.Fatalf("check ptm status: %v", err)
		}
		if leaveStatus != "PENDING" || ptmStatus != "REQUESTED" {
			t.Fatalf("rejected PATCHes mutated DB: leaveStatus=%s ptmStatus=%s", leaveStatus, ptmStatus)
		}
		_, _, afterNegO := portalWriteCounts(t, ctx, pool)
		if afterNegO != beforeO {
			t.Fatalf("rejected PATCHes emitted outbox events: %d -> %d", beforeO, afterNegO)
		}

		// Positive controls: same-school teacher succeeds with 200.
		st, raw = sec30MemberCall(t, app, http.MethodPatch, "/api/v1/leave-requests/"+leaveID+"/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"APPROVED"}`)
		if st != http.StatusOK {
			t.Fatalf("own-school PATCH leave-requests: status = %d, want 200 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, true, true)

		st, raw = sec30MemberCall(t, app, http.MethodPatch, "/api/v1/ptm-appointments/"+ptmID+"/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"CONFIRMED"}`)
		if st != http.StatusOK {
			t.Fatalf("own-school PATCH ptm-appointments: status = %d, want 200 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, true, true)
	})
}
