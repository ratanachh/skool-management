package i18n

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"path"
	"strings"
)

type langContextKeyType struct{}
type appShortNameContextKeyType struct{}
type cspNonceContextKeyType struct{}

var (
	langContextKey         = langContextKeyType{}
	appShortNameContextKey = appShortNameContextKeyType{}
	cspNonceContextKey     = cspNonceContextKeyType{}
)

// WithCSPNonce stores the per-request CSP nonce in ctx for inline script tags.
func WithCSPNonce(ctx context.Context, nonce string) context.Context {
	return context.WithValue(ctx, cspNonceContextKey, nonce)
}

// CSPNonceFromContext extracts the per-request CSP nonce from ctx, or "".
func CSPNonceFromContext(ctx context.Context) string {
	if ctx != nil {
		if val, ok := ctx.Value(cspNonceContextKey).(string); ok {
			return val
		}
	}
	return ""
}

// WithAppShortName stores the signed-in school's PWA short name in ctx for base layout meta tags.
func WithAppShortName(ctx context.Context, shortName string) context.Context {
	return context.WithValue(ctx, appShortNameContextKey, shortName)
}

// AppShortNameFromContext extracts the signed-in school's PWA short name from ctx, or "".
func AppShortNameFromContext(ctx context.Context) string {
	if ctx != nil {
		if val, ok := ctx.Value(appShortNameContextKey).(string); ok {
			return val
		}
	}
	return ""
}

// WithLang stores the language into a standard context.
func WithLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, langContextKey, lang)
}

// LangFromContext extracts the request language from the standard context, defaulting to "en".
func LangFromContext(ctx context.Context) string {
	if ctx != nil {
		if val, ok := ctx.Value(langContextKey).(string); ok && val != "" {
			return val
		}
	}
	return "en"
}

// DefaultMaintenanceNotice is the platform-wide default maintenance message across seeds and configuration.
const DefaultMaintenanceNotice = "Skool Management is undergoing scheduled maintenance. Services will resume shortly."

// LocalizeNoticeMessage returns the localized maintenance notice if the message is empty or matches
// the platform default, otherwise returning the custom administrator notice message as-is.
func LocalizeNoticeMessage(lang, message string) string {
	msg := strings.TrimSpace(message)
	if msg == "" ||
		msg == DefaultMaintenanceNotice ||
		msg == "Skool Management SaaS is undergoing scheduled maintenance. Services will resume shortly." ||
		msg == "The service will be back shortly." ||
		strings.EqualFold(strings.TrimSuffix(msg, "."), "skool management is undergoing scheduled maintenance. services will resume shortly") ||
		strings.EqualFold(strings.TrimSuffix(msg, "."), "skool management saas is undergoing scheduled maintenance. services will resume shortly") {
		return T(lang, "maintenance.defaultNotice")
	}
	return msg
}

//go:embed locales/*.json
var localeFS embed.FS

var (
	translations  map[string]map[string]string
	duplicateKeys []string
)

func init() {
	translations = make(map[string]map[string]string)
	loadAll(localeFS)
}

func loadAll(fsys fs.FS) {
	for _, lang := range []string{"en", "km"} {
		translations[lang] = make(map[string]string)
		loadLang(fsys, lang)
	}
}

func loadLang(fsys fs.FS, lang string) {
	entries, err := fs.ReadDir(fsys, "locales")
	if err != nil {
		log.Printf("Warning: failed to read locales directory: %v", err)
		return
	}

	mainFile := lang + ".json"
	areaSuffix := "." + lang + ".json"

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == mainFile || strings.HasSuffix(name, areaSuffix) {
			filePath := path.Join("locales", name)
			b, err := fs.ReadFile(fsys, filePath)
			if err != nil {
				log.Printf("Warning: failed to read %s: %v", filePath, err)
				continue
			}
			var dict map[string]string
			if err := json.Unmarshal(b, &dict); err != nil {
				log.Printf("Warning: failed to parse %s: %v", filePath, err)
				continue
			}
			for k, v := range dict {
				if _, exists := translations[lang][k]; exists {
					msg := fmt.Sprintf("duplicate i18n key %q in %s for lang %s", k, name, lang)
					log.Printf("ERROR: %s", msg)
					duplicateKeys = append(duplicateKeys, msg)
				}
				translations[lang][k] = v
			}
		}
	}
}

