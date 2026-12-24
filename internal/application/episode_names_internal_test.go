package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
	"masamong/internal/memory/store"
)

// Older notes that name a person by the number of a prompt get the person back where the order of the conversation and
// the item's speakers agree, and keep every word anywhere else. It happens once.
func TestOldNotesGetTheirPeopleBack(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	db := eng.Store.DB
	base := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	ref := func(account string) string { return store.PersonRef(account) }
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	obs := func(id string) string { return "discord:1:10:" + id }
	n := 0
	say := func(id, account, text string) string {
		n++
		if _, err := eng.Store.InsertObservations([]corpus.Observation{{ObservationID: obs(id), NativeMessageID: id, SourceRoom: "discord:1:10", Platform: "discord", ActorLabel: "name " + account,
			ActorAccount: account, Content: text, ParsedTime: base.Add(time.Duration(n) * time.Minute).Format(time.RFC3339Nano), RecordKind: corpus.HumanText}}, nil); err != nil {
			t.Fatal(err)
		}
		return obs(id)
	}
	episode := func(id, title string, lines ...string) {
		if _, err := db.DB.Exec(`INSERT INTO channel_episode(id,guild_id,channel_id,room,kind,title,status,source,segment,first_seen,last_seen,updated_at)
			VALUES(?,'1','10','discord:1:10','topic',?,'open','discord',?,?,?,?)`, id, title, js(lines), base.Format(time.RFC3339), base.Format(time.RFC3339), base.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	item := func(id, episode, text, saved, state string, evidence string, by ...string) {
		refs := []string{}
		for _, a := range by {
			refs = append(refs, ref(a))
		}
		if _, err := db.DB.Exec(`INSERT INTO episode_item(id,episode_id,kind,text,evidence,by_refs,state,created_at) VALUES(?,?,'fact',?,?,?,?,?)`,
			id, episode, text, js([]string{evidence}), js(refs), state, saved); err != nil {
			t.Fatal(err)
		}
	}
	const first, later = "2026-10-09T13:00:00Z", "2026-10-10T13:00:00Z"
	a1, b1 := say("1", "11", "토요일에 등산 갈래?"), say("2", "22", "좋아")
	episode("ep_plain", "p1과 p2의 등산", a1, b1)
	item("one", "ep_plain", "p1가 등산을 제안함", first, "active", a1, "11")
	item("two", "ep_plain", "p1과 p2가 토요일로 정함 (p2 차로)", first, "active", b1, "11", "22")
	item("other", "ep_plain", "p2가 김밥을 맡음", first, "active", a1, "11") // its speaker is not the person it counts to
	item("word", "ep_plain", "mp3 파일을 나눔", first, "active", a1, "11")
	item("hidden", "ep_plain", "p1가 늦는다고 함", first, "dirty", a1, "11")
	episode("ep_updated", "p1의 이사", a1, b1)
	item("early", "ep_updated", "p2가 이사를 도움", first, "active", b1, "22")
	item("late", "ep_updated", "p1가 이사를 미룸", later, "active", a1, "11") // counted in another part of the conversation
	c1, d1 := say("3", "11", "<@33> 너도 올래?"), say("4", "22", "나 갈게")
	episode("ep_called", "p2의 참석", c1, d1)
	item("before", "ep_called", "p1가 초대함", first, "active", c1, "11")
	item("after", "ep_called", "p2가 온다고 함", first, "active", d1, "22") // p2 may have been the person who was called
	episode("ep_gone", "p1의 여행", a1, obs("99"), b1)
	item("gone", "ep_gone", "p1가 여행을 감", first, "active", a1, "11")
	e1 := say("5", "44", "난 빠질게")
	episode("ep_withdrawn", "p1의 불참", e1)
	item("withdrawn", "ep_withdrawn", "p1가 빠진다고 함", first, "active", e1, "44")
	if err := db.WithWriter(func(tx *sql.Tx) error { return store.Tombstone(tx, "source", ref("44"), first) }); err != nil {
		t.Fatal(err)
	}

	check := func(when string, want map[string]string) {
		t.Helper()
		for id, text := range want {
			var got string
			if err := db.DB.QueryRow(`SELECT text FROM episode_item WHERE id=? UNION ALL SELECT title FROM channel_episode WHERE id=?`, id, id).Scan(&got); err != nil {
				t.Fatal(id, err)
			}
			if got != text {
				t.Errorf("%s, %s: %q, want %q", when, id, got, text)
			}
		}
	}
	p1, p2 := "{@"+ref("11")+"}", "{@"+ref("22")+"}"
	want := map[string]string{
		"one": p1 + "가 등산을 제안함", "two": p1 + "과 " + p2 + "가 토요일로 정함 (" + p2 + " 차로)", "ep_plain": p1 + "과 " + p2 + "의 등산",
		"other": "p2가 김밥을 맡음", "word": "mp3 파일을 나눔", "hidden": "p1가 늦는다고 함",
		"early": p2 + "가 이사를 도움", "late": "p1가 이사를 미룸", "ep_updated": "p1의 이사",
		"before": p1 + "가 초대함", "after": "p2가 온다고 함", "ep_called": "p2의 참석",
		"gone": "p1가 여행을 감", "ep_gone": "p1의 여행", "withdrawn": "p1가 빠진다고 함", "ep_withdrawn": "p1의 불참",
	}
	set := func(id, column, value string) {
		if _, err := db.DB.Exec(`UPDATE channel_episode SET `+column+`=? WHERE id=?`, value, id); err != nil {
			t.Fatal(err)
		}
	}
	// a title counts as written with the first items only where nothing has touched the episode since but the end of
	// its time
	episode("ep_retitled", "p1의 새 계획", a1, b1)
	item("planned", "ep_retitled", "p1가 계획을 꺼냄", first, "active", a1, "11")
	set("ep_retitled", "revision", "2")
	want["planned"], want["ep_retitled"] = p1+"가 계획을 꺼냄", "p1의 새 계획"
	episode("ep_expired", "p1의 지난 계획", a1, b1)
	item("past", "ep_expired", "p1가 계획을 꺼냄", first, "active", a1, "11")
	set("ep_expired", "revision", "2")
	set("ep_expired", "status", "expired")
	want["past"], want["ep_expired"] = p1+"가 계획을 꺼냄", p1+"의 지난 계획"
	// what somebody asked to have remembered has their own words, and so has a conversation that speaks of a gate p1
	episode("ep_asked", "p1 구역에 주차함", a1)
	item("asked_for", "ep_asked", "p1 구역에 주차함", first, "active", a1, "11")
	set("ep_asked", "source", explicitSource)
	want["asked_for"], want["ep_asked"] = "p1 구역에 주차함", "p1 구역에 주차함"
	h1 := say("8", "11", "p1 구역에 주차했어")
	episode("ep_typed", "p1 주차", h1)
	item("typed", "ep_typed", "p1에 주차함", first, "active", h1, "11")
	want["typed"], want["ep_typed"] = "p1에 주차함", "p1 주차"
	// a conversation somebody changed or deleted a message of since: the first may have spoken of the gate, and the
	// other's words are on their way out (the deletion is committed, its cleaning up is not done)
	i1, j1 := say("9", "11", "파란 구역에 주차했어"), say("10", "11", "매일 거기에 대")
	episode("ep_edited", "p1 주차", i1, j1)
	item("edited", "ep_edited", "매일 p1에 주차함", first, "active", j1, "11")
	want["edited"], want["ep_edited"] = "매일 p1에 주차함", "p1 주차"
	k1, l1 := say("12", "11", "나 이사 가"), say("13", "22", "도와줄게")
	episode("ep_deleting", "p1의 이삿날", k1, l1)
	item("deleting", "ep_deleting", "p2가 이사를 도움", first, "active", l1, "22")
	want["deleting"], want["ep_deleting"] = "p2가 이사를 도움", "p1의 이삿날"
	if err := db.WithWriter(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE memory_observations SET edited_at=? WHERE observation_id=?`, later, i1); err != nil {
			return err
		}
		return store.Tombstone(tx, "source", k1, later)
	}); err != nil {
		t.Fatal(err)
	}
	f1, g1 := say("6", "11", "<@999> 내일 비 와?"), say("7", "22", "우산 챙길게")
	episode("ep_bot", "p2의 우산", f1, g1)
	item("asked", "ep_bot", "p2가 우산을 챙김", first, "active", g1, "22")
	// who 999 is, the bot itself, is known once it is connected: until then such an episode waits as a whole
	want["asked"], want["ep_bot"], want["before"] = "p2가 우산을 챙김", "p2의 우산", "p1가 초대함"
	if err := s.nameOldEpisodes(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	check("before the connection", want)
	s.SetDiscord(botCalled{})
	want["asked"], want["ep_bot"], want["before"] = p2+"가 우산을 챙김", p2+"의 우산", p1+"가 초대함"
	if err := s.nameOldEpisodes(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	check("connected", want)
	item("new", "ep_plain", "p1가 물을 가져옴", first, "active", a1, "11")
	want["new"] = "p1가 물을 가져옴"
	if err := s.nameOldEpisodes(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	check("it runs once", want)
}

type botCalled struct{ offlineGateway }

func (botCalled) BotUser() (string, string) { return "999", "마사몽" }
