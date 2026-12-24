package cli

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"masamong/internal/catalog"
	"masamong/internal/i18n"
	"masamong/internal/tools"
)

// The command line is read in two steps. The first takes the words and the options as they were typed. Once the
// words name a command, each option is matched with the inputs that command declares (catalog.Inputs). A command
// that costs money or changes something runs only when all of its line was understood: an option it would have to
// ignore was meant to change what it does. A command that only reads says what it ignores and goes on.

// typedOption is one option as it was typed.
type typedOption struct {
	typed string // --dry-run, for messages
	name  string // dry_run: the spelling inputs are declared in
	value string
	bare  bool // it came without a value
}

func optionName(typed string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimLeft(typed, "-")), "-", "_")
}

// complaint is one thing that is wrong with a command line: a message and what it names.
type complaint struct {
	key  string
	args []string
}

func wrong(key string, args ...string) complaint { return complaint{"cli." + key, args} }

// usageError is a command line that is not carried out.
type usageError []string

func (e usageError) Error() string { return strings.Join(e, "\n") }

// programOptions are the options of the program itself, in the one spelling they have. Every command takes them.
var programOptions = []string{"--data-root", "--output", "--locale", "--no-color", "--no-interactive", "--interactive", "--help", "--version",
	"--no-tray", "--no-browser"}

// ParseArgs reads a command line: the program's own options, the Action (or the program's own command) it names
// and that Action's input. The error of a line that is not carried out says what is wrong and that nothing ran.
func ParseArgs(args []string) (Options, string, json.RawMessage, error) {
	opt := Options{} // empty: DecideOutput picks rich on TTY+color, JSON on pipe/CI/NO_COLOR
	// ADR-15: NO_COLOR and CI force the JSON Action schema, same as a pipe.
	if os.Getenv("NO_COLOR") != "" || os.Getenv("CI") != "" {
		opt.NoColor = true
	}
	kv := map[string]any{}
	var words []string
	var typed []typedOption
	var fatal []complaint
	help := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--" { // everything after it is a word
			words = append(words, args[i+1:]...)
			break
		}
		if len(args[i]) < 2 || args[i][0] != '-' {
			words = append(words, args[i])
			continue
		}
		name, value, given := strings.Cut(args[i], "=")
		if long := asForSSH[name]; long != "" && !given && len(words) > 0 && words[0] == "connect" {
			name = long
		}
		o := typedOption{typed: name, name: optionName(name), value: value, bare: !given}
		// a yes or no of the program never takes the next word: that is the command
		if set := programSwitch(&opt, kv, &words, &help, o); set != nil {
			v, bad := typedValue(catalog.Input{Kind: catalog.YesNo}, o)
			if bad != nil {
				fatal, v = append(fatal, bad...), false
			}
			set(v.(bool))
			continue
		}
		if o.bare && strings.HasPrefix(name, "--") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			i++
			o.value, o.bare = args[i], false
		}
		if dst := programValue(&opt, name); dst != nil {
			if *dst = o.value; strings.TrimSpace(o.value) == "" {
				fatal = append(fatal, wrong("option.value", "option", name))
			} else if name == "--output" && o.value != "json" && o.value != "rich" {
				fatal = append(fatal, wrong("option.choice", "option", name, "first", "json", "second", "rich", "value", o.value))
			}
			continue
		}
		typed = append(typed, o)
	}
	if help || len(words) == 0 || words[0] == "help" {
		opt.Usage = true
		if len(words) > 0 && words[0] == "help" {
			words = words[1:]
		}
		if act, used := route(words); used > 0 && used == len(words) {
			opt.about = act
		}
		words = nil
		if help {
			return opt, "help.version", json.RawMessage(`{}`), nil
		}
	}
	if len(words) > 1 && words[0] == "connect" {
		kv["host"] = words[1]
		words = append([]string{"connect"}, words[2:]...)
	}
	// `masamong autostart on|off` is the short form of `autostart set --enabled true|false`
	if len(words) > 1 && words[0] == "autostart" && (words[1] == "on" || words[1] == "off") {
		kv["enabled"] = words[1] == "on"
		words = append([]string{"autostart", "set"}, words[2:]...)
	}
	act, used := route(words)
	if !strings.HasPrefix(act, "launcher.") {
		delete(kv, "no_tray")
		delete(kv, "no_browser")
	}
	if act != "tools.test" && slices.ContainsFunc(typed, func(o typedOption) bool { return o.typed == "--input-file" }) {
		return Options{}, "", nil, fmt.Errorf("--input-file is read only by `masamong tools test`")
	}
	inputs, known := commandInputs(act)
	if !known {
		if len(fatal) > 0 {
			return Options{}, "", nil, refused(opt.Locale, "", nil, fatal)
		}
		// no such command, or a tool the operator defined: run finds out, and operatorInput reads the rest
		opt.words, opt.typed = words[used:], typed
		return opt, act, json.RawMessage(`{}`), nil
	}
	if extra := words[used:]; len(extra) > 0 {
		fatal = append(fatal, wordTooMany(words[:used], extra)...)
	}
	ends, slips := readOptions(inputs, typed, kv)
	fatal = append(fatal, ends...)
	if kv["input"] != nil && kv["input_file"] != nil {
		fatal = append(fatal, wrong("option.twice", "option", "--input"))
	}
	if len(fatal) > 0 || len(slips) > 0 && changesSomething(act) {
		return Options{}, "", nil, refused(opt.Locale, commandWords(act), inputs, append(fatal, slips...))
	}
	opt.notes = goesOn(opt.Locale, slips)
	if path, ok := kv["input_file"].(string); ok {
		input, err := readJSONInput(path, os.Stdin)
		if err != nil {
			return Options{}, "", nil, err
		}
		delete(kv, "input_file")
		kv["input"] = input
	}
	if act == "stats.export" {
		if err := takeStatsFile(kv, &opt); err != nil {
			return Options{}, "", nil, err
		}
	}
	if act == "runtime.doctor" {
		opt.All = kv["all"] == true
		delete(kv, "all")
	}
	raw, _ := json.Marshal(kv)
	return opt, act, raw, nil
}

