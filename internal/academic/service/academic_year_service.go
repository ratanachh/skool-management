package service

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// -------------------------------------------------------------
// Academic Years & Terms
// -------------------------------------------------------------

// MaxTermLookupIDs caps the ids one ListAcademicTermsByIDs call may ask for.
const MaxTermLookupIDs = 100

// ErrTooManyTermIDs is returned when a lookup asks for more than MaxTermLookupIDs ids.
var ErrTooManyTermIDs = apperr.New(fmt.Sprintf("at most %d term ids can be looked up per call", MaxTermLookupIDs))

// ListAcademicTermsByIDs returns the school's terms among ids, for other services that store only a
// term ID (assessment-service checks exam dates against them, via pkg/academicclient). Blank and
// repeated ids are dropped; with none left it returns an empty list without querying. Unknown ids and
// other schools' terms are left out.
func (s *AcademicService) ListAcademicTermsByIDs(ctx context.Context, schoolID string, ids []string) ([]*domain.AcademicTerm, error) {
	if len(ids) > MaxTermLookupIDs {
		return nil, ErrTooManyTermIDs
	}
	distinct := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(distinct, id) {
			distinct = append(distinct, id)
		}
	}
	if len(distinct) == 0 {
		return []*domain.AcademicTerm{}, nil
	}
	terms, err := s.repo.ListAcademicTermsByIDs(ctx, schoolID, distinct)
	if err != nil {
		return nil, fmt.Errorf("list terms by ids: %w", err)
	}
	return terms, nil
}

func (s *AcademicService) ListAcademicYears(ctx context.Context, schoolID string) ([]*domain.AcademicYear, error) {
	return s.repo.ListAcademicYears(ctx, schoolID)
}

func (s *AcademicService) GetAcademicYear(ctx context.Context, schoolID string, id string) (*domain.AcademicYear, error) {
	return s.repo.GetAcademicYear(ctx, schoolID, id)
}

func (s *AcademicService) GetActiveAcademicYear(ctx context.Context, schoolID string) (*domain.AcademicYear, error) {
	return s.repo.GetActiveAcademicYear(ctx, schoolID)
}

