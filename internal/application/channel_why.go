package application

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/i18n"
	"masamong/internal/tools"
)

// channels.why: what keeps the bot silent in a room, for an operator who asks why it does not answer
// there. It calls the functions a message goes through on its way to an answer (GuildAllowed,
// ChannelPolicyFor, Paused, chatOpen, the reply limits) instead of repeating their rules. It judges the
// room only: whether one message called the bot depends on that message, so those rules are notes.

// whyGate is one reason. blocks: nothing is answered here while it holds; else some messages are not.
type whyGate struct {
	Key    string         `json:"key"` // why.<key> in the console's texts
	Blocks bool           `json:"blocks"`
	Args   map[string]any `json:"args,omitempty"`
	Route  string         `json:"route"` // where it is changed
}

// whyNameDays is how far back messages that only named the bot are counted.
const whyNameDays = 30

func (s *Service) channelsWhy(ctx context.Context, req action.Request) action.Result {
	in := inputMap(req)
	g, c := strVal(in, "guild_id", ""), strVal(in, "channel_id", "")
	if g == "" || c == "" {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "guild_id and channel_id required", nil)
	}
	gates := s.roomGates(ctx, req, g, c)
	silent := slices.ContainsFunc(gates, func(w whyGate) bool { return w.Blocks })
	locale := uiCatalog().Resolve(orDefault(req.Locale, s.alertLocale()))
	list := make([]map[string]any, len(gates))
	for i, w := range gates {
		list[i] = map[string]any{"key": w.Key, "blocks": w.Blocks, "args": w.Args, "route": w.Route, "text": whyText(uiCatalog(), locale, w)}
	}
	return action.OK(req, map[string]any{"silent": silent, "gates": list, "scope": uiCatalog().T(locale, "why.scope")})
}

func whyText(c *i18n.Catalog, locale string, w whyGate) string {
	kv := make([]any, 0, 2*len(w.Args))
	for k, v := range w.Args {
		if perms, ok := v.([]string); ok {
			names := make([]string, len(perms))
			for i, p := range perms {
				names[i] = c.T(locale, "perm."+p)
			}
			v = strings.Join(names, ", ")
		}
		kv = append(kv, k, v)
	}
	return c.T(locale, "why."+w.Key, kv...)
}

