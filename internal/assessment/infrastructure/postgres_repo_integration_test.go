package infrastructure_test

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

const (
	scopedAlertSchool = "tenant-scoped-alerts-a"
	otherAlertSchool  = "tenant-scoped-alerts-b"
)

func newAttendanceRepo(t *testing.T) (*pgxpool.Pool, *infrastructure.PostgresAttendanceRepository) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	return pool, repo
}

// seedMixedAttendance writes the same mixed history to two schools: three classes, sections s1 and
// s2, DAILY records and PERIOD records of subjects m1 and m2, every status, with distinct creation
// times. School B's records are all ABSENT, so any of them leaking into school A's counts shows.
func seedMixedAttendance(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	statuses := []string{"PRESENT", "ABSENT", "LATE", "EXCUSED", "PRESENT", "ABSENT", "PRESENT"}
	base := time.Date(2026, 9, 1, 7, 0, 0, 0, time.UTC)
	n := 0
	for _, school := range []string{scopedAlertSchool, otherAlertSchool} {
		for _, class := range []string{"c1", "c2", "c3"} {
			for si, section := range []string{"s1", "s2"} {
				for st := 1; st <= 3; st++ {
					student := fmt.Sprintf("st%d-%s-%s", st, class, section)
					for day := range 12 {
						date := base.AddDate(0, 0, day).Format("2006-01-02")
						type row struct{ mode, period, subject string }
						rows := []row{{"DAILY", "", ""}, {"PERIOD", "p1", "m1"}, {"PERIOD", "p2", "m2"}}
						for ri, r := range rows {
							if (day+st+ri+si)%4 == 3 {
								continue // not every register is taken every day
							}
							n++
							status := statuses[(day*7+st*3+ri*5+si)%len(statuses)]
							if school == otherAlertSchool {
								status = "ABSENT"
							}
							var period, subject any
							if r.mode == "PERIOD" {
								period, subject = r.period, r.subject
							}
							_, err := pool.Exec(ctx, `
								INSERT INTO attendance_records
									(id, school_id, student_id, class_id, section_id, date, status, attendance_mode, period_id, subject_id, created_at)
								VALUES ($1, $2, $3, $4, $5, $6::date, $7, $8, $9, $10, $11)`,
								fmt.Sprintf("rec-%05d", n), school, student, class, section, date, status, r.mode, period, subject,
								base.Add(time.Duration(n)*time.Second))
							if err != nil {
								t.Fatalf("seed record %d: %v", n, err)
							}
						}
					}
				}
			}
		}
	}
}

// goLowAttendanceAlerts is the teacher path before the aggregate moved into SQL: read every record
// of each class the teacher may read (ListAttendanceRecords, no date), keep those
// Scope.CanReadAttendance allows, count per pupil and section in Go, keep the sections the teacher
// may see, and sort by the rounded percentage, ties in first-seen order.
func goLowAttendanceAlerts(t *testing.T, repo *infrastructure.PostgresAttendanceRepository, scope domain.Scope, classID string, sectionID string, threshold float64) []*domain.LowAttendanceAlert {
	t.Helper()
	classIDs := []string{classID}
	if classID == "" {
		classIDs = scope.ClassIDs()
	}
	type pupilKey struct{ studentID, classID, sectionID string }
	type tally struct{ total, absent, present int }
	tallies := make(map[pupilKey]*tally)
	var order []pupilKey
	for _, id := range classIDs {
		list, err := repo.ListAttendanceRecords(context.Background(), scopedAlertSchool, id, sectionID, "", "")
		if err != nil {
			t.Fatalf("list attendance records: %v", err)
		}
		for _, rec := range list {
			if !scope.CanReadAttendance(rec.ClassID, rec.SectionID, rec.AttendanceMode, rec.SubjectID) {
				continue
			}
			key := pupilKey{rec.StudentID, rec.ClassID, rec.SectionID}
			tl, ok := tallies[key]
			if !ok {
				tl = &tally{}
				tallies[key] = tl
				order = append(order, key)
			}
			tl.total++
			switch rec.Status {
			case domain.StatusAbsent:
				tl.absent++
			case domain.StatusPresent, domain.StatusLate:
				tl.present++
			}
		}
	}
	alerts := make([]*domain.LowAttendanceAlert, 0)
	for _, key := range order {
		tl := tallies[key]
		pct := float64(tl.present) / float64(tl.total) * 100
		if pct >= threshold || !scope.CanSeeSection(key.classID, key.sectionID) {
			continue
		}
		alert := &domain.LowAttendanceAlert{
			StudentID: key.studentID, ClassID: key.classID, SectionID: key.sectionID,
			AttendancePercentage: math.Round(pct*100) / 100, AbsentDays: tl.absent, TotalDays: tl.total, AlertLevel: "WARNING",
		}
		if alert.AttendancePercentage < 75.0 {
			alert.AlertLevel = "CRITICAL"
		}
		alerts = append(alerts, alert)
	}
	sort.SliceStable(alerts, func(i, j int) bool {
		return alerts[i].AttendancePercentage < alerts[j].AttendancePercentage
	})
	return alerts
}

