package service_test

import (
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

type health struct {
	Status, Error, Rustic string
	Time                  time.Time
}

func TestHealthReportsPinnedRusticAndServiceTime(t *testing.T) {
	c := newClock()
	url := start(t, t.TempDir(), c)

	var h health
	if code := getJSON(t, url+"/api/health", &h); code != 200 || h.Status != "ok" {
		t.Fatalf("health = %d %+v", code, h)
	}
	if h.Rustic != "0.12.0" {
		t.Errorf("rustic = %q, want the pinned 0.12.0", h.Rustic)
	}
	c.Advance(48 * time.Hour)
	getJSON(t, url+"/api/health", &h)
	if want := time.Date(2030, 1, 4, 3, 4, 5, 0, time.UTC); !h.Time.Equal(want) {
		t.Errorf("time = %v, want %v", h.Time, want)
	}
}

func TestPlaceholderPageLoadsNothingFromOtherSites(t *testing.T) {
	url := start(t, t.TempDir(), newClock())

	for path, want := range map[string]string{"/": "<h1>Rusticle</h1>", "/app.js": "/api/health", "/style.css": "color"} {
		res, err := http.Get(url + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 || !strings.Contains(string(body), want) {
			t.Errorf("GET %s = %d %s", path, res.StatusCode, body)
		}
		if strings.Contains(string(body), "//") {
			t.Errorf("GET %s refers to another site:\n%s", path, body)
		}
		// The browser refuses anything the check above misses.
		if csp := res.Header.Get("Content-Security-Policy"); csp != "default-src 'self'" {
			t.Errorf("GET %s Content-Security-Policy = %q", path, csp)
		}
	}
}

func TestPageTextIsReadableInLightAndDark(t *testing.T) {
	res, err := http.Get(start(t, t.TempDir(), newClock()) + "/style.css")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	css, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	colors := map[string][]string{}
	for _, m := range regexp.MustCompile(`--color-([a-z-]+): light-dark\(#(\w{6}), #(\w{6})\)`).FindAllStringSubmatch(string(css), -1) {
		colors[m[1]] = m[2:]
	}
	for _, text := range []string{"text", "text-muted", "status-ok", "status-danger"} {
		for i, theme := range []string{"light", "dark"} {
			if colors[text] == nil || colors["ground"] == nil {
				t.Fatalf("style.css does not set %s and ground", text)
			}
			if c := contrast(t, colors[text][i], colors["ground"][i]); c < 4.5 {
				t.Errorf("%s has contrast %.1f in %s, want at least 4.5", text, c, theme)
			}
		}
	}
}

// contrast is the WCAG 2 contrast ratio of two rrggbb colors.
func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	luminance := func(hex string) float64 {
		n, err := strconv.ParseUint(hex, 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		linear := func(v uint64) float64 {
			c := float64(v&0xff) / 255
			if c <= 0.04045 {
				return c / 12.92
			}
			return math.Pow((c+0.055)/1.055, 2.4)
		}
		return 0.2126*linear(n>>16) + 0.7152*linear(n>>8) + 0.0722*linear(n)
	}
	x, y := luminance(a)+0.05, luminance(b)+0.05
	return max(x, y) / min(x, y)
}
