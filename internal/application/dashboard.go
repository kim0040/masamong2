package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/launcher"
	"masamong/internal/storage"
)

// The dashboard (the console's Home and top bar) and what needs an operator. The console asks for the whole
// dashboard every 30 seconds and at every event, the alert loop only for the attention list every 5 minutes.
// Both build that list with the same rules (attentionList) from the same reads (readDashboard), so a message to
// the operators and the console never disagree. None of it runs the whole doctor, and only a number that is
// kept until it changes (memorySizes) comes from a pass over the memory.

type attention struct {
	Severity string `json:"severity"` // danger | warn | info
	Key      string `json:"key"`      // locale key under ui.attention.*
	Args     any    `json:"args,omitempty"`
	Route    string `json:"route"`
}

type toolCount struct {
	Tool string `json:"tool"`
	N    int    `json:"n"`
}

// dashboardState is what the attention rules read, and today's numbers beside it.
type dashboardState struct {
	pause    PauseState
	database map[string]any // status entries, as the doctor reports them
	discord  map[string]any
	llm      map[string]any
	broken   bool // the database does not answer, or one of these reads failed

	turns         map[string]int // today's turns by outcome
	byKind        map[string]float64
	spent, budget float64 // this month
	spentToday    float64
	jobs          []map[string]any // open jobs, newest first
	jobsFailed    int
	tools         []toolCount // the tools used most today
	today         string
}

func (s *Service) readDashboard(ctx context.Context, req action.Request, db *storage.Store, lap *laps) dashboardState {
	d := dashboardState{pause: s.pauseState(), turns: map[string]int{}, jobs: []map[string]any{}, tools: []toolCount{}}
	// The dashboard still draws when a section's read fails, but the failure is shown as an attention
	// row instead of a count of zero that reads as a quiet day.
	readFailed := func(section string, err error) {
		d.broken = true
		if s.loggedOnce.first("dashboard-read:" + section) {
			s.Log.Warn("dashboard section unreadable", "section", section, "err", err)
		}
	}
	d.database = map[string]any{"status": "ready", "backend": s.Store.Backend}
	if err := s.Store.Ping(ctx); err != nil {
		d.broken = true
		d.database = map[string]any{"status": "error", "backend": s.Store.Backend, "reason": err.Error()}
	}
	items := s.doctorItems(ctx, req, checkDiscord, checkLLM)
	d.llm, _ = items["llm"].(map[string]any)
	d.discord, _ = items["discord"].(map[string]any)
	if s.Discord() != nil {
		if s.Discord().Connected() {
			d.discord = map[string]any{"status": "ready", "guilds": len(s.Discord().Guilds())}
			if _, name := s.Discord().BotUser(); name != "" {
				d.discord["bot"] = name
			}
		} else if s.Doc().Discord.Enabled {
			d.discord = map[string]any{"status": "error", "reason": "gateway_disconnected"}
		}
	}
	lap.mark("ping_discord")

	d.today = s.Clock.Now().In(s.instanceZone()).Format("2006-01-02")
	if rows, err := db.Reader().Query(`SELECT outcome, COUNT(*) FROM turn_log WHERE lab=0 AND day=? GROUP BY outcome`, d.today); err != nil {
		readFailed("turns", err)
	} else {
		for rows.Next() {
			var o string
			var c int
			if rows.Scan(&o, &c) == nil {
				d.turns[o] = c
			}
		}
		if err := rows.Err(); err != nil {
			readFailed("turns", err)
		}
		rows.Close()
	}
	// the third result only says whether a memory engine exists to count spend: without one nothing was spent
	d.byKind, d.spent, _ = s.monthSpend()
	spendDay := s.Clock.Now().UTC().Format("2006-01-02") // memory_spend days are UTC (store.AddSpend)
	if err := db.Reader().QueryRow(`SELECT COALESCE(SUM(usd),0) FROM memory_spend WHERE day=?`, spendDay).Scan(&d.spentToday); err != nil {
		readFailed("spend", err)
	}
	d.spentToday = s.spendAfterResetDay(spendDay, d.spentToday)
	d.budget = parseUSD(s.Doc().Limits.MonthlyBudgetUSD, 0)
	lap.mark("turns_spend")

	if rows, err := db.Reader().Query(`SELECT id, type, status, checkpoint, updated_at FROM jobs WHERE status IN ('pending','retry_wait','running','leased','paused','failed') ORDER BY updated_at DESC LIMIT 20`); err != nil {
		readFailed("jobs", err)
	} else {
		for rows.Next() {
			var id, typ, st, upd string
			var cp sql.NullString
			if rows.Scan(&id, &typ, &st, &cp, &upd) == nil {
				if st == "failed" {
					d.jobsFailed++
					continue
				}
				d.jobs = append(d.jobs, map[string]any{"id": id, "type": typ, "status": st, "progress": cp.String, "updated_at": upd})
			}
		}
		if err := rows.Err(); err != nil {
			readFailed("jobs", err)
		}
		rows.Close()
	}
	if s.toolUsage() != nil {
		day, _ := s.toolDay()
		if rows, err := db.Reader().Query(`SELECT tool, n FROM tool_usage WHERE day=? AND scope='all' ORDER BY n DESC LIMIT 6`, day); err != nil {
			readFailed("tools", err)
		} else {
			for rows.Next() {
				var tc toolCount
				if rows.Scan(&tc.Tool, &tc.N) == nil {
					d.tools = append(d.tools, tc)
				}
			}
			if err := rows.Err(); err != nil {
				readFailed("tools", err)
			}
			rows.Close()
		}
	}
	lap.mark("jobs_tools")
	return d
}

