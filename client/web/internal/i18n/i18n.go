package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"log"
)

//go:embed locales/*.json
var localeFS embed.FS

var translations map[string]map[string]string

func init() {
	translations = make(map[string]map[string]string)
	
	// Pre-load available locales
	loadLocale("en")
	loadLocale("km")
}

func loadLocale(lang string) {
	path := fmt.Sprintf("locales/%s.json", lang)
	b, err := localeFS.ReadFile(path)
	if err != nil {
		log.Printf("Warning: failed to load %s locale: %v", lang, err)
		return
	}

	var dict map[string]string
	if err := json.Unmarshal(b, &dict); err != nil {
		log.Printf("Warning: failed to parse %s locale: %v", lang, err)
		return
	}
	
	translations[lang] = dict
}

// T translates a key into the given language.
// Falls back to English, then to the raw key if not found.
func T(lang, key string) string {
	if dict, ok := translations[lang]; ok {
		if val, exists := dict[key]; exists {
			return val
		}
	}
	
	// Fallback to English
	if dict, ok := translations["en"]; ok {
		if val, exists := dict[key]; exists {
			return val
		}
	}
	
	return key
}
