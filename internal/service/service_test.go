package service_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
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

func TestPageAndItsAssetsAreServed(t *testing.T) {
	url := start(t, t.TempDir(), newClock())
	get := func(path string) (string, http.Header) {
		res, err := http.Get(url + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			t.Errorf("GET %s = %d", path, res.StatusCode)
		}
		if csp := res.Header.Get("Content-Security-Policy"); csp != "default-src 'self'" {
			t.Errorf("GET %s Content-Security-Policy = %q", path, csp)
		}
		return string(body), res.Header
	}
	page, header := get("/")
	if c := header.Get("Cache-Control"); c != "" {
		t.Errorf("the page is cached (%q), so an upgrade would not show", c)
	}
	assets := regexp.MustCompile(`"(/assets/[^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(assets) < 2 {
		t.Fatalf("the page has no script and style:\n%s", page)
	}
	for _, m := range assets {
		if _, header := get(m[1]); !strings.Contains(header.Get("Cache-Control"), "immutable") {
			t.Errorf("%s is not cached", m[1])
		}
	}
}

func TestLiveUpdatesReportHealthAndEndWithTheService(t *testing.T) {
	dir := t.TempDir()
	s, err := service.Start(context.Background(), options(dir, newClock()))
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Get("http://" + s.Addr() + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	next := func() (h health) {
		t.Helper()
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				if err := json.Unmarshal([]byte(data), &h); err != nil {
					t.Fatal(err)
				}
				return h
			}
		}
		t.Fatalf("the stream ended: %v", lines.Err())
		return h
	}
	if h := next(); h.Status != "ok" || h.Rustic != "0.12.0" {
		t.Errorf("first update = %+v, want the current state", h)
	}
	if err := os.Remove(filepath.Join(dir, "rusticle.db")); err != nil {
		t.Fatal(err)
	}
	if h := next(); h.Status != "unhealthy" {
		t.Errorf("update after the database was deleted = %+v", h)
	}
	began := time.Now()
	if err := s.Close(); err != nil {
		t.Errorf("close with an open page: %v", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("an open page held up shutdown for %v", took)
	}
}

// Browsers open spare connections, and Go's shutdown waits for their first request.
func TestUnusedConnectionDoesNotFailShutdown(t *testing.T) {
	t.Parallel()
	s, err := service.Start(context.Background(), options(t.TempDir(), newClock()))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", s.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Connections are accepted in order, so this answer means the one above was too.
	if code := getJSON(t, "http://"+s.Addr()+"/api/health", &health{}); code != 200 {
		t.Fatalf("health = %d", code)
	}
	if err := s.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}
