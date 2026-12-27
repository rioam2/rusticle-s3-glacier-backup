package service_test

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

func TestOnlySetupIsAvailableUntilTheInstallIsClaimed(t *testing.T) {
	i := start(t, options(t.TempDir(), newClock()))
	if a := i.send(t, "GET", "/api/session", nil); a.status != 200 || a.State != "setup" {
		t.Errorf("session = %+v, want setup", a)
	}
	for _, path := range []string{"/api/events", "/api/anything"} {
		if a := i.send(t, "GET", path, nil); a.status != 401 {
			t.Errorf("GET %s = %+v, want 401", path, a)
		}
	}
	if a := i.send(t, "POST", "/api/session", body{"password": password}); a.status != 409 {
		t.Errorf("sign in before setup = %+v, want 409", a)
	}
	if code := i.oneTimeCode(); !regexp.MustCompile(`^[0-9A-Z]{4}-[0-9A-Z]{4}$`).MatchString(code) {
		t.Fatalf("one-time code = %q", code)
	}
	for _, code := range []string{"", "AAAA-AAAA"} {
		if a := i.send(t, "POST", "/api/setup/code", body{"code": code}); a.status != 401 {
			t.Errorf("code %q = %+v, want 401", code, a)
		}
		if a := i.send(t, "POST", "/api/setup", body{"code": code, "password": password}); a.status != 401 {
			t.Errorf("setup with code %q = %+v, want 401", code, a)
		}
	}
	// People type codes in lower case and leave out the dash.
	typed := strings.ToLower(strings.Replace(i.oneTimeCode(), "-", " ", 1))
	if a := i.send(t, "POST", "/api/setup/code", body{"code": typed}); a.status != 204 {
		t.Errorf("the right code = %+v", a)
	}
	// The limit counts characters, not bytes.
	if a := i.send(t, "POST", "/api/setup", body{"code": i.oneTimeCode(), "password": "éééééééé"}); a.status != 400 {
		t.Errorf("a password of 8 characters = %+v, want 400", a)
	}
	if a := i.send(t, "GET", "/api/session", nil); a.State != "setup" {
		t.Errorf("session = %+v, want setup still unfinished", a)
	}
}

func TestClaimingSignsInAndWorksOnce(t *testing.T) {
	dir, c := t.TempDir(), newClock()
	i, s := launch(t, options(dir, c))
	i.claim(t)
	if a := i.send(t, "GET", "/api/session", nil); a.State != "connect" {
		t.Errorf("session = %+v after claiming", a)
	}
	code := i.oneTimeCode()
	again := func(i *instance) {
		t.Helper()
		for path, b := range map[string]body{"/api/setup/code": {"code": code}, "/api/setup": {"code": code, "password": "another long password"}} {
			if a := i.send(t, "POST", path, b); a.status != 409 {
				t.Errorf("POST %s after setup = %+v, want 409", path, a)
			}
		}
	}
	again(i.stranger())
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	i = start(t, options(dir, c))
	if code := i.oneTimeCode(); code != "" {
		t.Errorf("a claimed install logged the code %q", code)
	}
	again(i)
	if a := i.send(t, "POST", "/api/session", body{"password": password}); a.status != 204 {
		t.Errorf("sign in after a restart = %+v", a)
	}
}

func TestOneTimeCodeChangesWithEachStart(t *testing.T) {
	dir, c := t.TempDir(), newClock()
	i, s := launch(t, options(dir, c))
	old := i.oneTimeCode()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	i = start(t, options(dir, c))
	if a := i.send(t, "POST", "/api/setup", body{"code": old, "password": password}); a.status != 401 {
		t.Errorf("the code from before the restart = %+v, want 401", a)
	}
	i.claim(t)
}

func TestConcurrentClaimsHaveOneWinner(t *testing.T) {
	i := start(t, options(t.TempDir(), newClock()))
	var wg sync.WaitGroup
	answers := make([]answer, 4)
	for n := range answers {
		wg.Go(func() {
			answers[n] = i.stranger().send(t, "POST", "/api/setup", body{"code": i.oneTimeCode(), "password": fmt.Sprintf("long password %d", n)})
		})
	}
	wg.Wait()
	won := 0
	for n, a := range answers {
		want := 401
		if a.status == 204 {
			won++
			want = 204
		} else if a.status != 409 {
			t.Errorf("claim %d = %+v, want 204 or 409", n, a)
		}
		if a := i.stranger().send(t, "POST", "/api/session", body{"password": fmt.Sprintf("long password %d", n)}); a.status != want {
			t.Errorf("sign in with password %d = %+v, want %d", n, a, want)
		}
	}
	if won != 1 {
		t.Errorf("%d claims won", won)
	}
}

