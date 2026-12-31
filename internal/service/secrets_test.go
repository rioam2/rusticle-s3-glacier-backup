package service_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// watched is a real Rusticle process. Everything it says is kept, so that leaks can look
// for secrets afterwards. Use it like an instance, then pass every secret to wantNoLeaks.
type watched struct {
	*instance
	configDir string
	pid       int
	stop      func()
	rustic    string // stands in for rustic, records its arguments, then runs the real one
	arguments string // file with those arguments
	responses *logBuffer
}

var buildRusticle = sync.OnceValues(func() (string, error) {
	path, err := filepath.Abs("../../bin/rusticle-watched")
	if err != nil {
		return "", err
	}
	out, err := exec.Command("go", "build", "-o", path, "../..").CombinedOutput()
	if err != nil {
		return string(out), err
	}
	return path, nil
})

func startWatched(t *testing.T, args ...string) *watched {
	t.Helper()
	return startWatchedWith(t, nil, args...)
}

// startWatchedWith also sets environment variables, such as HTTP_PROXY=http://localhost:1.
func startWatchedWith(t *testing.T, env []string, args ...string) *watched {
	t.Helper()
	program, err := buildRusticle()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, program)
	}
	dir := t.TempDir()
	w := &watched{
		instance: &instance{log: &logBuffer{}}, configDir: filepath.Join(dir, "config"),
		rustic: filepath.Join(dir, "rustic"), arguments: filepath.Join(dir, "arguments"), responses: &logBuffer{},
	}
	// Local folders stand in for the buckets.
	script := "#!/bin/sh\nexport RUSTIC_REPOSITORY='" + dir + "/cold' RUSTIC_REPO_HOT='" + dir + "/hot'\nprintf '%s\\n' \"$@\" >>'" + w.arguments + "'\nexec '" + rusticPath + "' \"$@\"\n"
	writeProgram(t, w.rustic, script)
	w.Jar, _ = cookiejar.New(nil)
	w.Transport = recorder{w.responses}

	cmd := exec.Command(program, append([]string{"-listen", "127.0.0.1:0", "-config", w.configDir, "-rustic", w.rustic}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = w.log, w.log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.pid = cmd.Process.Pid
	ended := make(chan struct{})
	go func() { cmd.Wait(); close(ended) }()
	w.stop = func() { cmd.Process.Signal(syscall.SIGTERM); <-ended }
	t.Cleanup(w.stop)
	for range 200 {
		if m := regexp.MustCompile(`listening on (\S+)`).FindStringSubmatch(w.log.String()); m != nil {
			w.url = "http://" + m[1]
			return w
		}
		select {
		case <-ended:
			t.Fatalf("the service stopped:\n%s", w.log)
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Fatalf("the service did not start:\n%s", w.log)
	return nil
}

// recorder keeps the headers and as much of each body as the test reads.
type recorder struct{ to *logBuffer }

func (r recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	head, err := httputil.DumpResponse(res, false)
	if err != nil {
		return nil, err
	}
	r.to.Write(head)
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.TeeReader(res.Body, r.to), res.Body}
	return res, nil
}

// leaks names the places where a secret can be read: "log", "response", "argument" or a database file.
func (w *watched) leaks(t *testing.T, secret string) (places []string) {
	t.Helper()
	if len(secret) < 8 {
		t.Fatalf("%q is too short to look for", secret)
	}
	arguments, err := exec.Command("ps", "-A", "-ww", "-o", "pid=,ppid=,args=").Output()
	if err != nil {
		t.Fatal(err)
	}
	rusticArguments, err := os.ReadFile(w.arguments)
	if err != nil {
		t.Fatal(err)
	}
	content := map[string][]byte{
		"log": []byte(w.log.String()), "response": []byte(w.responses.String()),
		"argument": append(familyOf(w.pid, arguments), rusticArguments...),
	}
	files, err := filepath.Glob(filepath.Join(w.configDir, "rusticle.db*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no database in %s: %v", w.configDir, err)
	}
	for _, file := range files {
		if content[filepath.Base(file)], err = os.ReadFile(file); err != nil {
			t.Fatal(err)
		}
	}
	inJSON, _ := json.Marshal(secret)
	forms := []string{
		secret, string(inJSON[1 : len(inJSON)-1]), url.QueryEscape(secret), hex.EncodeToString([]byte(secret)),
		base64.RawStdEncoding.EncodeToString([]byte(secret)), base64.RawURLEncoding.EncodeToString([]byte(secret)),
	}
	for place, text := range content {
		if slices.ContainsFunc(forms, func(form string) bool { return bytes.Contains(text, []byte(form)) }) {
			places = append(places, place)
		}
	}
	slices.Sort(places)
	return places
}

// familyOf keeps the lines of ps that belong to a process or its descendants.
func familyOf(pid int, ps []byte) (found []byte) {
	family := []string{strconv.Itoa(pid)}
	for n := 0; n < len(family); n++ {
		for line := range strings.Lines(string(ps)) {
			f := strings.Fields(line)
			if f[1] == family[n] {
				family = append(family, f[0])
			}
			if f[0] == family[n] {
				found = append(found, line...)
			}
		}
	}
	return found
}

// wantNoLeaks looks while the service runs and again after it has stopped.
func (w *watched) wantNoLeaks(t *testing.T, secrets ...string) {
	t.Helper()
	look := func(when string) {
		for n, secret := range secrets {
			if places := w.leaks(t, secret); len(places) > 0 {
				t.Errorf("secret %d can be read %s in: %v", n, when, places)
			}
		}
	}
	look("while running")
	w.stop()
	look("after stopping")
}

func TestPasswordAndEncryptionKeyStayPrivate(t *testing.T) {
	t.Parallel()
	w := startWatched(t)
	const second, typo = `an "odd" password & more`, "mistyped password"
	w.send(t, "POST", "/api/setup", body{"code": "AAAA-AAAA", "password": typo})
	w.send(t, "POST", "/api/setup", body{"code": w.oneTimeCode(), "password": "shorty"})
	if a := w.send(t, "POST", "/api/setup", body{"code": w.oneTimeCode(), "password": second}); a.status != 204 {
		t.Fatalf("claim = %+v", a)
	}
	w.send(t, "POST", "/api/session", body{"password": typo})
	w.send(t, "POST", "/api/session", body{"password": second})
	w.send(t, "GET", "/api/session", nil)
	w.follow(t)()
	const third, fourth = "the third password", `the "fourth" password`
	w.changePassword(t, typo, third)
	w.changePassword(t, second, "tiny pass")
	if a := w.changePassword(t, second, third); a.status != 204 {
		t.Fatalf("change = %+v", a)
	}
	for _, input := range []string{"tiny pass", fourth} {
		said, err := resetPassword(t, w.configDir, input)
		if (err == nil) != (input == fourth) {
			t.Fatalf("reset = %v, %s", err, said)
		}
		w.log.Write([]byte(said))
	}
	if status := w.signIn(t, fourth); status != 204 {
		t.Fatalf("sign in after the reset = %d", status)
	}
	key, err := os.ReadFile(filepath.Join(w.configDir, "encryption.key"))
	if err != nil {
		t.Fatal(err)
	}
	// The one-time code is meant to be in the log, and nowhere else.
	if places := w.leaks(t, w.oneTimeCode()); !slices.Equal(places, []string{"log"}) {
		t.Errorf("the one-time code can be read in %v, want only the log", places)
	}
	rawKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(key)))
	if err != nil {
		t.Fatal(err)
	}
	w.wantNoLeaks(t, second, typo, third, fourth, "tiny pass", strings.TrimSpace(string(key)), string(rawKey))
}

