package discord

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The slash command's region option is a place: words that are verbs when typed after !내설정 ("초기화",
// "clear", "timezone …") are not read as a reset or another setting.
func TestMySettingsSlashRegionIsAPlace(t *testing.T) {
	cmd, ok := ByName(shippedCatalog(), "mysettings")
	if !ok {
		t.Fatal("mysettings command missing")
	}
	for _, v := range []string{"초기화", "reset", "시간대 Asia/Tokyo", "Seoul"} {
		_, in := cmd.Build(map[string]string{"region": v}, InvokeContext{})
		if want := map[string]any{"weather_region": v}; !reflect.DeepEqual(in, want) {
			t.Errorf("/mysettings region:%q -> %v, want %v", v, in, want)
		}
	}
	// typed words still carry verbs
	typed := InvokeContext{Typed: true}
	for v, want := range map[string]map[string]any{
		"초기화":            {"reset": true},
		"시간대 Asia/Tokyo": {"timezone": "Asia/Tokyo"},
		"서울":             {"weather_region": "서울"},
		"지역 부산":          {"weather_region": "부산"},
	} {
		if _, in := cmd.Build(map[string]string{"region": v}, typed); !reflect.DeepEqual(in, want) {
			t.Errorf("!내설정 %s -> %v, want %v", v, in, want)
		}
	}
}

// Everyone can pick each language the bot has texts in, under the language's own name, and the answer comes in it.
func TestMySettingsOffersEveryLanguage(t *testing.T) {
	cat, svc := shippedCatalog(), everythingOn(t)
	cmd, _ := ByName(cat, "mysettings")
	labels, tags := map[string]string{}, []string{}
	for _, o := range localized(cat, cmd).Options {
		if o.Name != "language" {
			continue
		}
		for _, c := range o.Choices {
			tag := fmt.Sprint(c.Value)
			labels[tag], tags = c.Name, append(tags, tag)
			if own := len(c.NameLocalizations) == 0; own != (tag != "default") {
				t.Errorf("%s: a language keeps its own name in every client, %q", tag, c.NameLocalizations)
			}
		}
	}
	if want := append(cat.Locales(), "default"); !slices.Equal(tags, want) {
		t.Fatalf("choices %v, want %v", tags, want)
	}
	if labels["ko"] != "한국어" || labels["ja"] != "日本語" || labels["zh-Hans"] != "简体中文" || labels["es"] != "Español" || labels["en"] != "English" {
		t.Errorf("labels: %v", labels)
	}

	ictx := InvokeContext{GuildID: "g", ChannelID: "c", UserID: "u1", UserName: "a", Locale: "ko", Private: true, words: cat}
	for _, tag := range tags {
		res := svc.Execute(context.Background(), requestFor(cmd, map[string]string{"language": tag}, ictx, "r-"+tag))
		if !res.OK {
			t.Fatalf("%s: %+v", tag, res.Error)
		}
		text := embedText(Render(cat, res, cmd, "ko"))
		if tag == "default" {
			if got := svc.LocaleFor("u1", "fr"); got != "fr" {
				t.Errorf("default keeps %q", got)
			}
			continue
		}
		if got := svc.LocaleFor("u1", ""); got != tag || !strings.Contains(text, labels[tag]) || !strings.Contains(text, cat.T(tag, "prefs.saved")) {
			t.Errorf("%s: saved %q, card %s", tag, got, text)
		}
		if strings.Contains(text, "`") {
			t.Errorf("%s: a footer shows its Markdown: %s", tag, text)
		}
	}

	// typed: the tag, the language's own name or what any catalog calls it
	for v, want := range map[string]string{"언어 일본어": "ja", "언어 日本語": "ja", "언어 ZH-Hans": "zh-Hans", "언어 중국어": "zh-Hans", "language Spanish": "es", "언어 한국어": "ko", "idioma inglés": "en",
		"언어 기본": "", "언어 en-GB": "en-GB", "언어 엘프어": "엘프어"} {
		if _, in := cmd.Build(map[string]string{"region": v}, InvokeContext{Typed: true, words: cat}); !reflect.DeepEqual(in, map[string]any{"locale": want}) {
			t.Errorf("!내설정 %s -> %v, want %q", v, in, want)
		}
	}
}

// The period words after !랭킹 come from every language's catalog; anything else is the default week.
func TestRankingPeriodWordsFromTheCatalogs(t *testing.T) {
	for v, want := range map[string]string{
		"오늘": "today", "today": "today", "今日": "today", "hoy": "today",
		"이번 주": "week", "week": "week", "今週": "week",
		"이번달": "month", "This Month": "month", "本月": "month", "mes": "month",
		"전체": "all", "ALL": "all", "累計": "all", "todo": "all",
		"": "week", "어제": "week", "yesterday": "week",
	} {
		if got := rankingPeriod(shippedCatalog(), v); got != want {
			t.Errorf("rankingPeriod(shippedCatalog(), %q) = %q, want %q", v, got, want)
		}
	}
}
