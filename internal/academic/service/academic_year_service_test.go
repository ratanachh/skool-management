package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestAcademicService_AcademicYearFlow(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Academic Year
	start := time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	yearDTO := service.CreateAcademicYearDTO{
		Name:      "2025-2026 Academic Year",
		StartDate: start,
		EndDate:   end,
		IsCurrent: true,
	}

	year, err := svc.CreateAcademicYear(ctx, schoolID, "actor-1", yearDTO)
	if err != nil {
		t.Fatalf("CreateAcademicYear() failed: %v", err)
	}

	if year.Name != "2025-2026 Academic Year" {
		t.Errorf("Expected year name '2025-2026 Academic Year', got '%s'", year.Name)
	}

	// 2. Active Year check
	activeYear, err := svc.GetActiveAcademicYear(ctx, schoolID)
	if err != nil || activeYear.ID != year.ID {
		t.Fatalf("Expected active year %s, got %v (err: %v)", year.ID, activeYear, err)
	}

	// 3. Unhappy flow: End date before start date
	invalidYearDTO := service.CreateAcademicYearDTO{
		Name:      "Invalid Year",
		StartDate: end,
		EndDate:   start, // Reversed
	}
	_, err = svc.CreateAcademicYear(ctx, schoolID, "actor-1", invalidYearDTO)
	if !errors.Is(err, domain.ErrInvalidDateRange) {
		t.Errorf("Expected ErrInvalidDateRange, got %v", err)
	}
}

// Every calendar writer takes the school's calendar lock, and only that key.
func TestCalendarWritersTakeTheCalendarLock(t *testing.T) {
	t.Parallel()
	day := func(s string) time.Time {
		d, _ := time.Parse("2006-01-02", s)
		return d
	}
	tests := []struct {
		name  string
		write func(ctx context.Context, svc *service.AcademicService, yearID string) error
	}{
		{"create year", func(ctx context.Context, svc *service.AcademicService, _ string) error {
			_, err := svc.CreateAcademicYear(ctx, "s", "actor-1", service.CreateAcademicYearDTO{Name: "New", StartDate: day("2030-01-01"), EndDate: day("2030-12-31")})
			return err
		}},
		{"create term", func(ctx context.Context, svc *service.AcademicService, yearID string) error {
			_, err := svc.CreateAcademicTerm(ctx, "s", "actor-1", service.CreateTermDTO{AcademicYearID: yearID, Name: "T", StartDate: day("2026-09-01"), EndDate: day("2026-12-31")})
			return err
		}},
		{"set-active", func(ctx context.Context, svc *service.AcademicService, yearID string) error {
			return svc.SetActiveAcademicYear(ctx, "s", "actor-1", yearID)
		}},
		{"demo seed", func(ctx context.Context, svc *service.AcademicService, _ string) error {
			return svc.SyncInitialAcademicStructures(ctx, "seed")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			repo.years["y"] = &domain.AcademicYear{ID: "y", SchoolID: "s", Name: "Y", StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}
			if err := tt.write(context.Background(), newAcademicServiceForTest(repo), "y"); err != nil {
				t.Fatal(err)
			}
			if len(repo.lockedKeys) != 1 || repo.lockedKeys[0] != domain.CalendarKey {
				t.Errorf("locked %v, want [%s]", repo.lockedKeys, domain.CalendarKey)
			}
		})
	}
}

// Creating a current year or term clears the one before it, in the same scope only: a school has one
// current year, and each year one current term.
func TestCreateCurrent_ClearsThePreviousCurrentInItsScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	day := func(s string) time.Time {
		d, _ := time.Parse("2006-01-02", s)
		return d
	}
	repo := newMockAcademicRepository()
	repo.years["old"] = &domain.AcademicYear{ID: "old", SchoolID: "s", Name: "Old", StartDate: day("2025-09-01"), EndDate: day("2026-08-31"), IsCurrent: true}
	repo.years["other"] = &domain.AcademicYear{ID: "other", SchoolID: "other", Name: "Other", StartDate: day("2025-09-01"), EndDate: day("2026-08-31"), IsCurrent: true}
	repo.terms["old-t"] = &domain.AcademicTerm{ID: "old-t", SchoolID: "s", AcademicYearID: "old", Name: "T", StartDate: day("2025-09-01"), EndDate: day("2025-12-31"), IsCurrent: true}
	svc := newAcademicServiceForTest(repo)

	year, err := svc.CreateAcademicYear(ctx, "s", "actor-1", service.CreateAcademicYearDTO{Name: "New", StartDate: day("2026-09-01"), EndDate: day("2027-08-31"), IsCurrent: true})
	if err != nil {
		t.Fatal(err)
	}
	first, err := svc.CreateAcademicTerm(ctx, "s", "actor-1", service.CreateTermDTO{AcademicYearID: year.ID, Name: "T1", StartDate: day("2026-09-01"), EndDate: day("2026-12-31"), IsCurrent: true})
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateAcademicTerm(ctx, "s", "actor-1", service.CreateTermDTO{AcademicYearID: year.ID, Name: "T2", StartDate: day("2027-01-01"), EndDate: day("2027-04-30"), IsCurrent: true})
	if err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]bool{"old": false, year.ID: true, "other": true} {
		if got := repo.years[id].IsCurrent; got != want {
			t.Errorf("year %s current = %v, want %v", id, got, want)
		}
	}
	for id, want := range map[string]bool{"old-t": true, first.ID: false, second.ID: true} {
		if got := repo.terms[id].IsCurrent; got != want {
			t.Errorf("term %s current = %v, want %v", id, got, want)
		}
	}
}

