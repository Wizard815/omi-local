package argos

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestArgos_CompleteTurnsThinkingOffAndDropsThinkBlocks(t *testing.T) {
	var got map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"<think>hmm</think>\n{\"a\":1}"}}]}`))
	}))
	defer ts.Close()
	c := &Client{URL: ts.URL, Chat: "omi"}
	ans, err := c.Complete(context.Background(), []Msg{{Role: "user", Content: "x"}}, true, 100, "low")
	if err != nil || ans != `{"a":1}` {
		t.Fatalf("%q %v", ans, err)
	}
	if got["chat_template_kwargs"].(map[string]any)["enable_thinking"] != false || got["reasoning"].(map[string]any)["enabled"] != false {
		t.Fatalf("thinking not off: %v", got)
	}
}
