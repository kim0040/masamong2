package application_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/clock"
	"masamong/internal/config"
)

// unsteadyKMA is KMA and the worldwide weather source on one server. KMA's calls (earthquakes, warnings,
// weather) can be refused, or left open until the caller gives up.
type unsteadyKMA struct {
	srv     *httptest.Server
	arrived chan string // the calls that were left open

	mu      sync.Mutex
	refused map[string]int // by call: the status it is answered with
	open    map[string]bool
	asked   map[string]int
}

func newUnsteadyKMA(t *testing.T) *unsteadyKMA {
	t.Helper()
	sample := func(dir, name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "providers", dir, "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	weather, forecast := sample("kma", "ncst_flat.json"), sample("openmeteo", "forecast_tokyo.json")
	k := &unsteadyKMA{arrived: make(chan string, 64), asked: map[string]int{}}
	k.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call, body := "warnings", []byte(`[]`)
		switch {
		case strings.Contains(r.URL.Path, "getEqkMsg"):
			call, body = "earthquakes", []byte(`{"response":{"header":{"resultCode":"03","resultMsg":"NO_DATA"}}}`)
		case strings.Contains(r.URL.Path, "getUltraSrtNcst"):
			call, body = "weather", weather
		case r.URL.Path == "/v1/forecast":
			call, body = "worldwide", forecast
		}
		k.mu.Lock()
		k.asked[call]++
		status, open := k.refused[call], k.open[call]
		k.mu.Unlock()
		switch {
		case open:
			k.arrived <- call
			<-r.Context().Done()
		case status != 0:
			w.WriteHeader(status)
		default:
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(body)
		}
	}))
	t.Cleanup(func() { k.srv.CloseClientConnections(); k.srv.Close() })
	return k
}

