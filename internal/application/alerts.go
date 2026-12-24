package application

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/i18n"
	"masamong/locales"
)

// Operator alerts: the console's "needs attention" list reaches the operators (access.operators) as a
// Discord direct message, so a failed backup, a rejected key, the budget running out or a crash is not
// only visible to someone who happens to open the console.
//
// Every alertEvery the scheduler compares the list with what was already sent (admin_state
// alerts:sent) and sends only new items, in one message. An item that clears and returns within
// alertFlap is not sent again; a danger item still open after alertRepeat is sent once more. For an item the
// operators can only wait out, its end is sent as well (alertEnd). Things that happen once (the service
// restarting after a crash) are queued (alerts:queue) and go out with the next message, after Discord
// connects. The end of a long Discord outage is one of them; a connection that keeps failing sends at most
// one such message in alertFlap. Nothing is sent in practice mode or while alerts.discord is off.
//
// No process lock is held while the store or Discord works: the queue is changed in write transactions
// (kvUpdate), and a tick removes from it only the events its message carried, so an event queued while
// it sends goes out with the next one.

const (
	alertEvery      = 5 * time.Minute
	alertStartDelay = 2 * time.Minute // let Discord connect and the first index pass settle
	alertFlap       = time.Hour
	alertRepeat     = 24 * time.Hour
	alertForget     = 24 * time.Hour
	alertMaxLines   = 12
	alertMaxQueued  = 20
)

// Queued alert keys (attention.* strings in the console catalog).
const (
	alertCrash        = "crash_restarted"
	alertMemoryScope  = "memory_scope"
	alertDeliveryPerm = "delivery_permission" // a reply could not be posted: the bot lacks a right in a channel
	alertOutage       = "discord_outage"      // Discord could not be reached for a while; sent when it is over
	alertStuck        = "discord_stuck"       // the service restarted because its connection to Discord hung
)

// Attention items not worth a message: the operator did them on purpose, Discord itself is the
// problem (no message could arrive; its end is told, alertOutage), or nothing is wrong (the backup of a new
// version is being made).
var alertSkip = map[string]bool{
	"paused": true, "restart_pending": true, "restore_pending": true, "restore_done": true,
	"discord_down": true, "discord_disabled": true, "content_off": true, "upgrade_backup_running": true,
}

var severityRank = map[string]int{"info": 0, "warn": 1, "danger": 2}

type alertEvent struct {
	// ID tells events apart that are otherwise equal (same key, arguments and second), so a send removes
	// from the queue only the ones it carried. Events queued before it existed have none.
	ID   string         `json:"id,omitempty"`
	Key  string         `json:"key"`
	Args map[string]any `json:"args,omitempty"`
	At   string         `json:"at"`
}

type alertSent struct {
	At   string `json:"at"`             // last sent
	Gone string `json:"gone,omitempty"` // when it cleared
}

// alertDelivery is the last attempt, for the console.
type alertDelivery struct {
	At     string `json:"at"`
	Items  int    `json:"items"`
	Sent   int    `json:"sent"`   // operators reached
	Failed int    `json:"failed"` // operators not reached
	Reason string `json:"reason,omitempty"`
	Test   bool   `json:"test,omitempty"`
	// Attempt numbers the attempts of one run in the order they started, so one that ends after a later
	// one does not replace it as the last; Run tells this run's numbers from an earlier run's.
	Attempt int64  `json:"attempt,omitempty"`
	Run     string `json:"run,omitempty"`
}

const (
	alertQueueKey = "alerts:queue"
	alertLastKey  = "alerts:last"
)

// alertAttempts numbers the delivery attempts in memory, so a busy store writer never holds a DM back
// (the attempt is stored after the send); alertRun names this process's numbering. The services of one
// process share both: the numbers only need to grow in the order the attempts start.
var (
	alertAttempts atomic.Int64
	alertRun      = newID("run_")
)

// alertTicks holds the stores whose alert tick is running: two ticks of one instance at once would send
// the same new items twice. The scheduler starts none beside a running one (runs.alertTick); an entry
// lives only while its tick runs.
var alertTicks sync.Map // *storage.Store → struct{}

// queueAlert keeps a one-time event for the next message.
func (s *Service) queueAlert(key string, args map[string]any) {
	if s.Store == nil || s.practice {
		return
	}
	e := alertEvent{ID: newID("al_"), Key: key, Args: args, At: s.Clock.Now().UTC().Format(time.RFC3339)}
	err := kvUpdate(s, alertQueueKey, func(q []alertEvent) []alertEvent {
		q = append(q, e)
		if len(q) > alertMaxQueued {
			q = q[len(q)-alertMaxQueued:]
		}
		return q
	})
	if err != nil && s.Log != nil {
		s.Log.Warn("alert not queued", "key", key, "err", err)
	}
}

