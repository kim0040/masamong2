package cli

import (
	"os/user"
	"strings"
	"testing"

	"masamong/internal/launcher"
)

// Under the console's address: why the port is another one, and over SSH the command for the computer one sits at.
func TestAddressNotes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SSH_CONNECTION", "")
	info := launcher.DaemonInfo{PID: 1, Bind: "127.0.0.1:50123"}
	write := func() {
		if err := launcher.WriteInfo(root, info); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if got := addressNotes(root, "en"); got != "" {
		t.Errorf("nothing to explain: %q", got)
	}
	info.PortTaken = "8787"
	write()
	if got := addressNotes(root, "ko"); !strings.Contains(got, "8787") || !strings.Contains(got, "50123") || strings.Contains(got, "connect") {
		t.Errorf("another program holds the port: %q", got)
	}
	info.PortTaken = ""
	write()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSH_CONNECTION", "192.0.2.7 50000 192.0.2.1 22")
	// start and status print the hint too, not only open
	want := "masamong connect " + me.Username + `@192.0.2.1 --remote_data_root "` + root + `"`
	if got := addressNotes(root, "en"); !strings.HasSuffix(got, want) {
		t.Errorf("over SSH: %q, want %q", got, want)
	}
	t.Setenv("MASAMONG_DATA_ROOT", root)
	for ssh, want := range map[string]string{
		"192.0.2.7 50000 192.0.2.1 22":       "masamong connect " + me.Username + "@192.0.2.1",
		"2001:db8::7 50000 2001:db8::1 2222": "masamong connect -p 2222 " + me.Username + "@2001:db8::1",
		"something else":                     "masamong connect <user>@<server address>",
	} {
		t.Setenv("SSH_CONNECTION", ssh)
		if got := addressNotes(root, "en"); !strings.HasSuffix(got, ": "+want) {
			t.Errorf("SSH_CONNECTION=%q: %q, want %q at the end", ssh, got, want)
		}
	}
}