// readOptions matches what was typed with the inputs of a command and puts the values into kv. The complaints in
// ends stop every command, those in slips only one that costs money or changes something.
func readOptions(inputs []catalog.Input, typed []typedOption, kv map[string]any) (ends, slips []complaint) {
	for _, o := range typed {
		in, declared := match(inputs, o)
		if !declared {
			c := unknownOption(o, inputs)
			if nearProgramOption(o) != "" {
				ends = append(ends, c...)
				continue
			}
			slips = append(slips, c...)
			kv[o.name] = asBefore(o)
			continue
		}
		if _, twice := kv[o.name]; twice {
			slips = append(slips, wrong("option.twice", "option", o.typed))
		}
		v, bad := typedValue(in, o)
		if bad != nil {
			slips, v = append(slips, bad...), asBefore(o)
		}
		kv[o.name] = v
	}
	return ends, slips
}

// operatorInput is readOptions for a tool the operator defined: its parameters are in the configuration.
func operatorInput(act string, st tools.Settings, opt *Options) (json.RawMessage, error) {
	var inputs []catalog.Input
	names := map[string]string{}
	for _, p := range st.Params {
		inputs = append(inputs, catalog.Input{Name: optionName(p.Name), Empty: true})
		names[optionName(p.Name)] = p.Name
	}
	typed := map[string]any{}
	ends, slips := readOptions(inputs, opt.typed, typed)
	command := strings.ReplaceAll(act, ".", " ")
	if len(opt.words) > 0 {
		ends = append(ends, wrong("word.extra", "command", "masamong "+command, "word", opt.words[0]))
	}
	if len(ends) > 0 {
		return nil, refused(opt.Locale, command, inputs, append(ends, slips...))
	}
	opt.notes = goesOn(opt.Locale, slips)
	kv := map[string]any{}
	for name, v := range typed {
		if real, ok := names[name]; ok {
			name = real
		}
		kv[name] = v
	}
	raw, _ := json.Marshal(kv)
	return raw, nil
}

