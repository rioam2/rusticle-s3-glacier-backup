package service_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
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

// instance is a running service, seen through one browser's cookies.
type instance struct {
	http.Client
	url string
	log *logBuffer
}

type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// start runs the real service on a free port until the test ends.
func start(t *testing.T, o service.Options) *instance {
	t.Helper()
	i, s := launch(t, o)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return i
}

// launch is start for tests that stop the service themselves.
func launch(t *testing.T, o service.Options) (*instance, *service.Service) {
	t.Helper()
	i := &instance{log: &logBuffer{}}
	i.Jar, _ = cookiejar.New(nil)
	o.Log = log.New(i.log, "", 0)
	s, err := service.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	i.url = "http://" + s.Addr()
	return i, s
}

// stranger is another browser on the same service.
func (i *instance) stranger() *instance {
	jar, _ := cookiejar.New(nil)
	return &instance{Client: http.Client{Jar: jar}, url: i.url, log: i.log}
}

const password = "correct horse battery"

// oneTimeCode is "" when the log has none.
func (i *instance) oneTimeCode() string {
	if m := regexp.MustCompile(`one-time code: (\S+)`).FindStringSubmatch(i.log.String()); m != nil {
		return m[1]
	}
	return ""
}

// claim finishes setup, which also signs in.
func (i *instance) claim(t *testing.T) *instance {
	t.Helper()
	if a := i.send(t, "POST", "/api/setup", body{"code": i.oneTimeCode(), "password": password}); a.status != 204 {
		t.Fatalf("claim = %+v", a)
	}
	return i
}

type body map[string]string

type answer struct {
	status              int
	header              http.Header
	State, Ended, Error string
	Field               string
	SettingsBlock       string
	KeyID               string
	Password            string // of the repositories
	TestedAt            time.Time
	Problem             *struct{ Title, Text string }
	Limits              map[string]limit
	Status              string
	ReopensAt           time.Time
}

type limit struct {
	Values []int
	ReadAt time.Time
	Failed bool
}

// send makes one API request. headers are name, value pairs.
func (i *instance) send(t *testing.T, method, path string, b body, headers ...string) (a answer) {
	t.Helper()
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, i.url+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < len(headers); n += 2 {
		req.Header.Set(headers[n], headers[n+1])
	}
	if host := req.Header.Get("Host"); host != "" {
		req.Host = host
	}
	res, err := i.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	a.status, a.header = res.StatusCode, res.Header
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(res.Body).Decode(&a); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func options(configDir string, c *clock) service.Options {
	return service.Options{Listen: "127.0.0.1:0", ConfigDir: configDir, SourceDir: "/source", Rustic: rusticPath, Install: "nas", Now: c.Now}
}

func newClock() *clock {
	return &clock{now: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
}

// writeProgram holds back other tests from starting programs meanwhile. They would inherit the open
// file, and Linux refuses to run a program that is open for writing ("text file busy").
func writeProgram(t *testing.T, path, script string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}
