//go:build !windows

package cli

// Elsewhere no program gets a console window of its own.
func countConsoleProcesses() int { return 0 }

func systemLocale() string { return "" }