// The check above is only worth something if it can fail.
func TestSecretsCheckFindsLeaks(t *testing.T) {
	t.Parallel()
	const secret = `planted "secret" value`
	inJSON, _ := json.Marshal(secret)
	for name, c := range map[string]struct {
		args  []string
		plant func(t *testing.T, w *watched)
		want  string
	}{
		"nowhere": {nil, func(*testing.T, *watched) {}, ""},
		"log":     {nil, func(_ *testing.T, w *watched) { w.log.Write([]byte("failed with " + secret)) }, "log"},
		// What follows the options is ignored as long as it starts with an empty argument.
		"service's argument": {[]string{"", secret}, func(*testing.T, *watched) {}, "argument"},
		"rustic's argument":  {nil, func(t *testing.T, w *watched) { exec.Command(w.rustic, "--password", secret).Run() }, "argument"},
		"response, as JSON":  {nil, func(t *testing.T, w *watched) { respond(t, w, string(inJSON)) }, "response"},
		"response, encoded":  {nil, func(t *testing.T, w *watched) { respond(t, w, base64.StdEncoding.EncodeToString([]byte(secret))) }, "response"},
		"database": {nil, func(t *testing.T, w *watched) {
			edit(t, filepath.Join(w.configDir, "rusticle.db"), "CREATE TABLE x AS SELECT '"+secret+"' AS y")
		}, "rusticle.db"},
		"copy of a database": {nil, func(t *testing.T, w *watched) {
			os.WriteFile(filepath.Join(w.configDir, "rusticle.db.v1.bak"), []byte(secret), 0o600)
		}, "rusticle.db.v1.bak"},
	} {
		t.Run(name, func(t *testing.T) {
			w := startWatched(t, c.args...)
			c.plant(t, w)
			if got := strings.Join(w.leaks(t, secret), " "); got != c.want {
				t.Errorf("found in %q, want %q", got, c.want)
			}
		})
	}
}

func respond(t *testing.T, w *watched, text string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) { io.WriteString(out, text) }))
	defer server.Close()
	res, err := w.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(res.Body)
	res.Body.Close()
}
