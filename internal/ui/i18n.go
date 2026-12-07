package ui

import (
	"strings"
	"sync/atomic"
)

// uiLocaleEn stores whether the runtime UI locale is English.
// Defaults to false ("zh-Hans") so existing Chinese UI layouts and tests
// remain unchanged until explicitly switched via SetUILocale("en").
var uiLocaleEn atomic.Bool

// SetUILocale switches the runtime UI language between "zh-Hans" (default)
// and "en". Locale tags starting with "en" (case-insensitive, e.g. "en",
// "en-US") select English; any other value selects "zh-Hans".
func SetUILocale(locale string) {
	norm := strings.ToLower(strings.TrimSpace(locale))
	uiLocaleEn.Store(norm == "en" || strings.HasPrefix(norm, "en-") || strings.HasPrefix(norm, "en_"))
}

// UILocale returns the active runtime UI locale: "en" or "zh-Hans".
func UILocale() string {
	if uiLocaleEn.Load() {
		return "en"
	}
	return "zh-Hans"
}

// tr returns en when the active UI locale is English, otherwise zh.
func tr(zh, en string) string {
	if uiLocaleEn.Load() {
		return en
	}
	return zh
}

// tr delegates to the package-level bilingual localization helper.
func (a *App) tr(zh, en string) string {
	return tr(zh, en)
}
