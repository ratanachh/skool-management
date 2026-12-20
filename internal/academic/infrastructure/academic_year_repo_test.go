package infrastructure_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Which duplicate current year survives the one-current migration is decided by updated_at, so
// only the writes that are a school's choice may stamp a year: create (its INSERT) and set-active.
// Terms are decided by created_at, and nothing may stamp them after their insert. This fails when
// any other statement in the service code or the migrations writes updated_at of a year or term.
func TestOnlyCreateAndSetActiveStampAYearOrTerm(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repository root not found at %s: %v", root, err)
	}
	update := regexp.MustCompile("(?is)\\bUPDATE\\s+academic_(?:years|terms)\\b[^;`]*")
	upsert := regexp.MustCompile("(?is)\\bINSERT\\s+INTO\\s+academic_(?:years|terms)\\b[^;`]*\\bDO\\s+UPDATE\\b[^;`]*")
	allowed := map[string]string{
		"internal/academic/infrastructure/academic_year_repo.go": "SET is_current = TRUE, updated_at = NOW() WHERE id = $1 AND school_id = $2",
	}

	var stampers []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "docs", "client", "bin", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, "_test.go") || !(strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".sql")) {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, re := range []*regexp.Regexp{update, upsert} {
			for _, statement := range re.FindAllString(string(raw), -1) {
				if !strings.Contains(strings.ToLower(statement), "updated_at") {
					continue
				}
				if want, ok := allowed[filepath.ToSlash(rel)]; ok && strings.Contains(statement, want) {
					continue
				}
				stampers = append(stampers, rel+": "+strings.Join(strings.Fields(statement), " "))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stampers {
		t.Errorf("stamps a year or term outside create and set-active: %s", s)
	}
}
