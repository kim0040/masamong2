package tray

import (
	"os"
	"strings"

	"masamong/internal/i18n"
)

// envLanguageNames are the variables a login sets, in the order that decides the language.
func envLanguageNames() []string {
	return []string{os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG")}
}

// languageOf returns the language the locale names ask for (ko, ja, zh-Hans, es or en). C, POSIX and C.*
// say nothing and the next name decides; a locale without bundled texts is English. It returns "" when
// none of the names says anything.
func languageOf(names []string) string {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if i := strings.IndexAny(name, ".@"); i >= 0 {
			name = name[:i]
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		switch strings.ToUpper(name) {
		case "C", "POSIX":
			continue
		}
		switch i18n.Normalize(name) {
		case "ko":
			return "ko"
		case "ja":
			return "ja"
		case "es":
			return "es"
		case "zh-Hans":
			return "zh-Hans"
		}
		return "en"
	}
	return ""
}
