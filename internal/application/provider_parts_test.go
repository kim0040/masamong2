package application_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/errcode"
)

// kmaHost is KMA's API Hub for a key whose owner applied for some of the three services; the others answer 403.
func kmaHost(t *testing.T, refused map[string]int) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for path, status := range refused {
			if strings.Contains(r.URL.Path, path) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"result":{"status":403,"message":"활용신청이 필요한 API 입니다."}}`))
				return
			}
		}
		if strings.Contains(r.URL.Path, "wrn_now_data") {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`{"response":{"header":{"resultCode":"03","resultMsg":"NO_DATA"}}}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestKMAKeyIsTestedForEveryServiceTheBotUses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		refused map[string]int
		off     []string
		used    int
	}{
		{"all three are applied for", nil, nil, 3},
		{"no earthquakes", map[string]int{"getEqkMsg": 403}, []string{"earthquakes"}, 3},
		{"nothing is applied for", map[string]int{"getEqkMsg": 403, "getUltraSrtNcst": 403, "wrn_now_data": 403}, []string{"weather", "warnings", "earthquakes"}, 3},
	} {
		svc := setupSvc(t)
		pointAt(t, svc, "kma", kmaHost(t, tc.refused), "KMA_TEST_KEY", "k")
		r := exec(svc, "providers.test", map[string]any{"id": "kma"})
		off, _ := r.Output["not_enabled"].([]string)
		if !r.OK || !slices.Equal(off, tc.off) {
			t.Fatalf("%s: not enabled %v, want %v (%+v)", tc.name, off, tc.off, r.Error)
		}
		said, _ := r.Output["message"].(string)
		if tc.off == nil && said != "" || tc.off != nil && (!strings.Contains(said, "지진통보문조회") || !strings.Contains(said, "apihub.kma.go.kr")) {
			t.Errorf("%s: %q", tc.name, said)
		}
		health := out(t, svc, "providers.list", nil)["health"]
		if got := strings.Contains(asJSON(t, health), `"kma":{"last_ok"`); got != (tc.off == nil) {
			t.Errorf("%s: health %s", tc.name, asJSON(t, health))
		}
		if st, _ := svc.Registry().Status("kma"); st.UsedToday != tc.used {
			t.Errorf("%s: %d requests counted, want %d", tc.name, st.UsedToday, tc.used)
		}
	}

	// a key that KMA does not know is no matter of applying
	svc := setupSvc(t)
	pointAt(t, svc, "kma", kmaHost(t, map[string]int{"getUltraSrtNcst": 401}), "KMA_TEST_KEY", "k")
	if r := exec(svc, "providers.test", map[string]any{"id": "kma"}); r.OK || r.Error.Code == errcode.InvalidInput {
		t.Errorf("a refused key: %+v", r)
	}
}

func TestKakaoKeyIsTestedForPlacesToo(t *testing.T) {
	t.Parallel()
	places := http.StatusForbidden
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/v2/local/") {
			w.WriteHeader(places)
		}
		_, _ = w.Write([]byte(`{"documents":[],"meta":{}}`))
	}))
	t.Cleanup(srv.Close)
	svc := setupSvc(t)
	pointAt(t, svc, "kakao", srv.URL, "KAKAO_TEST_KEY", "kakao-test-key")
	ask := func() action.Result { return exec(svc, "providers.test", map[string]any{"id": "kakao"}) }
	if r := ask(); !r.OK || !strings.Contains(r.Output["message"].(string), "Kakao Map") {
		t.Fatalf("Kakao Map is off: %+v", r)
	}
	places = http.StatusOK
	if r := ask(); !r.OK || r.Output["message"] != nil {
		t.Fatalf("both work: %+v", r)
	}
}
