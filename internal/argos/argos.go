// Package argos is Omi's one door to models: speech to text, chat and
// embeddings, all through Argos's OpenAI-compatible /v1.
package argos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrOff means model calls are switched off.
var ErrOff = errors.New("model calls are switched off")

type Client struct {
	URL   string // e.g. http://argos:8080/v1
	Key   string
	STT   string // Argos name for speech to text (whisper-1)
	Chat  string // Argos name for summaries and answers (omi)
	Embed string // Argos name for embeddings (omi-embed); empty = no embeddings
	Voice string // Argos name for speaker embeddings (speaker-embed); empty = no voice labels
	On    func(context.Context) bool
	HTTP  *http.Client
}

func (c *Client) ok(ctx context.Context) error {
	if c.URL == "" {
		return errors.New("no Argos address set (OMI_ARGOS_URL)")
	}
	if c.On != nil && !c.On(ctx) {
		return ErrOff
	}
	return nil
}

func (c *Client) do(ctx context.Context, path, ctype string, body []byte, priority string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("X-Argos-App", "omi")
	if priority != "" {
		req.Header.Set("X-Argos-Priority", priority)
	}
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Minute}
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("Argos isn't answering: %v", err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode != 200 {
		return fmt.Errorf("Argos said %d: %s", res.StatusCode, strings.TrimSpace(string(b[:min(len(b), 300)])))
	}
	return json.Unmarshal(b, out)
}

// Transcribe sends a WAV to Argos's speech to text.
func (c *Client) Transcribe(ctx context.Context, wav []byte, priority string) (string, error) {
	if err := c.ok(ctx); err != nil {
		return "", err
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	w.WriteField("model", c.STT)
	w.WriteField("response_format", "json")
	fw, _ := w.CreateFormFile("file", "piece.wav")
	fw.Write(wav)
	w.Close()
	var out struct {
		Text string `json:"text"`
	}
	if err := c.do(ctx, "/audio/transcriptions", w.FormDataContentType(), b.Bytes(), priority, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Text), nil
}

type Msg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Complete asks the chat model. jsonOut asks for a JSON object back.
func (c *Client) Complete(ctx context.Context, msgs []Msg, jsonOut bool, maxTokens int, priority string) (string, error) {
	if err := c.ok(ctx); err != nil {
		return "", err
	}
	req := map[string]any{"model": c.Chat, "messages": msgs, "max_tokens": maxTokens, "temperature": 0.2}
	if jsonOut {
		req["response_format"] = map[string]string{"type": "json_object"}
	}
	// Summaries and answers don't need a reasoning block, and a thinking
	// model would spend max_tokens on it and send nothing. llama.cpp (Argos)
	// reads chat_template_kwargs; OpenRouter-style servers read reasoning.
	req["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	req["reasoning"] = map[string]any{"enabled": false}
	body, _ := json.Marshal(req)
	var out struct {
		Choices []struct {
			Message Msg `json:"message"`
		} `json:"choices"`
	}
	if err := c.do(ctx, "/chat/completions", "application/json", body, priority, &out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", errors.New("Argos sent no answer")
	}
	ans := strings.TrimSpace(stripThink(out.Choices[0].Message.Content))
	if ans == "" {
		return "", errors.New("the model sent an empty answer (a thinking model that ran out of tokens?)")
	}
	return ans, nil
}

// stripThink drops a <think>…</think> block some models put in the answer.
func stripThink(s string) string {
	for {
		i := strings.Index(s, "<think>")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "</think>")
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+j+len("</think>"):]
	}
}

// Embeddings returns one vector per text. Without an embed model it returns nil.
func (c *Client) Embeddings(ctx context.Context, texts []string) ([][]float32, error) {
	if c.Embed == "" || len(texts) == 0 {
		return nil, nil
	}
	if err := c.ok(ctx); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{"model": c.Embed, "input": texts})
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := c.do(ctx, "/embeddings", "application/json", body, "low", &out); err != nil {
		return nil, err
	}
	vs := make([][]float32, len(texts))
	for _, d := range out.Data {
		if d.Index >= 0 && d.Index < len(vs) {
			vs[d.Index] = d.Embedding
		}
	}
	return vs, nil
}

// Ping says whether Argos answers its model list (for the House page). It is
// not a model call, so it works with Model calls off.
func (c *Client) Ping(ctx context.Context) bool {
	if c.URL == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(c.URL, "/")+"/models", nil)
	if err != nil {
		return false
	}
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	req.Header.Set("X-Argos-App", "omi")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 3 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == 200
}

// SpeakerEmbed returns a voice print of a WAV from Argos's speaker model
// (POST /upstream/<model>/embed, multipart file, {"embedding": [...]}). Without
// a voice model it returns nil.
func (c *Client) SpeakerEmbed(ctx context.Context, wav []byte) ([]float32, error) {
	if c.Voice == "" {
		return nil, nil
	}
	if err := c.ok(ctx); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	fw, _ := w.CreateFormFile("file", "piece.wav")
	fw.Write(wav)
	w.Close()
	root := *c
	root.URL = strings.TrimSuffix(strings.TrimRight(c.URL, "/"), "/v1")
	var out struct {
		Embedding []float32 `json:"embedding"`
	}
	if err := root.do(ctx, "/upstream/"+url.PathEscape(c.Voice)+"/embed", w.FormDataContentType(), b.Bytes(), "low", &out); err != nil {
		return nil, err
	}
	if len(out.Embedding) == 0 {
		return nil, errors.New("the voice model sent no embedding")
	}
	return out.Embedding, nil
}

// JSONObject cuts the first {...} out of a model answer (some models wrap
// it in words or a code fence).
func JSONObject(s string) string {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return ""
	}
	return s[i : j+1]
}
