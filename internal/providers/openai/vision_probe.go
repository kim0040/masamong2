package openai

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"maps"
	"math/big"
	"net/http"
	"strings"
	"time"

	"masamong/internal/providers"
)

// VisionProbeMaxTokens is the probe's output cap: the conservative settlement charges it as the
// worst-case completion length.
const VisionProbeMaxTokens = 64

// ProbeVision asks model to name the color of a small generated PNG. It is a diagnostic request only:
// it does not read or change the learned-shape/refusal memories, so a probe never alters production chat.
// The status is recognized, unsupported (the host clearly says the model takes no pictures) or
// inconclusive (the call was accepted but the answer was not one exact color word). Transport, key,
// quota and parse failures are returned as their typed errors.
func (a *Adapter) ProbeVision(ctx context.Context, model string) (string, ChatResult, error) {
	if !a.Configured() {
		return "", ChatResult{}, fmt.Errorf("%w: %v", ErrProbeNotSent, providers.ErrNoCredential)
	}
	// The single-attempt guarantee lives here, not with the caller: a chargeable diagnostic is never
	// retried and never followed across a redirect, whoever drives the adapter (mirrors ProbeChat).
	client := *a.Client
	client.MaxRetries = 0
	if client.HTTP != nil {
		hc := *client.HTTP
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client.HTTP = &hc
	}
	probe := New(&client, a.BaseURL, a.Cred)
	probe.API = a.API
	probe.Headers = maps.Clone(a.Headers)
	probe.ByokOnly = maps.Clone(a.ByokOnly)
	probe.Price, probe.CachedPrice, probe.ContextPrice = a.Price, a.CachedPrice, a.ContextPrice
	probe.Caps = a.Caps
	colors, picture, err := visionProbeImage()
	if err != nil {
		return "", ChatResult{}, fmt.Errorf("%w: %v", ErrProbeNotSent, err)
	}
	req := ChatRequest{
		Model: model,
		Messages: []Message{{
			Role:    "user",
			Content: "Read the four horizontal stripes from top to bottom. Reply with four color words separated by spaces. Use only red, green, blue, or yellow; colors may repeat.",
			Images:  []ImagePart{{MIME: "image/png", Data: picture}},
		}},
		MaxTokens: VisionProbeMaxTokens,
		Once:      true,
	}
	requestedAt := time.Now()
	body, err := probe.shapedBody(req, shape{}, probe.knownCaps(req.Model))
	if err != nil {
		return "", ChatResult{}, fmt.Errorf("%w: %v", ErrProbeNotSent, err)
	}
	addr, headers := probe.BaseURL+"/chat/completions", probe.headers()
	if probe.API == APIAnthropic {
		addr, headers = probe.anthropicBase()+"/messages", probe.anthropicHeaders()
	}
	resp, err := client.PostJSON(final(ctx), addr, headers, body)
	if err != nil {
		err = mapErr(err, resp)
		failed := ChatResult{}
		if resp != nil {
			failed.Elapsed = resp.Elapsed // Usage keeps the time of the HTTP attempt even when it failed
		}
		if visionRefused(err) {
			return "unsupported", failed, nil
		}
		return "", failed, err
	}
	parse := ParseChat
	if probe.API == APIAnthropic {
		parse = ParseAnthropicChat
	}
	out, err := parse(resp.ContentType, resp.Body)
	out.Elapsed = resp.Elapsed
	if err == nil || out.PromptTokens+out.CompletionTokens > 0 {
		probe.estimateWrittenAt(&out.CostUSD, &out.CostEstimated, req.Model, out.PromptTokens, out.CachedTokens, out.CacheWriteTokens, out.CompletionTokens, requestedAt)
	}
	if err != nil {
		return "", out, err
	}
	answer := strings.ToLower(strings.TrimSpace(out.Content))
	answer = strings.TrimSuffix(answer, ".")
	answer = strings.ReplaceAll(answer, ",", " ")
	if strings.Join(strings.Fields(answer), " ") == strings.Join(colors, " ") {
		return "recognized", out, nil
	}
	return "inconclusive", out, nil
}

// visionProbeImage is a 128×128 PNG of four horizontal 32px stripes, each independently sampled
// with crypto/rand. A model that ignores the image and guesses the vocabulary has only a 1/256
// chance of matching the ordered sequence; the answer is never written into the request beyond the
// fixed instruction's color vocabulary.
func visionProbeImage() ([]string, []byte, error) {
	palette := []struct {
		name string
		rgb  color.RGBA
	}{
		{"red", color.RGBA{R: 224, G: 49, B: 49, A: 255}},
		{"green", color.RGBA{R: 47, G: 158, B: 68, A: 255}},
		{"blue", color.RGBA{R: 25, G: 113, B: 194, A: 255}},
		{"yellow", color.RGBA{R: 245, G: 159, B: 0, A: 255}},
	}
	img := image.NewRGBA(image.Rect(0, 0, 128, 128))
	colors := make([]string, 4)
	for stripe := 0; stripe < 4; stripe++ {
		n, err := cryptorand.Int(cryptorand.Reader, big.NewInt(int64(len(palette))))
		if err != nil {
			return nil, nil, err
		}
		pick := palette[n.Int64()]
		colors[stripe] = pick.name
		for y := stripe * 32; y < (stripe+1)*32; y++ {
			for x := 0; x < 128; x++ {
				img.SetRGBA(x, y, pick.rgb)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, nil, err
	}
	return colors, buf.Bytes(), nil
}
