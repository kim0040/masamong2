package discord

import (
	"os"
	"testing"

	"masamong/internal/i18n"
)

// Tests never reach the network (see providers.ErrOffline).
func TestMain(m *testing.M) {
	os.Setenv("MASAMONG_OFFLINE", "1")
	// The texts are read when they are first needed: here, not within the time limit of whichever test comes first.
	texts := i18n.New()
	for _, locale := range texts.Locales() {
		texts.T(locale, "generic.error")
	}
	os.Exit(m.Run())
}