// roomGates lists what holds for this room now, in the order a message meets it, the notes last.
func (s *Service) roomGates(ctx context.Context, req action.Request, g, c string) []whyGate {
	gates := []whyGate{}
	block := func(key, route string, args map[string]any) { gates = append(gates, whyGate{key, true, args, route}) }
	note := func(key, route string, args map[string]any) { gates = append(gates, whyGate{key, false, args, route}) }
	room := "/rooms/" + g + "/" + c
	doc := s.Doc()

	items := s.doctorItems(ctx, req, checkDiscord, checkLLM)
	state := func(item string) string {
		m, _ := items[item].(map[string]any)
		st, _ := m["status"].(string)
		return st
	}
	switch state("discord") {
	case "disabled":
		block("discord_off", "/connections", nil)
	case "ready", "degraded":
	default:
		block("discord_down", "/connections", nil)
	}
	if !s.GuildAllowed(g) {
		block("server_pending", "/rooms?view=servers", nil)
	}
	if missing, known := s.missingPerms(g, c); known && len(missing) > 0 {
		// a plain reply needs no embeds
		blocks := slices.ContainsFunc(missing, func(p string) bool { return p != "embed_links" })
		gates = append(gates, whyGate{"perms", blocks, map[string]any{"missing": missing}, room + "?tab=access"})
	}
	pol := s.ChannelPolicyFor(g, c)
	if pol.Respond != "mention" && pol.Respond != "always" {
		block("respond_"+pol.Respond, room+"?tab=behavior", nil) // off, command
	}
	if s.Paused(g, c) {
		scope, route := s.pauseScope(g, c), room
		if scope == "all" {
			route = "/"
		}
		block("paused_"+scope, route, nil)
	}
	here := ChatInput{GuildID: g, ChannelID: c, DryRun: true} // DryRun: the pause has its own line
	switch err := s.chatOpen(here); {
	case errors.Is(err, ErrChatDisabled):
		block("chat_off", "/tools/chat.respond", nil)
	case errors.Is(err, ErrChatBudget):
		block("budget", "/usage", nil)
	}
	if dec, ok := s.replyLimit(g, c); ok && !dec.OK {
		block("limit_"+dec.Scope, "/tools/chat.respond", map[string]any{"used": dec.Used, "limit": dec.Limit})
	}
	if state("llm") != "ready" {
		block("no_model", "/connections", nil)
	}

	switch {
	case pol.Respond != "mention" && pol.Respond != "always":
	case !doc.Discord.MessageContent: // only a mention comes with its words: the rules about names never apply
		note("content_off", "/connections", nil)
	case pol.Respond == "mention":
		note("mention", room+"?tab=behavior", nil)
		switch pol.NameCall {
		case "off":
			n, _ := s.namesUnanswered(g, c)
			key := "name_off"
			if n > 0 {
				key = "name_off_n"
			}
			note(key, room+"?tab=behavior", map[string]any{"n": n, "days": whyNameDays})
		case "addressed":
			note("name_judged", room+"?tab=behavior", nil)
		}
	default:
		note("to_someone", room+"?tab=behavior", nil)
	}
	if n := len(doc.Access.BlockedUsers) + len(doc.Guilds[g].BlockedUsers); n > 0 {
		note("blocked_people", "/people", map[string]any{"n": n})
	}
	if id, ok := s.lastTurnFailed(ctx, g, c); ok {
		note("last_failed", "/turns?id="+id, nil)
	}
	return gates
}

// pauseScope is which switch pauses a room that Paused calls paused: all, guild or channel.
func (s *Service) pauseScope(g, c string) string {
	switch st := s.pauseState(); {
	case st.All:
		return "all"
	case st.Guilds[g]:
		return "guild"
	}
	return "channel"
}

// replyLimit is what the reply limits say about this room now, without taking a reply from them. The
// limits per person cannot be judged for a room.
func (s *Service) replyLimit(g, c string) (tools.Decision, bool) {
	r, ok := tools.Find(s.toolRegistry(), "chat.respond")
	u := s.toolUsage()
	if !ok || u == nil {
		return tools.Decision{}, false
	}
	day, now := s.toolDay()
	dec, err := u.Peek(day, now, r.ID, r.Limits, tools.Caller{Channel: channelKeyOf(&action.Invoker{Via: "reply", GuildID: g, ChannelID: c})})
	return dec, err == nil
}

// namesUnanswered counts the messages that only named the bot and got no answer because name_call is off.
func (s *Service) namesUnanswered(g, c string) (n int, err error) {
	db, err := s.adminDB()
	if err != nil {
		return 0, err
	}
	since := s.Clock.Now().UTC().AddDate(0, 0, -whyNameDays).Format(time.RFC3339)
	err = db.Reader().QueryRow(`SELECT COUNT(*) FROM conversation_log WHERE guild_id=? AND channel_id=? AND created_at>=? AND kind=? AND decision=?`,
		g, c, since, convNameCall, convNameOff).Scan(&n)
	return n, err
}

// lastTurnFailed is the room's newest real turn when it ended in an error.
func (s *Service) lastTurnFailed(ctx context.Context, g, c string) (id string, failed bool) {
	db, err := s.adminDB()
	if err != nil {
		return "", false
	}
	var outcome string
	err = db.Reader().QueryRowContext(ctx, `SELECT id, outcome FROM turn_log WHERE guild_id=? AND channel_id=? AND lab=0 ORDER BY at DESC LIMIT 1`, g, c).Scan(&id, &outcome)
	return id, !errors.Is(err, sql.ErrNoRows) && err == nil && outcome == "error"
}