// CreateAcademicYear saves a year, and the terms sent with it, in one transaction under the calendar
// lock. Checks, in order: the year's name and dates, each term's name and dates, at most one current
// term, terms inside the year, the year name, year overlap, terms overlapping each other. The first
// failure answers and nothing is written.
func (s *AcademicService) CreateAcademicYear(ctx context.Context, schoolID string, actorID string, dto CreateAcademicYearDTO) (*domain.AcademicYear, error) {
	now := time.Now()
	year := &domain.AcademicYear{
		ID:        uuid.New().String(),
		SchoolID:  schoolID,
		Name:      strings.TrimSpace(dto.Name),
		StartDate: dto.StartDate,
		EndDate:   dto.EndDate,
		IsCurrent: dto.IsCurrent,
		CreatedAt: now,
		UpdatedAt: now,
	}

	if err := year.Validate(); err != nil {
		return nil, err
	}
	terms, err := newYearTerms(year, dto.Terms, now)
	if err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		if err := checkYearFree(ctx, txRepo, year); err != nil {
			return err
		}
		if err := checkTermsApart(terms); err != nil {
			return err
		}
		if err := insertAcademicYear(ctx, txRepo, year); err != nil {
			return err
		}
		for _, term := range termsByID(terms) {
			if err := insertAcademicTerm(ctx, txRepo, term); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, domain.EventAcademicYearCreated, schoolID, domain.AcademicYearChangedPayload{
			AcademicYearID: year.ID, SchoolID: schoolID, Name: year.Name, IsCurrent: dto.IsCurrent,
			ActorUserID: actorID,
		}); err != nil {
			return err
		}
		for _, term := range termsByID(terms) {
			if err := s.publish(ctx, tx, domain.EventAcademicTermCreated, schoolID, domain.AcademicTermCreatedPayload{
				AcademicTermID: term.ID, SchoolID: schoolID, AcademicYearID: year.ID, Name: term.Name,
				ActorUserID: actorID,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(terms) > 0 {
		year.Terms = terms
	}
	return year, nil
}

// newYearTerms builds and checks the terms sent with a new year, in start date order: their count,
// each term's name and dates, at most one current term, each inside the year. Overlap between them
// is checked later (checkTermsApart), after the year's own conflicts, to keep the check order.
func newYearTerms(year *domain.AcademicYear, dtos []CreateYearTermDTO, now time.Time) ([]*domain.AcademicTerm, error) {
	if len(dtos) > domain.MaxTermsPerYear {
		return nil, domain.ErrTooManyTerms
	}
	terms := make([]*domain.AcademicTerm, 0, len(dtos))
	current := 0
	for _, dto := range dtos {
		term := &domain.AcademicTerm{
			ID:             uuid.New().String(),
			SchoolID:       year.SchoolID,
			AcademicYearID: year.ID,
			Name:           strings.TrimSpace(dto.Name),
			StartDate:      dto.StartDate,
			EndDate:        dto.EndDate,
			ExamStartDate:  dto.ExamStartDate,
			ExamEndDate:    dto.ExamEndDate,
			IsCurrent:      dto.IsCurrent,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if err := term.Validate(); err != nil {
			return nil, err
		}
		if term.IsCurrent {
			current++
		}
		terms = append(terms, term)
	}
	if current > 1 {
		return nil, domain.ErrOneCurrentTerm
	}
	for _, term := range terms {
		if !term.FitsIn(year) {
			return nil, domain.ErrTermOutsideYear
		}
	}
	sort.SliceStable(terms, func(i, j int) bool { return terms[i].StartDate.Before(terms[j].StartDate) })
	return terms, nil
}

// checkYearFree refuses a new year whose name another year of the school has (trimmed,
// case-insensitive), then one that shares a day with another year of the school. Run it in the
// transaction, after lockCalendar, so it sees every year the previous calendar writer committed.
func checkYearFree(ctx context.Context, repo domain.AcademicRepository, year *domain.AcademicYear) error {
	return checkYearAgainstOthers(ctx, repo, year, true, true)
}

// checkYearAgainstOthers judges the year against the school's other years: the name rule when name
// is set, then the overlap rule when dates is set. A year is never judged against itself.
func checkYearAgainstOthers(ctx context.Context, repo domain.AcademicRepository, year *domain.AcademicYear, name bool, dates bool) error {
	if !name && !dates {
		return nil
	}
	years, err := repo.ListAcademicYears(ctx, year.SchoolID)
	if err != nil {
		return fmt.Errorf("list the school's years: %w", err)
	}
	for _, other := range years {
		if name && other.ID != year.ID && other.SameName(year) {
			return domain.ErrDuplicateAcademicYear
		}
	}
	for _, other := range years {
		if dates && other.ID != year.ID && other.Overlaps(year) {
			return domain.ErrYearOverlap
		}
	}
	return nil
}

// checkTermsApart refuses terms sent together that share a day.
func checkTermsApart(terms []*domain.AcademicTerm) error {
	for i, term := range terms {
		for _, other := range terms[i+1:] {
			if term.Overlaps(other) {
				return domain.ErrTermOverlap
			}
		}
	}
	return nil
}

// termsByID returns the terms in ascending ID order, the order calendar writers write rows in.
func termsByID(terms []*domain.AcademicTerm) []*domain.AcademicTerm {
	sorted := append([]*domain.AcademicTerm(nil), terms...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	return sorted
}

func (s *AcademicService) SetActiveAcademicYear(ctx context.Context, schoolID string, actorID string, yearID string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		if err := txRepo.SetActiveAcademicYear(ctx, schoolID, yearID); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventAcademicYearActivated, schoolID, domain.AcademicYearChangedPayload{
			AcademicYearID: yearID, SchoolID: schoolID, IsCurrent: true,
			ActorUserID: actorID,
		})
	})
}

func (s *AcademicService) ListAcademicTerms(ctx context.Context, schoolID string, academicYearID string) ([]*domain.AcademicTerm, error) {
	return s.repo.ListAcademicTerms(ctx, schoolID, academicYearID)
}

func (s *AcademicService) CreateAcademicTerm(ctx context.Context, schoolID string, actorID string, dto CreateTermDTO) (*domain.AcademicTerm, error) {
	term := &domain.AcademicTerm{
		ID:             uuid.New().String(),
		SchoolID:       schoolID,
		AcademicYearID: dto.AcademicYearID,
		Name:           strings.TrimSpace(dto.Name),
		StartDate:      dto.StartDate,
		EndDate:        dto.EndDate,
		ExamStartDate:  dto.ExamStartDate,
		ExamEndDate:    dto.ExamEndDate,
		IsCurrent:      dto.IsCurrent,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	if err := term.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		// The calendar lock comes before the year's parent lock, so that two terms created together
		// are each checked against the other and only the last one stays current.
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{AcademicYearID: term.AcademicYearID}); err != nil {
			return err
		}
		if err := checkTermFits(ctx, txRepo, term); err != nil {
			return err
		}
		if err := insertAcademicTerm(ctx, txRepo, term); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventAcademicTermCreated, schoolID, domain.AcademicTermCreatedPayload{
			AcademicTermID: term.ID, SchoolID: schoolID, AcademicYearID: term.AcademicYearID, Name: term.Name,
			ActorUserID: actorID,
		})
	})
	if err != nil {
		return nil, err
	}
	return term, nil
}

