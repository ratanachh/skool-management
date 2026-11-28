package assessment_test

// The ADR-004 teacher-scope stack for integration tests: real academic, member and assessment
// databases (testcontainers, migrations applied), with academic-service and member-service served
// over real HTTP behind service tokens, and assessment-service wired as cmd/assessment-service does.
// Fakes are used only for the fail-closed cases (ADR-004 security test list, case 14).

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	academicHandler "github.com/ratanachh/skool-management/internal/academic/handler"
	academicInfra "github.com/ratanachh/skool-management/internal/academic/infrastructure"
	academicService "github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	memberHandler "github.com/ratanachh/skool-management/internal/member/handler"
	memberInfra "github.com/ratanachh/skool-management/internal/member/infrastructure"
	memberService "github.com/ratanachh/skool-management/internal/member/service"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// Fixture IDs. School A: class C1 (sections S1, S2) and C2 (S3, S4), subjects M1 and M2. School B:
// class C9 (S9), subject M9.
const (
	tsSchoolA = "ts-school-a"
	tsSchoolB = "ts-school-b"

	tsC1, tsS1, tsS2 = "ts-c1", "ts-s1", "ts-s2"
	tsC2, tsS3, tsS4 = "ts-c2", "ts-s3", "ts-s4"
	tsC9, tsS9       = "ts-c9", "ts-s9"
	tsM1, tsM2, tsM9 = "ts-m1", "ts-m2", "ts-m9"

	// Teacher A: mapped to C1/S1/M1 only (section mapping), plus a current-year slot there.
	tsUserA, tsStaffA = "ts-usr-teacher-a", "ts-stf-a"
	// Head teacher of C1/S1 with no subject.
	tsUserHead, tsStaffHead = "ts-usr-head", "ts-stf-head"
	// Teacher 2: mapped to C1/S2/M1 (owns the other section's pupils).
	tsUser2, tsStaff2 = "ts-usr-teacher-2", "ts-stf-2"
	// Teacher U: mapped to C2/S3/M2; the unassignment case removes it.
	tsUserU, tsStaffU = "ts-usr-teacher-u", "ts-stf-u"
	tsMappingU        = "ts-map-u"
	// Teacher T: grants only from the timetable: C2/S4/M1 this year, C2/S3/M2 in a past year.
	tsUserT, tsStaffT = "ts-usr-teacher-t", "ts-stf-t"
	// A TEACHER user with no staff row.
	tsUserNoStaff = "ts-usr-no-staff"
	// School B's teacher: mapped to C9/S9/M9 in school B.
	tsUserB, tsStaffB = "ts-usr-teacher-b", "ts-stf-b"
	tsUserAdmin       = "ts-usr-admin"

	// Pupils: st1, st2 in C1/S1; st3 in C1/S2; st4 in C2/S3; st5 in C2/S4; stb in C9/S9 (school B).
	tsSt1, tsSt2, tsSt3, tsSt4, tsSt5, tsStB = "ts-st1", "ts-st2", "ts-st3", "ts-st4", "ts-st5", "ts-stb"
)

// tsStack is one running stack.
type tsStack struct {
	memberPool, academicPool, assessmentPool *pgxpool.Pool
	memberURL, academicURL                   string
	academicApp                              *fiber.App // public academic routes, called in-process

	// Seeded assessment records.
	examID, schedM1, schedM2, examBID, schedB    string
	asgnS1, asgnS2, asgnC2, asgnClassWide, asgnB string
	subS1St1, subS2St3, subCWSt1, subCWSt3, subB string
}

// serveFiber serves app on a loopback port for the test's lifetime and returns its base URL.
func serveFiber(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(2 * time.Second) })
	return "http://" + ln.Addr().String()
}