// dropSentAlerts removes from the queue the events one message carried, matched by their ID; what was
// queued while the message went out stays for the next one, even an event equal to a sent one that the
// cap pushed out meanwhile.
func (s *Service) dropSentAlerts(sent []alertEvent) error {
	if len(sent) == 0 {
		return nil
	}
	left := map[string]int{}
	for _, e := range sent {
		left[alertIdentity(e)]++
	}
	return kvUpdate(s, alertQueueKey, func(q []alertEvent) []alertEvent {
		kept := []alertEvent{}
		for _, e := range q {
			if id := alertIdentity(e); left[id] > 0 {
				left[id]--
				continue
			}
			kept = append(kept, e)
		}
		return kept
	})
}

func alertIdentity(e alertEvent) string {
	b, _ := json.Marshal(e) // the ID makes it unique; map keys are sorted, so an old event without one matches its equal
	return string(b)
}

// uiCatalog holds the console strings, where the attention sentences live.
var uiCatalog = sync.OnceValue(func() *i18n.Catalog {
	c := i18n.New()
	if sub, err := fs.Sub(locales.UIFS, "ui"); err == nil {
		_ = c.LoadFS(sub)
	}
	return c
})

func (s *Service) alertLocale() string {
	if l := s.Doc().I18n.DefaultLocale; l != "" {
		return uiCatalog().Resolve(l)
	}
	return "ko"
}

// alertText is an attention item's sentence, with the IDs of tools, providers, model roles, steps and checks named
// as the console names them.
func alertText(locale, key string, args map[string]any) string {
	c := uiCatalog()
	if key == "crash_restarted" {
		if reason, _ := args["reason"].(string); strings.TrimSpace(reason) == "" {
			return c.T(locale, "attention.crash_restarted_no_reason")
		}
	}
	var kv []any
	for k, v := range args {
		if str, ok := v.(string); ok {
			switch k {
			case "tool":
				if name, ok := c.Lookup(locale, "tool."+str); ok {
					v = name
				}
			case "provider":
				parts := strings.Split(str, "/")
				for i, p := range parts {
					p = strings.TrimSpace(p)
					if name, ok := c.Lookup(locale, "conn.provider."+p); ok {
						p = name
					}
					parts[i] = p
				}
				v = strings.Join(parts, " / ")
			case "roles":
				parts := strings.Split(str, ",")
				for i, p := range parts {
					p = strings.TrimSpace(p)
					if name, ok := c.Lookup(locale, "role."+p); ok {
						p = name
					}
					parts[i] = p
				}
				v = strings.Join(parts, ", ")
			case "step", "check":
				if name, ok := c.Lookup(locale, "attention."+k+"."+str); ok {
					v = name
				}
			}
		}
		kv = append(kv, k, v)
	}
	return c.T(locale, "attention."+key, kv...)
}

func alertFingerprint(a attention) string {
	var id []string
	if m, ok := a.Args.(map[string]any); ok {
		for _, k := range []string{"channel_id", "guild_id", "name", "provider", "safety", "step", "tool"} {
			if v, ok := m[k]; ok {
				id = append(id, k+"="+strings.TrimSpace(anyString(v)))
			}
		}
	}
	return a.Severity + "|" + a.Key + "|" + strings.Join(id, ",")
}

// alertEnd is the sentence (attention.<key>) and its arguments that tell the operators that the item with
// this fingerprint, which they got at told, has ended. ok is false for an item without one, and while the
// item is gone but nothing got better.
func (s *Service) alertEnd(fingerprint string, told time.Time) (key string, args map[string]any, ok bool) {
	_, item, _ := strings.Cut(fingerprint, "|")
	switch item, _, _ = strings.Cut(item, "|"); item {
	case "disaster_checks_failing":
		return s.disasterChecksBack(told)
	}
	return "", nil, false
}

func anyString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// alertsReady says whether a message can go out now, and why not.
func (s *Service) alertsReady() (DiscordSender, string) {
	doc := s.Doc()
	switch {
	case s.practice:
		return nil, "practice"
	case !doc.Alerts.DiscordOn():
		return nil, "off"
	case len(doc.Access.Operators) == 0:
		return nil, "no_operators"
	}
	dm, ok := s.Discord().(DiscordSender)
	if !ok || s.Discord() == nil || !s.Discord().Connected() {
		return nil, "discord_offline"
	}
	return dm, ""
}