// refused is the answer to a command line that is not carried out.
func refused(locale, command string, inputs []catalog.Input, list []complaint) usageError {
	lines := say(locale, list)
	if command != "" {
		lines = append(lines, "  "+optionsOf(command, inputs, locale))
	}
	return append(lines, "  "+fill(locale, wrong("refused")))
}

// goesOn is what a command that only reads says about the options it ignores.
func goesOn(locale string, slips []complaint) []string {
	if len(slips) == 0 {
		return nil
	}
	return append(say(locale, slips), "  "+fill(locale, wrong("goes_on")))
}

// programValue is where the value of one of the program's own options goes; nil when name is none of them.
func programValue(opt *Options, name string) *string {
	switch name {
	case "--data-root":
		return &opt.DataRoot
	case "--output":
		return &opt.Output
	case "--locale":
		return &opt.Locale
	}
	return nil
}

// programSwitch is what one of the program's own yes/no options does; nil when o is none of them.
func programSwitch(opt *Options, kv map[string]any, words *[]string, help *bool, o typedOption) func(on bool) {
	switch o.typed {
	case "--no-color":
		return func(on bool) { opt.NoColor = opt.NoColor || on }
	case "--no-interactive":
		return func(on bool) { opt.NoInteractive = on }
	case "-i", "--interactive":
		return func(on bool) { opt.NoInteractive, opt.Interactive = false, on }
	case "-h", "--help":
		return func(on bool) { *help = *help || on }
	case "--no-tray", "--no_tray", "--no-browser", "--no_browser": // read by the commands that start the service
		return func(on bool) { kv[o.name] = on }
	case "--version":
		// on its own it asks for this program's version; after a command it is that command's input
		// (updates notes --version 1.2.3)
		if len(*words) == 0 && o.bare {
			return func(bool) { *words = append(*words, "version") }
		}
	}
	return nil
}

// asForSSH are the two options people add to ssh to reach a server. After `masamong connect` they mean the same.
var asForSSH = map[string]string{"-i": "--ssh_key", "-p": "--ssh_port"}

// ownCommands are the commands that have no Action, with their inputs.
var ownCommands = map[string][]catalog.Input{
	"launcher.open": nil, "launcher.start": nil, "launcher.restart": nil, "launcher.stop": nil, "launcher.status": nil, "launcher.tray": nil,
	"launcher.connect": {{Name: "host"}, {Name: "ssh_key"}, {Name: "ssh_port", Kind: catalog.Whole}, {Name: "port", Kind: catalog.Whole},
		{Name: "remote_data_root"}, {Name: "remote_command"}},
	"admin.open": nil, "admin.url": nil, "admin.token": nil, "admin.token.rotate": nil,
}

// commandInputs are the inputs of a command, and whether there is such a command.
func commandInputs(act string) ([]catalog.Input, bool) {
	if in, ok := ownCommands[act]; ok {
		return in, true
	}
	in := catalog.Inputs(act)
	switch act { // what is read here, not by the Action: files, in the shell that names them, and how much to print
	case "config.apply", "config.diff", "config.validate", "stats.export":
		in = append(in, catalog.Input{Name: "file"})
	case "tools.test":
		in = append(in, catalog.Input{Name: "input_file"})
	case "runtime.doctor":
		in = append(in, catalog.Input{Name: "all", Kind: catalog.YesNo})
	}
	return in, knownAction(act)
}

