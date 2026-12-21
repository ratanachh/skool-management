package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Study Materials & Digital Content
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateStudyMaterial(ctx context.Context, material *domain.StudyMaterial) error {
	query := `
		INSERT INTO study_materials (
			id, school_id, teacher_id, class_id, section_id, subject_id,
			lesson_plan_id, title, description, material_type, file_url,
			file_size_bytes, mime_type, unit_chapter, topic, status,
			publish_at, download_count, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
	`
	var classID, sectionID, lessonPlanID *string
	if material.ClassID != "" {
		classID = &material.ClassID
	}
	if material.SectionID != "" {
		sectionID = &material.SectionID
	}
	if material.LessonPlanID != "" {
		lessonPlanID = &material.LessonPlanID
	}

	_, err := r.db.Exec(ctx, query,
		material.ID, material.SchoolID, material.TeacherID, classID, sectionID, material.SubjectID,
		lessonPlanID, material.Title, material.Description, string(material.MaterialType), material.FileURL,
		material.FileSizeBytes, material.MimeType, material.UnitChapter, material.Topic, string(material.Status),
		material.PublishAt, material.DownloadCount, material.CreatedAt, material.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert study material: %w", err)
	}
	return nil
}

// studyMaterialSelect reads a material with its class, section and subject names. Every query that
// uses it adds its own WHERE, which always holds sm.school_id.
const studyMaterialSelect = `
		SELECT
			sm.id, sm.school_id, sm.teacher_id, COALESCE(sm.class_id, ''),
			COALESCE(c.name, ''), COALESCE(sm.section_id, ''), COALESCE(sec.name, ''),
			sm.subject_id, sub.name, sub.name_km, COALESCE(sm.lesson_plan_id, ''),
			sm.title, COALESCE(sm.description, ''), sm.material_type, sm.file_url,
			sm.file_size_bytes, COALESCE(sm.mime_type, ''), COALESCE(sm.unit_chapter, ''),
			COALESCE(sm.topic, ''), sm.status, sm.publish_at, sm.download_count,
			sm.created_at, sm.updated_at
		FROM study_materials sm
		LEFT JOIN classes c ON sm.class_id = c.id
		LEFT JOIN sections sec ON sm.section_id = sec.id
		INNER JOIN subjects sub ON sm.subject_id = sub.id`

// visibleToLearnersSQL is domain.StudyMaterial.VisibleToLearners in SQL: published (and its publish
// time, if set, has come) or scheduled with a publish time that has come. Drafts never match.
const visibleToLearnersSQL = `
		  AND ((sm.status = 'PUBLISHED' AND (sm.publish_at IS NULL OR sm.publish_at <= NOW()))
		    OR (sm.status = 'SCHEDULED' AND sm.publish_at <= NOW()))`

// learnerClassSQL keeps the materials of a learner's classes, given as two parallel text arrays:
// $n the class IDs and $n+1 the section IDs (” for a student with no section). A material matches
// a class when its class (if any) and its section (if any) are that enrolment's; a material with
// neither class nor section is the whole school's. Empty arrays keep only the school's materials.
func learnerClassSQL(n int) string {
	return fmt.Sprintf(`
		  AND ((sm.class_id IS NULL AND sm.section_id IS NULL)
		    OR EXISTS (
		      SELECT 1 FROM unnest($%d::text[], $%d::text[]) AS lc(class_id, section_id)
		      WHERE (sm.class_id IS NULL OR sm.class_id = lc.class_id)
		        AND (sm.section_id IS NULL OR sm.section_id = lc.section_id)))`, n, n+1)
}

// learnerClassArrays splits classes into the two arrays learnerClassSQL reads. They are never nil,
// so the query receives empty arrays rather than NULL.
func learnerClassArrays(classes []domain.LearnerClass) ([]string, []string) {
	classIDs := make([]string, 0, len(classes))
	sectionIDs := make([]string, 0, len(classes))
	for _, c := range classes {
		classIDs = append(classIDs, c.ClassID)
		sectionIDs = append(sectionIDs, c.SectionID)
	}
	return classIDs, sectionIDs
}

func scanStudyMaterial(row pgx.Row) (*domain.StudyMaterial, error) {
	var sm domain.StudyMaterial
	var matTypeStr, statusStr string
	if err := row.Scan(
		&sm.ID, &sm.SchoolID, &sm.TeacherID, &sm.ClassID,
		&sm.ClassName, &sm.SectionID, &sm.SectionName,
		&sm.SubjectID, &sm.SubjectName, &sm.SubjectNameKm, &sm.LessonPlanID,
		&sm.Title, &sm.Description, &matTypeStr, &sm.FileURL,
		&sm.FileSizeBytes, &sm.MimeType, &sm.UnitChapter,
		&sm.Topic, &statusStr, &sm.PublishAt, &sm.DownloadCount,
		&sm.CreatedAt, &sm.UpdatedAt,
	); err != nil {
		return nil, err
	}
	sm.MaterialType = domain.MaterialType(matTypeStr)
	sm.Status = domain.MaterialStatus(statusStr)
	return &sm, nil
}