// alertTick sends what is new. The scheduler calls it every alertEvery.
func (s *Service) alertTick(ctx context.Context) {
	if s.Store == nil {
		return
	}
	if _, running := alertTicks.LoadOrStore(s.Store, struct{}{}); running {
		return // the running tick sends what is new; the next one sends what it missed
	}
	defer alertTicks.Delete(s.Store)
	dm, why := s.alertsReady()
	if why == "off" || why == "no_operators" || why == "practice" {
		// nobody to tell; do not send a stale backlog later
		_ = kvUpdate(s, alertQueueKey, func([]alertEvent) []alertEvent { return []alertEvent{} })
		return
	}
	if dm == nil {
		return // Discord is not connected yet: try again next time
	}
	now := s.Clock.Now()
	locale := s.alertLocale()
	least := severityRank[s.Doc().Alerts.Least()]
	items := s.attentionItems(ctx)
	sent := map[string]alertSent{}
	_, _ = s.kvGet("alerts:sent", &sent)
	var queue []alertEvent
	_, _ = s.kvGet(alertQueueKey, &queue)

	var lines []string
	danger := false
	current := map[string]bool{}
	for _, a := range items {
		if alertSkip[a.Key] || severityRank[a.Severity] < least {
			continue
		}
		fp := alertFingerprint(a)
		current[fp] = true
		prev, seen := sent[fp]
		if seen {
			if prev.Gone != "" {
				gone, _ := time.Parse(time.RFC3339, prev.Gone)
				if now.Sub(gone) < alertFlap {
					sent[fp] = alertSent{At: prev.At} // back after a moment: already told
					continue
				}
			} else {
				at, _ := time.Parse(time.RFC3339, prev.At)
				if a.Severity != "danger" || now.Sub(at) < alertRepeat {
					continue
				}
			}
		}
		args, _ := a.Args.(map[string]any)
		lines = append(lines, alertText(locale, a.Key, args))
		danger = danger || a.Severity == "danger"
		sent[fp] = alertSent{At: now.UTC().Format(time.RFC3339)}
	}
	var carried []alertEvent // the events of the queue that go out now
	var over []string        // what is over
	outageTold, _ := time.Parse(time.RFC3339, sent[alertOutage].At)
	for _, e := range queue {
		key := e.Key
		if key == alertOutage {
			if now.Sub(outageTold) < alertFlap {
				continue // it waits: a connection that comes and goes is no news every time
			}
			over = append(over, alertText(locale, key, e.Args))
			sent[key] = alertSent{At: now.UTC().Format(time.RFC3339)}
			carried = append(carried, e)
			continue
		}
		if key == alertCrash && e.Args["gave_up"] == true {
			key = "crash_gave_up"
		}
		lines = append(lines, alertText(locale, key, e.Args))
		carried = append(carried, e)
		danger = true
	}
	good := len(lines) == 0 // only good news, if any
	lines = append(lines, over...)
	for fp, v := range sent {
		if current[fp] {
			continue
		}
		told, _ := time.Parse(time.RFC3339, v.At)
		if key, args, ok := s.alertEnd(fp, told); ok {
			lines = append(lines, alertText(locale, key, args))
			delete(sent, fp) // they know it is over: if it returns, that is news
			continue
		}
		if v.Gone == "" {
			v.Gone = now.UTC().Format(time.RFC3339)
			sent[fp] = v
		} else if gone, err := time.Parse(time.RFC3339, v.Gone); err != nil || now.Sub(gone) > alertForget {
			delete(sent, fp)
		}
	}
	if len(lines) == 0 {
		_ = s.kvSet("alerts:sent", sent)
		return
	}
	tone := "warn"
	if danger {
		tone = "error"
	} else if good {
		tone = "ok"
	}
	d := s.sendAlert(ctx, dm, locale, lines, tone, false)
	if d.Sent == 0 && d.Reason != "dm_closed" {
		return // nobody reached for a passing reason: the same items go out next time
	}
	_ = s.kvSet("alerts:sent", sent)
	if err := s.dropSentAlerts(carried); err != nil && s.Log != nil {
		s.Log.Warn("sent alerts left in the queue", "err", err) // they go out once more with the next message
	}
}

