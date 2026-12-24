//go:build windows

package tray

import "golang.org/x/sys/windows"

// SystemLang returns the language Windows is set to use (ko, ja, zh-Hans, es or en).
func SystemLang() string {
	if names, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME); err == nil {
		if l := languageOf(names); l != "" {
			return l
		}
	}
	if l := languageOf(envLanguageNames()); l != "" {
		return l
	}
	return "en"
}