// changesSomething reports whether act costs money or changes something, by the catalog's own mark. Of the
// commands without an Action only status merely looks.
func changesSomething(act string) bool {
	if d, ok := catalog.Lookup(act); ok {
		return d.Effects != "read"
	}
	_, own := ownCommands[act]
	return own && act != "launcher.status"
}

func match(inputs []catalog.Input, o typedOption) (catalog.Input, bool) {
	if strings.HasPrefix(o.typed, "--") {
		for _, in := range inputs {
			if in.Is(o.name) {
				return in, true
			}
		}
	}
	return catalog.Input{}, false
}

// typedValue turns what was typed for in into what its Action reads, or says what is wrong with it.
func typedValue(in catalog.Input, o typedOption) (any, []complaint) {
	s := strings.TrimSpace(o.value)
	missing := []complaint{wrong("option.value", "option", o.typed)}
	switch {
	case o.bare && in.Kind == catalog.YesNo:
		s = "true"
	case s == "" && in.Empty && !o.bare:
		return "", nil
	case s == "":
		return nil, missing
	case in.Default && strings.EqualFold(s, "default"):
		return "default", nil
	}
	bad := func(key string, args ...string) (any, []complaint) {
		out := []complaint{wrong("option."+key, append([]string{"option", o.typed, "value", o.value}, args...)...)}
		if (s[0] == '{' || s[0] == '[') && !strings.Contains(s, `"`) { // {name:1}: the shell took them away
			out = append(out, wrong("option.quotes"))
		}
		return nil, out
	}
	switch in.Kind {
	case catalog.YesNo:
		yes, ok := yesOrNo(s)
		switch {
		case !ok:
			return bad("choice", "first", "true", "second", "false")
		case in.Yes == "":
			return yes, nil
		case yes:
			return in.Yes, nil
		}
		return in.No, nil
	case catalog.Whole:
		n, err := strconv.Atoi(s)
		if err != nil {
			return bad("whole")
		}
		return n, nil
	case catalog.USD:
		if f, err := strconv.ParseFloat(s, 64); err != nil || !(f >= 0) || math.IsInf(f, 0) {
			return bad("usd")
		}
		return s, nil
	case catalog.JSON:
		if (s[0] != '{' && s[0] != '[') || !json.Valid([]byte(s)) {
			return bad("json", "example", `{"name": 1}`)
		}
		return json.RawMessage(s), nil
	case catalog.List:
		if s[0] != '[' {
			if strings.Trim(s, ", ") == "" && !in.Empty {
				return nil, missing
			}
			return o.value, nil
		}
		items, ok := jsonList(s, in.Objects)
		if !ok {
			return bad("list", "example", `["a", "b"]`)
		}
		if len(items) == 0 && !in.Empty {
			return nil, missing
		}
		return items, nil
	}
	return o.value, nil // a text, as it was typed
}

// yesOrNo reads the words the console, the documentation and PowerShell ($true) use for a yes or no.
func yesOrNo(s string) (yes, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "yes", "on", "1":
		return true, true
	case "false", "no", "off", "0":
		return false, true
	}
	return false, false
}

// jsonList reads a JSON list of texts. A number becomes its text, so an ID written without quotation marks is not
// lost. Empty items do not count: they would leave a list that names nothing.
func jsonList(s string, objects bool) (items []any, ok bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var typed []any
	if !json.Valid([]byte(s)) || dec.Decode(&typed) != nil {
		return nil, false
	}
	items = []any{}
	for _, v := range typed {
		switch t := v.(type) {
		case string:
			if strings.TrimSpace(t) != "" {
				items = append(items, t)
			}
		case json.Number:
			items = append(items, t.String())
		case map[string]any:
			if !objects {
				return nil, false
			}
			items = append(items, t)
		default:
			return nil, false
		}
	}
	return items, true
}

// asBefore is what an option is worth where nothing declares it: a number, true or false, else a text.
func asBefore(o typedOption) any {
	if o.bare {
		return true
	}
	return coerce(o.value)
}