func TestSigningInAndOut(t *testing.T) {
	t.Parallel() // waits for live updates
	i := start(t, options(t.TempDir(), newClock())).claim(t).stranger()
	if a := i.send(t, "GET", "/api/session", nil); a.State != "signedOut" || a.Ended != "" {
		t.Errorf("session of a stranger = %+v", a)
	}
	if a := i.send(t, "POST", "/api/session", body{"password": password + "x"}); a.status != 401 {
		t.Errorf("wrong password = %+v, want 401", a)
	}
	a := i.send(t, "POST", "/api/session", body{"password": password})
	if a.status != 204 {
		t.Fatalf("sign in = %+v", a)
	}
	cookie := a.header.Get("Set-Cookie")
	for _, want := range []string{"HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(cookie, want) {
			t.Errorf("cookie %q has no %s", cookie, want)
		}
	}
	if strings.Contains(cookie, "Secure") {
		t.Errorf("cookie %q is marked secure, so browsers would drop it over plain HTTP", cookie)
	}
	next := i.follow(t)
	if _, ok := next(); !ok {
		t.Fatal("no live update")
	}
	token, _, _ := strings.Cut(cookie, ";")
	if a := i.send(t, "DELETE", "/api/session", nil); a.status != 204 {
		t.Errorf("sign out = %+v", a)
	}
	if a := i.stranger().send(t, "GET", "/api/events", nil, "Cookie", token); a.status != 401 {
		t.Errorf("the old cookie after signing out = %+v, want 401", a)
	}
	if u, ok := next(); ok {
		t.Errorf("live update after signing out: %+v", u)
	}
	if a := i.send(t, "GET", "/api/session", nil); a.State != "signedOut" || a.Ended != "" {
		t.Errorf("session after signing out = %+v", a)
	}
}

func TestSessionsEndAfterTwelveHoursWithoutActivity(t *testing.T) {
	t.Parallel() // waits for live updates
	c := newClock()
	i := start(t, options(t.TempDir(), c)).claim(t)
	c.Advance(11 * time.Hour)
	i.send(t, "GET", "/api/session", nil) // what the page asks when it opens is activity
	next := i.follow(t)
	if _, ok := next(); !ok {
		t.Fatal("no live update")
	}
	c.Advance(11 * time.Hour)
	// Neither an open stream, what a page reads after an update nor the check after a lost stream keeps the session alive.
	if status := i.api(t, "GET", "/api/plans", nil, nil); status != 200 {
		t.Fatalf("plans = %d", status)
	}
	if _, ok := next(); !ok {
		t.Fatal("signed out 11 hours after opening the page")
	}
	if a := i.send(t, "GET", "/api/session?passive", nil); a.State != "connect" {
		t.Errorf("session = %+v after 11 hours", a)
	}
	c.Advance(time.Hour)
	if u, ok := next(); ok {
		t.Errorf("live update after 12 hours: %+v", u)
	}
	if a := i.send(t, "GET", "/api/session?passive", nil); a.State != "signedOut" || a.Ended != "inactivity" {
		t.Errorf("session = %+v after 12 hours", a)
	}
	if a := i.send(t, "GET", "/api/events", nil); a.status != 401 {
		t.Errorf("live updates after 12 hours = %+v", a)
	}
}

