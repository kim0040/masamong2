package application

import (
	"strings"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/tools"
)

// What a member of a server reads about a tool or a command: its name in their language instead of its id,
// how to write a command that was sent without its words, and no advice only an operator can follow.

// toolName is the tool's name in locale, the one the console shows. An operator's own tool goes by its first
// command word; without one, by its id.
func (s *Service) toolName(locale, id string) string {
	if v := consoleWord(locale, "tool."+id); v != "" {
		return v
	}
	if r, ok := tools.Find(s.toolRegistry(), id); ok && len(r.Aliases) > 0 {
		return r.Aliases[0]
	}
	return id
}

// providerName is the name the console shows for a service of this kind; without one, kind itself.
func providerName(locale, kind string) string {
	return orDefault(consoleWord(locale, "conn.provider."+strings.ToLower(kind)), kind)
}

// FeatureName is the name the console shows for one of the doctor's items; without one, the item's id.
func FeatureName(locale, item string) string {
	return orDefault(consoleWord(locale, "feature."+item), item)
}

// StateName is the console's word for the status of one of the doctor's items.
func StateName(locale, status string) string {
	return orDefault(consoleWord(locale, "state."+status), status)
}

// consoleWord is one of the console's own texts, or "".
func consoleWord(locale, key string) string {
	c := uiCatalog()
	v, _ := c.Lookup(c.Resolve(locale), key)
	return v
}

// paramWords says an operator tool's inputs in the words the operator described them with.
func (s *Service) paramWords(tool string, names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = name
		for _, p := range s.Doc().Tools[tool].Params {
			if p.Name == name && strings.TrimSpace(p.Description) != "" {
				out[i] = strings.TrimSpace(p.Description)
			}
		}
	}
	return out
}

// forOperator reports whether the answer goes to somebody who can change the settings: the console, the command
// line, or an operator in Discord.
func (s *Service) forOperator(req action.Request) bool {
	return req.Invoker == nil || s.IsOperator(req.Invoker.UserID)
}

// setupMsg is the sentence about something that is not set up: how to set it up for who can, else that it is
// not ready.
func (s *Service) setupMsg(req action.Request, key string, args ...any) string {
	if s.forOperator(req) {
		return s.msg(req, key, args...)
	}
	return s.msg(req, "tool.not_ready")
}

// adminsTurnOn reports whether a server manager can turn on saving messages in Discord: not while the whole bot
// saves none, or when only operators may change it.
func (s *Service) adminsTurnOn() bool {
	d := s.Doc()
	return d.Memory.Capture && d.Access.GuildAdminsAllowed()
}

// commandWord is how the person who asked calls the command called name (its canonical name): "/알림목록" after a
// slash command, or where typed commands are not read; else "!알림목록", with the word the operator set for it.
func (s *Service) commandWord(req action.Request, name string) string {
	d, inv := s.Doc().Discord, req.Invoker
	read := d.MessageContent || inv != nil && (inv.Via == "command" || inv.GuildID == "") // they just typed one; DMs need no intent
	if d.CommandPrefix == "" || !read || inv != nil && inv.Slash {
		return "/" + orDefault(s.commandText(req.Locale, name, "name"), name)
	}
	return d.CommandPrefix + s.commandAlias(req.Locale, name)
}

// commandArgs are the commands named in key's text, each with the word this person calls it by (commandWord).
func (s *Service) commandArgs(req action.Request, key string) []any {
	var args []any
	for _, name := range s.I18n.CommandsIn(key) {
		args = append(args, "/"+name, s.commandWord(req, name))
	}
	return args
}

// commandAlias is the first word that runs the command after the prefix. The words an operator sets replace
// those of the first command on a tool (discord.PrefixTable).
func (s *Service) commandAlias(locale, name string) string {
	if menu := s.commandMenu.Load(); menu != nil {
		first := map[string]bool{}
		for _, h := range *menu {
			if h.Name == name && !first[h.Action] {
				if r, ok := tools.Find(s.toolRegistry(), h.Action); ok && len(r.Aliases) > 0 {
					return r.Aliases[0]
				}
			}
			first[h.Action] = true
		}
	}
	word, _, _ := strings.Cut(s.commandText(locale, name, "aliases"), ",")
	return orDefault(strings.TrimSpace(word), name)
}

// wordsNeeded are the tools whose command says nothing without its words ("!검색"): the input that is missing
// then, the command, and the sentence that shows how to write it.
var wordsNeeded = map[string]struct{ input, command, key string }{
	"search.web":      {"query", "search", "usage.search"},
	"places.search":   {"query", "places", "usage.places"},
	"finance.quote":   {"symbol", "quote", "usage.quote"},
	"images.generate": {"prompt", "image", "usage.image"},
	"polls.create":    {"question", "poll", "usage.poll"},
}

// checkWords refuses a command sent without its words before it counts toward the tool's limits.
func (s *Service) checkWords(req action.Request) *action.Result {
	need, ok := wordsNeeded[req.Action]
	if !ok || req.Invoker == nil || req.Invoker.Via != "command" || strings.TrimSpace(strVal(inputMap(req), need.input, "")) != "" {
		return nil
	}
	res := s.refuse(req, errcode.InvalidInput, need.key, "command", s.commandWord(req, need.command))
	return &res
}

// inputErrors are the sentences that tell the person how to write what they asked for.
var inputErrors = map[string]bool{
	"fx.invalid_currency": true, "fx.invalid_amount": true, "fx.unsupported_currency": true,
	"usage.search": true, "usage.places": true, "usage.quote": true, "usage.image": true, "usage.poll": true, "tool.missing_params": true,
	"fortune.bad_date": true, "fortune.bad_birth_time": true, "fortune.bad_gender": true, "fortune.bad_sign": true, "fortune.bad_time": true,
	"notices.need_school": true, "notices.bad_school": true, "notices.bad_degree": true, "notices.bad_grade": true, "notices.bad_topic": true,
	"notices.need_university": true, "notices.bad_university": true,
	"prefs.bad_language": true, "prefs.bad_timezone": true, "prefs.quiet_pair": true, "prefs.region_long": true,
	"access.bad_op": true, "access.bad_mode": true, "access.need_user": true, "access.bad_id": true,
	"privacy.scope_unknown": true,
}

// IsInputError reports whether res tells the person how to write the command (words that are missing, a value that
// cannot be used). It is an answer: no chat turn carries on from it, and after a slash command only the person who
// typed sees it.
func IsInputError(res action.Result) bool {
	return !res.OK && res.Error != nil && res.Error.Code == errcode.InvalidInput && inputErrors[res.Error.MessageKey]
}