// checkTermFits refuses a term that lies outside its academic year or shares a day with another
// term of that year. Run it in the transaction, after lockCalendar.
func checkTermFits(ctx context.Context, repo domain.AcademicRepository, term *domain.AcademicTerm) error {
	year, err := repo.GetAcademicYear(ctx, term.SchoolID, term.AcademicYearID)
	if err != nil {
		return err
	}
	if !term.FitsIn(year) {
		return domain.ErrTermOutsideYear
	}
	terms, err := repo.ListAcademicTerms(ctx, term.SchoolID, term.AcademicYearID)
	if err != nil {
		return fmt.Errorf("list the year's terms: %w", err)
	}
	for _, other := range terms {
		if other.ID != term.ID && term.Overlaps(other) {
			return domain.ErrTermOverlap
		}
	}
	return nil
}

// lockCalendar takes the school's calendar lock (domain.CalendarKey). Every writer of years and terms
// calls it first in its transaction, before any other lock.
func lockCalendar(ctx context.Context, txRepo domain.AcademicRepository, schoolID string) error {
	if err := txRepo.LockSchoolKey(ctx, schoolID, domain.CalendarKey); err != nil {
		return fmt.Errorf("lock the school calendar: %w", err)
	}
	return nil
}

// insertAcademicYear clears the school's current year before inserting a current one, so the school
// never has two (the last write wins). Run it under lockCalendar, in the same transaction.
func insertAcademicYear(ctx context.Context, txRepo domain.AcademicRepository, year *domain.AcademicYear) error {
	if year.IsCurrent {
		if err := txRepo.ClearCurrentAcademicYear(ctx, year.SchoolID); err != nil {
			return err
		}
	}
	return txRepo.CreateAcademicYear(ctx, year)
}

// insertAcademicTerm clears the year's current term before inserting a current one, so a year never
// has two (the last write wins). The school's current term is the current term of its current year.
// Run it under lockCalendar, in the same transaction.
func insertAcademicTerm(ctx context.Context, txRepo domain.AcademicRepository, term *domain.AcademicTerm) error {
	if term.IsCurrent {
		if err := txRepo.ClearCurrentAcademicTerm(ctx, term.SchoolID, term.AcademicYearID); err != nil {
			return err
		}
	}
	return txRepo.CreateAcademicTerm(ctx, term)
}