// The teacher's low-attendance alerts computed in SQL equal the old Go count over the same records,
// in the same order, and never include a class the teacher holds no grant in or another school.
func TestScopedLowAttendanceMatchesGoCountAndStaysInScope(t *testing.T) {
	pool, repo := newAttendanceRepo(t)
	seedMixedAttendance(t, pool)
	ctx := context.Background()

	subjectM1 := domain.ScopeGrant{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: domain.GrantSourceMapping}
	headC1S2 := domain.ScopeGrant{ClassID: "c1", SectionID: "s2", Source: domain.GrantSourceHeadTeacher}
	wholeClassM2 := domain.ScopeGrant{ClassID: "c2", SubjectID: "m2", Source: domain.GrantSourceTimetable}
	tests := []struct {
		name      string
		grants    []domain.ScopeGrant
		classID   string
		sectionID string
		threshold float64
	}{
		{name: "subject teacher of one section", grants: []domain.ScopeGrant{subjectM1}, threshold: 90},
		{name: "head teacher of one section", grants: []domain.ScopeGrant{headC1S2}, threshold: 90},
		{name: "whole-class subject teacher", grants: []domain.ScopeGrant{wholeClassM2}, threshold: 90},
		{name: "several grants, classes in grant order", grants: []domain.ScopeGrant{wholeClassM2, headC1S2, subjectM1}, threshold: 100},
		{name: "narrowed to a class", grants: []domain.ScopeGrant{wholeClassM2, headC1S2, subjectM1}, classID: "c1", threshold: 100},
		{name: "narrowed to a section", grants: []domain.ScopeGrant{wholeClassM2, headC1S2, subjectM1}, classID: "c2", sectionID: "s2", threshold: 100},
		{name: "low threshold", grants: []domain.ScopeGrant{wholeClassM2, headC1S2, subjectM1}, threshold: 50},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scope := domain.NewTeacherScope("stf-1", tt.grants, nil)
			got, err := repo.GetLowAttendanceStudentsInScope(ctx, scopedAlertSchool, tt.classID, tt.sectionID, tt.threshold, scope.Grants())
			if err != nil {
				t.Fatalf("GetLowAttendanceStudentsInScope: %v", err)
			}
			want := goLowAttendanceAlerts(t, repo, scope, tt.classID, tt.sectionID, tt.threshold)
			if len(want) == 0 {
				t.Fatal("the seed gives no alert for this case; the comparison would prove nothing")
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("SQL alerts differ from the Go count:\n got %s\nwant %s", alertsString(got), alertsString(want))
			}
			for _, a := range got {
				if a.ClassID == "c3" || !scope.CanSeeSection(a.ClassID, a.SectionID) {
					t.Errorf("alert %+v is outside the teacher's grants", *a)
				}
			}
		})
	}

	t.Run("no grant reads nothing", func(t *testing.T) {
		got, err := repo.GetLowAttendanceStudentsInScope(ctx, scopedAlertSchool, "", "", 100, nil)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("GetLowAttendanceStudentsInScope(no grants) = (%v, %v), want an empty list", got, err)
		}
	})

	t.Run("another school's records never count", func(t *testing.T) {
		// School B's records are all ABSENT: counted into school A they would change every total.
		grants := []domain.ScopeGrant{headC1S2}
		got, err := repo.GetLowAttendanceStudentsInScope(ctx, scopedAlertSchool, "", "", 101, grants)
		if err != nil {
			t.Fatal(err)
		}
		var total int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM attendance_records WHERE school_id = $1 AND class_id = 'c1' AND section_id = 's2'`, scopedAlertSchool).Scan(&total); err != nil {
			t.Fatal(err)
		}
		sum := 0
		for _, a := range got {
			sum += a.TotalDays
		}
		if sum != total {
			t.Errorf("head teacher's alerts count %d records, want %d (school A's c1/s2 only)", sum, total)
		}
		other, err := repo.GetLowAttendanceStudentsInScope(ctx, otherAlertSchool, "", "", 101, grants)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range other {
			if a.AttendancePercentage != 0 {
				t.Errorf("school B alert %+v counts a record of school A", *a)
			}
		}
	})
}

// ListAttendanceRecords filters on the date as a date: one day returns that day's records only,
// no date returns every day, and a value that is not a date matches nothing instead of failing.
func TestListAttendanceRecordsFiltersByDate(t *testing.T) {
	pool, repo := newAttendanceRepo(t)
	seedMixedAttendance(t, pool)
	ctx := context.Background()

	day, err := repo.ListAttendanceRecords(ctx, scopedAlertSchool, "c1", "s1", "2026-09-03", "")
	if err != nil {
		t.Fatal(err)
	}
	var want int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM attendance_records WHERE school_id = $1 AND class_id = 'c1' AND section_id = 's1' AND date = '2026-09-03'`, scopedAlertSchool).Scan(&want); err != nil {
		t.Fatal(err)
	}
	if want == 0 || len(day) != want {
		t.Fatalf("one day: got %d records, want %d", len(day), want)
	}
	for _, rec := range day {
		if rec.Date != "2026-09-03" || rec.SchoolID != scopedAlertSchool {
			t.Errorf("record %s of %s/%s is outside the filter", rec.ID, rec.SchoolID, rec.Date)
		}
	}

	all, err := repo.ListAttendanceRecords(ctx, scopedAlertSchool, "c1", "s1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) <= len(day) {
		t.Errorf("no date: got %d records, want more than one day's %d", len(all), len(day))
	}

	bad, err := repo.ListAttendanceRecords(ctx, scopedAlertSchool, "c1", "s1", "03/09/2026", "")
	if err != nil || len(bad) != 0 {
		t.Errorf("a value that is not a date = (%d records, %v), want none and no error", len(bad), err)
	}
}

func alertsString(alerts []*domain.LowAttendanceAlert) string {
	out := ""
	for _, a := range alerts {
		out += fmt.Sprintf("\n  %s %s/%s %.2f%% %d/%d %s", a.StudentID, a.ClassID, a.SectionID, a.AttendancePercentage, a.AbsentDays, a.TotalDays, a.AlertLevel)
	}
	return out
}
