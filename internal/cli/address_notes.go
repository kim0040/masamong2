package cli

import (
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"masamong/internal/i18n"
	"masamong/internal/launcher"
)

// addressNotes are the lines under a console address for what the address alone does not say: that its port is not
// the configured one, and why; and, when opened over SSH, how to open it from the computer somebody sits at.
func addressNotes(root, locale string) string {
	text, notes := i18n.New(), ""
	if info, ok := launcher.ReadInfo(root); ok && info.PortTaken != "" {
		_, port, _ := net.SplitHostPort(info.Bind)
		notes += "\n" + text.T(locale, "daemon.port_taken", "taken", info.PortTaken, "port", port)
	}
	if ssh := os.Getenv("SSH_CONNECTION"); ssh != "" {
		command := "masamong connect " + text.T(locale, "daemon.user_at_server")
		// client address and port, server address and port; behind a router the server knows only its inner address
		if at := strings.Fields(ssh); len(at) == 4 {
			if u, err := user.Current(); err == nil && u.Username != "" {
				command = "masamong connect "
				if at[3] != "22" {
					command += "-p " + at[3] + " "
				}
				command += u.Username + "@" + at[2]
			}
		}
		if filepath.Clean(root) != filepath.Clean(launcher.DefaultDataRoot()) {
			command += fmt.Sprintf(` --remote_data_root "%s"`, root)
		}
		notes += "\n" + text.T(locale, "daemon.over_ssh", "command", command)
	}
	return notes
}
