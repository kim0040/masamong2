package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/providers"
)

type visionProbeRequest struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	Messages  []struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
	} `json:"messages"`
}

func probeColor(t *testing.T, raw []byte) (string, visionProbeRequest) {
	t.Helper()
	var req visionProbeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("probe body: %v", err)
	}
	if req.Model != "vision-model" || req.MaxTokens != 64 || len(req.Messages) != 1 {
		t.Fatalf("probe request shape: %+v", req)
	}
	var dataURL, prompt string
	for _, part := range req.Messages[0].Content {
		if part.Type == "image_url" {
			dataURL = part.ImageURL.URL
		}
		if part.Type == "text" {
			prompt = part.Text
		}
	}
	if prompt != "Read the four horizontal stripes from top to bottom. Reply with four color words separated by spaces. Use only red, green, blue, or yellow; colors may repeat." {
		t.Fatalf("fixed probe prompt changed: %q", prompt)
	}
	if !strings.HasPrefix(dataURL, "data:image/png;base64,") {
		t.Fatalf("no inline png: %q", dataURL)
	}
	rawPNG, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 128 || img.Bounds().Dy() != 128 {
		t.Fatalf("sample size: %v", img.Bounds())
	}
	colors := make([]string, 4)
	for stripe, y := range []int{16, 48, 80, 112} {
		r, g, b, _ := img.At(64, y).RGBA()
		switch {
		case r > 50000 && g < 15000:
			colors[stripe] = "red"
		case g > 30000 && r < 15000:
			colors[stripe] = "green"
		case b > 40000:
			colors[stripe] = "blue"
		default:
			colors[stripe] = "yellow"
		}
	}
	return strings.Join(colors, " "), req
}

func TestVisionProbeRecognizesInlinePNGColor(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer offline" {
			t.Errorf("unexpected probe request %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		raw, _ := io.ReadAll(r.Body)
		colors, _ := probeColor(t, raw)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": colors + "."}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 20, "completion_tokens": 1},
		})
	}))
	defer srv.Close()
	c := providers.NewClient(time.Second, nil)
	c.MaxRetries = 0
	a := New(c, srv.URL+"/v1", providers.Offline())
	status, res, err := a.ProbeVision(context.Background(), "vision-model")
	if err != nil || status != "recognized" || res.PromptTokens != 20 || res.CompletionTokens != 1 {
		t.Fatalf("probe: status=%q err=%v res=%+v", status, err, res)
	}
	if calls.Load() != 1 {
		t.Fatalf("one probe request, got %d", calls.Load())
	}
}

func TestVisionProbeStatusesAndNoRetries(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status  int
		body    string
		want    string
		errIs   error
		wantErr bool // a transport/upstream failure is an error either way; the invariant is the single attempt
	}{
		"clear refusal":    {400, `{"error":{"message":"image_url is only supported by certain models","type":"invalid_request_error"}}`, "unsupported", nil, false},
		"wrong answer":     {200, `{"choices":[{"message":{"content":"octarine"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`, "inconclusive", nil, false},
		"auth stays error": {401, `{"error":{"message":"bad key","code":401}}`, "", ErrAuth, true},
		"server failure":   {500, `{"error":{"message":"backend failed","code":500}}`, "", nil, true},
		"rate limited":     {429, `{"error":{"message":"slow down","code":429}}`, "", nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := providers.NewClient(time.Second, nil)
			c.MaxRetries = 7 // ProbeVision itself must not multiply a chargeable request even on a retrying client.
			a := New(c, srv.URL, providers.Offline())
			status, _, err := a.ProbeVision(context.Background(), "vision-model")
			errOK := tc.wantErr == (err != nil) && (tc.errIs == nil || errors.Is(err, tc.errIs))
			if status != tc.want || !errOK {
				t.Fatalf("status=%q err=%v want status=%q errIs=%v wantErr=%v", status, err, tc.want, tc.errIs, tc.wantErr)
			}
			if calls.Load() != 1 {
				t.Fatalf("no retry even on failure: %d calls", calls.Load())
			}
			if status == "unsupported" && a.VisionUnsupported("vision-model") {
				t.Fatal("a probe must not write production vision refusal memory")
			}
		})
	}
}

// A redirect is never followed either: the chargeable diagnostic stays one request even when the host
// answers 307 to another address (the client's normal policy would follow it).
func TestVisionProbeDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	var calls, followed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/other" {
			followed.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "red red red red"}, "finish_reason": "stop"}}})
			return
		}
		calls.Add(1)
		w.Header().Set("Location", "/v1/other")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c := providers.NewClient(time.Second, nil)
	c.MaxRetries = 3
	a := New(c, srv.URL+"/v1", providers.Offline())
	_, _, err := a.ProbeVision(context.Background(), "vision-model")
	if err == nil {
		t.Fatal("a 307 answer is not a successful probe")
	}
	if calls.Load() != 1 {
		t.Fatalf("exactly one chargeable request, got %d", calls.Load())
	}
	if followed.Load() != 0 {
		t.Fatalf("the redirect target must never be reached, got %d", followed.Load())
	}
}
