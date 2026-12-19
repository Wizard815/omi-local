package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// /mcp: apps (FAITH, Hermes, getmytools, the DASH gateway) read ONE
// person's conversations with that person's read key. It only reads: no
// tool changes anything, and none calls a model, so FAITH asking Omi can
// never loop back into FAITH.
var tools = []map[string]any{
	{"name": "omi_search", "description": "Search this person's own conversations picked up by their Omi pendant, by words and meaning. Returns dated snippets with conversation ids.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"query": map[string]string{"type": "string"}}, "required": []string{"query"}}},
	{"name": "omi_day", "description": "This person's day: the day summary, conversation titles and summaries, marked moments, plans heard and new action items. date is YYYY-MM-DD (default today).",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"date": map[string]string{"type": "string"}}}},
	{"name": "omi_conversation", "description": "One conversation's summary and full transcript, by id.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]string{"type": "integer"}}, "required": []string{"id"}}},
	{"name": "omi_memories", "description": "Lasting facts Omi kept about this person (newest first).",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
}

func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	tok := bearer(r)
	k, err := s.DB.KeyByHash(r.Context(), HashToken(tok))
	if !strings.HasPrefix(tok, ReadPrefix) || err != nil || k.Kind != "read" || k.Person == 0 {
		fail(w, 401, "Send a read key: Authorization: Bearer omi_read_… (make one on the Omi page, Keys)")
		return
	}
	var req struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	reply := func(result any) {
		writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	text := func(t string, isErr bool) {
		reply(map[string]any{"content": []any{map[string]string{"type": "text", "text": t}}, "isError": isErr})
	}
	switch req.Method {
	case "initialize":
		reply(map[string]any{"protocolVersion": "2025-06-18", "serverInfo": map[string]string{"name": "omi", "version": "1"},
			"capabilities": map[string]any{"tools": map[string]any{}}})
		return
	case "notifications/initialized":
		w.WriteHeader(202)
		return
	case "tools/list":
		reply(map[string]any{"tools": tools})
		return
	case "tools/call":
	default:
		writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "unknown method"}})
		return
	}
	ctx, loc := r.Context(), s.H.Cfg.Loc
	args := req.Params.Arguments
	str := func(k string) string { v, _ := args[k].(string); return strings.TrimSpace(v) }
	var b strings.Builder
	switch req.Params.Name {
	case "omi_search":
		q := str("query")
		if q == "" {
			text("Give a query.", true)
			return
		}
		hits, err := s.H.Search(ctx, k.Person, q, 10)
		if err != nil {
			text(err.Error(), true)
			return
		}
		if len(hits) == 0 {
			text("Nothing found.", false)
			return
		}
		for _, h := range hits {
			fmt.Fprintf(&b, "- [%d] %s %s: %s\n", h.Conversation, time.UnixMilli(h.Start).In(loc).Format("Mon 2 Jan 15:04"), h.Title, clip(h.Text, 400))
		}
	case "omi_day":
		day := time.Now()
		if d := str("date"); d != "" {
			t, err := time.ParseInLocation("2006-01-02", d, loc)
			if err != nil {
				text("date is YYYY-MM-DD", true)
				return
			}
			day = t
		}
		d, err := s.H.Day(ctx, k.Person, day)
		if err != nil {
			text(err.Error(), true)
			return
		}
		fmt.Fprintf(&b, "%s: %d conversations\n", d.Date, len(d.Conversations))
		if d.Summary != nil {
			fmt.Fprintf(&b, "Day summary: %s. %s\n", d.Summary.Title, d.Summary.Summary)
		}
		for i := len(d.Conversations) - 1; i >= 0; i-- {
			c := d.Conversations[i]
			mark := ""
			if c.Mark > 0 {
				mark = " (marked)"
			}
			fmt.Fprintf(&b, "- [%d] %s %s%s: %s\n", c.ID, time.UnixMilli(c.Start).In(loc).Format("15:04"), c.Title, mark, clip(c.Summary, 300))
		}
		for _, e := range d.Events {
			fmt.Fprintf(&b, "- plan heard: %s %s %s\n", e.Date, e.Time, e.Title)
		}
		for _, m := range d.Moments {
			fmt.Fprintf(&b, "- moment marked at %s\n", time.UnixMilli(m.At).In(loc).Format("15:04"))
		}
		for _, a := range d.Actions {
			fmt.Fprintf(&b, "- to do: %s\n", a.Text)
		}
	case "omi_conversation":
		id, _ := args["id"].(float64)
		c, err := s.DB.Conversation(ctx, int64(id), k.Person)
		if err != nil {
			text("No such conversation.", true)
			return
		}
		segs, _ := s.DB.Segments(ctx, c.ID)
		fmt.Fprintf(&b, "%s (%s)\n%s\n\n", c.Title, time.UnixMilli(c.Start).In(loc).Format("Mon 2 Jan 15:04"), c.Summary)
		for _, x := range segs {
			fmt.Fprintf(&b, "[%s] %s\n", time.UnixMilli(x.Start).In(loc).Format("15:04:05"), x.Text)
		}
	case "omi_memories":
		ms, _ := s.DB.Memories(ctx, k.Person, 100)
		for _, m := range ms {
			b.WriteString("- " + m.Text + "\n")
		}
		if len(ms) == 0 {
			b.WriteString("No memories yet.")
		}
	default:
		text("Unknown tool.", true)
		return
	}
	text(clip(b.String(), 20000), false)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
