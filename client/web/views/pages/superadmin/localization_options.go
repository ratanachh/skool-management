package superadmin

import "slices"

// localizationOption is one choice in a Localization tab dropdown or checkbox list.
type localizationOption struct {
	Value string
	Label string
}

// timezoneOptions lists the IANA zones offered by default, Cambodia and its region first. Offsets
// are shown only for zones without daylight saving time.
var timezoneOptions = []localizationOption{
	{"Asia/Phnom_Penh", "Asia/Phnom_Penh (UTC+07:00)"},
	{"Asia/Ho_Chi_Minh", "Asia/Ho_Chi_Minh (UTC+07:00)"},
	{"Asia/Singapore", "Asia/Singapore (UTC+08:00)"},
}

var currencyOptions = []localizationOption{
	{"USD", "USD — US Dollar ($)"},
	{"KHR", "KHR — Cambodian Riel (៛)"},
	{"VND", "VND — Vietnamese Dong (₫)"},
	{"LAK", "LAK — Lao Kip (₭)"},
	{"SGD", "SGD — Singapore Dollar (S$)"},
	{"MYR", "MYR — Malaysian Ringgit (RM)"},
	{"IDR", "IDR — Indonesian Rupiah (Rp)"},
	{"PHP", "PHP — Philippine Peso (₱)"},
	{"CNY", "CNY — Chinese Yuan (¥)"},
	{"JPY", "JPY — Japanese Yen (¥)"},
	{"EUR", "EUR — Euro (€)"},
}

var dateFormatOptions = []localizationOption{
	{"YYYY-MM-DD", "YYYY-MM-DD (2026-10-29)"},
	{"DD/MM/YYYY", "DD/MM/YYYY (29/10/2026)"},
	{"MM/DD/YYYY", "MM/DD/YYYY (10/29/2026)"},
	{"DD-MM-YYYY", "DD-MM-YYYY (29-10-2026)"},
	{"DD MMM YYYY", "DD MMM YYYY (29 Oct 2026)"},
	{"DD MMM YY", "DD MMM YY (29 Oct 26)"},
	{"DD MMM", "DD MMM (29 Oct)"},
	{"MM-DD-YYYY", "MM-DD-YYYY (10-29-2026)"},
	{"MM-DD-YY", "MM-DD-YY (10-29-26)"},
	{"MM/DD/YY", "MM/DD/YY (10/29/26)"},
	{"DD Mon YYYY", "DD Mon YYYY (29 Oct 2026)"},
	{"DD Mon YY", "DD Mon YY (29 Oct 26)"},
}

// languageOptions are the languages the web client has translations for (internal/i18n/locales).
var languageOptions = []localizationOption{
	{"en", "English"},
	{"km", "ខ្មែរ (Khmer)"},
}

// withCurrent returns options, plus current as an extra choice if it isn't one of them, so a
// stored value set outside this page (e.g. by the bootstrap seed) still shows as selected
// instead of silently changing to the first option on the next save.
func withCurrent(options []localizationOption, current string) []localizationOption {
	if current == "" || slices.ContainsFunc(options, func(o localizationOption) bool { return o.Value == current }) {
		return options
	}
	return append([]localizationOption{{Value: current, Label: current}}, options...)
}
