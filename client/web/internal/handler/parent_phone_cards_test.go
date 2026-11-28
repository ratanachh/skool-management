package handler_test

import (
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var (
	tagPattern   = regexp.MustCompile(`<[^>]*>`)
	spacePattern = regexp.MustCompile(`\s+`)
)

// visibleText is the text of a markup fragment with tags removed and whitespace collapsed.
func visibleText(fragment string) string {
	return strings.TrimSpace(spacePattern.ReplaceAllString(html.UnescapeString(tagPattern.ReplaceAllString(fragment, " ")), " "))
}

// itemsAfter splits markup into the fragments that start at each occurrence of marker, each cut at
// the next occurrence or at end.
func itemsAfter(markup string, marker string, end string) []string {
	parts := strings.Split(markup, marker)
	items := make([]string, 0, len(parts))
	for _, p := range parts[1:] {
		if stop := strings.Index(p, end); stop >= 0 {
			p = p[:stop]
		}
		items = append(items, p)
	}
	return items
}

// assertCardsMatchRows checks card i against table row i: every non-empty cell of the row is shown
// in the card with the same position, so the phone shows the same data in the same order.
func assertCardsMatchRows(t *testing.T, body string, cardMarker string, cardEnd string, rowMarker string) {
	t.Helper()
	cards := itemsAfter(body, cardMarker, cardEnd)
	rows := itemsAfter(body, rowMarker, "</tr>")
	if len(cards) == 0 || len(cards) != len(rows) {
		t.Fatalf("expected one card per table row, got %d cards and %d rows", len(cards), len(rows))
	}
	for i, row := range rows {
		card := visibleText(cards[i])
		for _, cell := range itemsAfter(row, "<td", "</td>") {
			text := visibleText("<td" + cell)
			// An empty cell shows a dash in the table; the card leaves the line out.
			if text == "" || text == "—" || text == "-" {
				continue
			}
			if !strings.Contains(card, text) {
				t.Errorf("card %d is missing %q from table row %d\ncard: %s", i+1, text, i+1, card)
			}
		}
	}
}

func TestParentAttendance_EachPhoneCardHoldsItsTableRowValues(t *testing.T) {
	for _, lang := range []string{"en", "km"} {
		t.Run(lang, func(t *testing.T) {
			app := parentApp(t, parentAttendanceGateway())
			status, body := getAs(t, app, "parent", "/parent/attendance", lang)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			if lang == "km" && !strings.Contains(body, `lang="km"`) {
				t.Fatalf("the page was not rendered in Khmer")
			}
			assertCardsMatchRows(t, body, `data-testid="attendance-card"`, `</li>`, `data-testid="attendance-row"`)
		})
	}
}

func TestParentProgress_EachPhoneResultCardHoldsItsTableRowValues(t *testing.T) {
	gw, _ := newProgressGateway(t)
	app := parentApp(t, gw)
	status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertCardsMatchRows(t, body, `data-testid="result-card"`, `</li>`, `data-testid="result-row"`)
}