// DuplicateKeys returns any duplicate keys discovered during locale loading.
func DuplicateKeys() []string {
	dup := make([]string, len(duplicateKeys))
	copy(dup, duplicateKeys)
	return dup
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

// ValidateParity validates that across the files in fsys:
// 1. Every *.en.json has a matching *.km.json (and vice-versa).
// 2. Matching file pairs have identical key sets.
// 3. No km value is empty or whitespace-only.
// 4. No duplicate keys exist across files for any language.
func ValidateParity(fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, "locales")
	if err != nil {
		return fmt.Errorf("failed to read locales dir: %w", err)
	}

	enFiles := make(map[string]bool)
	kmFiles := make(map[string]bool)

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == "en.json" {
			enFiles[""] = true
		} else if name == "km.json" {
			kmFiles[""] = true
		} else if strings.HasSuffix(name, ".en.json") {
			prefix := strings.TrimSuffix(name, ".en.json")
			enFiles[prefix] = true
		} else if strings.HasSuffix(name, ".km.json") {
			prefix := strings.TrimSuffix(name, ".km.json")
			kmFiles[prefix] = true
		}
	}

	// Check matching file pairs
	for prefix := range enFiles {
		if !kmFiles[prefix] {
			return fmt.Errorf("missing km file for prefix %q", prefix)
		}
	}
	for prefix := range kmFiles {
		if !enFiles[prefix] {
			return fmt.Errorf("missing en file for prefix %q", prefix)
		}
	}

	// Check duplicate keys across files and key parity per file
	seenKeysPerLang := map[string]map[string]string{
		"en": make(map[string]string),
		"km": make(map[string]string),
	}

	for prefix := range enFiles {
		var enName, kmName string
		if prefix == "" {
			enName = "en.json"
			kmName = "km.json"
		} else {
			enName = prefix + ".en.json"
			kmName = prefix + ".km.json"
		}

		enData, err := loadJSONMap(fsys, path.Join("locales", enName))
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", enName, err)
		}
		kmData, err := loadJSONMap(fsys, path.Join("locales", kmName))
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", kmName, err)
		}

		// Check duplicate keys across files
		for k := range enData {
			if prevFile, exists := seenKeysPerLang["en"][k]; exists {
				return fmt.Errorf("duplicate key %q in %s and %s for en", k, prevFile, enName)
			}
			seenKeysPerLang["en"][k] = enName
		}
		for k := range kmData {
			if prevFile, exists := seenKeysPerLang["km"][k]; exists {
				return fmt.Errorf("duplicate key %q in %s and %s for km", k, prevFile, kmName)
			}
			seenKeysPerLang["km"][k] = kmName
		}

		// Check key parity between en and km for this file
		for k := range enData {
			if _, exists := kmData[k]; !exists {
				return fmt.Errorf("key %q present in %s but missing in %s", k, enName, kmName)
			}
		}
		for k, v := range kmData {
			if _, exists := enData[k]; !exists {
				return fmt.Errorf("key %q present in %s but missing in %s", k, kmName, enName)
			}
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("empty or whitespace-only km value for key %q in %s", k, kmName)
			}
		}
	}

	return nil
}

func loadJSONMap(fsys fs.FS, filePath string) (map[string]string, error) {
	b, err := fs.ReadFile(fsys, filePath)
	if err != nil {
		return nil, err
	}
	var dict map[string]string
	if err := json.Unmarshal(b, &dict); err != nil {
		return nil, err
	}
	if dict == nil {
		dict = make(map[string]string)
	}
	return dict, nil
}

// EmbeddedLocalesFS returns the embedded filesystem of locales for testing.
func EmbeddedLocalesFS() fs.FS {
	return localeFS
}