func (r *PostgresAcademicRepository) GetStudyMaterial(ctx context.Context, schoolID string, id string) (*domain.StudyMaterial, error) {
	query := studyMaterialSelect + `
		WHERE sm.id = $1 AND sm.school_id = $2`
	return r.getStudyMaterial(ctx, query, id, schoolID)
}

func (r *PostgresAcademicRepository) GetVisibleStudyMaterial(ctx context.Context, schoolID string, id string, classes []domain.LearnerClass) (*domain.StudyMaterial, error) {
	classIDs, sectionIDs := learnerClassArrays(classes)
	query := studyMaterialSelect + `
		WHERE sm.id = $1 AND sm.school_id = $2` + visibleToLearnersSQL + learnerClassSQL(3)
	return r.getStudyMaterial(ctx, query, id, schoolID, classIDs, sectionIDs)
}

func (r *PostgresAcademicRepository) getStudyMaterial(ctx context.Context, query string, args ...any) (*domain.StudyMaterial, error) {
	sm, err := scanStudyMaterial(r.db.QueryRow(ctx, query, args...))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrMaterialNotFound
		}
		return nil, fmt.Errorf("failed to get study material: %w", err)
	}
	return sm, nil
}

// studyMaterialFilterSQL is the WHERE clause of a material list: $1 school, then optional ($n = ”
// means any) $2 teacher, $3 class (materials with no class always match) and $4 subject.
const studyMaterialFilterSQL = `
		WHERE sm.school_id = $1
		  AND (sm.teacher_id = $2 OR $2 = '')
		  AND (sm.class_id = $3 OR $3 = '' OR sm.class_id IS NULL)
		  AND (sm.subject_id = $4 OR $4 = '')`

const studyMaterialOrderSQL = `
		ORDER BY sm.created_at DESC`

func (r *PostgresAcademicRepository) ListStudyMaterials(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*domain.StudyMaterial, error) {
	query := studyMaterialSelect + studyMaterialFilterSQL + `
		  AND (sm.status = $5 OR $5 = '')` + studyMaterialOrderSQL
	return r.listStudyMaterials(ctx, query, schoolID, teacherID, classID, subjectID, status)
}

func (r *PostgresAcademicRepository) ListVisibleStudyMaterials(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, classes []domain.LearnerClass) ([]*domain.StudyMaterial, error) {
	classIDs, sectionIDs := learnerClassArrays(classes)
	query := studyMaterialSelect + studyMaterialFilterSQL + visibleToLearnersSQL + learnerClassSQL(5) + studyMaterialOrderSQL
	return r.listStudyMaterials(ctx, query, schoolID, teacherID, classID, subjectID, classIDs, sectionIDs)
}

func (r *PostgresAcademicRepository) listStudyMaterials(ctx context.Context, query string, args ...any) ([]*domain.StudyMaterial, error) {
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query study materials: %w", err)
	}
	defer rows.Close()

	var list []*domain.StudyMaterial
	for rows.Next() {
		sm, err := scanStudyMaterial(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan study material: %w", err)
		}
		list = append(list, sm)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read study materials: %w", err)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateStudyMaterial(ctx context.Context, material *domain.StudyMaterial) error {
	query := `
		UPDATE study_materials
		SET title = $2, description = $3, material_type = $4, file_url = $5,
		    file_size_bytes = $6, mime_type = $7, unit_chapter = $8, topic = $9,
		    status = $10, publish_at = $11, updated_at = NOW()
		WHERE id = $1 AND school_id = $12
	`
	tag, err := r.db.Exec(ctx, query,
		material.ID, material.Title, material.Description, string(material.MaterialType), material.FileURL,
		material.FileSizeBytes, material.MimeType, material.UnitChapter, material.Topic,
		string(material.Status), material.PublishAt, material.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update study material: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMaterialNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) DeleteStudyMaterial(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM study_materials WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete study material: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMaterialNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) IncrementMaterialDownloadCount(ctx context.Context, schoolID string, id string) error {
	query := `
		UPDATE study_materials
		SET download_count = download_count + 1, updated_at = NOW()
		WHERE id = $1 AND school_id = $2
	`
	_, err := r.db.Exec(ctx, query, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to increment download count: %w", err)
	}
	return nil
}