// UpdateAcademicYear replaces a year's name and dates, and the name and dates of the terms of that
// year listed with it, in one transaction under the calendar lock, judged on the end state (a year and
// its terms may move together, and two terms may swap). A rule is judged only when the request changes
// one of its inputs, and only for the edited rows, so a row that already breaks a rule can be renamed
// and edited into a valid state. Check order after the body: the year (404), the listed term IDs,
// names and dates, edited terms inside the year, the year name, year overlap, edited terms keeping
// their own exam window (an exam date that lay within the term stays within it) and not overlapping
// another term, then year shrink (a term that was inside the year must stay inside). The first failure
// answers and nothing is written. No edit changes is_current, the school, a term's year or updated_at.
// Only the year and listed terms whose name or dates change are written and get an update event.
func (s *AcademicService) UpdateAcademicYear(ctx context.Context, schoolID string, actorID string, id string, dto UpdateAcademicYearDTO) (*domain.AcademicYear, error) {
	if dto.StartDate.IsZero() || dto.EndDate.IsZero() {
		return nil, domain.ErrDatesRequired
	}
	for _, t := range dto.Terms {
		if t.StartDate.IsZero() || t.EndDate.IsZero() {
			return nil, domain.ErrDatesRequired
		}
	}
	if len(dto.Terms) > domain.MaxTermsPerYear {
		return nil, domain.ErrTooManyTerms
	}

	var saved *domain.AcademicYear
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		old, err := txRepo.GetAcademicYear(ctx, schoolID, id)
		if err != nil {
			return err
		}
		stored, err := txRepo.ListAcademicTerms(ctx, schoolID, id)
		if err != nil {
			return fmt.Errorf("list the year's terms: %w", err)
		}
		year := *old
		year.Name = strings.TrimSpace(dto.Name)
		year.StartDate = domain.CalendarDate(dto.StartDate)
		year.EndDate = domain.CalendarDate(dto.EndDate)

		edited, err := listedTerms(stored, dto.Terms)
		if err != nil {
			return err
		}
		if err := checkYearEdit(ctx, txRepo, old, &year, stored, edited); err != nil {
			return err
		}

		// Only rows whose stored values change are written and get an update event: an unchanged year
		// or listed term is left as it is.
		yearChanged := !year.SameEdit(old)
		if yearChanged {
			if err := txRepo.UpdateAcademicYearDates(ctx, schoolID, id, year.Name, year.StartDate, year.EndDate); err != nil {
				return err
			}
		}
		ordered := changedTerms(stored, termsByID(edited))
		for _, term := range ordered {
			if err := txRepo.UpdateAcademicTermDates(ctx, schoolID, term.ID, term.Name, term.StartDate, term.EndDate); err != nil {
				return err
			}
		}
		if yearChanged {
			if err := s.publish(ctx, tx, domain.EventAcademicYearUpdated, schoolID, domain.AcademicYearUpdatedPayload{
				AcademicYearID: id, SchoolID: schoolID,
				ActorUserID: actorID,
			}); err != nil {
				return err
			}
		}
		for _, term := range ordered {
			if err := s.publish(ctx, tx, domain.EventAcademicTermUpdated, schoolID, domain.AcademicTermUpdatedPayload{
				AcademicTermID: term.ID, SchoolID: schoolID, AcademicYearID: id,
				ActorUserID: actorID,
			}); err != nil {
				return err
			}
		}

		written, err := txRepo.GetAcademicYear(ctx, schoolID, id)
		if err != nil {
			return err
		}
		answer := *written
		if len(dto.Terms) > 0 {
			if answer.Terms, err = txRepo.ListAcademicTerms(ctx, schoolID, id); err != nil {
				return fmt.Errorf("list the year's terms: %w", err)
			}
		}
		saved = &answer
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// listedTerms resolves the terms listed with a year edit against the year's stored terms and returns
// their edited copies, in the order listed. An empty or unknown ID, or a term of another year or
// school, is ErrAcademicTermNotFound; an ID listed twice is ErrTermListed.
func listedTerms(stored []*domain.AcademicTerm, dtos []UpdateYearTermDTO) ([]*domain.AcademicTerm, error) {
	byID := make(map[string]*domain.AcademicTerm, len(stored))
	for _, term := range stored {
		byID[term.ID] = term
	}
	seen := make(map[string]bool, len(dtos))
	edited := make([]*domain.AcademicTerm, 0, len(dtos))
	for _, dto := range dtos {
		id := strings.TrimSpace(dto.ID)
		old, ok := byID[id]
		if !ok {
			return nil, domain.ErrAcademicTermNotFound
		}
		if seen[id] {
			return nil, domain.ErrTermListed
		}
		seen[id] = true
		term := *old
		term.Name = strings.TrimSpace(dto.Name)
		term.StartDate = domain.CalendarDate(dto.StartDate)
		term.EndDate = domain.CalendarDate(dto.EndDate)
		edited = append(edited, &term)
	}
	return edited, nil
}

// changedTerms keeps, in order, the edited terms whose name or dates differ from the stored term.
func changedTerms(stored []*domain.AcademicTerm, edited []*domain.AcademicTerm) []*domain.AcademicTerm {
	byID := make(map[string]*domain.AcademicTerm, len(stored))
	for _, term := range stored {
		byID[term.ID] = term
	}
	changed := make([]*domain.AcademicTerm, 0, len(edited))
	for _, term := range edited {
		if old, ok := byID[term.ID]; !ok || !term.SameEdit(old) {
			changed = append(changed, term)
		}
	}
	return changed
}

// checkYearEdit judges a year edit on its end state, in the check order of UpdateAcademicYear, after
// the term IDs. old and stored are the year and its terms as saved; edited are the listed terms with
// their new values.
func checkYearEdit(
	ctx context.Context,
	repo domain.AcademicRepository,
	old *domain.AcademicYear,
	year *domain.AcademicYear,
	stored []*domain.AcademicTerm,
	edited []*domain.AcademicTerm,
) error {
	if err := year.Validate(); err != nil {
		return err
	}
	for _, term := range edited {
		if err := term.ValidateEdit(); err != nil {
			return err
		}
	}

	// The end state: every term of the year, the listed ones with their new values. A listed term
	// whose dates changed is "moved"; only moved terms are judged by the term rules.
	storedByID := make(map[string]*domain.AcademicTerm, len(stored))
	for _, term := range stored {
		storedByID[term.ID] = term
	}
	endState := make(map[string]*domain.AcademicTerm, len(stored))
	for _, term := range stored {
		endState[term.ID] = term
	}
	moved := make(map[string]bool, len(edited))
	for _, term := range edited {
		endState[term.ID] = term
		moved[term.ID] = !term.SameDates(storedByID[term.ID])
	}

	for _, term := range edited {
		if moved[term.ID] && !term.FitsIn(year) {
			return domain.ErrTermOutsideYear
		}
	}
	datesChanged := !old.SameDates(year)
	if err := checkYearAgainstOthers(ctx, repo, year, !old.SameName(year), datesChanged); err != nil {
		return err
	}
	for _, term := range edited {
		if !moved[term.ID] {
			continue
		}
		if err := term.KeepsExamWindow(storedByID[term.ID]); err != nil {
			return err
		}
		for _, other := range endState {
			if other.ID != term.ID && term.Overlaps(other) {
				return domain.ErrTermOverlap
			}
		}
	}
	if datesChanged {
		for _, term := range stored {
			if moved[term.ID] {
				continue
			}
			if term.FitsIn(old) && !term.FitsIn(year) {
				return domain.ErrYearExcludesTerms
			}
		}
	}
	return nil
}

// UpdateAcademicTerm replaces a term's name and dates in one transaction under the calendar lock. When
// the dates change, the term must lie inside its year and share no day with another term of the year;
// a name-only edit is not judged by those rules, and an exam date (exam_start_date, exam_end_date)
// that lay within the term must still lie within it (ErrExamOutsideTerm; one already outside does not
// block). The term's year, is_current, exam dates and updated_at are never changed. An edit that changes neither name nor dates writes nothing and publishes
// no event. An unknown or other school's ID is ErrAcademicTermNotFound.
func (s *AcademicService) UpdateAcademicTerm(ctx context.Context, schoolID string, actorID string, id string, dto UpdateTermDTO) (*domain.AcademicTerm, error) {
	if dto.StartDate.IsZero() || dto.EndDate.IsZero() {
		return nil, domain.ErrDatesRequired
	}
	var saved *domain.AcademicTerm
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		old, err := txRepo.GetAcademicTerm(ctx, schoolID, id)
		if err != nil {
			return err
		}
		term := *old
		term.Name = strings.TrimSpace(dto.Name)
		term.StartDate = domain.CalendarDate(dto.StartDate)
		term.EndDate = domain.CalendarDate(dto.EndDate)
		if err := term.ValidateEdit(); err != nil {
			return err
		}
		if !term.SameDates(old) {
			if err := checkTermFits(ctx, txRepo, &term); err != nil {
				return err
			}
			if err := term.KeepsExamWindow(old); err != nil {
				return err
			}
		}
		if term.SameEdit(old) {
			// Nothing stored changes: no write and no update event.
			saved = old
			return nil
		}
		if err := txRepo.UpdateAcademicTermDates(ctx, schoolID, id, term.Name, term.StartDate, term.EndDate); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, domain.EventAcademicTermUpdated, schoolID, domain.AcademicTermUpdatedPayload{
			AcademicTermID: id, SchoolID: schoolID, AcademicYearID: term.AcademicYearID,
			ActorUserID: actorID,
		}); err != nil {
			return err
		}
		saved, err = txRepo.GetAcademicTerm(ctx, schoolID, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}
