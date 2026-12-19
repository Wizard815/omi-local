package house

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Pendant news for Radio Tower: battery low, a pendant gone quiet, a
// firmware update out. Only news about the pendant itself goes there, never
// anything heard; Radio Tower's omi desk can post but never read.

const (
	batteryLow   = 15 // percent: say so once
	batteryOK    = 30 // percent: charged again, may say it again later
	pendantQuiet = 2 * time.Hour
	newsEvery    = 5 * time.Minute
)

func (h *House) pendantNews(ctx context.Context, now time.Time) {
	if h.Links == nil || h.Links.RadioURL == "" || h.Links.RadioKey == "" {
		return
	}
	h.mu.Lock()
	if now.Sub(h.newsAt) < newsEvery {
		h.mu.Unlock()
		return
	}
	h.newsAt = now
	h.mu.Unlock()
	people, err := h.DB.People(ctx)
	if err != nil {
		return
	}
	for _, p := range people {
		on := p.Role == "admin" // members opt in: it's their pendant
		if pr := ReadPrefs(p.Prefs); pr.Radio != nil {
			on = *pr.Radio
		}
		if !on {
			continue
		}
		devs, err := h.DB.Devices(ctx, p.ID)
		if err != nil {
			continue
		}
		for _, d := range devs {
			name := d.Name
			if name == "" {
				name = "pendant"
			}
			who := p.Name + "'s " + name
			flag := func(what, v string) bool { // true when it changed
				k := "radio_" + what + "_" + d.ID
				if h.DB.Setting(ctx, k) == v {
					return false
				}
				h.DB.SetSetting(ctx, k, v)
				return true
			}
			switch {
			case d.Battery >= 0 && d.Battery <= batteryLow:
				if flag("battery", "low") {
					h.radio(ctx, fmt.Sprintf("🔋 %s battery is at %d%%. Charge it soon, or it stops listening.", who, d.Battery))
				}
			case d.Battery >= batteryOK:
				flag("battery", "")
			}
			seen := time.UnixMilli(d.LastSeen)
			if d.LastSeen > 0 && now.Sub(seen) > pendantQuiet && now.Sub(seen) < 7*24*time.Hour {
				if flag("quiet", "quiet") {
					h.radio(ctx, fmt.Sprintf("📴 %s hasn't been heard from since %s. It may be off, out of battery or away from the phone.", who, seen.In(h.Cfg.Loc).Format("Mon 3:04 PM")))
				}
			} else if now.Sub(seen) < newsEvery {
				flag("quiet", "")
			}
			if fw, ok := h.FW.For(d.Model, d.Firmware); ok && flag("firmware", fw.Version) {
				h.radio(ctx, fmt.Sprintf("⬆️ Firmware %s is out for %s (it runs %s). Update from the phone: Omi app, Devices.", fw.Version, who, d.Firmware))
			}
		}
	}
}

func (h *House) radio(ctx context.Context, text string) {
	b, _ := json.Marshal(map[string]string{"room": "office", "kind": "news", "text": text})
	h.DB.Enqueue(ctx, "radio", string(b))
}
