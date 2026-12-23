package application

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/memory/engine"
	"masamong/internal/storage"
)

// bothAttention returns what the dashboard says needs an operator, after checking that the alert loop, which
// looks by itself every five minutes, sees exactly the same.
func bothAttention(t *testing.T, s *Service) []attention {
	t.Helper()
	var shown, told []attention
	// one is read after the other, and a worker may change something in between: a lasting difference is the fault
	for range 20 {
		r := s.Execute(context.Background(), action.Request{Action: "dashboard.overview"})
		if !r.OK {
			t.Fatalf("dashboard: %+v", r.Error)
		}
		shown = r.Output["attention"].([]attention)
		if told = s.attentionItems(context.Background()); reflect.DeepEqual(shown, told) {
			return shown
		}
	}
	t.Fatalf("the dashboard and the alert loop disagree\n shown %v\n told  %v", shown, told)
	return nil
}

func hasAttention(list []attention, key, severity string) bool {
	return slices.ContainsFunc(list, func(a attention) bool { return a.Key == key && a.Severity == severity })
}

// offlineGateway is a Discord connection that is down.
type offlineGateway struct{}

func (offlineGateway) Connected() bool                          { return false }
func (offlineGateway) BotUser() (string, string)                { return "", "" }
func (offlineGateway) Guilds() []GuildInfo                      { return nil }
func (offlineGateway) Channels(string) []ChannelInfo            { return nil }
func (offlineGateway) Permissions(string, string) (int64, bool) { return 0, false }