// attentionList is every rule about what needs an operator, in the order the console shows them.
func (s *Service) attentionList(d dashboardState, lap *laps) []attention {
	att := []attention{}
	if d.pause.All {
		att = append(att, attention{"warn", "paused", nil, "/"})
	}
	if d.broken {
		att = append(att, attention{"danger", "db_error", nil, "/maintenance"})
	}
	if d.llm["status"] != "ready" {
		att = append(att, attention{"danger", "llm_unconfigured", nil, "/connections"})
	}
	switch d.discord["status"] {
	case "error":
		att = append(att, attention{"danger", "discord_down", nil, "/connections"})
	case "disabled":
		att = append(att, attention{"info", "discord_disabled", nil, "/connections"})
	case "ready":
		if s.readsTooLittle() {
			att = append(att, attention{"warn", "content_off", nil, "/connections"})
		}
	}
	if d.budget > 0 && d.spent >= d.budget {
		att = append(att, attention{"danger", "budget_reached", map[string]any{"spent": fmt.Sprintf("%.2f", d.spent), "budget": fmt.Sprintf("%.2f", d.budget)}, "/usage"})
	} else if d.budget > 0 && d.spent >= float64(s.Doc().Limits.AlertPercent())/100*d.budget {
		att = append(att, attention{"warn", "budget_near", map[string]any{"pct": int(100 * d.spent / d.budget)}, "/usage"})
	}
	att = append(att, s.creditAttention(d.spent, d.budget)...)
	att = append(att, s.opsAttention()...)
	att = append(att, s.diskAttention()...)
	lap.mark("ops_attention")
	att = append(att, s.permsAttention()...)
	att = append(att, s.serversAttention()...)
	lap.mark("discord_attention")
	att = append(att, s.reconciliationAttention()...) // quarantined Discord edits/deletes (gateway_health.go)
	att = append(att, s.disasterAttention()...)
	att = append(att, s.stepAttention()...)
	att = append(att, s.changesAttention()...) // edits/deletes the database does not hold (waiting_changes_ops.go)
	if d.jobsFailed > 0 {
		att = append(att, attention{"warn", "jobs_failed", map[string]any{"n": d.jobsFailed}, "/jobs"})
	}
	// Only what stops the bot or loses data is an alert. A tool whose key is missing (disasters without
	// a KMA key) is optional: the tools page marks it, the dashboard does not nag about it.
	if roles := s.unpricedRoles(); len(roles) > 0 {
		att = append(att, attention{"warn", "price_unknown", map[string]any{"roles": strings.Join(roles, ", ")}, "/connections"})
	}
	changed := s.embedModelChanged()
	if changed {
		att = append(att, attention{"warn", "embed_model_changed", nil, "/blocks"})
	}
	att = append(att, s.indexAttention(!changed)...)
	if s.restartPending() {
		att = append(att, attention{"warn", "restart_pending", nil, "/maintenance"})
	}
	lap.mark("other_attention")
	return att
}

// readsTooLittle reports whether the bot is to answer in a room and remember it, and may not read what is written there.
// Without that wish (rooms for commands only, or a memory that is off) reading nothing is a choice.
func (s *Service) readsTooLittle() bool {
	doc := s.Doc()
	if doc.Discord.MessageContent || !doc.Memory.Capture {
		return false
	}
	for g, guild := range doc.Guilds {
		for c := range guild.Channels {
			if r := s.ChannelPolicyFor(g, c).Respond; r == "mention" || r == "always" {
				return true
			}
		}
	}
	return false
}

// attentionItems is the dashboard's attention list without the rest of the dashboard, for the alert loop.
func (s *Service) attentionItems(ctx context.Context) []attention {
	db, err := s.adminDB()
	if err != nil {
		return nil
	}
	lap := s.laps(withBackgroundRead(ctx), "alerts")
	defer lap.done()
	return s.attentionList(s.readDashboard(ctx, action.Request{}, db, lap), lap)
}

