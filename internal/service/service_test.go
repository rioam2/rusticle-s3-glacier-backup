package service_test

import (
	"io"
	"net/http"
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

	for path, want := range map[string]string{"/": "<h1>Rusticle</h1>", "/app.js": "/api/health"} {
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
