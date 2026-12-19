package service_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

// rusticPath is the pinned rustic binary that every test runs against.
var rusticPath string

func TestMain(m *testing.M) {
	script, err := filepath.Abs("../../scripts/fetch-rustic.sh")
	if err != nil {
		panic(err)
	}
	// The script's hash is in the name, so changing the pin fetches again.
	pin, err := os.ReadFile(script)
	if err != nil {
		panic(err)
	}
	rusticPath = filepath.Join(filepath.Dir(script), "../bin", fmt.Sprintf("rustic-%x", sha256.Sum256(pin)))
	if _, err := os.Stat(rusticPath); err != nil {
		out, err := exec.Command(script, runtime.GOOS+"-"+runtime.GOARCH, rusticPath).CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "fetch rustic: %v\n%s", err, out)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

// clock is the time the service under test sees. It moves only when a test moves it.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// start runs the real service on a free port until the test ends and returns its base URL.
func start(t *testing.T, configDir string, c *clock) string {
	t.Helper()
	s, err := service.Start(context.Background(), options(configDir, c))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return "http://" + s.Addr()
}

func options(configDir string, c *clock) service.Options {
	return service.Options{Listen: "127.0.0.1:0", ConfigDir: configDir, Rustic: rusticPath, Now: c.Now}
}

func newClock() *clock {
	return &clock{now: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
}

// getJSON decodes the response body and returns the HTTP status.
func getJSON(t *testing.T, url string, body any) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(body); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode
}