// Every rule reaches the operators' message as well as the console. Rules with a test of their own (disasters, waiting
// changes, permissions, prices, the index) use bothAttention there.
func TestAttentionItemsReachTheDashboardAndTheAlertLoop(t *testing.T) {
	t.Parallel()
	at := func(s *Service, ago time.Duration) string {
		return s.Clock.Now().Add(-ago).UTC().Format(time.RFC3339)
	}
	keep := func(t *testing.T, s *Service, key string, v any) {
		t.Helper()
		if err := s.kvSet(key, v); err != nil {
			t.Fatal(err)
		}
	}
	spend := func(t *testing.T, s *Service, usd float64) {
		t.Helper()
		eng, err := s.MemoryEngine()
		if err != nil {
			t.Fatal(err)
		}
		if err := eng.Store.AddSpend("chat", usd, 1); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		make func(t *testing.T, s *Service)
		want map[string]string // key -> severity
	}{
		{"nothing set up", func(t *testing.T, s *Service) {}, map[string]string{"llm_unconfigured": "danger", "discord_disabled": "info"}},
		{"paused, without a connection", func(t *testing.T, s *Service) {
			awayConfig(t, s, func(d *config.Document) { d.Discord.Enabled = true })
			s.SetDiscord(offlineGateway{})
			if r := s.Execute(context.Background(), action.Request{Action: "runtime.pause", Input: []byte(`{"paused":true,"scope":"all"}`)}); !r.OK {
				t.Fatal(r.Error)
			}
		}, map[string]string{"paused": "warn", "discord_down": "danger"}},
		{"a table is broken", func(t *testing.T, s *Service) {
			if _, err := s.Store.DB.Exec(`DROP TABLE jobs`); err != nil {
				t.Fatal(err)
			}
		}, map[string]string{"db_error": "danger"}},
		{"budget near", func(t *testing.T, s *Service) {
			awayConfig(t, s, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "10" })
			spend(t, s, 9)
		}, map[string]string{"budget_near": "warn"}},
		{"budget reached", func(t *testing.T, s *Service) {
			awayConfig(t, s, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "10" })
			spend(t, s, 10)
		}, map[string]string{"budget_reached": "danger"}},
		{"a job failed", func(t *testing.T, s *Service) {
			now := at(s, 0)
			if _, err := s.Store.DB.Exec(`INSERT INTO jobs(id, type, status, created_at, updated_at) VALUES('j1','memory.prepare','failed',?,?)`, now, now); err != nil {
				t.Fatal(err)
			}
		}, map[string]string{"jobs_failed": "warn"}},
		{"no backup since the first start, and a crash", func(t *testing.T, s *Service) {
			keep(t, s, "uptime:events", []uptimeEvent{{At: at(s, 48*time.Hour), Kind: "start"}, {At: at(s, time.Hour), Kind: "crash"}, {At: at(s, time.Hour), Kind: "start"}})
		}, map[string]string{"backup_none": "warn", "crashed": "warn"}},
		{"an old backup, the last one failed, one is running", func(t *testing.T, s *Service) {
			dir := filepath.Join(s.backupDir(), "backup-20260101-000000")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"created_at":"`+at(s, 40*24*time.Hour)+`","backend":"sqlite"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			keep(t, s, "schedule:backup", scheduleState{LastRun: at(s, time.Hour), Error: "disk full"})
			s.backupNow.Store(&backupRun{kind: backupUpgrade, started: s.Clock.Now()})
		}, map[string]string{"backup_stale": "warn", "backup_failed": "warn", "upgrade_backup_running": "info"}},
		{"after a restore, another one waits", func(t *testing.T, s *Service) {
			keep(t, s, "restore:last", RestoreResult{Name: "b1", OK: true, At: at(s, time.Hour)})
			if err := os.WriteFile(filepath.Join(s.DataRoot, maintenancePending), []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}, map[string]string{"restore_done": "info", "restore_pending": "warn"}},
		{"keys", func(t *testing.T, s *Service) {
			old := filepath.Join(t.TempDir(), "key")
			if err := os.WriteFile(old, []byte("fixture-only"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(old, time.Time{}, s.Clock.Now().Add(-200*24*time.Hour)); err != nil {
				t.Fatal(err)
			}
			awayConfig(t, s, func(d *config.Document) {
				d.Providers["elsewhere"] = config.Provider{Kind: "tavily", CredentialRef: "file:" + old}
			})
			keep(t, s, "provider:openrouter", ProviderHealth{Rejected: true})
		}, map[string]string{"key_rejected": "danger", "key_old": "info"}},
		{"another database is set", func(t *testing.T, s *Service) {
			if err := storage.SaveSettings(s.DataRoot, storage.Settings{Backend: storage.BackendSQLite, SQLiteFile: "other.db"}); err != nil {
				t.Fatal(err)
			}
		}, map[string]string{"restart_pending": "warn"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := privacyService(t)
			tc.make(t, s)
			got := map[string]string{}
			for _, a := range bothAttention(t, s) {
				got[a.Key] = a.Severity
			}
			for key, severity := range tc.want {
				if got[key] != severity {
					t.Errorf("%s: severity %q, want %q (all: %v)", key, got[key], severity, got)
				}
			}
		})
	}
}

// The alert loop looks every five minutes, whether or not a console is open: it must not count the memory, nor
// start the count of the messages that wait for a vector (10-20 s at half a million messages).
func TestTheAlertLoopCountsNothing(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	sizedMemory(t, s)
	counted := 0
	s.hooks.pendingCount = func(context.Context, *engine.Engine, string) (int, error) { counted++; return 1, nil }
	ctx := context.Background()
	if list := s.attentionItems(ctx); hasAttention(list, "embed_model_changed", "warn") || hasAttention(list, "llm_unconfigured", "danger") {
		t.Fatalf("attention %v", list)
	}
	if counted != 0 || !s.memSizes.at.IsZero() {
		t.Fatalf("the alert loop counted: waiting messages %d times, the memory at %v", counted, s.memSizes.at)
	}
	// the dashboard counts the memory once, and leaves the waiting messages to the doctor
	bothAttention(t, s)
	first := s.memSizes.at
	if counted != 0 || first.IsZero() {
		t.Fatalf("dashboard: waiting messages counted %d times, the memory at %v", counted, first)
	}
	for _, name := range []string{"dashboard.overview", "runtime.doctor", "memory.blocks.list"} {
		if r := s.Execute(ctx, action.Request{Action: name}); !r.OK {
			t.Fatalf("%s: %+v", name, r.Error)
		}
		if !s.memSizes.at.Equal(first) {
			t.Fatalf("%s counted the memory again", name)
		}
	}
	if counted == 0 {
		t.Fatal("the doctor and the block list did not count the waiting messages")
	}
}
