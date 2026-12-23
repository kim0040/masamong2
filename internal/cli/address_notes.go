package cli

import (
	"fmt"
	"net"
	"os"
	"path/filepath"

	"masamong/internal/i18n"
	"masamong/internal/launcher"
)

// addressNotes are the lines under a console address for what the address alone does not say: that its port is not
// the configured one, and why; and, when opened over SSH, how to open it from the computer somebody sits at.
func addressNotes(root, locale string, opened bool) string {
	text, notes := i18n.New(), ""
	if info, ok := launcher.ReadInfo(root); ok && info.PortTaken != "" {
		_, port, _ := net.SplitHostPort(info.Bind)
		notes += "\n" + text.T(locale, "daemon.port_taken", "taken", info.PortTaken, "port", port)
	}
	if opened && os.Getenv("SSH_CONNECTION") != "" {
		// the server does not know the name or address it was reached by
		command := "masamong connect " + text.T(locale, "daemon.user_at_server")
		if filepath.Clean(root) != filepath.Clean(launcher.DefaultDataRoot()) {
			command += fmt.Sprintf(` --remote_data_root "%s"`, root)
		}
		notes += "\n" + text.T(locale, "daemon.over_ssh", "command", command)
	}
	return notes
}
