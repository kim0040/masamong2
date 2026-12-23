package cli

import (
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
	if got := addressNotes(root, "en", true); got != "" {
		t.Errorf("nothing to explain: %q", got)
	}
	info.PortTaken = "8787"
	write()
	if got := addressNotes(root, "ko", false); !strings.Contains(got, "8787") || !strings.Contains(got, "50123") || strings.Contains(got, "connect") {
		t.Errorf("another program holds the port: %q", got)
	}
	info.PortTaken = ""
	write()
	t.Setenv("SSH_CONNECTION", "192.0.2.7 50000 192.0.2.1 22")
	if got := addressNotes(root, "en", false); got != "" {
		t.Errorf("start opens nothing: %q", got)
	}
	if got := addressNotes(root, "en", true); !strings.Contains(got, `masamong connect <user>@<server address> --remote_data_root "`+root+`"`) || strings.Contains(got, "192.0.2") {
		t.Errorf("over SSH: %q", got)
	}
	t.Setenv("MASAMONG_DATA_ROOT", root)
	if got := addressNotes(root, "en", true); !strings.HasSuffix(got, "masamong connect <user>@<server address>") {
		t.Errorf("the server's own folder needs no option: %q", got)
	}
}
