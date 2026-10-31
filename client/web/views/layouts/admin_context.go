package layouts

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var hexColorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// AdminContext carries what every school admin page needs: who is signed in and how their school is
// branded and localized.
type AdminContext struct {
	Lang         string
	UserName     string
	SchoolName   string
	LogoURL      string
	PrimaryColor string
	AccentColor  string
	Currency     string
}

// SafeLogoURL returns the school's logo if it is an uploaded asset or an https URL. The API validates
// it too; this also skips the unusable placeholder path schools get at registration.
func (a AdminContext) SafeLogoURL() string {
	if strings.HasPrefix(a.LogoURL, "/api/v1/assets/") || strings.HasPrefix(a.LogoURL, "https://") {
		return a.LogoURL
	}
	return ""
}

// BrandingCSS returns the style rules applying the school's colors, or "" without a valid primary
// color. Colors are re-checked because the result is written into a style element unescaped.
func (a AdminContext) BrandingCSS() string {
	if !hexColorPattern.MatchString(a.PrimaryColor) {
		return ""
	}
	css := fmt.Sprintf(".school-btn{background-color:%s!important;color:%s!important;box-shadow:none!important}.school-btn:hover{filter:brightness(1.1)}", a.PrimaryColor, readableTextColor(a.PrimaryColor))
	if hexColorPattern.MatchString(a.AccentColor) {
		css += fmt.Sprintf(".school-accent{color:%s!important}", a.AccentColor)
	}
	return css
}

// readableTextColor picks black or white text for a background, by its perceived brightness.
func readableTextColor(background string) string {
	channel := func(from int) float64 {
		value, _ := strconv.ParseInt(background[from:from+2], 16, 32)
		return float64(value)
	}
	if channel(1)*0.299+channel(3)*0.587+channel(5)*0.114 > 160 {
		return "#111111"
	}
	return "#ffffff"
}
