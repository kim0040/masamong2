//go:build darwin

package tray

import (
	"os/exec"
	"strings"
)

// SystemLang returns the language of this computer's desktop or login (ko, ja, zh-Hans, es or en).
func SystemLang() string {
	if l := languageOf(envLanguageNames()); l != "" {
		return l
	}
	// an app started from the Dock has no LANG: AppleLanguages is what it reads instead
	if out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
		if first := firstAppleLanguage(string(out)); first != "" {
			if l := languageOf([]string{first}); l != "" {
				return l
			}
		}
	}
	return "en"
}

// firstAppleLanguage reads the first entry of `defaults read -g AppleLanguages` output.
func firstAppleLanguage(out string) string {
	text := strings.TrimSpace(out)
	text = strings.TrimPrefix(text, "(")
	text = strings.TrimSuffix(text, ")")
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
		if v := strings.Trim(strings.TrimSpace(part), `"`); v != "" {
			return v
		}
	}
	return ""
}
