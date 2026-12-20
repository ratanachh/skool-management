package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxAppNameUnits      = 45
	maxAppShortNameUnits = 12
	khmerCoeng           = '\u17D2'
	zeroWidthSpace       = '\u200B'
)

// FormatAppName returns the manifest name (max 45 grapheme units) and short_name (max 12 units)
// for a school name, never splitting combining marks or Khmer coeng subscript clusters.
func FormatAppName(raw string) (string, string) {
	cleaned := normalizeAppName(raw)
	if cleaned == "" {
		return "", ""
	}
	units := splitAppNameUnits(cleaned)
	name := joinUnits(units, maxAppNameUnits)

	if len(units) <= maxAppShortNameUnits {
		return name, name
	}

	// Find the longest run of leading whole words (split by ' ' or U+200B) fitting in 12 units.
	lastWordEnd := 0
	firstWordEnd := 0
	for i, u := range units {
		if u == " " || u == string(zeroWidthSpace) {
			if firstWordEnd == 0 {
				firstWordEnd = i
			}
			if i <= maxAppShortNameUnits {
				lastWordEnd = i
			}
		}
	}
	if lastWordEnd > 0 {
		return name, strings.TrimRight(joinUnits(units, lastWordEnd), " \u200B")
	}
	return name, joinUnits(units, maxAppShortNameUnits)
}

func normalizeAppName(raw string) string {
	var b strings.Builder
	inSpace := false
	wroteAny := false
	for _, r := range raw {
		if !utf8.ValidRune(r) || r == utf8.RuneError {
			continue
		}
		if unicode.IsSpace(r) {
			if wroteAny {
				inSpace = true
			}
			continue
		}
		if r == zeroWidthSpace {
			if wroteAny && !inSpace {
				b.WriteRune(r)
			}
			continue
		}
		if inSpace {
			b.WriteByte(' ')
			inSpace = false
		}
		b.WriteRune(r)
		wroteAny = true
	}
	return strings.Trim(b.String(), " \u200B")
}

func splitAppNameUnits(s string) []string {
	runes := []rune(s)
	units := make([]string, 0, len(runes))
	for i := 0; i < len(runes); {
		var u strings.Builder
		u.WriteRune(runes[i])
		i++
		for i < len(runes) {
			r := runes[i]
			if r == khmerCoeng {
				u.WriteRune(r)
				i++
				if i < len(runes) {
					u.WriteRune(runes[i])
					i++
				}
				continue
			}
			if unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) {
				u.WriteRune(r)
				i++
				continue
			}
			break
		}
		units = append(units, u.String())
	}
	return units
}

func joinUnits(units []string, limit int) string {
	if limit > len(units) {
		limit = len(units)
	}
	return strings.Join(units[:limit], "")
}
