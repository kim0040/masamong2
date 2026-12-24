package catalog

import (
	"slices"
	"strings"
)

// Kind is what an input holds. The command line turns a typed value into it, and refuses one that is none of it
// before a command that costs money or changes something runs.
type Kind int

const (
	Text  Kind = iota // as it was typed, also when it looks like a number
	YesNo             // a yes or no
	Whole             // a whole number
	USD               // an amount in US dollars, sent as text
	List              // texts: a JSON list, or one text with commas between them
	JSON              // a JSON object or list
)

// Input is one named value an Action reads from the console or the command line.
type Input struct {
	Name string // a * at the end stands for a family of names (feature_*)
	Kind Kind
	// Empty: an empty value means something here, such as "take the setting away" or "no note". Everywhere else the
	// Action would take it for "not given" and work on more than was meant: every room, the default budget.
	Empty bool
	// Default: the word "default" is taken too; it goes back to what the program sets itself.
	Default bool
	// Objects: the items of a List may be objects.
	Objects bool
	// Yes and No are the texts the Action reads for a YesNo; without them it reads a JSON boolean.
	Yes, No string
}

// Inputs is what Action id reads, in the order it is declared. An Action without an entry reads nothing.
func Inputs(id string) []Input {
	return slices.Clone(actionInputs[id])
}

// Is reports whether in is the input called name.
func (in Input) Is(name string) bool {
	if family, ok := strings.CutSuffix(in.Name, "*"); ok {
		return strings.HasPrefix(name, family) && name != family
	}
	return in.Name == name
}

func inputsOf(kind Kind, names []string) []Input {
	out := make([]Input, len(names))
	for i, n := range names {
		out[i] = Input{Name: n, Kind: kind}
	}
	return out
}

func text(names ...string) []Input   { return inputsOf(Text, names) }
func yesNo(names ...string) []Input  { return inputsOf(YesNo, names) }
func whole(names ...string) []Input  { return inputsOf(Whole, names) }
func usd(names ...string) []Input    { return inputsOf(USD, names) }
func list(names ...string) []Input   { return inputsOf(List, names) }
func object(names ...string) []Input { return inputsOf(JSON, names) }

func change(in []Input, fn func(*Input)) []Input {
	for i := range in {
		fn(&in[i])
	}
	return in
}

func empty(in []Input) []Input     { return change(in, func(i *Input) { i.Empty = true }) }
func orDefault(in []Input) []Input { return change(in, func(i *Input) { i.Default = true }) }
func objects(in []Input) []Input   { return change(in, func(i *Input) { i.Objects = true }) }

// says is a yes or no that the Action reads as one of two texts.
func says(yes, no string, names ...string) []Input {
	return change(yesNo(names...), func(i *Input) { i.Yes, i.No = yes, no })
}

func all(parts ...[]Input) []Input { return slices.Concat(parts...) }