func TestRestartSignsOutWithoutBlamingInactivity(t *testing.T) {
	o := options(t.TempDir(), newClock())
	i, s := launch(t, o)
	i.claim(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	o.Listen = strings.TrimPrefix(i.url, "http://")
	start(t, o)
	i.CloseIdleConnections()
	if a := i.send(t, "GET", "/api/session", nil); a.State != "signedOut" || a.Ended != "unknown" {
		t.Errorf("session after a restart = %+v", a)
	}
}

func TestAttemptsPauseAfterFiveWrongOnes(t *testing.T) {
	wrong := map[string]body{"/api/session": {"password": "wrong"}, "/api/setup/code": {"code": "AAAA-AAAA"}, "/api/setup": {"code": "AAAA-AAAA", "password": password}}
	for path, b := range wrong {
		t.Run(path, func(t *testing.T) {
			c := newClock()
			i := start(t, options(t.TempDir(), c))
			right := body{"code": i.oneTimeCode(), "password": password}
			if path == "/api/session" {
				i.claim(t)
			}
			for n := range 4 {
				if a := i.send(t, "POST", path, b); a.status != 401 {
					t.Fatalf("wrong attempt %d = %+v, want 401", n+1, a)
				}
			}
			// A right answer starts the count again.
			if path != "/api/setup" {
				if a := i.send(t, "POST", path, right); a.status != 204 {
					t.Fatalf("right answer after 4 wrong ones = %+v", a)
				}
				for range 4 {
					i.send(t, "POST", path, b)
				}
			}
			want := time.Date(2030, 1, 2, 3, 9, 5, 0, time.UTC)
			if a := i.send(t, "POST", path, b); a.status != 429 || !a.ReopensAt.Equal(want) || a.header.Get("Retry-After") != "300" {
				t.Errorf("fifth wrong attempt = %+v, want a pause until %v", a, want)
			}
			c.Advance(4 * time.Minute)
			// The right answer is refused too, and doesn't make the pause longer.
			if a := i.send(t, "POST", path, right); a.status != 429 || !a.ReopensAt.Equal(want) || a.header.Get("Retry-After") != "60" {
				t.Errorf("right answer during the pause = %+v", a)
			}
			c.Advance(time.Minute)
			if a := i.send(t, "POST", path, right); a.status != 204 {
				t.Errorf("right answer after the pause = %+v", a)
			}
		})
	}
}

func TestConcurrentAttemptsDoNotPassTheLimit(t *testing.T) {
	i := start(t, options(t.TempDir(), newClock())).claim(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { i.stranger().send(t, "POST", "/api/session", body{"password": "wrong"}) })
	}
	wg.Wait()
	if a := i.send(t, "POST", "/api/session", body{"password": password}); a.status != 429 {
		t.Errorf("sign in after 20 wrong attempts at once = %+v, want 429", a)
	}
}

func TestLimitFollowsTheClientAddress(t *testing.T) {
	proxies, err := service.ParseProxies("127.0.0.1, 10.1.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		proxies         bool
		blocked, tested string // X-Forwarded-For
		want            int
	}{
		"another client":                     {true, "192.0.2.1", "192.0.2.2", 204},
		"the same client":                    {true, "192.0.2.1", "192.0.2.1", 429},
		"a client that makes up an address":  {true, "192.0.2.1", "192.0.2.9, 192.0.2.1", 429},
		"a client behind a second proxy":     {true, "192.0.2.1", "192.0.2.1, 10.1.2.3", 429},
		"another client behind that proxy":   {true, "192.0.2.1, 10.1.2.3", "192.0.2.2, 10.1.2.3", 204},
		"an address that makes no sense":     {true, "192.0.2.1", "nonsense", 204},
		"two that make no sense":             {true, "nonsense", "192.0.2.5, rubbish", 429},
		"IPv6 in one network":                {true, "2001:db8:1:2::1", "2001:db8:1:2:ffff::2", 429},
		"IPv6 in another network":            {true, "2001:db8:1:2::1", "2001:db8:1:3::1", 204},
		"IPv4 written as IPv6":               {true, "192.0.2.1", "::ffff:192.0.2.1", 429},
		"headers from an unconfigured proxy": {false, "192.0.2.1", "192.0.2.2", 429},
	} {
		t.Run(name, func(t *testing.T) {
			o := options(t.TempDir(), newClock())
			if c.proxies {
				o.TrustedProxies = proxies
			}
			i := start(t, o)
			for range 5 {
				i.send(t, "POST", "/api/setup/code", body{"code": "wrong"}, "X-Forwarded-For", c.blocked)
			}
			if a := i.send(t, "POST", "/api/setup/code", body{"code": i.oneTimeCode()}, "X-Forwarded-For", c.tested); a.status != c.want {
				t.Errorf("the right code = %+v, want %d", a, c.want)
			}
		})
	}
}

