package application

import (
	"os"
	"strings"
	"testing"

	"masamong/internal/i18n"
)

// Tests never reach the network: keyless providers (worldwide weather, the open exchange-rate
// endpoint) fail fast instead, and keys are stored in files, not the developer's keychain. Key
// variables in the developer's shell (MASAMONG_OPENROUTER_KEY …) are cleared, since the default
// config reads them and a test would then see a provider with a key it did not set up.
func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "MASAMONG_") && strings.HasSuffix(name, "_KEY") {
			os.Unsetenv(name)
		}
	}
	os.Setenv("MASAMONG_OFFLINE", "1")
	os.Setenv("MASAMONG_SECRET_STORE", "file")
	// The texts are read when they are first needed. On a busy machine under the race detector that takes many seconds,
	// which would count against the time limit of whichever test comes first.
	texts := i18n.New()
	for _, locale := range texts.Locales() {
		texts.T(locale, "generic.error")
	}
	uiCatalog()
	os.Exit(m.Run())
}