// testIdentity stands in for the gateway identity middleware: tenant, user and role from headers.
func testIdentity(c *fiber.Ctx) error {
	if v := c.Get("X-Test-Tenant"); v != "" {
		c.Locals(middleware.LocalTenantID, v)
	}
	if v := c.Get("X-Test-User"); v != "" {
		c.Locals(middleware.LocalUserID, v)
	}
	if v := c.Get("X-Test-Role"); v != "" {
		c.Locals(middleware.LocalUserRole, v)
	}
	return c.Next()
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

// newTeacherScopeStack starts the stack and seeds it.
func newTeacherScopeStack(t *testing.T) *tsStack {
	t.Helper()
	st := &tsStack{}
	var cleanups []func()
	t.Cleanup(func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	})
	var c func()
	st.memberPool, c = testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	cleanups = append(cleanups, c)
	st.academicPool, c = testutil.SetupTestPostgres(t, academicMigrations.MigrationFiles)
	cleanups = append(cleanups, c)
	st.assessmentPool, c = testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	cleanups = append(cleanups, c)

	st.seedMember(t)
	st.seedAcademic(t)

	// member-service: internal routes trusting academic- and assessment-service.
	memberRepo, err := memberInfra.NewPostgresMemberRepository(st.memberPool)
	if err != nil {
		t.Fatal(err)
	}
	memberApp := fiber.New()
	memberInternal := memberApp.Group("/api/v1/internal",
		middleware.RequireServiceToken(servicetokentest.ServiceVerifier("member-service", "academic-service", "assessment-service")))
	memberHandler.NewMemberHTTPHandler(memberService.NewMemberService(memberRepo, memberRepo, outbox.NewStore())).RegisterInternalRoutes(memberInternal)
	st.memberURL = serveFiber(t, memberApp)

	st.academicURL, st.academicApp = st.newAcademic(t, st.memberURL)
	st.seedAssessment(t)
	return st
}

// newAcademic builds academic-service against memberURL: internal routes served over HTTP for
// assessment-service, public routes returned for in-process calls.
func (st *tsStack) newAcademic(t *testing.T, memberURL string) (string, *fiber.App) {
	t.Helper()
	repo, err := academicInfra.NewPostgresAcademicRepository(st.academicPool)
	if err != nil {
		t.Fatal(err)
	}
	members := memberclient.NewClient(memberURL, servicetokentest.ServiceSigner("academic-service"), memberclient.WithRetryDelays())
	scope := academicService.NewTeacherScopeService(repo, repo, members)
	h := academicHandler.NewAcademicHTTPHandler(academicService.NewAcademicService(repo, repo, outbox.NewStore()), academicHandler.WithTeacherScope(scope))

	internalApp := fiber.New()
	h.RegisterInternalRoutes(internalApp.Group("/api/v1/internal",
		middleware.RequireServiceToken(servicetokentest.ServiceVerifier("academic-service", "assessment-service"))))
	url := serveFiber(t, internalApp)

	public := fiber.New()
	public.Use(testIdentity)
	h.RegisterRoutes(public.Group("/api/v1"))
	return url, public
}

// tsAssessment is assessment-service wired to a given academic and member URL.
type tsAssessment struct {
	app        *fiber.App
	assessment *service.AssessmentService
	attendance *service.AttendanceService
}