// Set-active of an unknown or another school's year is not found and leaves every current year as it was.
func TestSetActiveAcademicYear_UnknownOrForeignIDChangesNothing(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"missing", "other-year"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			repo.years["mine"] = &domain.AcademicYear{ID: "mine", SchoolID: "s", IsCurrent: true}
			repo.years["other-year"] = &domain.AcademicYear{ID: "other-year", SchoolID: "other", IsCurrent: true}
			err := newAcademicServiceForTest(repo).SetActiveAcademicYear(context.Background(), "s", "actor-1", id)
			if !errors.Is(err, domain.ErrAcademicYearNotFound) {
				t.Errorf("err = %v, want not found", err)
			}
			if !repo.years["mine"].IsCurrent || !repo.years["other-year"].IsCurrent {
				t.Error("a current year was cleared")
			}
		})
	}
}

// newYearRulesService is a service over a mock school "s" that has the year 2026-2027 (Sep to Aug)
// and another school with a year on the same dates. It returns the outbox so a test can see events.
func newYearRulesService(t *testing.T) (*service.AcademicService, *mockAcademicRepository, *mockOutboxAppender) {
	t.Helper()
	repo := newMockAcademicRepository()
	for _, y := range []*domain.AcademicYear{
		{ID: "y1", SchoolID: "s", Name: "2026-2027", StartDate: ymd("2026-09-01"), EndDate: ymd("2027-08-31")},
		{ID: "other", SchoolID: "other", Name: "2027-2028", StartDate: ymd("2027-09-01"), EndDate: ymd("2028-08-31")},
	} {
		repo.years[y.ID] = y
	}
	events := &mockOutboxAppender{}
	return service.NewAcademicService(repo, &mockTxRunner{repo: repo}, events, service.WithStaffDirectory(&mockStaffDirectory{})), repo, events
}

func ymd(s string) time.Time {
	d, _ := time.Parse(time.DateOnly, s)
	return d
}

func ymdPtr(s string) *time.Time {
	d := ymd(s)
	return &d
}