// unknownOption says that nothing takes o, and which option was probably meant.
func unknownOption(o typedOption, inputs []catalog.Input) []complaint {
	out := []complaint{wrong("option.unknown", "option", o.typed)}
	near := nearProgramOption(o)
	if near == "" {
		best := 1 << 30
		for _, in := range inputs {
			if d := editDistance(squeeze(o.name), squeeze(in.Name)); d < best && (d <= max(2, len(o.name)/3) || startsLike(o.name, in.Name)) {
				near, best = "--"+in.Name, d
			}
		}
	}
	if near != "" {
		out = append(out, wrong("near", "text", near))
	}
	return out
}

// nearProgramOption is the program option o is a slip of (--dataroot, --data_root, -output), or "". Such a slip
// ends every command: without --data-root it would work on another instance than the one that was named.
func nearProgramOption(o typedOption) string {
	name := squeeze(o.name)
	for _, p := range programOptions {
		if q := squeeze(p); p != o.typed && (editDistance(name, q) <= min(2, len(q)/3) || startsLike(name, q)) {
			return p
		}
	}
	return ""
}

// squeeze removes what people get wrong first: capital letters, dashes and underscores.
func squeeze(name string) string {
	return strings.NewReplacer("-", "", "_", "", "*", "").Replace(strings.ToLower(name))
}

// startsLike reports whether one of two names is the beginning of the other (--budget for budget_usd).
func startsLike(a, b string) bool {
	a, b = squeeze(a), squeeze(b)
	return min(len(a), len(b)) >= 3 && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a))
}

// wordTooMany says which word a command does not take, and which command was probably meant.
func wordTooMany(command, extra []string) []complaint {
	is := strings.Join(command, " ")
	out := []complaint{wrong("word.extra", "command", "masamong "+is, "word", extra[0])}
	if near := suggest(is + " " + strings.Join(extra, " ")); near != "" && near != is {
		out = append(out, wrong("near", "text", "masamong "+near))
	}
	return out
}

// optionsOf names the options a command takes.
func optionsOf(command string, inputs []catalog.Input, locale string) string {
	var names []string
	for _, in := range inputs {
		if name := "--" + in.Name; !slices.Contains(programOptions, name) { // --locale is the program's, also where an input has that name
			names = append(names, name)
		}
	}
	command = "masamong " + command
	if len(names) == 0 {
		return fill(locale, wrong("options.none", "command", command))
	}
	return fill(locale, wrong("options.list", "command", command, "options", strings.Join(names, ", ")))
}

// commandWords is how a command is typed.
func commandWords(act string) string {
	if d, ok := catalog.Lookup(act); ok {
		return d.CLI
	}
	_, verb, _ := strings.Cut(act, ".")
	if strings.HasPrefix(act, "admin.") {
		return "admin " + strings.ReplaceAll(verb, ".", " ")
	}
	return verb
}

// say writes complaints out, the hints below what they belong to.
func say(locale string, list []complaint) []string {
	var out []string
	for _, c := range list {
		prefix := "masamong: "
		if c.key == "cli.near" || c.key == "cli.option.quotes" {
			prefix = "  "
		}
		out = append(out, prefix+fill(locale, c))
	}
	return out
}

var messages = sync.OnceValue(i18n.New)

// fill puts what was typed into a message last: it can hold braces, which the catalog takes for its own.
func fill(locale string, c complaint) string {
	args := make([]any, len(c.args))
	for i, a := range c.args {
		if args[i] = a; i%2 == 1 {
			args[i] = fmt.Sprintf("\x00%d\x00", i)
		}
	}
	text := messages().T(locale, c.key, args...)
	for i := 1; i < len(c.args); i += 2 {
		text = strings.ReplaceAll(text, fmt.Sprintf("\x00%d\x00", i), c.args[i])
	}
	return text
}
