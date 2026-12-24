package application_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/testutil"
)

// silentHost is a model service that nobody may ask.
func silentHost(t *testing.T, asked *atomic.Int32) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// "disabled: true" stops every request to a service (config.Provider.Disabled), also when it is the first choice of a
// role: the role's first fallback on another service answers, a role without one is as if it was not set, and the
// embeddings keep their space, so that no stored vector looks like one of another model.
func TestAServiceThatIsTurnedOffIsAskedByNoRole(t *testing.T) {
	t.Parallel()
	var asked, answered atomic.Int32
	off, on := silentHost(t, &asked), chatServer(t, "다른 서비스가 답함", "stop", &answered)
	svc := routedSvc(t, off, off)
	applyDoc(t, svc, func(d *config.Document) {
		d.Providers["other"] = config.Provider{Kind: config.KindOpenAI, BaseURL: on, CredentialRef: "env:FAKE_OR_KEY"}
		d.Models["response"] = config.Model{Provider: "resp-host", Model: "first/model", Fallbacks: []config.ModelFallback{
			{Provider: "plan-host", Model: "second/model"}, {Provider: "other", Model: "third/model"}}}
		d.Models["planner"] = config.Model{Provider: "plan-host", Model: "plan/model"}
		d.Models["embed"] = config.Model{Provider: "plan-host", Model: "embed/model", Dimensions: 64}
		d.Models["rerank"] = config.Model{Provider: "plan-host", Model: "rerank/model"}
		d.Memory.Retrieve = "off"
	})
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	space := eng.EmbedSpace()
	if eng.Models.Rerank != "rerank/model" || space == "" {
		t.Fatalf("before: rerank %q, space %q", eng.Models.Rerank, space)
	}
	turnOff := func(ids ...string) {
		applyDoc(t, svc, func(d *config.Document) {
			for _, id := range ids {
				p := d.Providers[id]
				p.Disabled = true
				d.Providers[id] = p
			}
		})
		// a price list that was asked for while the service was on may still be on its way
		testutil.WaitFor(t, 30*time.Second, "the price lists", func() bool { return !application.FetchingPricesForTest(svc, "resp-host", "plan-host") })
		asked.Store(0)
	}
	chat := func() (string, error) {
		r, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", Message: "안녕", Speaker: "철수", SpeakerID: "u1"})
		return r.Answer, err
	}
	llm := func() string {
		r := svc.Execute(context.Background(), action.Request{Action: "runtime.doctor", Input: []byte(`{}`)})
		item, ok := r.Output["features"].(map[string]any)["llm"].(map[string]any)
		if !ok {
			t.Fatalf("no llm item: %+v", r.Output["features"])
		}
		return fmt.Sprint(item["status"])
	}

	turnOff("resp-host", "plan-host")
	if text, err := chat(); err != nil || !strings.Contains(text, "다른 서비스가 답함") {
		t.Fatalf("the fallback did not answer: %q, %v", text, err)
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("%d requests to services that are turned off", n)
	}
	if got := llm(); got != "ready" {
		t.Fatalf("doctor says %q while a fallback answers", got)
	}
	if eng, err = svc.MemoryEngine(); err != nil {
		t.Fatal(err)
	}
	if eng.Models.Rerank != "" || eng.LLM != nil || eng.EmbedSpace() != space {
		t.Fatalf("rerank %q, an adapter for the embeddings: %v, space %q (was %q)", eng.Models.Rerank, eng.LLM != nil, eng.EmbedSpace(), space)
	}

	turnOff("other")
	answers := answered.Load()
	if _, err := chat(); err == nil {
		t.Fatal("a turn was answered although every service is turned off")
	}
	if asked.Load() != 0 || answered.Load() != answers {
		t.Fatalf("services that are turned off were asked: %d, %d", asked.Load(), answered.Load()-answers)
	}
	if got := llm(); got != "unconfigured" {
		t.Fatalf("doctor says %q while no model can answer", got)
	}
}

// A role whose own service cannot be used (its key cannot be read) fails like one without a key. Its calls do not go to
// the embedding service, which would be asked for a model it does not have.
func TestAModelWithoutAUsableServiceIsNotAskedForElsewhere(t *testing.T) {
	t.Parallel()
	var asked atomic.Int32
	host := silentHost(t, &asked)
	svc := setupSvc(t)
	svc.SetEnvForTest(t, "FAKE_OR_KEY", "k")
	applyDoc(t, svc, func(d *config.Document) {
		d.Providers["embedder"] = config.Provider{Kind: config.KindOpenAI, BaseURL: host, CredentialRef: "env:FAKE_OR_KEY"}
		d.Providers["ranker"] = config.Provider{Kind: config.KindOpenAI, BaseURL: host, CredentialRef: "file:" + t.TempDir()} // a folder is no key file
		d.Models["embed"] = config.Model{Provider: "embedder", Model: "embed/model", Dimensions: 64}
		d.Models["rerank"] = config.Model{Provider: "ranker", Model: "rerank/model"}
		d.Models["summary"] = config.Model{Provider: "ranker", Model: "summary/model"}
	})
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if eng.LLM == nil || !eng.LLM.Configured() {
		t.Fatal("the embeddings have no adapter")
	}
	if eng.RerankLLM == nil || eng.RerankLLM.Configured() || eng.SummaryLLM == nil || eng.SummaryLLM.Configured() {
		t.Fatalf("rerank %+v, summary %+v: want adapters without a key", eng.RerankLLM, eng.SummaryLLM)
	}
	if eng.CallProviders.Rerank != "ranker" || eng.CallProviders.Summary != "ranker" {
		t.Fatalf("the calls are booked under %+v", eng.CallProviders)
	}
}