// newAssessment wires assessment-service as cmd/assessment-service does, against academicURL and
// memberURL (real services or failing fakes).
func (st *tsStack) newAssessment(t *testing.T, academicURL string, memberURL string) *tsAssessment {
	t.Helper()
	repo, err := infrastructure.NewPostgresAssessmentRepository(st.assessmentPool)
	if err != nil {
		t.Fatal(err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(st.assessmentPool)
	if err != nil {
		t.Fatal(err)
	}
	academic := academicclient.NewClient(academicURL, servicetokentest.ServiceSigner("assessment-service"))
	members := memberclient.NewClient(memberURL, servicetokentest.ServiceSigner("assessment-service"))
	resolver := service.NewTeacherScopeResolver(academic, members)

	store := outbox.NewStore()
	att := service.NewAttendanceService(attRepo, attRepo, store).UseTeacherScope(resolver)
	asmt := service.NewAssessmentService(repo, attRepo, repo, store).UseTeacherScope(resolver)

	app := fiber.New()
	app.Use(testIdentity)
	api := app.Group("/api/v1")
	handler.NewAttendanceHTTPHandler(att).RegisterRoutes(api)
	handler.NewAssessmentHTTPHandler(asmt).RegisterRoutes(api)
	return &tsAssessment{app: app, assessment: asmt, attendance: att}
}

func (st *tsStack) seedMember(t *testing.T) {
	t.Helper()
	staff := []struct{ id, school, user string }{
		{tsStaffA, tsSchoolA, tsUserA}, {tsStaffHead, tsSchoolA, tsUserHead}, {tsStaff2, tsSchoolA, tsUser2},
		{tsStaffU, tsSchoolA, tsUserU}, {tsStaffT, tsSchoolA, tsUserT}, {tsStaffB, tsSchoolB, tsUserB},
	}
	for _, s := range staff {
		mustExec(t, st.memberPool, `INSERT INTO staff_members (id, school_id, user_id, employee_code, first_name, last_name, email, role)
			VALUES ($1, $2, $3, $1, 'T', $1, $4, 'TEACHER')`, s.id, s.school, s.user, s.id+"@example.test")
	}
	students := []struct{ id, school, class, section string }{
		{tsSt1, tsSchoolA, tsC1, tsS1}, {tsSt2, tsSchoolA, tsC1, tsS1}, {tsSt3, tsSchoolA, tsC1, tsS2},
		{tsSt4, tsSchoolA, tsC2, tsS3}, {tsSt5, tsSchoolA, tsC2, tsS4}, {tsStB, tsSchoolB, tsC9, tsS9},
	}
	for _, s := range students {
		mustExec(t, st.memberPool, `INSERT INTO students (id, school_id, admission_number, first_name, last_name, gender, class_id, section_id)
			VALUES ($1, $2, $1, 'Pupil', $1, 'F', $3, $4)`, s.id, s.school, s.class, s.section)
	}
}

func (st *tsStack) seedAcademic(t *testing.T) {
	t.Helper()
	p := st.academicPool
	mustExec(t, p, `INSERT INTO academic_years (id, school_id, name, start_date, end_date, is_current) VALUES
		('ts-yr-cur', $1, '2026-27', '2026-08-01', '2027-07-31', TRUE),
		('ts-yr-old', $1, '2025-26', '2025-08-01', '2026-07-31', FALSE),
		('ts-yr-b', $2, '2026-27', '2026-08-01', '2027-07-31', TRUE)`, tsSchoolA, tsSchoolB)
	mustExec(t, p, `INSERT INTO classes (id, school_id, name, code, grade_level) VALUES
		($1, $4, 'Grade 7', 'G7', 7), ($2, $4, 'Grade 8', 'G8', 8), ($3, $5, 'Grade 9', 'G9', 9)`, tsC1, tsC2, tsC9, tsSchoolA, tsSchoolB)
	mustExec(t, p, `INSERT INTO sections (id, school_id, class_id, name, head_teacher_id) VALUES
		($1, $7, $5, 'A', $8), ($2, $7, $5, 'B', NULL), ($3, $7, $6, 'A', NULL), ($4, $7, $6, 'B', NULL)`,
		tsS1, tsS2, tsS3, tsS4, tsC1, tsC2, tsSchoolA, tsStaffHead)
	mustExec(t, p, `INSERT INTO sections (id, school_id, class_id, name) VALUES ($1, $2, $3, 'A')`, tsS9, tsSchoolB, tsC9)
	mustExec(t, p, `INSERT INTO subjects (id, school_id, code, name) VALUES
		($1, $4, 'MATH', 'Mathematics'), ($2, $4, 'SCI', 'Science'), ($3, $5, 'HIST', 'History')`, tsM1, tsM2, tsM9, tsSchoolA, tsSchoolB)
	mustExec(t, p, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id) VALUES
		('ts-map-a', $1, $2, $3, $4, $5)`, tsSchoolA, tsC1, tsS1, tsM1, tsStaffA)
	mustExec(t, p, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id) VALUES
		('ts-map-2', $1, $2, $3, $4, $5)`, tsSchoolA, tsC1, tsS2, tsM1, tsStaff2)
	mustExec(t, p, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id) VALUES
		($1, $2, $3, $4, $5, $6)`, tsMappingU, tsSchoolA, tsC2, tsS3, tsM2, tsStaffU)
	mustExec(t, p, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id) VALUES
		('ts-map-b', $1, $2, $3, $4, $5)`, tsSchoolB, tsC9, tsS9, tsM9, tsStaffB)
	mustExec(t, p, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time) VALUES
		('ts-p1', $1, 'Period 1', 1, '08:00', '08:50')`, tsSchoolA)
	mustExec(t, p, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week) VALUES
		('ts-sl-a', $1, 'ts-yr-cur', $2, $3, $4, $5, 'ts-p1', 'MONDAY'),
		('ts-sl-t', $1, 'ts-yr-cur', $6, $7, $4, $8, 'ts-p1', 'TUESDAY'),
		('ts-sl-old', $1, 'ts-yr-old', $6, $9, $10, $8, 'ts-p1', 'WEDNESDAY')`,
		tsSchoolA, tsC1, tsS1, tsM1, tsStaffA, tsC2, tsS4, tsStaffT, tsS3, tsM2)
}

