package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"

	"masamong/internal/i18n"
	"masamong/internal/launcher"
)

// On Windows a program gets a console window of its own when it is not started from a terminal: by a double click, or
// by the entry that runs at login. Nobody typed a command there, and what is printed goes away with the window.

// Seams for tests.
var (
	consoleProcesses           = countConsoleProcesses // the programs in this console window; 0 = there is none
	respawn                    = launcher.Spawn
	windowInput      io.Reader = os.Stdin
	serviceBeside              = daemonBeside
)

// doubleClicked reports that masamong was started by itself: without a word, alone in its console window, and with that
// window as its output. A program that reads the output can have given it a console of its own, too.
func doubleClicked(args []string, processes int, stdoutTTY bool) bool {
	return len(args) == 0 && processes == 1 && stdoutTTY
}

// openFromDesktop is `masamong open` for a double click. When it cannot open, the window waits until the reason was read.
func openFromDesktop(ctx context.Context, stdout, stderr io.Writer, stdoutTTY bool) int {
	opt, text, code := Options{Locale: systemLocale()}, i18n.New(), 1
	if serviceBeside() {
		code = launchCommand(ctx, "launcher.open", opt, nil, stdout, stderr, stdoutTTY)
	} else { // Windows starts a program inside a ZIP file without the files next to it
		fmt.Fprintln(stderr, text.T(opt.Locale, "daemon.unpack_first"))
	}
	if code != 0 {
		fmt.Fprintf(stderr, "\n%s\n", text.T(opt.Locale, "daemon.press_enter"))
		_, _ = bufio.NewReader(windowInput).ReadString('\n')
	}
	return code
}

// daemonBeside reports whether the service program is next to this one.
func daemonBeside() bool {
	_, daemon, err := launcher.Binaries()
	if err != nil {
		return false
	}
	_, err = os.Stat(daemon)
	return err == nil
}

// leftWindow starts the icon again without a window when it is alone in one: the entry that runs at login opens a
// console window that would stay as long as the icon does. The copy has no console, so it does not come here again.
func leftWindow(processes int, dataRoot, locale string) bool {
	if processes != 1 {
		return false
	}
	args := []string{"--data-root", dataRoot}
	if locale != "" {
		args = append(args, "--locale", locale)
	}
	return respawn(append(args, "tray")...) == nil
}
