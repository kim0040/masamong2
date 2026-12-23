package openai

import (
	"os"
	"testing"
)

// The tests here talk to fake servers under the real hosts' names. With the network switched off for the whole
// run (MASAMONG_OFFLINE=1, as start-test --check does) those requests would be refused, and the tests that wait
// for a request would wait forever.
func TestMain(m *testing.M) {
	os.Unsetenv("MASAMONG_OFFLINE")
	os.Exit(m.Run())
}
