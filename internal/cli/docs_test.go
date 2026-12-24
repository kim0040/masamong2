package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"masamong/internal/testutil"
)

var (
	codeSpan    = regexp.MustCompile("`([^`\n]+)`")
	placeholder = regexp.MustCompile(`<[^<>]*>|\$\w+|"\.\.\."`)
	orElse      = regexp.MustCompile(`(\[[^\[\]|]*) \\?\| [^\[\]]*\]`) // [--input JSON \| --input-file F]
	oneOf       = regexp.MustCompile(`\\?\|\S*`)                       // off\|shadow\|conservative
	letters     = regexp.MustCompile(`^[A-Z]+$`)                       // --base_revision N
	remark      = regexp.MustCompile(`(^|\s)#\s.*`)
)

// shown are the command lines a documentation page writes down, in the order they stand there. The pages that list
// all commands leave the name of the program out of their tables (bare).
func shown(page string, bare bool) []string {
	var out []string
	add := func(s string) {
		if i := strings.Index(s, "masamong "); i == 0 || i > 0 && strings.ContainsAny(s[i-1:i], " (/;&|") {
			out = append(out, s[i+len("masamong "):])
		}
	}
	fence, commands := false, false
	for l := range strings.Lines(page) {
		l = strings.TrimRight(l, "\r\n") // git writes the pages with \r\n on Windows
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
			continue
		}
		if fence {
			add(remark.ReplaceAllString(l, ""))
			continue
		}
		commands = strings.HasPrefix(l, "|") && (commands || strings.HasPrefix(l, "| Command") || strings.HasPrefix(l, "| 명령"))
		first, _, _ := strings.Cut(strings.ReplaceAll(strings.TrimPrefix(l, "|"), `\|`, "\x00"), "|")
		first = strings.ReplaceAll(first, "\x00", `\|`)
		for _, m := range codeSpan.FindAllStringSubmatch(l, -1) {
			switch {
			case strings.HasPrefix(m[1], "masamong "):
				add(m[1])
			case bare && commands && strings.Contains(first, m[0]) && !strings.HasPrefix(m[1], "masamongd"):
				out = append(out, m[1])
			}
		}
	}
	return out
}

// asTyped is what a person types for a command line that is shown with places to fill in: <name>, $name and N get a
// value, optional parts are there, and of several choices the first is taken. Words with a slash are one command each.
func asTyped(line, file string) [][]string {
	line = orElse.ReplaceAllString(placeholder.ReplaceAllString(line, "1"), "$1]")
	var args []string
	var word strings.Builder
	quote, started := rune(0), false
	end := func() {
		if started {
			args = append(args, word.String())
		}
		word.Reset()
		started = false
	}
scan:
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '"' || r == '\'':
			quote, started = r, true
		case r == ' ' || r == '[' || r == ']':
			end()
		case r == ';' || r == '>' || r == '&' || r == ')' || r == '|' && !started: // the next command, or where the output goes
			break scan
		default:
			word.WriteRune(r)
			started = true
		}
	}
	end()
	commands := [][]string{nil}
	option := ""
	for _, a := range args {
		a = oneOf.ReplaceAllString(a, "")
		choices := []string{a}
		switch {
		case a == "", a == `\`, a == "...": // and more of the same
			continue
		case strings.HasPrefix(a, "--"):
			option = a
		case option == "--input-file":
			choices = []string{file}
		case option != "" && letters.MatchString(a):
			choices = []string{"1"}
		case option == "" && !strings.Contains(a, "@"):
			choices = strings.Split(a, "/")
		}
		var next [][]string
		for _, c := range commands {
			for _, w := range choices {
				next = append(next, append(append([]string{}, c...), w))
			}
		}
		commands = next
	}
	return commands
}

// Every command line the documentation shows is one the program carries out, and the mistakes it shows are refused.
func TestDocumentedCommandsAreUnderstood(t *testing.T) {
	mistakes := []string{"staus", "admin token rotat", "memory reindex --dry_rum true"}
	root, file, checked := testutil.RepoRoot(t), filepath.Join(t.TempDir(), "input.json"), 0
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if n := d.Name(); rel != "." && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "experimental" || n == "contracts" || n == "release-notes") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".md") {
			return nil
		}
		page, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name := filepath.Base(path)
		for _, line := range shown(string(page), strings.HasPrefix(name, "CLI-")) {
			for _, args := range asTyped(line, file) {
				if len(args) == 1 && args[0] == "off" { // the second half of `autostart on` / `off`
					continue
				}
				checked++
				_, act, _, err := ParseArgs(args)
				_, known := commandInputs(act)
				if understood := err == nil && known; understood == slices.Contains(mistakes, strings.Join(args, " ")) {
					t.Errorf("%s: masamong %s\n\t%q: %s %v", rel, line, args, act, err)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d command lines", checked)
	if checked < 300 {
		t.Errorf("only %d command lines were found: the pages are written in another way now", checked)
	}
}

// What the installers, the start scripts, the release checks and the menu entries run.
func TestScriptedCommandsAreUnderstood(t *testing.T) {
	for _, line := range []string{
		"autostart off --output json", "stop --output json", "version --output json", "status --output json", "restart --output json", // install.sh
		"--output json version", "--output json --data-root D status", "--output json --data-root D autostart off", "--output json --data-root D stop",
		"--output json --data-root D start",                                                                              // install.ps1
		"--data-root D stop", "--data-root D open --no-tray", "--data-root D open", "--data-root D status --output json", // start-test.command
		"--data-root D --output json status", "--data-root D --output json stop", "--data-root D --output json open --no-tray", // start-test.ps1
		"open --output json", "open", // the macOS app and the Linux menu entry
		"--data-root D --output json setup --instance windows-smoke", "--data-root D --output json start --no-tray", "--data-root D --output json doctor", // release.yml
		"--data-root D tray", "--data-root=D tray", // autostart and the console's tray button
		"--data-root D open --no-browser --output json", // masamong connect, on the other computer
	} {
		_, act, _, err := ParseArgs(strings.Fields(line))
		if _, known := commandInputs(act); err != nil || !known {
			t.Errorf("masamong %s: %s %v", line, act, err)
		}
	}
}
