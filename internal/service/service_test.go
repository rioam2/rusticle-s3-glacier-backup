package service_test

import (
	"bufio"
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
)

func TestHealthTellsStrangersNothingMore(t *testing.T) {
	i := start(t, options(t.TempDir(), newClock()))
	res, err := i.Get(i.url + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || strings.TrimSpace(string(got)) != `{"status":"ok"}` {
		t.Errorf("health = %d %s", res.StatusCode, got)
	}
}

func TestPageAndItsAssetsAreServed(t *testing.T) {
	url := start(t, options(t.TempDir(), newClock())).url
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
		if csp := res.Header.Get("Content-Security-Policy"); csp != "default-src 'self'; frame-ancestors 'none'" {
			t.Errorf("GET %s Content-Security-Policy = %q", path, csp)
		}
		return string(body), res.Header
	}
	page, header := get("/")
	if c := header.Get("Cache-Control"); c != "" {
		t.Errorf("the page is cached (%q), so an upgrade would not show", c)
	}
	if settings, _ := get("/settings"); settings != page {
		t.Errorf("GET /settings is not the page:\n%s", settings)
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

type update struct {
	Status, Error, Rustic string
	Time                  time.Time
	Attention             []struct{ Title, Text string }
	Running               []struct {
		ID        int64
		Name      string
		Stalled   bool
		Cancelled bool
		Progress  progress
	}
	Queued       []int64
	SettingsCopy copyStatus
}

// follow opens a stream of live updates. next reports false once the stream has ended.
func (i *instance) follow(t *testing.T) (next func() (update, bool)) {
	t.Helper()
	res, err := i.Get(i.url + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != 200 {
		t.Fatalf("live updates = %d", res.StatusCode)
	}
	lines := bufio.NewScanner(res.Body)
	return func() (u update, ok bool) {
		t.Helper()
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				if err := json.Unmarshal([]byte(data), &u); err != nil {
					t.Fatal(err)
				}
				return u, true
			}
		}
		return u, false
	}
}

func TestLiveUpdatesReportTheServiceAndEndWithIt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	i, s := launch(t, options(dir, newClock()))
	next := i.claim(t).follow(t)
	want := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if u, _ := next(); u.Status != "ok" || u.Rustic != "0.12.0" || !u.Time.Equal(want) || len(u.Attention) != 0 {
		t.Errorf("first update = %+v, want the current state", u)
	}
	if err := os.Remove(filepath.Join(dir, "rusticle.db")); err != nil {
		t.Fatal(err)
	}
	if u, _ := next(); u.Status != "unhealthy" || u.Error == "" {
		t.Errorf("update after the database was deleted = %+v", u)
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
	i, s := launch(t, options(t.TempDir(), newClock()))
	conn, err := net.Dial("tcp", s.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Connections are accepted in order, so this answer means the one above was too.
	if a := i.send(t, "GET", "/api/health", nil); a.status != 200 {
		t.Fatalf("health = %+v", a)
	}
	if err := s.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}