// sendAlert sends one message with lines to every operator and records the attempt. tone is how it looks:
// "warn", "error" when something in it is serious, "ok" when it only says that something is over.
func (s *Service) sendAlert(ctx context.Context, dm DiscordSender, locale string, lines []string, tone string, test bool) alertDelivery {
	c := uiCatalog()
	shown := lines
	more := 0
	if len(shown) > alertMaxLines {
		shown, more = lines[:alertMaxLines], len(lines)-alertMaxLines
	}
	var b strings.Builder
	for _, l := range shown {
		b.WriteString("• " + l + "\n")
	}
	if more > 0 {
		b.WriteString(c.T(locale, "alerts.more", "n", more) + "\n")
	}
	card := action.Card{Title: c.T(locale, "alerts.title"), Text: strings.TrimSpace(b.String()), Tone: tone,
		Footer: c.T(locale, "alerts.footer", "instance", s.Doc().Instance.ID)}
	if tone == "ok" {
		card.Title = c.T(locale, "alerts.ended_title")
	}
	if test {
		card.Title = c.T(locale, "alerts.test_title")
	}
	d := alertDelivery{At: s.Clock.Now().UTC().Format(time.RFC3339), Items: len(lines), Test: test,
		Attempt: alertAttempts.Add(1), Run: alertRun}
	ops := append([]string(nil), s.Doc().Access.Operators...)
	sort.Strings(ops)
	closed := 0
	for _, id := range ops {
		sendCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := dm.SendDM(sendCtx, id, card, "")
		cancel()
		switch {
		case err == nil:
			d.Sent++
		case errors.Is(err, ErrDMClosed):
			d.Failed++
			closed++
		default:
			d.Failed++
			d.Reason = "send_failed"
			if s.Log != nil {
				s.Log.Warn("alert not delivered", "err", err) // no user ID in logs
			}
		}
	}
	if d.Sent == 0 && closed == len(ops) && len(ops) > 0 {
		d.Reason = "dm_closed"
	} else if closed > 0 && d.Reason == "" {
		d.Reason = "dm_closed_some"
	}
	s.recordAlertAttempt(d)
	return d
}

// recordAlertAttempt keeps d as the last attempt for the console, unless an attempt of the same run that
// started after it (a test sent while a tick's send waited) is kept already. An earlier run's attempt is
// always replaced.
func (s *Service) recordAlertAttempt(d alertDelivery) {
	err := kvUpdate(s, alertLastKey, func(prev alertDelivery) alertDelivery {
		if prev.Run == d.Run && prev.Attempt > d.Attempt {
			return prev
		}
		return d
	})
	if err != nil && s.Log != nil {
		s.Log.Warn("alert attempt not recorded", "err", err)
	}
}

// alertsAction: alerts.status (settings, readiness, last delivery) and alerts.test (send one now).
func (s *Service) alertsAction(ctx context.Context, req action.Request) action.Result {
	doc := s.Doc()
	var last *alertDelivery
	if s.Store != nil {
		var d alertDelivery
		if ok, _ := s.kvGet(alertLastKey, &d); ok {
			last = &d
		}
	}
	_, why := s.alertsReady()
	status := map[string]any{"discord": doc.Alerts.DiscordOn(), "min_severity": doc.Alerts.Least(), "operators": len(doc.Access.Operators),
		"ready": why == "", "reason": why, "last": last, "every_min": int(alertEvery.Minutes())}
	if req.Action == "alerts.status" {
		return action.OK(req, status)
	}
	// a test works with alerts off: it checks that the operators can be reached
	var dm DiscordSender
	switch d, ok := s.Discord().(DiscordSender); {
	case s.practice:
		why = "practice"
	case len(doc.Access.Operators) == 0:
		why = "no_operators"
	case !ok || !s.Discord().Connected():
		why = "discord_offline"
	default:
		dm, why = d, ""
	}
	if dm == nil || why != "" {
		code := errcode.InvalidInput
		if why == "discord_offline" {
			code = errcode.DiscordNotConnected
		}
		return s.failErr(req, code, "alerts.cannot_send", errors.New("alerts cannot be sent: "+why), map[string]any{"reason": why})
	}
	locale := s.alertLocale()
	d := s.sendAlert(ctx, dm, locale, []string{uiCatalog().T(locale, "alerts.test_line")}, "warn", true)
	status["last"] = d
	if d.Sent == 0 {
		return s.failErr(req, errcode.ProviderUnavailable, "alerts.unreachable", errors.New("no operator could be reached: "+d.Reason),
			map[string]any{"reason": d.Reason, "last": d})
	}
	return action.OK(req, status)
}