// actionInputs declares what each Action reads. The command line refuses every other option of a command that costs
// money or changes something, so an input an Action starts to read belongs here as well
// (TestActionsReadWhatTheCatalogDeclares in tools/codemap compares the two).
var actionInputs = map[string][]Input{
	"access.policy": all(text("guild_id", "approve", "revoke", "block", "unblock"),
		empty(list("servers", "blocked_users", "operators")), yesNo("server_approval", "guild_admins")),
	"activity.ranking":            text("scope", "period"),
	"admin.prefs.set":             object("prefs"),
	"agent.simulate":              all(object("plan"), text("fixture")),
	"audit.list":                  all(text("action", "actor", "guild_id", "via", "result", "since", "until"), whole("before_id", "limit")),
	"backup.delete":               text("name"),
	"backup.restore":              all(text("name", "confirm"), says("true", "false", "restart")),
	"backup.restoreDryRun":        all(text("name", "path"), yesNo("wait")),
	"backup.verify":               all(text("name", "path"), yesNo("wait")),
	"channels.attachments.add":    text("guild_id", "channel_id", "id", "path", "source_path", "filename", "mime", "purpose"),
	"channels.attachments.remove": text("guild_id", "channel_id", "id", "attachment_id"),
	"channels.configure": all(text("guild_id", "id", "channel_id", "respond", "persona_ref", "logging_level"), whole("logging_retain"),
		yesNo("capture"), says("on", "off", "memory_use", "disaster_alerts", "update_news"), empty(text("rules")), object("watch_level")),
	"channels.invite":      text("guild_id"),
	"channels.leave":       all(text("guild_id"), yesNo("confirm")),
	"channels.ops_log":     all(text("guild_id", "channel_id", "id"), whole("limit")),
	"channels.permissions": text("guild_id", "channel_id"),
	"channels.view.attach": text("guild_id", "channel_id", "id", "block_id"),
	"channels.view.detach": text("guild_id", "channel_id", "id", "block_id"),
	"channels.view.show":   text("guild_id", "channel_id", "id"),
	"channels.why":         text("guild_id", "channel_id"),
	"chat.respond": all(text("message", "guild_id", "channel_id", "speaker", "speaker_id", "persona_ref", "ranking"),
		empty(text("draft_style", "draft_rules")), yesNo("detail")),
	"config.apply":            all(configDocument(), whole("base_revision")),
	"config.changes":          whole("from", "to"),
	"config.diff":             configDocument(),
	"config.patch":            all(object("ops"), whole("base_revision"), yesNo("dry_run")),
	"config.rollback":         whole("revision"),
	"config.snapshot":         all(text("name"), empty(text("note"))),
	"config.snapshot.delete":  text("id"),
	"config.snapshot.restore": all(text("id"), yesNo("dry_run")),
	"config.validate":         configDocument(),
	"conversation.log":        all(text("guild_id", "channel_id"), whole("days", "limit")),
	"disasters.alerts":        yesNo("areas"),
	"disasters.query":         all(whole("days"), text("fixture")),
	"discord.check":           yesNo("apply"),
	"eval.run":                all(list("modes"), whole("limit", "top_k"), yesNo("dry_run")),
	"eval.runs":               text("id"),
	"events.timeline":         all(text("guild_id", "channel_id", "query", "from", "to"), list("rooms"), whole("limit")),
	"feedback.summary":        whole("days"),
	"finance.fx":              all(text("amount", "currency", "base", "home", "locale_tag"), list("symbols")),
	"finance.quote":           all(text("symbol", "fixture"), yesNo("krw")),
	"fortune.query":           text("what", "sign"),
	"fortune.subscribe":       text("user_id", "op"),
	"images.generate": all(text("prompt", "aspect_ratio", "guild_id", "channel_id", "user_id", "memory_detail"), list("subjects"),
		whole("timeout_sec", "queue_wait_sec"), yesNo("dry_run")),
	"imports.preview": text("source", "path", "room", "export_locale"),
	"imports.start": all(text("source", "path", "room", "collection", "timezone", "export_locale", "merge_into"),
		empty(text("label")), list("rooms")),
	"instance.reset":       all(text("confirm"), yesNo("backup", "delete_keys")),
	"jobs.cancel":          text("id"),
	"jobs.get":             text("id"),
	"jobs.retry":           text("id"),
	"lab.review":           all(text("verdict", "channel_key", "delete"), empty(text("question", "answer", "note")), empty(list("tags")), object("meta")),
	"lab.reviews":          whole("limit"),
	"memory.backfill":      all(text("guild_id", "channel_id"), yesNo("status")),
	"memory.blocks.delete": text("source_room", "block_id", "id", "source", "confirm"),
	"memory.blocks.list":   yesNo("message_vectors_estimate"),
	"memory.blocks.prepare": all(text("source_room", "block_id", "id", "source", "mode"), usd("budget_usd"), whole("limit"),
		yesNo("dry_run", "background")),
	"memory.blocks.show": text("source_room", "block_id", "id"),
	"memory.blocks.update": all(text("source_room", "block_id", "id", "source", "label"), empty(text("note", "mode")), empty(usd("budget_usd")),
		yesNo("auto_update", "discard_batch")),
	"memory.episodes.extract": all(text("source_room", "block_id", "id", "source"), usd("budget_usd"), whole("limit"), yesNo("dry_run", "run_now")),
	"memory.episodes.forget":  text("id", "episode_id", "guild_id", "channel_id", "room"),
	"memory.episodes.list":    all(text("guild_id", "channel_id", "room", "status"), whole("limit")),
	"memory.episodes.show":    text("id", "episode_id"),
	"memory.mine.forget":      text("guild_id", "user_id", "scope", "confirm"),
	"memory.mine.show":        text("guild_id", "user_id"),
	"memory.people.backfill": all(text("guild_id", "mode", "provider", "model", "since", "until", "run_id", "confirm"), list("rooms"),
		usd("budget_usd"), yesNo("requeue_unknown")),
	"memory.people.backfill.review": text("guild_id", "run_id"),
	"memory.person.hide":            text("guild_id", "user_id", "claim_id"),
	"memory.reindex":                all(list("rooms"), usd("budget_usd"), whole("limit"), yesNo("dry_run")),
	"memory.review":                 all(text("leaf_id", "kind"), empty(text("note"))),
	"memory.reviews":                text("kind"),
	"memory.search":                 all(text("query", "q", "guild_id", "channel_id", "ranking"), list("rooms", "targets"), whole("top_k")),
	"memory.state.show":             text("guild_id", "channel_id"),
	"memory.summaries.rewrite":      all(list("rooms"), usd("budget_usd"), whole("limit"), yesNo("dry_run", "background")),
	"messages.search":               all(text("query", "q", "guild_id", "channel_id"), list("rooms"), whole("top_k")),
	"migration.apply":               all(text("path"), yesNo("confirm")),
	"models.embed_width":            all(whole("dimensions"), text("direction"), yesNo("include_embed", "reindex")),
	"models.list":                   all(text("provider", "role", "filter"), yesNo("refresh")),
	"models.recommend":              all(text("provider"), object("picks"), yesNo("apply", "include_embed", "reindex", "refresh")),
	"models.select":                 all(text("role", "provider", "model"), yesNo("clear", "include_embed")),
	"models.test_vision":            all(text("provider", "model"), yesNo("confirm_cost")),
	"notices.subscribe":             all(text("user_id", "kind", "op"), list("sources")),
	"participation.mode":            all(text("guild_id", "channel_id", "mode", "review"), empty(text("verdict")), whole("limit")),
	"people.merge":                  all(text("name"), list("aliases"), yesNo("remove")),
	"people.servers":                text("guild_id", "user_id", "q"),
	"personas.apply":                all(text("id", "persona_ref", "guild_id", "channel_id"), list("targets")),
	"places.search":                 all(text("query"), whole("size")),
	"polls.close":                   all(text("id", "scope"), whole("base_revision"), yesNo("latest")),
	"polls.create": all(text("question", "id", "scope", "options_text"), objects(list("options")), list("option_ids"),
		whole("duration_hours", "max_select"), yesNo("allow_multiselect")),
	"polls.result":          text("id"),
	"polls.vote":            all(text("id", "scope", "participant", "option_ids_text"), list("option_ids"), whole("base_revision"), yesNo("latest")),
	"preferences.set":       all(text("user_id"), empty(text("locale", "timezone", "quiet_start", "quiet_end", "weather_region")), yesNo("reset")),
	"privacy.consent":       all(text("user_id", "scope", "decision"), yesNo("confirmed")),
	"providers.add":         text("id", "kind", "host", "base_url", "api"),
	"providers.credentials": text("id", "credential_ref", "expect_host", "secret", "value"), // the last two only to say that no key goes here
	"providers.remove":      text("id"),
	"providers.test":        all(text("id", "provider", "confirm_chat_model"), yesNo("list_only")),
	"reminders.update":      all(text("user_id", "guild_id", "channel_id", "id", "op", "status"), whole("limit")),
	"reports.create":        whole("days"),
	"room.style.build":      all(text("guild_id", "channel_id"), yesNo("dry_run")),
	"room.style.decide":     all(text("guild_id", "channel_id", "decision"), whole("version")),
	"room.style.preview":    all(text("guild_id", "channel_id", "message"), whole("version")),
	"room.style.show":       text("guild_id", "channel_id"),
	"runtime.autostart.set": yesNo("enabled"),
	"runtime.drain":         yesNo("draining", "enabled"),
	"runtime.history":       whole("days"),
	"runtime.logs":          all(text("level", "q"), whole("limit", "after_id")),
	"runtime.pause":         all(yesNo("paused"), text("scope", "guild_id", "channel_id"), empty(text("reason"))),
	"schedules.run":         text("id"),
	"search.web":            all(text("query", "topic", "depth", "fresh", "provider"), list("queries"), whole("size", "pages")),
	"serverlog.test":        text("guild_id"),
	"setup.resume":          text("instance", "locale", "timezone", "backend", "db_backend", "dsn_ref"),
	"stats.export":          all(text("from", "to"), yesNo("reset_id")),
	"stats.quality":         whole("days"),
	"stats.rollup":          all(text("group", "since"), yesNo("force")),
	"stats.series":          whole("days"),
	"stats.weekly":          text("guild_id", "channel_id"),
	"storage.migrate":       all(text("to", "sqlite_file", "dsn_ref", "switch"), yesNo("confirm")),
	"storage.status":        yesNo("counts"),
	"summaries.channel": all(text("guild_id", "channel_id"), whole("look_back", "min_messages", "max_chars", "max_tokens", "increment_max"),
		yesNo("refresh", "saved")),
	"tools.configure": all(text("id", "guild_id", "channel_id"), orDefault(yesNo("enabled", "chat", "commands")),
		empty(list("aliases")), empty(text("description", "route")), text("defaults"),
		orDefault(whole("per_day", "per_user_per_day", "per_channel_per_day", "cooldown_sec"))),
	"tools.test":      text("id", "input"),
	"trace.show":      text("id"),
	"transfer.recent": all(text("universities"), whole("days", "limit")),
	"turns.get":       text("id"),
	"turns.list": all(text("guild_id", "channel_id", "outcome", "tool", "lab", "since", "before", "signal", "rated", "mark", "kind",
		"memory_state", "preset"), whole("limit", "days", "min_ms"), yesNo("tools_only")),
	"turns.mark":        text("id", "verdict"),
	"turns.marks":       whole("days"),
	"turns.sample":      all(whole("n", "days"), text("lab", "kind"), yesNo("include_marked")),
	"updates.apply":     text("confirm"),
	"updates.notes":     all(text("version", "audience"), yesNo("previous")),
	"updates.subscribe": all(text("user_id", "op"), yesNo("enabled")),
	"usage.models":      text("period"),
	"usage.period":      text("period"),
	"usage.reset":       yesNo("undo"),
	"weather.query":     all(text("region", "region_source", "source", "fixture"), whole("nx", "ny", "day_offset")),
	"web.read":          all(text("url"), whole("max_chars")),
}

// configDocument is a whole configuration, or the fields of the short settings form (form=operator).
func configDocument() []Input {
	return all(text("yaml", "form", "default_locale", "timezone", "response_provider", "response_model"),
		usd("monthly_budget_usd", "per_request_budget_usd"), whole("max_external_attempts"), yesNo("feature_*"))
}