// However many addresses someone uses, the service remembers a fixed number and lets no extra attempts through.
func TestManyAddressesShareALimit(t *testing.T) {
	proxies, _ := service.ParseProxies("127.0.0.1")
	o := options(t.TempDir(), newClock())
	o.TrustedProxies = proxies
	i := start(t, o)
	last := answer{}
	for n := range 1100 {
		last = i.send(t, "POST", "/api/setup/code", body{"code": "wrong"}, "X-Forwarded-For", fmt.Sprintf("10.0.%d.%d", n/250, n%250))
	}
	if last.status != 429 {
		t.Errorf("attempt from address 1100 = %+v, want 429", last)
	}
}

func TestCookieIsSecureBehindATrustedHTTPSProxy(t *testing.T) {
	proxies, _ := service.ParseProxies("127.0.0.1")
	for name, c := range map[string]struct {
		trusted bool
		proto   string
		want    bool
	}{
		"HTTPS":                   {true, "https", true},
		"HTTP":                    {true, "http", false},
		"HTTPS from a stranger":   {false, "https", false},
		"HTTP, client says HTTPS": {true, "https, http", false},
	} {
		t.Run(name, func(t *testing.T) {
			o := options(t.TempDir(), newClock())
			if c.trusted {
				o.TrustedProxies = proxies
			}
			i := start(t, o).claim(t)
			a := i.send(t, "POST", "/api/session", body{"password": password}, "X-Forwarded-Proto", c.proto)
			cookie := a.header.Get("Set-Cookie")
			if got := strings.Contains(cookie, "Secure"); a.status != 204 || got != c.want {
				t.Errorf("sign in = %+v, want secure = %v", a, c.want)
			}
			// Browsers refuse to replace a secure cookie over plain HTTP, so the two need different names.
			name := "rusticle_session="
			if c.want {
				name = "__Host-rusticle_session="
			}
			if !strings.HasPrefix(cookie, name) {
				t.Errorf("cookie = %q, want %s", cookie, name)
			}
			token, _, _ := strings.Cut(cookie, ";")
			headers := []string{"X-Forwarded-Proto", c.proto, "Cookie", token}
			if a := i.stranger().send(t, "GET", "/api/session", nil, headers...); a.State != "connect" {
				t.Errorf("session = %+v with cookie %q", a, token)
			}
			if a := i.stranger().send(t, "DELETE", "/api/session", nil, headers...); !strings.HasPrefix(a.header.Get("Set-Cookie"), name+";") {
				t.Errorf("sign out = %+v, want %s cleared", a, name)
			}
		})
	}
}

func TestOtherSitesCannotChangeState(t *testing.T) {
	i := start(t, options(t.TempDir(), newClock())).claim(t)
	host := strings.TrimPrefix(i.url, "http://")
	name, _, _ := strings.Cut(host, ":")
	for what, c := range map[string]struct {
		headers []string
		want    int
	}{
		"this page over HTTP":                 {[]string{"Origin", i.url}, 204},
		"another site over HTTP":              {[]string{"Origin", "http://evil.example"}, 403},
		"another app on this NAS":             {[]string{"Origin", "http://" + name + ":1"}, 403},
		"another app on this NAS, over HTTPS": {[]string{"Sec-Fetch-Site", "same-site", "Origin", "https://other.example.com"}, 403},
		"another site over HTTPS":             {[]string{"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"}, 403},
		// The browser talks to https://nas.example.com, and the proxy passes plain HTTP on.
		"behind HTTPS":                                 {[]string{"Sec-Fetch-Site", "same-origin", "Origin", "https://nas.example.com", "Host", "nas.example.com"}, 204},
		"behind HTTPS, host name replaced":             {[]string{"Sec-Fetch-Site", "same-origin", "Origin", "https://nas.example.com"}, 204},
		"behind HTTPS, browser without Sec-Fetch-Site": {[]string{"Origin", "https://nas.example.com", "Host", "nas.example.com"}, 204},
	} {
		if a := i.stranger().send(t, "DELETE", "/api/session", nil, c.headers...); a.status != c.want {
			t.Errorf("%s = %+v, want %d", what, a, c.want)
		}
	}
	if a := i.send(t, "DELETE", "/api/session", nil, "Origin", "http://evil.example"); a.status != 403 {
		t.Errorf("sign out from another site = %+v, want 403", a)
	}
	if a := i.send(t, "GET", "/api/session", nil); a.State != "connect" {
		t.Errorf("session = %+v", a)
	}
}
