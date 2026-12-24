package application_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/chat"
	"masamong/internal/config"
)

// TestLiveFirstPart shows on a real model what sending the first paragraph ahead gains (reply_start: early), and prints
// every reply as the channel gets it, to be read: does the first message stand alone, does the rest go on from it? It
// spends about three cents, so it runs only when MASAMONG_LIVE_FIRST_PART names a file with an OpenRouter key (never in
// CI). MASAMONG_LIVE_RESPONSE_MODEL is the model that answers.
//
//	MASAMONG_LIVE_FIRST_PART=~/openrouter.key go test ./internal/application -run TestLiveFirstPart -v
func TestLiveFirstPart(t *testing.T) {
	// sequential: it sets process environment variables
	file := os.Getenv("MASAMONG_LIVE_FIRST_PART")
	if file == "" || os.Getenv("CI") != "" {
		t.Skip("set MASAMONG_LIVE_FIRST_PART to a file with an OpenRouter key")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal("the key file cannot be read")
	}
	key := strings.TrimSpace(string(raw))
	if _, value, named := strings.Cut(key, "="); named { // NAME=value, as an env file has it
		key = strings.Trim(value, `"'`)
	}
	t.Setenv("MASAMONG_OFFLINE", "")
	svc := setupSvcEnv(t, map[string]string{"LIVE_FIRST_PART_KEY": key})
	serveAnyServer(t, svc)
	model := os.Getenv("MASAMONG_LIVE_RESPONSE_MODEL")
	if model == "" {
		model = "deepseek/deepseek-v4.1-flash"
	}
	personas := []string{"friendly_ko_v2", "warm_ko_v2"}
	asked := []string{ // half of them want a short reply, half a long one
		"요즘 입맛이 없는데 저녁 뭐 먹을지 추천 좀 해줘", "자취방 벽에 곰팡이 폈는데 어떻게 없애?", "기타 독학하려는데 뭐부터 해야 돼?", "커피 끊고 싶은데 방법 좀 알려줘",
		"재즈랑 블루스가 어떻게 다른지 자세히 설명해줘", "블랙홀이 어떻게 생기는지 자세히 알려줘", "면접 자기소개를 어떻게 준비하면 좋을지 자세히 알려줘",
		"김치찌개 끓이는 법 순서대로 자세히 알려줘", "주식이랑 채권이 어떻게 다른지 자세히 알려줘", "고양이가 새벽에 깨우는 이유랑 해결법 자세히 알려줘",
	}
	applyDoc(t, svc, func(d *config.Document) {
		p := d.Providers["openrouter"]
		p.CredentialRef = "env:LIVE_FIRST_PART_KEY"
		d.Providers["openrouter"] = p
		d.Models["response"] = config.Model{Provider: "openrouter", Model: model, Effort: "high"}
		d.Models["planner"] = config.Model{Provider: "openrouter", Model: "openai/gpt-6-luna"}
		d.Memory.Retrieve = "off"
		rooms := map[string]config.ChannelPolicy{}
		for i := range asked {
			rooms[fmt.Sprintf("c%d", i)] = config.ChannelPolicy{Respond: "mention", PersonaRef: personas[i%len(personas)]}
		}
		d.Guilds = map[string]config.GuildSettings{"g": {Channels: rooms}}
	})
	var spent float64
	var firsts, wholes []time.Duration
	for i, question := range asked {
		if spent > .045 {
			t.Logf("stopped after %d questions: $%.4f spent", i, spent)
			break
		}
		var mu sync.Mutex
		var there []string
		var first, rest time.Duration
		began := time.Now()
		post := func(at *time.Duration) func(context.Context, chat.Result) string {
			return func(_ context.Context, res chat.Result) string {
				mu.Lock()
				defer mu.Unlock()
				*at = time.Since(began)
				if res.Answer != "" {
					there = append(there, res.Answer)
				}
				return strings.Join(there, "\n\n")
			}
		}
		res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: fmt.Sprintf("c%d", i), MessageID: fmt.Sprintf("m%d", i),
			Message: question, Speaker: "영희", SpeakerID: "u1", DeliverFirst: post(&first), Deliver: post(&rest)})
		if err != nil {
			t.Errorf("%d: %v", i, err)
			continue
		}
		spent += res.CostUSD
		if first > 0 {
			firsts, wholes = append(firsts, first), append(wholes, rest)
		}
		t.Logf("%d %s | first after %.1f s, all after %.1f s, %d characters, %d messages, $%.4f\nQ: %s\n%s", i, personas[i%len(personas)],
			first.Seconds(), rest.Seconds(), len([]rune(res.Answer)), len(there), res.CostUSD, question, strings.Join(there, "\n----- next message -----\n"))
		if got := strings.Join(there, "\n\n"); got != res.Answer {
			t.Errorf("%d: the channel does not show the answer that is kept:\n%q\n%q", i, got, res.Answer)
		}
	}
	for i := range firsts {
		t.Logf("sooner by %.1f s (%.1f instead of %.1f)", (wholes[i] - firsts[i]).Seconds(), firsts[i].Seconds(), wholes[i].Seconds())
	}
	t.Logf("%d of %d replies had a first part; $%.4f spent", len(firsts), len(asked), spent)
}
