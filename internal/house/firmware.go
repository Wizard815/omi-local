package house

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Firmware updates: Omi keeps the pendant on stock firmware, so it looks at
// the public Omi firmware releases once a day (metadata only, no login) and
// tells the person on the Devices page when a newer one is out. The update
// itself is done from the phone with Nordic's "nRF Connect Device Manager"
// app and the release's OTA zip (docs/android.md).

// Firmware is the newest stock release for one pendant model.
type Firmware struct {
	Version  string `json:"version"`
	Tag      string `json:"tag"`
	URL      string `json:"url"`       // release page
	Zip      string `json:"zip"`       // the OTA zip
	MinFirst string `json:"min_first"` // the pendant must be on at least this first
	Notes    string `json:"notes,omitempty"`
}

type FirmwareWatch struct {
	URL  string // releases API; "" = off
	HTTP *http.Client

	mu      sync.Mutex
	checked time.Time
	latest  map[string]Firmware // tag prefix -> newest
	err     string
}

// prefixFor maps the model the pendant reports (device info 2a24) to the
// release tag prefix.
func prefixFor(model string) string {
	switch strings.TrimSpace(model) {
	case "Omi CV 1", "nrf5340":
		return "Omi_CV1"
	case "Omi DevKit 2":
		return "Omi_DK2"
	case "Friend DevKit 1", "Friend", "Friend DevKit 1 SPI SD":
		return "Friend"
	}
	return ""
}

var kvBlock = regexp.MustCompile(`(?s)<!-- KEY_VALUE_START\s*(.*?)\s*KEY_VALUE_END -->`)

func releaseKV(body string) map[string]string {
	out := map[string]string{}
	m := kvBlock.FindStringSubmatch(body)
	if m == nil {
		return out
	}
	for _, line := range strings.Split(m[1], "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

func parseVersion(s string) []int {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	var out []int
	for _, p := range strings.Split(s, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	for len(out) < 3 {
		out = append(out, 0)
	}
	return out
}

// Newer says whether version a is newer than b.
func Newer(a, b string) bool {
	va, vb := parseVersion(a), parseVersion(b)
	if va == nil || vb == nil {
		return false
	}
	for i := 0; i < len(va) && i < len(vb); i++ {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return len(va) > len(vb)
}

type ghRelease struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Published  string `json:"published_at"`
	Body       string `json:"body"`
	HTML       string `json:"html_url"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// Check reads the releases if the last read is over a day old.
func (f *FirmwareWatch) Check(ctx context.Context, now time.Time) {
	if f == nil || f.URL == "" {
		return
	}
	f.mu.Lock()
	if now.Sub(f.checked) < 24*time.Hour {
		f.mu.Unlock()
		return
	}
	f.checked = now
	f.mu.Unlock()
	latest, err := f.read(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		f.err = err.Error()
		f.checked = now.Add(-23 * time.Hour) // try again in an hour
		return
	}
	f.latest, f.err = latest, ""
}

func (f *FirmwareWatch) read(ctx context.Context) (map[string]Firmware, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", f.URL, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	hc := f.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("firmware releases: %v", err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("firmware releases said %d", res.StatusCode)
	}
	var rels []ghRelease
	if err := json.Unmarshal(b, &rels); err != nil {
		return nil, fmt.Errorf("firmware releases: %v", err)
	}
	return pickFirmware(rels), nil
}

var tagRe = regexp.MustCompile(`^([A-Za-z0-9]+(?:_[A-Za-z0-9]+)*)_v[0-9]+(?:\.[0-9]+){1,2}$`)

// pickFirmware keeps, per tag prefix, the newest published release that is
// out for everyone (not blocked, no test audience, rollout 100%).
func pickFirmware(rels []ghRelease) map[string]Firmware {
	out := map[string]Firmware{}
	for _, r := range rels {
		m := tagRe.FindStringSubmatch(r.Tag)
		if r.Draft || r.Prerelease || r.Published == "" || m == nil {
			continue
		}
		kv := releaseKV(r.Body)
		if strings.ToLower(kv["blocked"]) == "true" || kv["allow_uid_sha256"] != "" || kv["channels"] != "" {
			continue
		}
		if p := kv["rollout_percent"]; p != "" && p != "100" {
			continue
		}
		v := kv["release_firmware_version"]
		if parseVersion(v) == nil {
			continue
		}
		fw := Firmware{Version: strings.TrimPrefix(v, "v"), Tag: r.Tag, URL: r.HTML, MinFirst: kv["minimum_firmware_required"], Notes: kv["changelog"]}
		for _, a := range r.Assets {
			if n := strings.ToLower(a.Name); strings.Contains(n, "ota") && strings.HasSuffix(n, ".zip") {
				fw.Zip = a.URL
			}
		}
		if fw.Zip == "" {
			continue
		}
		if old, ok := out[m[1]]; !ok || Newer(fw.Version, old.Version) {
			out[m[1]] = fw
		}
	}
	return out
}

// For says whether a pendant (model, firmware) has a newer release.
func (f *FirmwareWatch) For(model, firmware string) (Firmware, bool) {
	if f == nil {
		return Firmware{}, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	fw, ok := f.latest[prefixFor(model)]
	if !ok || firmware == "" || !Newer(fw.Version, firmware) {
		return Firmware{}, false
	}
	return fw, true
}

// Status is for the House page.
func (f *FirmwareWatch) Status() map[string]any {
	if f == nil || f.URL == "" {
		return map[string]any{"on": false}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return map[string]any{"on": true, "checked": f.checked, "error": f.err, "latest": f.latest}
}