// A year sent with its terms is saved with them, the terms in start date order in the answer, one
// creation event each; a year that only touches another's neighbouring day, or overlaps only another
// school's year, is accepted.
func TestCreateAcademicYear_WithTermsSavesTheYearAndItsTerms(t *testing.T) {
	t.Parallel()
	svc, repo, events := newYearRulesService(t)
	year, err := svc.CreateAcademicYear(context.Background(), "s", "actor-1", service.CreateAcademicYearDTO{
		Name: " 2027-2028 ", StartDate: ymd("2027-09-01"), EndDate: ymd("2028-08-31"), IsCurrent: true,
		Terms: []service.CreateYearTermDTO{
			{Name: "Term 2", StartDate: ymd("2028-02-01"), EndDate: ymd("2028-06-30")},
			{Name: " Term 1 ", StartDate: ymd("2027-09-01"), EndDate: ymd("2028-01-31"), ExamStartDate: ymdPtr("2028-01-10"), ExamEndDate: ymdPtr("2028-01-20"), IsCurrent: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if year.Name != "2027-2028" || len(year.Terms) != 2 || year.Terms[0].Name != "Term 1" || year.Terms[1].Name != "Term 2" {
		t.Fatalf("answer = %+v, want the year with Term 1 then Term 2", year)
	}
	current := 0
	for _, term := range year.Terms {
		stored := repo.terms[term.ID]
		if stored == nil || stored.AcademicYearID != year.ID || stored.SchoolID != "s" {
			t.Errorf("term %s stored as %+v, want it in the new year of school s", term.Name, stored)
		}
		if term.IsCurrent {
			current++
		}
	}
	if current != 1 || !year.Terms[0].IsCurrent || year.Terms[0].ExamStartDate == nil {
		t.Errorf("terms = %+v, want only Term 1 current, with its exam dates", year.Terms)
	}
	if !repo.years[year.ID].IsCurrent {
		t.Error("the year is not current")
	}
	var types []string
	for _, evt := range events.events() {
		types = append(types, evt.Type)
	}
	if len(types) != 3 || types[0] != domain.EventAcademicYearCreated || types[1] != domain.EventAcademicTermCreated || types[2] != domain.EventAcademicTermCreated {
		t.Errorf("events = %v, want the year's then one per term", types)
	}
}

// Each refusal of a year create has its own message, follows the check order and writes and emits
// nothing.
func TestCreateAcademicYear_RefusalsWriteNothing(t *testing.T) {
	t.Parallel()
	term := func(name string, start string, end string) service.CreateYearTermDTO {
		return service.CreateYearTermDTO{Name: name, StartDate: ymd(start), EndDate: ymd(end)}
	}
	free := service.CreateAcademicYearDTO{Name: "2028-2029", StartDate: ymd("2028-09-01"), EndDate: ymd("2029-08-31")}
	with := func(edit func(dto *service.CreateAcademicYearDTO)) service.CreateAcademicYearDTO {
		dto := free
		edit(&dto)
		return dto
	}
	many := make([]service.CreateYearTermDTO, domain.MaxTermsPerYear+1)
	for i := range many {
		many[i] = term("T", "2028-09-01", "2028-09-02")
	}
	tests := []struct {
		name string
		dto  service.CreateAcademicYearDTO
		want error
	}{
		{"year overlaps another of the school", with(func(d *service.CreateAcademicYearDTO) { d.StartDate = ymd("2027-08-31") }), domain.ErrYearOverlap},
		{"year inside another of the school", with(func(d *service.CreateAcademicYearDTO) {
			d.StartDate, d.EndDate = ymd("2026-10-01"), ymd("2026-12-31")
		}), domain.ErrYearOverlap},
		{"name used, other case and spacing", with(func(d *service.CreateAcademicYearDTO) { d.Name = " 2026-2027 " }), domain.ErrDuplicateAcademicYear},
		{"name used and dates overlap: the name answers", with(func(d *service.CreateAcademicYearDTO) {
			d.Name, d.StartDate = "2026-2027", ymd("2027-01-01")
		}), domain.ErrDuplicateAcademicYear},
		{"too many terms", with(func(d *service.CreateAcademicYearDTO) { d.Terms = many }), domain.ErrTooManyTerms},
		{"two current terms", with(func(d *service.CreateAcademicYearDTO) {
			a, b := term("A", "2028-09-01", "2028-12-31"), term("B", "2029-01-01", "2029-06-30")
			a.IsCurrent, b.IsCurrent = true, true
			d.Terms = []service.CreateYearTermDTO{a, b}
		}), domain.ErrOneCurrentTerm},
		{"term outside the year", with(func(d *service.CreateAcademicYearDTO) {
			d.Terms = []service.CreateYearTermDTO{term("A", "2028-08-31", "2028-12-31")}
		}), domain.ErrTermOutsideYear},
		{"term end before start", with(func(d *service.CreateAcademicYearDTO) {
			d.Terms = []service.CreateYearTermDTO{term("A", "2028-12-31", "2028-09-01")}
		}), domain.ErrInvalidDateRange},
		{"exam dates outside the term", with(func(d *service.CreateAcademicYearDTO) {
			a := term("A", "2028-09-01", "2028-12-31")
			a.ExamStartDate, a.ExamEndDate = ymdPtr("2029-01-02"), ymdPtr("2029-01-05")
			d.Terms = []service.CreateYearTermDTO{a}
		}), domain.ErrExamOutsideTerm},
		{"terms overlap each other", with(func(d *service.CreateAcademicYearDTO) {
			d.Terms = []service.CreateYearTermDTO{term("A", "2028-09-01", "2028-12-31"), term("B", "2028-12-31", "2029-03-01")}
		}), domain.ErrTermOverlap},
		{"year overlap answers before terms overlapping each other", with(func(d *service.CreateAcademicYearDTO) {
			d.StartDate = ymd("2027-08-01")
			d.Terms = []service.CreateYearTermDTO{term("A", "2028-09-01", "2028-12-31"), term("B", "2028-12-31", "2029-03-01")}
		}), domain.ErrYearOverlap},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc, repo, events := newYearRulesService(t)
			if _, err := svc.CreateAcademicYear(context.Background(), "s", "actor-1", tt.dto); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if len(repo.years) != 2 || len(repo.terms) != 0 || len(events.events()) != 0 {
				t.Errorf("wrote %d years, %d terms, %d events; want nothing", len(repo.years)-2, len(repo.terms), len(events.events()))
			}
		})
	}
}

// Overlap is judged only against the school's own years.
func TestCreateAcademicYear_OverlapIgnoresOtherSchools(t *testing.T) {
	t.Parallel()
	svc, _, _ := newYearRulesService(t)
	if _, err := svc.CreateAcademicYear(context.Background(), "s", "actor-1", service.CreateAcademicYearDTO{
		Name: "2027-2028", StartDate: ymd("2027-09-01"), EndDate: ymd("2028-08-31"),
	}); err != nil {
		t.Fatalf("a year on another school's dates and name = %v, want it saved", err)
	}
}

// A year or term edit publishes an update event only for a row whose stored values change: a resent
// A term edit, alone or listed with its year, that moves the term's own exam window from inside to
// outside the term is refused with ErrExamOutsideTerm and writes nothing; a window already outside, a
// window still inside and a name-only edit pass.
func TestTermEdits_KeepTheTermsOwnExamWindow(t *testing.T) {
	t.Parallel()
	termEdit := func(svc *service.AcademicService, end string) error {
		_, err := svc.UpdateAcademicTerm(context.Background(), "s", "actor-1", "t1", service.UpdateTermDTO{Name: "Term 1", StartDate: ymd("2026-09-01"), EndDate: ymd(end)})
		return err
	}
	yearEdit := func(svc *service.AcademicService, end string) error {
		_, err := svc.UpdateAcademicYear(context.Background(), "s", "actor-1", "y1", service.UpdateAcademicYearDTO{Name: "2026-2027", StartDate: ymd("2026-09-01"), EndDate: ymd("2027-08-31"),
			Terms: []service.UpdateYearTermDTO{{ID: "t1", Name: "Term 1", StartDate: ymd("2026-09-01"), EndDate: ymd(end)}}})
		return err
	}
	tests := []struct {
		name               string
		examStart, examEnd string
		newEnd             string
		wantErr            error
	}{
		{"window moved outside", "2027-01-10", "2027-01-20", "2027-01-15", domain.ErrExamOutsideTerm},
		{"window still inside, on the new last day", "2027-01-10", "2027-01-20", "2027-01-20", nil},
		{"window already outside", "2027-03-01", "2027-03-10", "2027-01-15", nil},
		{"dates unchanged", "2027-01-10", "2027-01-20", "2027-01-31", nil},
	}
	for _, edit := range []struct {
		name string
		run  func(svc *service.AcademicService, end string) error
	}{{"term edit", termEdit}, {"year edit with terms", yearEdit}} {
		for _, tt := range tests {
			t.Run(edit.name+": "+tt.name, func(t *testing.T) {
				t.Parallel()
				svc, repo, events := newYearRulesService(t)
				repo.terms["t1"] = &domain.AcademicTerm{ID: "t1", SchoolID: "s", AcademicYearID: "y1", Name: "Term 1", StartDate: ymd("2026-09-01"), EndDate: ymd("2027-01-31"),
					ExamStartDate: ymdPtr(tt.examStart), ExamEndDate: ymdPtr(tt.examEnd)}
				err := edit.run(svc, tt.newEnd)
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("edit = %v, want %v", err, tt.wantErr)
				}
				wantEnd := ymd(tt.newEnd)
				if tt.wantErr != nil {
					wantEnd = ymd("2027-01-31")
					if len(events.appended) != 0 {
						t.Errorf("a refused edit stored %d events", len(events.appended))
					}
				}
				if got := repo.terms["t1"]; !got.EndDate.Equal(wantEnd) || !got.ExamEndDate.Equal(ymd(tt.examEnd)) {
					t.Errorf("term t1 ends %v with exam end %v, want %v and the exam dates kept", got.EndDate, got.ExamEndDate, wantEnd)
				}
			})
		}
	}
}

// year, or a term listed as stored, gets none, and a change of case in a name is a change.
func TestCalendarEdits_PublishOnlyForChangedRows(t *testing.T) {
	t.Parallel()
	seed := func(t *testing.T) (*service.AcademicService, *mockAcademicRepository, *mockOutboxAppender) {
		t.Helper()
		svc, repo, events := newYearRulesService(t)
		repo.terms["t1"] = &domain.AcademicTerm{ID: "t1", SchoolID: "s", AcademicYearID: "y1", Name: "Term 1", StartDate: ymd("2026-09-01"), EndDate: ymd("2027-01-31")}
		repo.terms["t2"] = &domain.AcademicTerm{ID: "t2", SchoolID: "s", AcademicYearID: "y1", Name: "Term 2", StartDate: ymd("2027-02-01"), EndDate: ymd("2027-06-30")}
		return svc, repo, events
	}
	stored := func(id string) service.UpdateYearTermDTO {
		if id == "t1" {
			return service.UpdateYearTermDTO{ID: "t1", Name: "Term 1", StartDate: ymd("2026-09-01"), EndDate: ymd("2027-01-31")}
		}
		return service.UpdateYearTermDTO{ID: "t2", Name: "Term 2", StartDate: ymd("2027-02-01"), EndDate: ymd("2027-06-30")}
	}
	yearEdit := func(name string, end string, terms ...service.UpdateYearTermDTO) service.UpdateAcademicYearDTO {
		return service.UpdateAcademicYearDTO{Name: name, StartDate: ymd("2026-09-01"), EndDate: ymd(end), Terms: terms}
	}
	renamedT2 := stored("t2")
	renamedT2.Name = "Spring"
	tests := []struct {
		name string
		edit func(svc *service.AcademicService) error
		want []string
	}{
		{"year resent as stored", func(svc *service.AcademicService) error {
			_, err := svc.UpdateAcademicYear(context.Background(), "s", "actor-1", "y1", yearEdit("2026-2027", "2027-08-31"))
			return err
		}, nil},
		{"year and its terms resent as stored", func(svc *service.AcademicService) error {
			_, err := svc.UpdateAcademicYear(context.Background(), "s", "actor-1", "y1", yearEdit("2026-2027", "2027-08-31", stored("t1"), stored("t2")))
			return err
		}, nil},
		{"year as stored, one listed term renamed", func(svc *service.AcademicService) error {
			_, err := svc.UpdateAcademicYear(context.Background(), "s", "actor-1", "y1", yearEdit("2026-2027", "2027-08-31", stored("t1"), renamedT2))
			return err
		}, []string{domain.EventAcademicTermUpdated + " t2"}},
		{"year end moved, listed terms as stored", func(svc *service.AcademicService) error {
			_, err := svc.UpdateAcademicYear(context.Background(), "s", "actor-1", "y1", yearEdit("2026-2027", "2027-07-31", stored("t1"), stored("t2")))
			return err
		}, []string{domain.EventAcademicYearUpdated + " y1"}},
		{"year name changes case only", func(svc *service.AcademicService) error {
			_, err := svc.UpdateAcademicYear(context.Background(), "s", "actor-1", "y1", yearEdit("2026-2027 a", "2027-08-31"))
			if err != nil {
				return err
			}
			_, err = svc.UpdateAcademicYear(context.Background(), "s", "actor-1", "y1", yearEdit("2026-2027 A", "2027-08-31"))
			return err
		}, []string{domain.EventAcademicYearUpdated + " y1", domain.EventAcademicYearUpdated + " y1"}},
		{"term resent as stored", func(svc *service.AcademicService) error {
			_, err := svc.UpdateAcademicTerm(context.Background(), "s", "actor-1", "t2", service.UpdateTermDTO{Name: "Term 2", StartDate: ymd("2027-02-01"), EndDate: ymd("2027-06-30")})
			return err
		}, nil},
		{"term renamed", func(svc *service.AcademicService) error {
			_, err := svc.UpdateAcademicTerm(context.Background(), "s", "actor-1", "t2", service.UpdateTermDTO{Name: "Spring", StartDate: ymd("2027-02-01"), EndDate: ymd("2027-06-30")})
			return err
		}, []string{domain.EventAcademicTermUpdated + " t2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc, repo, events := seed(t)
			if err := tt.edit(svc); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, evt := range events.events() {
				var payload struct {
					YearID string `json:"academic_year_id"`
					TermID string `json:"academic_term_id"`
				}
				if err := json.Unmarshal(evt.Payload, &payload); err != nil {
					t.Fatal(err)
				}
				id := payload.YearID
				if payload.TermID != "" {
					id = payload.TermID
				}
				got = append(got, evt.Type+" "+id)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("events = %v, want %v", got, tt.want)
			}
			if repo.terms["t1"].Name != "Term 1" {
				t.Errorf("t1 = %+v, want it unchanged", repo.terms["t1"])
			}
		})
	}
}