func (st *tsStack) seedAssessment(t *testing.T) {
	t.Helper()
	// Seeding as SCHOOL_ADMIN needs no scope lookup, so no running services.
	a := st.newAssessment(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	ctx := context.Background()
	admin := service.Caller{SchoolID: tsSchoolA, UserID: tsUserAdmin, Role: "SCHOOL_ADMIN"}
	adminB := service.Caller{SchoolID: tsSchoolB, UserID: tsUserAdmin, Role: "SCHOOL_ADMIN"}

	exam, err := a.assessment.CreateExam(ctx, tsSchoolA, service.CreateExamDTO{AcademicYearID: "ts-yr-cur", Name: "Mid-term", ExamType: domain.ExamTypeFinal, StartDate: "2026-12-10", EndDate: "2026-12-14"})
	if err != nil {
		t.Fatal(err)
	}
	st.examID = exam.ID
	for subject, out := range map[string]*string{tsM1: &st.schedM1, tsM2: &st.schedM2} {
		sched, err := a.assessment.CreateExamSchedule(ctx, tsSchoolA, exam.ID, service.CreateExamScheduleDTO{ClassID: tsC1, SubjectID: subject, ExamDate: "2026-12-10", StartTime: "09:00", EndTime: "10:00", MaxMarks: 100, PassMarks: 40})
		if err != nil {
			t.Fatal(err)
		}
		*out = sched.ID
	}
	examB, err := a.assessment.CreateExam(ctx, tsSchoolB, service.CreateExamDTO{AcademicYearID: "ts-yr-b", Name: "B exam", ExamType: domain.ExamTypeFinal, StartDate: "2026-12-10", EndDate: "2026-12-14"})
	if err != nil {
		t.Fatal(err)
	}
	st.examBID = examB.ID
	schedB, err := a.assessment.CreateExamSchedule(ctx, tsSchoolB, examB.ID, service.CreateExamScheduleDTO{ClassID: tsC9, SubjectID: tsM9, ExamDate: "2026-12-10", StartTime: "09:00", EndTime: "10:00", MaxMarks: 100, PassMarks: 40})
	if err != nil {
		t.Fatal(err)
	}
	st.schedB = schedB.ID

	mkAsgn := func(caller service.Caller, class string, section string, subject string) string {
		asgn, err := a.assessment.CreateAssignment(ctx, caller, service.CreateAssignmentDTO{ClassID: class, SectionID: section, SubjectID: subject, TeacherID: "ts-stf-creator", Title: "Homework " + class + section + subject, DueDate: time.Now().Add(48 * time.Hour), MaxMarks: 20})
		if err != nil {
			t.Fatal(err)
		}
		return asgn.ID
	}
	st.asgnS1 = mkAsgn(admin, tsC1, tsS1, tsM1)
	st.asgnS2 = mkAsgn(admin, tsC1, tsS2, tsM1)
	st.asgnC2 = mkAsgn(admin, tsC2, tsS3, tsM2)
	st.asgnClassWide = mkAsgn(admin, tsC1, "", tsM1)
	st.asgnB = mkAsgn(adminB, tsC9, tsS9, tsM9)

	mkSub := func(caller service.Caller, asgnID string, student string) string {
		sub, err := a.assessment.SubmitAssignment(ctx, caller, asgnID, service.SubmitAssignmentDTO{StudentID: student, SubmissionText: "answer"})
		if err != nil {
			t.Fatal(err)
		}
		return sub.ID
	}
	st.subS1St1 = mkSub(admin, st.asgnS1, tsSt1)
	st.subS2St3 = mkSub(admin, st.asgnS2, tsSt3)
	st.subCWSt1 = mkSub(admin, st.asgnClassWide, tsSt1)
	st.subCWSt3 = mkSub(admin, st.asgnClassWide, tsSt3)
	st.subB = mkSub(adminB, st.asgnB, tsStB)
}

// call sends one request to app as (school, user, role) and returns the status and body.
func call(t *testing.T, app *fiber.App, method string, path string, school string, user string, role string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Tenant", school)
	req.Header.Set("X-Test-User", user)
	req.Header.Set("X-Test-Role", role)
	resp, err := app.Test(req, 15000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// expect fails the test unless the status is want.
func expect(t *testing.T, what string, got int, body []byte, want int) {
	t.Helper()
	if got != want {
		t.Errorf("%s: status %d, want %d (body %s)", what, got, want, body)
	}
}

// countRows counts rows of an assessment table matching where (school-scoped by the caller).
func (st *tsStack) countRows(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := st.assessmentPool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", sql, err)
	}
	return n
}

// dataOf decodes the data field of an API envelope.
func dataOf(t *testing.T, body []byte, out any) {
	t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		t.Fatalf("decode data %s: %v", env.Data, err)
	}
}

// failingServer is a fake service that answers every request with handler.
func failingServer(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

// deadURL is the address of a server that is no longer listening.
func deadURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	return url
}
