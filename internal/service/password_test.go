package service_test

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const newPassword = "another long password"

func (i *instance) changePassword(t *testing.T, current, new string) answer {
	t.Helper()
	return i.send(t, "POST", "/api/password", body{"current": current, "new": new})
}

func (i *instance) signIn(t *testing.T, password string) int {
	t.Helper()
	return i.send(t, "POST", "/api/session", body{"password": password}).status
}

func TestChangingThePasswordEndsEveryOtherSession(t *testing.T) {
	t.Parallel() // waits for live updates
	i := start(t, options(t.TempDir(), newClock())).claim(t)
	other := i.stranger()
	other.signIn(t, password)
	u, _ := url.Parse(i.url)
	copied := i.stranger() // has a stolen copy of the cookie
	copied.Jar.SetCookies(u, i.Jar.Cookies(u))
	streams := map[string]func() (update, bool){"other": other.follow(t), "copied": copied.follow(t)}
	for name, next := range streams {
		if _, ok := next(); !ok {
			t.Fatalf("no live update for the %s session", name)
		}
	}
	if a := i.changePassword(t, password, newPassword); a.status != 204 {
		t.Fatalf("change = %+v", a)
	}
	for name, next := range streams {
		if !ends(next) {
			t.Errorf("the %s session still gets live updates", name)
		}
	}
	if a := copied.send(t, "GET", "/api/connection", nil); a.status != 401 {
		t.Errorf("the copied session = %+v, want 401", a)
	}
	if a := other.send(t, "GET", "/api/events", nil); a.status != 401 {
		t.Errorf("the other session = %+v, want 401", a)
	}
	if a := other.send(t, "GET", "/api/session", nil); a.State != "signedOut" || a.Ended != "unknown" {
		t.Errorf("the other session = %+v", a)
	}
	if a := i.send(t, "GET", "/api/session", nil); a.State != "connect" {
		t.Errorf("the session that changed it = %+v", a)
	}
	if status := other.signIn(t, password); status != 401 {
		t.Errorf("sign in with the old password = %d", status)
	}
	if status := other.signIn(t, newPassword); status != 204 {
		t.Errorf("sign in with the new password = %d", status)
	}
}

func TestAPasswordChangeIsRefused(t *testing.T) {
	c := newClock()
	i := start(t, options(t.TempDir(), c)).claim(t)
	if a := i.stranger().changePassword(t, password, newPassword); a.status != 401 || a.Error != "sign in first" {
		t.Errorf("without signing in = %+v", a)
	}
	if a := i.changePassword(t, password, "éééééééé"); a.status != 400 || !strings.Contains(a.Error, "12 characters") {
		t.Errorf("a short password = %+v", a)
	}
	// A stolen session gives no more guesses than the sign-in page, and shares its limit.
	for n := range 4 {
		if a := i.changePassword(t, "wrong", newPassword); a.status != 401 || a.Error != "wrong" {
			t.Fatalf("wrong attempt %d = %+v", n+1, a)
		}
	}
	if a := i.changePassword(t, "wrong", newPassword); a.status != 429 || a.ReopensAt.IsZero() {
		t.Errorf("fifth wrong attempt = %+v, want a pause", a)
	}
	if a := i.changePassword(t, password, newPassword); a.status != 429 {
		t.Errorf("the right password during the pause = %+v", a)
	}
	if status := i.stranger().signIn(t, password); status != 429 {
		t.Errorf("sign in during the pause = %d", status)
	}
	c.Advance(5 * time.Minute)
	if status := i.stranger().signIn(t, password); status != 204 {
		t.Errorf("sign in with the unchanged password = %d", status)
	}
}

func TestConcurrentPasswordChangesHaveOneWinner(t *testing.T) {
	i := start(t, options(t.TempDir(), newClock())).claim(t)
	passwords := []string{"long password 0", "long password 1", "long password 2"}
	sessions, statuses := make([]*instance, len(passwords)), make([]int, len(passwords))
	for n := range sessions {
		sessions[n] = i.stranger()
		sessions[n].signIn(t, password)
	}
	var wg sync.WaitGroup
	for n := range sessions {
		wg.Go(func() { statuses[n] = sessions[n].changePassword(t, password, passwords[n]).status })
	}
	wg.Wait()
	won := 0
	for n, s := range sessions {
		want, state := 401, "signedOut"
		if statuses[n] == 204 {
			won, want, state = won+1, 204, "connect"
		}
		if a := s.send(t, "GET", "/api/session", nil); statuses[n] != want || a.State != state {
			t.Errorf("change %d = %d, and its session is %+v", n, statuses[n], a)
		}
		if status := i.stranger().signIn(t, passwords[n]); status != want {
			t.Errorf("sign in with password %d = %d, want %d", n, status, want)
		}
	}
	if won != 1 {
		t.Errorf("%d changes won", won)
	}
}

