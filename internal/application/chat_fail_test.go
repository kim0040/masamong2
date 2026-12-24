package application_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/tools"
)

// The console's test answer is the first thing a new operator tries. When it fails it says what to do: put credit on
// the account, enter the key again, choose another model. It used to say that a step of the memory did not finish.
func TestAFailedTestAnswerSaysWhatToDo(t *testing.T) {
	t.Parallel()
	refusing := func(status int, body string) func(*testing.T) *application.Service {
		return func(t *testing.T) *application.Service {
			host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(host.Close)
			return routedSvc(t, host.URL, host.URL)
		}
	}
	changed := func(edit func(*config.Document)) func(*testing.T) *application.Service {
		return func(t *testing.T) *application.Service {
			svc := routedSvc(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
			applyDoc(t, svc, edit)
			return svc
		}
	}
	ask := func(svc *application.Service) action.Result {
		return asKo(svc, "chat.respond", map[string]any{"guild_id": "g", "channel_id": "c", "message": "안녕"}, nil)
	}
	for _, c := range []struct {
		name  string
		svc   func(*testing.T) *application.Service
		code  string
		words string // of the Korean sentence
	}{
		{"no credit", refusing(402, `{"error":{"message":"Insufficient credits","code":402,"metadata":{"limit_source":"openrouter_credits"}}}`), errcode.ProviderRejected, "크레딧을 충전"},
		{"a refused key", refusing(401, `{"error":{"message":"No auth credentials found","code":401}}`), errcode.ProviderRejected, "키를 다시"},
		{"an unknown model", refusing(404, `{"error":{"message":"No endpoints found for shared/model.","code":404}}`), errcode.ProviderRejected, "shared/model 모델을 쓸 수 없어서"},
		{"the daily limit that is set here", func(t *testing.T) *application.Service {
			svc := changed(func(d *config.Document) {
				p := d.Providers["resp-host"]
				p.DailyLimit = 1
				d.Providers["resp-host"] = p
			})(t)
			ask(svc)
			return svc
		}, errcode.ToolLimited, "하루 호출 한도"},
		{"the limit of replies", func(t *testing.T) *application.Service {
			svc := changed(func(d *config.Document) {
				d.Tools["chat.respond"] = tools.Settings{Limits: tools.Limits{PerDay: 1}}
			})(t)
			ask(svc)
			return svc
		}, errcode.ToolLimited, "정해 둔 사용 한도"},
		{"a refused key of one's own", refusing(403, `{"error":{"message":"invalid x-api-key","code":403,"metadata":{"is_byok":true}}}`), errcode.ProviderRejected, "BYOK"},
		{"declined", refusing(403, `{"error":{"message":"The request was stopped.","code":"content_policy_violation"}}`), errcode.ProviderUnavailable, "다른 말로"},
		{"nobody there", changed(func(*config.Document) {}), errcode.ProviderUnavailable, "인터넷 연결"},
		{"replies off", changed(func(d *config.Document) { d.Tools["chat.respond"] = tools.Settings{Enabled: boolp(false)} }), errcode.FeatureDisabled, "꺼져 있습니다"},
		{"no key", changed(func(d *config.Document) {
			p := d.Providers["resp-host"]
			p.CredentialRef = "env:MASAMONG_NO_SUCH_KEY_IN_TESTS"
			d.Providers["resp-host"] = p
		}), errcode.ProviderUnconfigured, "키가 아직 없어서"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			res := ask(c.svc(t))
			if res.OK || res.Error == nil {
				t.Fatalf("answered: %+v", res.Output)
			}
			if res.Error.Code != c.code || !strings.Contains(res.Error.Message, c.words) || strings.ContainsAny(res.Error.Message, "{}") || strings.Contains(res.Error.Message, "기억") {
				t.Fatalf("%s: %s", res.Error.Code, res.Error.Message)
			}
		})
	}
}