func (s *Service) dashboardOverview(ctx context.Context, req action.Request) action.Result {
	db, err := s.adminDB()
	if err != nil {
		return s.adminDBFail(req, err)
	}
	lap := s.laps(ctx, "dashboard")
	defer lap.done()
	d := s.readDashboard(ctx, req, db, lap)
	att := s.attentionList(d, lap)
	memory := s.doctorItems(ctx, req, checkMemory)["memory"]
	sizes := map[string]int{}
	if eng, err := s.MemoryEngine(); err == nil {
		if size, err := s.memorySizes(eng); err == nil {
			sizes = size.counts
		}
	}
	lap.mark("memory")
	recent := s.turnsAction(ctx, action.Request{Action: "turns.list", Input: json.RawMessage(`{"limit":6}`)}).Output["turns"]
	lap.mark("recent_turns")

	month := map[string]any{"spent_usd": d.spent, "budget_usd": d.budget, "by_kind": d.byKind}
	if credit := s.providerCredit(); len(credit) > 0 {
		month["key_credit"] = credit
	}
	if reset, ok := s.activeSpendReset(s.Clock.Now()); ok {
		month["reset"] = spendResetInfo(reset)
	}
	return action.OK(req, map[string]any{
		"instance": s.Doc().Instance.ID, "version": s.version(), "revision": s.Revision(),
		"uptime_sec": int(time.Since(startedAt).Seconds()), "pause": d.pause,
		"status": map[string]any{
			"daemon":  map[string]any{"status": "ready"},
			"discord": d.discord,
			"db":      d.database,
			"llm":     d.llm,
			"memory":  memory,
			"jobs":    map[string]any{"status": ternary(d.jobsFailed > 0, "degraded", "ready"), "running": len(d.jobs), "failed": d.jobsFailed},
		},
		"attention": att,
		"checklist": s.checklist(db, sizes),
		"today":     map[string]any{"day": d.today, "turns": d.turns, "cost_usd": d.spentToday},
		"month":     month,
		"jobs":      d.jobs,
		"top_tools": d.tools,
		"recent":    recent,
		"memory":    sizes,
	})
}

func ternary[T any](c bool, a, b T) T {
	if c {
		return a
	}
	return b
}

// checklist items are computed from real state, never from "the button was pressed".
func (s *Service) checklist(db *storage.Store, memCounts map[string]int) []map[string]any {
	num := func(q string, args ...any) int {
		var n int
		// a failed count leaves the item unchecked; the dashboard's own reads report a broken database
		_ = db.Reader().QueryRow(q, args...).Scan(&n)
		return n
	}
	llmReady := false
	for _, role := range []string{"response", "planner"} {
		if m, ok := modelOf(s.Doc(), role); ok {
			if st, ok := s.Registry().Status(m.Provider); ok && st.Configured {
				llmReady = true
			}
		}
	}
	roomReady := false
	for _, g := range s.Doc().Guilds {
		for _, c := range g.Channels {
			if c.Respond != "" && c.Respond != "off" {
				roomReady = true
			}
		}
	}
	intOf := func(k string) int { return memCounts[k] }
	anyLimits := false
	for _, t := range s.Doc().Tools {
		if t.Limits.PerDay > 0 || t.Limits.PerUserPerDay > 0 || t.Limits.PerChannelPerDay > 0 || t.Limits.CooldownSec > 0 {
			anyLimits = true
		}
	}
	backups, _ := os.ReadDir(s.backupDir()) // no readable directory means no backup yet: the item stays unchecked
	budgetReviewed := s.Doc().Limits.MonthlyBudgetUSD != config.Default("", "").Limits.MonthlyBudgetUSD
	var ack map[string]bool
	_, _ = s.kvGet("checklist:ack", &ack) // optional: without the acknowledgements those two items just stay unchecked
	items := []map[string]any{
		{"id": "model_key", "done": llmReady, "route": "/connections"},
		{"id": "discord", "done": s.Discord() != nil && s.Discord().Connected(), "route": "/connections"},
		{"id": "first_room", "done": roomReady, "route": "/rooms"},
		{"id": "test_chat", "done": num(`SELECT COUNT(*) FROM turn_log WHERE outcome='answered'`) > 0, "route": "/lab"},
	}
	if !s.practice { // the practice service never starts by itself
		if st := s.startsWithComputer(); st.Supported {
			items = append(items, map[string]any{"id": "autostart", "done": st.Enabled && st.Linger != "off", "route": "/maintenance"})
		}
	}
	return append(items, []map[string]any{
		{"id": "import", "done": intOf("observations") > 0, "route": "/blocks?import=1"},
		{"id": "index", "done": intOf("leaves_embedded") > 0, "route": "/blocks"},
		{"id": "tool_limits", "done": anyLimits || ack["tool_limits"], "route": "/tools"},
		{"id": "budget", "done": budgetReviewed || ack["budget"], "route": "/usage"},
		{"id": "backup", "done": len(backups) > 0, "route": "/maintenance"},
	}...)
}

// startsWithComputer is how Masamong starts with the computer. The answer is kept: on Windows it takes a run of
// reg.exe, and an open console asks for the dashboard every 30 seconds.
func (s *Service) startsWithComputer() launcher.Autostart {
	st, _ := s.startup.get("now", func() (launcher.Autostart, bool, error) {
		if s.hooks.autostart != nil {
			return s.hooks.autostart(), true, nil
		}
		return launcher.AutostartStatus(s.DataRoot), true, nil
	})
	return st
}
