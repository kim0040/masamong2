//go:build linux || freebsd

package tray

// SystemLang returns the language of this computer's desktop or login (ko, ja, zh-Hans, es or en).
func SystemLang() string {
	if l := languageOf(envLanguageNames()); l != "" {
		return l
	}
	return "en"
}