// ends skips updates that were sent before the password changed, which can be several on a busy computer.
func ends(next func() (update, bool)) bool {
	for began := time.Now(); time.Since(began) < 20*time.Second; {
		if _, ok := next(); !ok {
			return true
		}
	}
	return false
}

// resetPassword runs the command that someone with access to the container uses, and returns all it says.
func resetPassword(t *testing.T, configDir, input string, args ...string) (said string, err error) {
	t.Helper()
	program, err := buildRusticle()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, program)
	}
	cmd := exec.Command(program, append([]string{"-config", configDir, "reset-password"}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestResettingThePasswordWhileTheServiceRunsEndsEverySession(t *testing.T) {
	t.Parallel() // waits for live updates
	dir := t.TempDir()
	i := start(t, options(dir, newClock())).claim(t)
	next := i.follow(t)
	next()
	// Whoever forgot the password has probably tried a few.
	for range 5 {
		i.stranger().signIn(t, "wrong")
	}
	said, err := resetPassword(t, dir, newPassword+"\r\n")
	if err != nil || !strings.Contains(said, "was changed") || strings.Contains(said, newPassword) {
		t.Fatalf("reset = %v, %q", err, said)
	}
	if !ends(next) {
		t.Error("an old session still gets live updates")
	}
	if a := i.send(t, "GET", "/api/connection", nil); a.status != 401 {
		t.Errorf("an old session = %+v, want 401", a)
	}
	if a := i.changePassword(t, password, newPassword); a.status != 401 || a.Error != "sign in first" {
		t.Errorf("a change with an old session = %+v", a)
	}
	if status := i.signIn(t, password); status != 401 {
		t.Errorf("sign in with the old password = %d", status)
	}
	if status := i.signIn(t, newPassword); status != 204 {
		t.Errorf("sign in with the new password = %d", status)
	}
	info, err := os.Stat(filepath.Join(dir, "rusticle.db"))
	if err != nil {
		t.Fatal(err)
	}
	if journals, _ := filepath.Glob(filepath.Join(dir, "rusticle.db?*")); len(journals) > 0 || info.Size() == 0 {
		t.Errorf("left behind: %v", journals)
	}
}

func TestAResetThatCannotWorkChangesNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	i := start(t, options(dir, newClock()))
	if said, err := resetPassword(t, dir, newPassword); err == nil || !strings.Contains(said, "setup is not finished") {
		t.Errorf("before setup = %v, %q", err, said)
	}
	i.claim(t)
	for name, c := range map[string]struct {
		input string
		args  []string
		want  string
	}{
		"no terminal and no input": {"", nil, "docker exec -it"},
		"an empty line":            {"\n", nil, "docker exec -it"},
		"too short":                {"short\n", nil, "12 characters"},
		"too long to sign in with": {strings.Repeat("x", 5000), nil, "1000 characters"},
		"not UTF-8":                {"password with \xe9\n", nil, "can't be typed"},
		"an arrow key":             {"password with \x1b[D\n", nil, "can't be typed"},
		"as an argument":           {newPassword, []string{newPassword}, "part of the command"},
	} {
		if said, err := resetPassword(t, dir, c.input, c.args...); err == nil || !strings.Contains(said, c.want) || !strings.Contains(said, "not changed") || strings.Contains(said, newPassword) {
			t.Errorf("%s = %v, %q, want %q", name, err, said, c.want)
		}
	}
	if a := i.send(t, "GET", "/api/session", nil); a.State != "connect" {
		t.Errorf("session = %+v", a)
	}
	if status := i.stranger().signIn(t, password); status != 204 {
		t.Errorf("sign in = %d", status)
	}

	empty := filepath.Join(t.TempDir(), "config")
	if said, err := resetPassword(t, empty, newPassword); err == nil || !strings.Contains(said, "-config") {
		t.Errorf("without a database = %v, %q", err, said)
	}
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Errorf("the reset made a config folder: %v", err)
	}
	old := t.TempDir()
	edit(t, filepath.Join(old, "rusticle.db"), "PRAGMA user_version = 2")
	if said, err := resetPassword(t, old, newPassword); err == nil || !strings.Contains(said, "version") {
		t.Errorf("with an older database = %v, %q", err, said)
	}
	if v := schemaVersion(t, filepath.Join(old, "rusticle.db")); v != 2 {
		t.Errorf("the reset upgraded the database to version %d", v)
	}
}
