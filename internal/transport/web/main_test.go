//go:build !noweb

package web

import (
	"os"
	"testing"

	"masamong/internal/i18n"
)

// Tests store keys in 0600 files (never the developer's login keychain) and never reach the network.
func TestMain(m *testing.M) {
	os.Setenv("MASAMONG_SECRET_STORE", "file")
	os.Setenv("MASAMONG_OFFLINE", "1")
	// The texts are read when they are first needed: here, not within the time limit of whichever test comes first.
	texts := i18n.New()
	for _, locale := range texts.Locales() {
		texts.T(locale, "generic.error")
	}
	os.Exit(m.Run())
}