// refuse answers the calls named, or every one of KMA's, with status (0: normally). 400 is one no client
// tries again.
func (k *unsteadyKMA) refuse(status int, calls ...string) {
	if len(calls) == 0 {
		calls = []string{"earthquakes", "warnings", "weather"}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.refused = map[string]int{}
	for _, c := range calls {
		k.refused[c] = status
	}
}

// leaveOpen never answers the calls named; the others are answered.
func (k *unsteadyKMA) leaveOpen(calls ...string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.open = map[string]bool{}
	for _, c := range calls {
		k.open[c] = true
	}
}

func (k *unsteadyKMA) count(call string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.asked[call]
}

// watching is a service that watches k for one room and can write to its operator.
type watching struct {
	*application.Service
	kma  *unsteadyKMA
	gw   *dmGateway
	logs *lockedBuffer
	now  time.Time
}

func watchKMA(t *testing.T) *watching {
	t.Helper()
	w := &watching{kma: newUnsteadyKMA(t), gw: &dmGateway{}, logs: &lockedBuffer{}, now: time.Date(2026, 10, 1, 1, 0, 0, 0, time.UTC)}
	w.Service = setupSvcLog(t, func(*application.Service) *slog.Logger { return slog.New(slog.NewTextHandler(w.logs, nil)) })
	pointAt(t, w.Service, "kma", w.kma.srv.URL, "KMA_TEST_KEY", "k")
	if r := exec(w.Service, "config.patch", map[string]any{"ops": []any{
		map[string]any{"path": []any{"providers", "openmeteo", "base_url"}, "value": w.kma.srv.URL},
	}}); !r.OK {
		t.Fatal(r.Error)
	}
	if r := exec(w.Service, "channels.configure", map[string]any{"id": "c1", "guild_id": "g1", "respond": "mention"}); !r.OK {
		t.Fatal(r.Error)
	}
	applyDoc(t, w.Service, func(d *config.Document) {
		d.Access.Operators, d.I18n.DefaultLocale, d.I18n.Timezone = []string{"op1"}, "ko", "Asia/Seoul"
	})
	w.SetDiscord(&areaGateway{w.gw})
	w.Clock = clock.Fixed{T: w.now}
	return w
}

// minutes lets n scheduler minutes pass and says in which of them the weather warnings were asked for.
func (w *watching) minutes(n int) (warnings []int) {
	for i := 1; i <= n; i++ {
		w.now = w.now.Add(time.Minute)
		w.Clock = clock.Fixed{T: w.now}
		before := w.kma.count("warnings")
		application.DisasterTickForTest(w.Service, context.Background())
		if w.kma.count("warnings") > before {
			warnings = append(warnings, i)
		}
	}
	return warnings
}

func (w *watching) state(t *testing.T, check string) map[string]any {
	t.Helper()
	st, _ := out(t, w.Service, "disasters.alerts", nil)["state"].(map[string]any)
	c, _ := st[check].(map[string]any)
	if c == nil {
		t.Fatalf("no state of the %s check: %v", check, st)
	}
	return c
}

func (w *watching) lines(parts ...string) (found []string) {
	for _, l := range strings.Split(w.logs.String(), "\n") {
		all := strings.Contains(l, "disaster alerts")
		for _, p := range parts {
			all = all && strings.Contains(l, p)
		}
		if all {
			found = append(found, l)
		}
	}
	return found
}

func rfc(at time.Time) string { return at.UTC().Format(time.RFC3339) }

// A warning check that failed comes again the next minute, not five minutes later; after five failures in
// a row it comes every second minute, and once KMA answers every five minutes as before.
func TestAFailedWarningCheckIsRepeatedTheNextMinute(t *testing.T) {
	t.Parallel()
	w := watchKMA(t)
	w.kma.refuse(400)
	if got := fmt.Sprint(w.minutes(12)); got != "[1 2 3 4 5 7 9 11]" {
		t.Fatalf("the warnings were asked for in the minutes %s", got)
	}
	w.kma.refuse(0)
	if got := fmt.Sprint(w.minutes(12)); got != "[1 6 11]" {
		t.Fatalf("after KMA answered, the warnings were asked for in the minutes %s", got)
	}
	if n := w.kma.count("earthquakes"); n != 24 {
		t.Fatalf("earthquakes are asked for once a minute: %d in 24 minutes", n)
	}
}

// An outage does not fill the log: each check writes a line when it starts to fail, one an hour while it
// goes on, and one when it works again. Failures that come and go do not start over within the hour.
func TestFailingChecksAreLoggedOnceAnHour(t *testing.T) {
	t.Parallel()
	w := watchKMA(t)
	w.minutes(1)
	w.kma.refuse(400)
	w.minutes(60)
	if l := w.lines("level=WARN"); len(l) != 2 {
		t.Fatalf("60 failing minutes wrote %d warnings:\n%s", len(l), strings.Join(l, "\n"))
	}
	w.minutes(5)
	if l := w.lines("level=WARN", "check=earthquake"); len(l) != 2 || !strings.Contains(l[1], "failures=61 ") || !strings.Contains(l[1], "took_ms=") {
		t.Fatalf("the hourly line counts the failures:\n%s", strings.Join(l, "\n"))
	}
	w.kma.refuse(0)
	w.minutes(5)
	if l := w.lines("level=INFO", "check=earthquake"); len(l) != 1 || !strings.Contains(l[0], "failures=65 ") || !strings.Contains(l[0], "lasted=1h5m0s") {
		t.Fatalf("the end of the outage and its length:\n%s", strings.Join(l, "\n"))
	}
	if l := w.lines("level=INFO", "check=warning"); len(l) != 1 {
		t.Fatalf("the end of the outage for the other check:\n%s", strings.Join(l, "\n"))
	}
	written := len(w.lines())
	for range 5 { // single failures within the hour of the last line
		w.kma.refuse(400)
		w.minutes(1)
		w.kma.refuse(0)
		w.minutes(1)
	}
	if l := w.lines(); len(l) != written {
		t.Fatalf("failures that come and go fill the log:\n%s", strings.Join(l[written:], "\n"))
	}
	w.minutes(60)
	w.kma.refuse(400)
	w.minutes(1)
	// the last four of the outage and the five single ones had no line
	if l := w.lines("level=WARN", "check=earthquake"); len(l) != 3 || !strings.Contains(l[2], "failures=1 ") || !strings.Contains(l[2], "not_logged=9 ") {
		t.Fatalf("the next line tells how many failures it left out:\n%s", strings.Join(l, "\n"))
	}
}

// The console gets the last check that succeeded, not the last one that ran: a failure leaves it as it is
// and shows since when and why; a success takes the error away. Only a change is stored.
func TestTheConsoleSeesTheLastSuccessfulCheck(t *testing.T) {
	t.Parallel()
	w := watchKMA(t)
	for _, check := range []string{"earthquake", "warning"} {
		if c := w.state(t, check); c["status"] != "never" || c["last_ok_at"] != nil {
			t.Fatalf("%s before the first check: %v", check, c)
		}
	}
	w.minutes(1)
	answered := rfc(w.now)
	for _, check := range []string{"earthquake", "warning"} {
		if c := w.state(t, check); c["status"] != "ok" || c["last_ok_at"] != answered || c["last_error"] != nil {
			t.Fatalf("%s after a check: %v", check, c)
		}
	}
	w.kma.refuse(503)
	w.minutes(1)
	began := rfc(w.now)
	w.minutes(13)
	c := w.state(t, "earthquake")
	if c["status"] != "ok" || c["last_ok_at"] != answered || c["failures"] != float64(14) || c["failing_since"] != began || c["error_class"] != "overloaded" || c["last_error"] == "" {
		t.Fatalf("after 14 failures: %v", c)
	}
	w.minutes(1)
	for _, check := range []string{"earthquake", "warning"} {
		if c := w.state(t, check); c["status"] != "failing" || c["last_ok_at"] != answered {
			t.Fatalf("%s 15 minutes after the last answer: %v", check, c)
		}
	}
	// a restart in the middle of an outage does not make it look new
	again, err := application.ReopenForTest(w.Service, clock.Fixed{T: w.now}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	again.SetDiscord(&areaGateway{w.gw})
	w.Service = again
	w.minutes(1)
	if c := w.state(t, "earthquake"); c["status"] != "failing" || c["failing_since"] != began || c["last_ok_at"] != answered {
		t.Fatalf("after a restart: %v", c)
	}
	w.kma.refuse(0)
	w.minutes(2)
	for _, check := range []string{"earthquake", "warning"} {
		c := w.state(t, check)
		if c["status"] != "ok" || c["last_error"] != nil || c["error_class"] != nil || c["failing_since"] != nil || c["failures"] != nil {
			t.Fatalf("%s after the outage: %v", check, c)
		}
	}
	if c := w.state(t, "earthquake"); c["last_ok_at"] != rfc(w.now) {
		t.Fatalf("the last success is now: %v", c)
	}
	stored := func() (at string) {
		if err := w.Store.DB.QueryRow(`SELECT updated_at FROM admin_state WHERE k='disaster:state'`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	before := stored()
	w.minutes(12)
	if after := stored(); after != before {
		t.Fatalf("successful checks wrote to the database: %s -> %s", before, after)
	}
}

func (w *watching) items(t *testing.T) (found []map[string]any) {
	t.Helper()
	list, _ := out(t, w.Service, "dashboard.overview", nil)["attention"].([]any)
	for _, a := range list {
		if m := a.(map[string]any); m["key"] == "disaster_checks_failing" {
			found = append(found, m)
		}
	}
	return found
}

// messages runs one comparison of the operator alerts and returns what it sent.
func (w *watching) messages() []string {
	w.AlertTickForTest(context.Background())
	texts, _ := w.gw.take()
	return texts
}

// Half an hour without a successful check is one item for the operators and one message; when the checks
// work again one message says so. A later outage is news again.
func TestOperatorsHearOfFailingChecksAndOfTheirReturn(t *testing.T) {
	t.Parallel()
	w := watchKMA(t)
	w.minutes(5)
	w.messages() // what a new instance has to say
	w.kma.refuse(400)
	w.minutes(30) // the first failure is 29 minutes old
	if items := w.items(t); len(items) != 0 {
		t.Fatalf("a short outage is no item: %v", items)
	}
	if m := w.messages(); len(m) != 0 {
		t.Fatalf("a short outage is no message: %q", m)
	}
	w.minutes(1)
	items := w.items(t)
	if len(items) != 1 || items[0]["severity"] != "warn" || items[0]["route"] != "/tools/disasters.query?tab=ops" {
		t.Fatalf("one item after half an hour: %v", items)
	}
	if a := items[0]["args"].(map[string]any); a["since"] != "10:06" || a["check"] != "both" {
		t.Fatalf("since when, on the instance's clock, and what: %v", a)
	}
	m := w.messages()
	if len(m) != 1 || !strings.Contains(m[0], "10:06") || strings.Contains(m[0], "{") {
		t.Fatalf("one message: %q", m)
	}
	w.minutes(5)
	if m := w.messages(); len(m) != 0 {
		t.Fatalf("the same outage was told again: %q", m)
	}
	w.kma.refuse(0)
	w.minutes(2)
	if items := w.items(t); len(items) != 0 {
		t.Fatalf("the checks work again: %v", items)
	}
	m = w.messages()
	if len(m) != 1 || !strings.Contains(m[0], "10:42") || strings.Contains(m[0], "10:06") || strings.Contains(m[0], "{") {
		t.Fatalf("one message that they work again: %q", m)
	}
	if m := w.messages(); len(m) != 0 {
		t.Fatalf("the return was told again: %q", m)
	}
	w.kma.refuse(400)
	w.minutes(31)
	if m := w.messages(); len(m) != 1 || !strings.Contains(m[0], "10:44") {
		t.Fatalf("after they were told it works, the next outage is news: %q", m)
	}
}

// One check that gets through is not yet the end when the next one fails again: the operators hear that the
// checks work once they do.
func TestAReturnThatFailsAgainIsNotToldYet(t *testing.T) {
	t.Parallel()
	w := watchKMA(t)
	w.minutes(1)
	w.messages()
	w.kma.refuse(400)
	w.minutes(31)
	if m := w.messages(); len(m) != 1 {
		t.Fatalf("the outage was not told: %q", m)
	}
	w.kma.refuse(0)
	w.minutes(2) // both checks get through
	w.kma.refuse(400)
	w.minutes(1)
	if m := w.messages(); len(m) != 0 {
		t.Fatalf("the last check failed, and yet: %q", m)
	}
	w.kma.refuse(0)
	w.minutes(5)
	// the earthquakes were back in the first minute, the warnings in the second
	if m := w.messages(); len(m) != 1 || !strings.Contains(m[0], "10:36") {
		t.Fatalf("one message that they work again: %q", m)
	}
	if m := w.messages(); len(m) != 0 {
		t.Fatalf("the return was told again: %q", m)
	}
}

// After a night switched off, the bot does not call yesterday's failures an outage before it has checked
// again; and when that check gets through, the operators who were told hear it.
func TestAnOutageFromBeforeALongPauseIsNotReported(t *testing.T) {
	t.Parallel()
	w := watchKMA(t)
	w.minutes(1)
	w.messages()
	w.kma.refuse(400)
	w.minutes(31)
	if m := w.messages(); len(m) != 1 {
		t.Fatalf("the outage was not told: %q", m)
	}
	w.now = w.now.Add(10 * time.Hour)
	again, err := application.ReopenForTest(w.Service, clock.Fixed{T: w.now}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	again.SetDiscord(&areaGateway{w.gw})
	w.Service = again
	if c := w.state(t, "earthquake"); c["status"] != "never" {
		t.Fatalf("before the first check: %v", c)
	}
	if items := w.items(t); len(items) != 0 {
		t.Fatalf("before the first check: %v", items)
	}
	if m := w.messages(); len(m) != 0 {
		t.Fatalf("before the first check: %q", m)
	}
	w.kma.refuse(0)
	w.minutes(1)
	if m := w.messages(); len(m) != 1 || !strings.Contains(m[0], "20:33") {
		t.Fatalf("one message that they work again: %q", m)
	}
}

// Alerts that are turned off during an outage are not reported as working again, and an outage from
// before does not count when they are turned on days later.
func TestAlertsTurnedOffDuringAnOutageAreNoReturn(t *testing.T) {
	t.Parallel()
	w := watchKMA(t)
	w.minutes(1)
	w.messages()
	w.kma.refuse(400)
	w.minutes(31)
	if m := w.messages(); len(m) != 1 {
		t.Fatalf("the outage was not told: %q", m)
	}
	turn := func(on bool) {
		t.Helper()
		if r := exec(w.Service, "config.patch", map[string]any{"ops": []any{map[string]any{"path": []any{"disaster_alerts", "enabled"}, "value": on}}}); !r.OK {
			t.Fatal(r.Error)
		}
	}
	turn(false)
	w.minutes(1)
	if items := w.items(t); len(items) != 0 {
		t.Fatalf("nothing is checked now: %v", items)
	}
	if m := w.messages(); len(m) != 0 {
		t.Fatalf("turning the alerts off was told as a return: %q", m)
	}
	w.now = w.now.Add(72 * time.Hour)
	turn(true)
	w.minutes(1)
	if items := w.items(t); len(items) != 0 {
		t.Fatalf("one failure after three days without checks: %v", items)
	}
	w.minutes(30)
	if items := w.items(t); len(items) != 1 {
		t.Fatalf("half an hour of failures since they were turned on: %v", items)
	}
}
