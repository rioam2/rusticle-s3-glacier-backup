package service_test

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

// receiver is a webhook that keeps what it was sent.
type receiver struct {
	*httptest.Server
	address string // with a secret in it, as many services have
	mu      sync.Mutex
	status  int
	got     []webhookAlert
}

type webhookAlert struct {
	Event, Install, Time, Plan, Result, Title, Text string
	Run                                             int64
}

const webhookSecret = "/hooks/tOpSeCrEtPaTh0123?token=aLsOsEcReT"

func startReceiver(t *testing.T) *receiver {
	h := &receiver{status: 204}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, _ := io.ReadAll(r.Body)
		var a webhookAlert
		if err := json.Unmarshal(text, &a); err != nil || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || r.URL.RequestURI() != webhookSecret {
			t.Errorf("%s %s with %s: %v", r.Method, r.URL, text, err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.got = append(h.got, a)
		w.WriteHeader(h.status)
	}))
	t.Cleanup(h.Close)
	h.address = h.URL + webhookSecret
	return h
}

func (h *receiver) answer(status int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status = status
}

func (h *receiver) alerts() []webhookAlert {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.got)
}

func (a *standIn) sent() []email {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.emails)
}

func (i *instance) setWebhook(t *testing.T, address string) {
	t.Helper()
	if status := i.api(t, "PUT", "/api/alerts/webhook", body{"address": address}, nil); status != 204 {
		t.Fatalf("set the webhook = %d", status)
	}
}

// failing is a failure that isn't retried, so its alert is sent at once.
const failing = `if [ $backup ]; then echo 'error: PermissionDenied (persistent) at write, response: Parts { status: 403 }' >&2; exit 1; fi`

func TestAFailedRunAlertsByEmailAndWebhook(t *testing.T) {
	t.Parallel()
	c := newClock()
	hook, aws := startReceiver(t), startStandIn(t)
	i, _ := alerting(t, aws, c, failing, "Photos")
	i.setWebhook(t, hook.address)
	i.backUp(t, 1)
	waitFor(t, "both alerts", func() bool { return len(hook.alerts()) == 1 && len(aws.sent()) == 1 })
	a := hook.alerts()[0]
	if a.Event != "run" || a.Install != "nas" || a.Time != "2030-01-02T03:04:05Z" || a.Plan != "Photos" || a.Run != 1 || a.Result != "failed" ||
		a.Title != "The backup failed" || !strings.Contains(a.Text, "stored backups are not affected") {
		t.Errorf("webhook = %+v", a)
	}
	e := aws.sent()[0]
	if e.topic != alertTopic || e.subject != "Rusticle: a backup failed" {
		t.Errorf("email = %+v", e)
	}
	for _, want := range []string{"Photos", "failed", "nas", "2030-01-02 03:04 UTC", "stored backups are not affected"} {
		if !strings.Contains(e.text, want) {
			t.Errorf("email without %q:\n%s", want, e.text)
		}
	}
}

// alerting is a finished install with a plan of each name. script stands in for rustic.
func alerting(t *testing.T, aws *standIn, c *clock, script string, names ...string) (*instance, local) {
	t.Helper()
	i, _, _, l := launchAlerting(t, aws, c, script, names...)
	return i, l
}

// launchAlerting is alerting for tests that stop the service themselves, or start it again.
func launchAlerting(t *testing.T, aws *standIn, c *clock, script string, names ...string) (*instance, *service.Service, service.Options, local) {
	t.Helper()
	o, l := alertingOptions(t, aws, c, script, names...)
	i, s := launch(t, o)
	t.Cleanup(func() { s.Close() })
	i.setUp(t)
	for _, name := range names {
		// The clock starts on a Wednesday, so no test gets to this time.
		i.createPlan(t, plan{Name: name, Folders: []string{o.SourceDir + "/" + name}, StorageClass: "GLACIER", Schedule: &schedule{new(2), "02:00"}})
	}
	i.waitForCopy(t, "saved") // so that no save in the background disturbs the test
	return i, s, o, l
}

// setUp finishes setup.
func (i *instance) setUp(t *testing.T) {
	t.Helper()
	i.claim(t)
	i.connect(t, "/api/connection", connection())
	_, res := i.download(t, "")
	i.confirmKit(t, res)
}

// again starts a stopped service, signed in.
func again(t *testing.T, o service.Options) *instance {
	t.Helper()
	i := start(t, o)
	i.send(t, "POST", "/api/session", body{"password": password})
	return i
}

func alertingOptions(t *testing.T, aws *standIn, c *clock, script string, names ...string) (service.Options, local) {
	t.Helper()
	var paths []string
	for _, name := range names {
		paths = append(paths, name+"/file")
	}
	o := withSources(t, awsOptions(t.TempDir(), aws), paths...)
	o.Now = c.Now
	o, l := withRepository(t, o, script)
	testdata, err := filepath.Abs("testdata/rustic")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.dir, "testdata"), []byte(testdata), 0o600); err != nil {
		t.Fatal(err)
	}
	return o, l
}

// script makes rustic do what the file "do" next to it says: work, fail, break in a way that a retry might
// fix, or skip the files it names. After "hold", it first waits like the script wait.
// A failure is named after a file in testdata/rustic, which holds what rustic 0.12.0 really printed for an
// answer from an S3 server. The paths and the server's address were replaced.
const script = `if [ $backup ]; then
	read -r do rest <"$(dirname "$0")/do"
	[ $do = hold ] && { read -r do rest <<-EOF
		$rest
		EOF
		while [ -e "$(dirname "$0")/hold" ]; do sleep 0.02; done; }
	case $do in
		break) echo 'error: it broke' >&2; exit 1;;
		fail) cat "$(cat "$(dirname "$0")/testdata")/$rest.txt" >&2; exit 1;;
		skip) real "$@"; for f in $rest; do echo '{"message_type":"error","error":{"message":"Error: Failed"},"during":"archival","item":"/source/'$f'"}' >&2; done; exit 3;;
	esac
fi`

func (l local) next(t *testing.T, do string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(l.dir, "do"), []byte(do+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Each step is a run. want says whether it sends an alert.
func TestAContinuingProblemIsNotRepeatedEachTime(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	type step struct {
		after time.Duration
		plan  int64
		do    string
		want  bool
	}
	for name, steps := range map[string][]step{
		"the same failure comes again after three days":  {{0, 1, "fail upload-denied", true}, {day, 1, "fail upload-denied-later", false}, {day, 1, "fail upload-denied", false}, {day + time.Hour, 1, "fail upload-denied-later", true}, {day, 1, "fail upload-denied", false}},
		"the same failure before any upload":             {{0, 1, "fail open-denied", true}, {day, 1, "fail open-denied-later", false}},
		"another bucket or error gets through":           {{0, 1, "fail upload-denied", true}, {0, 1, "fail upload-to-hot-denied", true}, {0, 1, "fail upload-wrong-key", true}, {day, 1, "fail open-denied", true}, {0, 1, "fail upload-denied-later", false}},
		"an alert from the future suppresses nothing":    {{0, 1, "fail upload-denied", true}, {-365 * day, 1, "fail upload-denied-later", true}, {day, 1, "fail upload-denied", false}},
		"a failure after a good backup is new":           {{0, 1, "fail upload-denied", true}, {day, 1, "work", false}, {day, 1, "fail upload-denied", true}},
		"a failure after one with warnings is new":       {{0, 1, "fail upload-denied", true}, {0, 1, "skip a", true}, {0, 1, "fail upload-denied", true}, {0, 1, "skip a", false}},
		"only a file that was not skipped before is new": {{0, 1, "skip a b", true}, {day, 1, "skip a b", false}, {0, 1, "skip b", false}, {0, 1, "skip b c", true}},
		"warnings after a good backup are new":           {{0, 1, "skip a", true}, {0, 1, "work", false}, {0, 1, "skip a", true}},
		"each plan counts on its own":                    {{0, 1, "fail upload-denied", true}, {0, 2, "fail upload-denied", true}, {0, 2, "work", false}, {0, 1, "fail upload-denied", false}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			aws := startStandIn(t)
			i, l := alerting(t, aws, c, script, "A", "B", "C")
			var want, got []int64
			for _, s := range steps {
				if s.after != 0 {
					c.Advance(s.after)
					i.send(t, "POST", "/api/session", body{"password": password}) // the old session has ended
				}
				l.next(t, s.do)
				id := i.backUp(t, s.plan).ID
				if s.want {
					want = append(want, id)
					waitFor(t, fmt.Sprintf("the alert about run %d", id), func() bool { return len(aws.sent()) >= len(want) })
				}
			}
			// Alerts go out in the order of the runs, so after this one, none is left that shouldn't be.
			l.next(t, "fail open-denied")
			want = append(want, i.backUp(t, 3).ID)
			waitFor(t, "the last alert", func() bool { return len(aws.sent()) >= len(want) })
			for _, e := range aws.sent() {
				id, _ := strconv.ParseInt(regexp.MustCompile(`Run: (\d+)`).FindStringSubmatch(e.text)[1], 10, 64)
				got = append(got, id)
			}
			if !slices.Equal(got, want) {
				t.Errorf("alerts about runs %v, want %v", got, want)
			}
		})
	}
}

type alertChannel struct {
	AcceptedAt  *int64
	Failures    int
	LastFailure *struct {
		Run, At               int64
		Plan, Result, Problem string
	}
}

type alertState struct {
	Install string
	Email   alertChannel
	Webhook *alertChannel
}

func (i *instance) alerts(t *testing.T) (a alertState) {
	t.Helper()
	if status := i.api(t, "GET", "/api/alerts", nil, &a); status != 200 {
		t.Fatalf("alerts = %d", status)
	}
	return a
}

// attention is what is under the bell.
func (i *instance) attention(t *testing.T) string {
	t.Helper()
	u, _ := i.follow(t)()
	return fmt.Sprint(u.Attention)
}

type testAnswer struct{ Email, Webhook *string }

// testAlert returns what each channel answered: "" if it accepted the alert, "not set" if there is no webhook.
func (i *instance) testAlert(t *testing.T) (email, webhook string) {
	t.Helper()
	var a testAnswer
	if status := i.api(t, "POST", "/api/alerts/test", nil, &a); status != 200 || a.Email == nil {
		t.Fatalf("test alert = %d %+v", status, a)
	}
	if a.Webhook == nil {
		return *a.Email, "not set"
	}
	return *a.Email, *a.Webhook
}

func TestATestAlertSaysWhichChannelAcceptedIt(t *testing.T) {
	t.Parallel()
	c, hook, aws := newClock(), startReceiver(t), startStandIn(t)
	i, _ := alerting(t, aws, c, "")
	if a := i.alerts(t); a.Install != "nas" || a.Email.AcceptedAt != nil || a.Webhook != nil {
		t.Errorf("before any alert = %+v", a)
	}
	if e, w := i.testAlert(t); e != "" || w != "not set" {
		t.Errorf("without a webhook = %q, %q", e, w)
	}
	if got := aws.sent(); len(got) != 1 || got[0].subject != "Rusticle: test alert" || !strings.Contains(got[0].text, "Install: nas") {
		t.Errorf("email = %+v", got)
	}
	i.setWebhook(t, hook.address)
	if e, w := i.testAlert(t); e != "" || w != "" {
		t.Errorf("both = %q, %q", e, w)
	}
	if got := hook.alerts(); len(got) != 1 || got[0].Event != "test" || got[0].Install != "nas" || got[0].Time != "2030-01-02T03:04:05Z" || got[0].Run != 0 || got[0].Title == "" || got[0].Text == "" {
		t.Errorf("webhook = %+v", got)
	}
	if a := i.alerts(t); *a.Email.AcceptedAt != c.Now().Unix() || a.Webhook == nil || *a.Webhook.AcceptedAt != c.Now().Unix() {
		t.Errorf("after a test = %+v", a)
	}

	// A failed test shows at once and is not kept.
	hook.answer(404)
	aws.set(func() { aws.refused = []string{"Publish"} })
	if e, w := i.testAlert(t); !strings.HasPrefix(e, "AWS answered with the error AuthorizationError. Test the connection") || w != "it answered 404. Check the address, and that the service accepts Rusticle's JSON body." {
		t.Errorf("refused = %q, %q", e, w)
	}
	aws.set(func() { aws.refused = []string{"DescribeAlarms"} })
	if e, _ := i.testAlert(t); !strings.HasPrefix(e, "AWS answered with the error AccessDenied. ") {
		t.Errorf("no access to the alarms = %q", e)
	}
	aws.set(func() { aws.refused, aws.topic = nil, "arn:aws:sns:eu-north-1:123456789012:other" })
	if e, _ := i.testAlert(t); !strings.Contains(e, "no alarm that names the alert topic. Run “terraform apply” again.") {
		t.Errorf("no topic = %q", e)
	}
	if a := i.alerts(t); a.Email.Failures != 0 || a.Webhook.Failures != 0 {
		t.Errorf("after failed tests = %+v", a)
	}
}

func TestAlertsThatAreNotAcceptedShowUntilOneIs(t *testing.T) {
	t.Parallel()
	c, hook, aws := newClock(), startReceiver(t), startStandIn(t)
	i, l := alerting(t, aws, c, script, "A")
	i.setWebhook(t, hook.address)
	hook.answer(500)
	for n, problem := range []string{"fail upload-denied", "fail upload-denied-later", "fail upload-wrong-key"} {
		l.next(t, problem)
		i.backUp(t, 1)
		// It was never accepted, so the same problem is tried again.
		waitFor(t, "the webhook to refuse it", func() bool { return i.alerts(t).Webhook.Failures == n+1 })
	}
	a := i.alerts(t)
	if f := a.Webhook.LastFailure; f == nil || f.Run != 3 || f.Plan != "A" || f.Result != "failed" || f.At != c.Now().Unix() || f.Problem != "it answered 500. Check the service that gets the webhook." || a.Webhook.AcceptedAt != nil {
		t.Errorf("webhook = %+v with %+v", a.Webhook, f)
	}
	if a.Email.Failures != 0 || a.Email.AcceptedAt == nil || len(aws.sent()) != 2 {
		t.Errorf("email = %+v, want it unaffected by the webhook", a.Email)
	}
	if got := i.attention(t); !strings.Contains(got, "was not accepted: it answered 500") {
		t.Errorf("under the bell = %q", got)
	}
	hook.answer(200)
	if _, w := i.testAlert(t); w != "" {
		t.Errorf("test = %q", w)
	}
	if a := i.alerts(t); a.Webhook.Failures != 0 || a.Webhook.LastFailure != nil || strings.Contains(i.attention(t), "Alerts by") {
		t.Errorf("after the webhook works again = %+v", a.Webhook)
	}
}

func TestTheWebhookCanBeReplacedAndRemoved(t *testing.T) {
	t.Parallel()
	first, second, aws := startReceiver(t), startReceiver(t), startStandIn(t)
	i, _ := alerting(t, aws, newClock(), failing, "A")
	for _, address := range []string{"", "example.com/hook", "ftp://example.com/", "https://", "https:///path", "http://exa mple.com/s3cret", "http://example.com:port/s3cret", "javascript:alert(1)"} {
		var a struct{ Error string }
		if status := i.api(t, "PUT", "/api/alerts/webhook", body{"address": address}, &a); status != 400 || !strings.Contains(a.Error, "full address") || strings.Contains(a.Error, "s3cret") {
			t.Errorf("%q = %d %q", address, status, a.Error)
		}
	}
	i.setWebhook(t, first.address)
	i.backUp(t, 1)
	waitFor(t, "the first webhook", func() bool { return len(first.alerts()) == 1 })
	i.setWebhook(t, " "+second.address+"\n")
	if a := i.alerts(t); a.Webhook == nil || a.Webhook.AcceptedAt != nil {
		t.Errorf("new webhook = %+v, want nothing from the old one", a.Webhook)
	}
	i.backUp(t, 1) // the same problem, but this address hasn't heard of it
	waitFor(t, "the second webhook", func() bool { return len(second.alerts()) == 1 })
	if status := i.api(t, "DELETE", "/api/alerts/webhook", nil, nil); status != 204 {
		t.Fatalf("remove = %d", status)
	}
	if a := i.alerts(t); a.Webhook != nil {
		t.Errorf("removed webhook = %+v", a.Webhook)
	}
	i.testAlert(t)
	if len(first.alerts()) != 1 || len(second.alerts()) != 1 {
		t.Error("a webhook was used after it was replaced or removed")
	}
	for _, r := range [][2]string{{"GET", "/api/alerts"}, {"PUT", "/api/alerts/webhook"}, {"DELETE", "/api/alerts/webhook"}, {"POST", "/api/alerts/test"}} {
		if a := i.stranger().send(t, r[0], r[1], nil); a.status != 401 {
			t.Errorf("%v without signing in = %d", r, a.status)
		}
	}
}

func TestAWebhookThatDoesNotWorkSaysWhy(t *testing.T) {
	t.Parallel()
	i, _ := alerting(t, startStandIn(t), newClock(), "")
	elsewhere := startReceiver(t)
	serve := func(h http.HandlerFunc) string {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return s.URL + webhookSecret
	}
	closed := httptest.NewServer(nil)
	closed.Close()
	secure := httptest.NewTLSServer(nil)
	t.Cleanup(secure.Close)
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	const check = " Check the address and that this NAS can reach it."
	cases := map[string]string{
		serve(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, elsewhere.address, 307) }): "it answered 307 and points to another address, which Rusticle doesn't follow. Enter the address it points to.",
		serve(func(w http.ResponseWriter, r *http.Request) { panic(http.ErrAbortHandler) }):                 "it could not be reached." + check,
		serve(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body) // otherwise it doesn't notice that the service hung up
			<-r.Context().Done()
		}): "it did not answer within 10 seconds." + check,
		// Only the status counts, so neither the size nor the speed of the rest matters.
		serve(func(w http.ResponseWriter, r *http.Request) {
			for http.NewResponseController(w).Flush() == nil {
				if _, err := w.Write(make([]byte, 1<<20)); err != nil {
					return
				}
			}
		}): "",
		closed.URL + webhookSecret: "it could not be reached." + check,
		secure.URL + webhookSecret: "its certificate is not valid, or this container doesn't trust it. Give the service a certificate that public authorities trust. On your home network, an http:// address works too.",
	}
	if os.Getenv("HTTP_PROXY")+os.Getenv("http_proxy") == "" { // a proxy looks up the name itself
		cases["http://rusticle-test.invalid"+webhookSecret] = "the name in its address was not found." + check
	}
	for address, want := range cases {
		i.setWebhook(t, address)
		began := time.Now()
		if _, got := i.testAlert(t); got != want {
			t.Errorf("%s = %q, want %q", address, got, want)
		}
		if took := time.Since(began); took > 12*time.Second {
			t.Errorf("%s took %v", address, took)
		}
	}
	if len(elsewhere.alerts()) != 0 {
		t.Error("a redirect was followed")
	}
	if text := i.log.String(); strings.Contains(text, "tOpSeCrEt") || strings.Contains(text, "invalid") || !strings.Contains(text, "alert by webhook was not accepted: it could not be reached") {
		t.Errorf("log = %s", text)
	}
}

// Backups go on while a webhook hangs, stopping doesn't wait for it, and the next start sends what was cut off.
func TestASlowWebhookHoldsUpNothing(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, s, o, l := launchAlerting(t, aws, newClock(), script, "A", "B")
	reached := make(chan struct{}, 10)
	hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		reached <- struct{}{}
		<-r.Context().Done()
	}))
	t.Cleanup(hanging.Close)
	i.setWebhook(t, hanging.URL)
	began := time.Now()
	l.next(t, "fail upload-denied")
	i.backUp(t, 1)
	<-reached
	l.next(t, "work")
	if r := i.backUp(t, 2); r.Result != "succeeded" {
		t.Errorf("backup while the webhook hangs = %+v", r)
	}
	if took := time.Since(began); took > 9*time.Second {
		t.Skipf("this machine is too slow to tell: the backups took %v", took)
	}
	began = time.Now()
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("stopping took %v", took)
	}
	i = again(t, o)
	<-reached
	if a := i.alerts(t); a.Webhook.Failures != 0 {
		t.Errorf("being cut off counts as a failure: %+v", a.Webhook.LastFailure)
	}
	if n := len(aws.sent()); n != 1 {
		t.Errorf("%d emails, want one, although the webhook is tried again", n)
	}
}

func TestRunsFromBeforeAlertsStayQuiet(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, s, o, _ := launchAlerting(t, aws, newClock(), failing, "A")
	i.backUp(t, 1)
	waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), undoAlerts+"PRAGMA user_version = 6")
	aws.set(func() { aws.settings = settingsObject{} }) // there was no copy yet, and an unknown one would send an alert
	i = again(t, o)
	i.backUp(t, 1)
	waitFor(t, "the alert about the new run", func() bool { return len(aws.sent()) == 2 })
	if text := aws.sent()[1].text; !strings.Contains(text, "Run: 2") {
		t.Errorf("alert = %s", text)
	}
}

func TestTheWebhookAddressStaysPrivate(t *testing.T) {
	t.Parallel()
	hook := startReceiver(t)
	w := startWatched(t, "-aws-endpoint", startStandIn(t).URL)
	w.claim(t)
	w.connect(t, "/api/connection", connection())
	w.setWebhook(t, hook.address)
	for _, status := range []int{200, 404} {
		hook.answer(status)
		w.testAlert(t)
	}
	hook.Close()
	if _, got := w.testAlert(t); !strings.HasPrefix(got, "it could not be reached.") {
		t.Errorf("closed webhook = %q", got)
	}
	w.alerts(t)
	w.follow(t)()
	w.wantNoLeaks(t, hook.address, strings.TrimPrefix(hook.URL, "http://"), webhookSecret, "tOpSeCrEtPaTh0123", "aLsOsEcReT")
}

// Everything that leaves the process and its children goes through a proxy, which only knows AWS and the webhook.
func TestOnlyAWSAndTheWebhookAreContacted(t *testing.T) {
	t.Parallel()
	aws, hook := startStandIn(t), startReceiver(t)
	var mu sync.Mutex
	contacted := map[string]int{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		contacted[r.Host]++
		mu.Unlock()
		switch r.Host {
		case "aws.example":
			aws.answer(t, w, r)
		case "hook.example":
			hook.Config.Handler.ServeHTTP(w, r)
		default:
			w.WriteHeader(502)
		}
	}))
	t.Cleanup(proxy.Close)
	dir := t.TempDir()
	files(t, dir, "source/a/file")
	source, err := filepath.EvalSymlinks(filepath.Join(dir, "source"))
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"HTTP_PROXY=" + proxy.URL, "HTTPS_PROXY=" + proxy.URL, "http_proxy=" + proxy.URL, "https_proxy=" + proxy.URL, "ALL_PROXY=" + proxy.URL, "NO_PROXY=", "no_proxy="}
	w := startWatchedWith(t, env, "-aws-endpoint", "http://aws.example", "-source", source)
	w.setUp(t)
	w.setWebhook(t, "http://hook.example"+webhookSecret)
	w.createPlan(t, plan{Name: "A", Folders: []string{filepath.Join(source, "a")}, StorageClass: "GLACIER"})
	if r := w.backUp(t, 1); r.Result != "succeeded" {
		t.Fatalf("run = %+v", r)
	}
	writeProgram(t, w.rustic, "#!/bin/sh\nbackup=1\n"+failing)
	w.backUp(t, 1)
	waitFor(t, "the alert", func() bool { return len(hook.alerts()) == 1 && len(aws.sent()) == 1 })
	if e, h := w.testAlert(t); e != "" || h != "" {
		t.Errorf("test alert = %q, %q", e, h)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(contacted) != 2 || contacted["aws.example"] == 0 || contacted["hook.example"] != 2 {
		t.Errorf("contacted %v, want only AWS and the webhook", contacted)
	}
}

// An answer that comes after the webhook was replaced or removed says nothing about the new one.
func TestAnAnswerCountsOnlyForTheSavedWebhook(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]int{"replaced": 200, "removed": 500} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			aws, second := startStandIn(t), startReceiver(t)
			i, l := alerting(t, aws, newClock(), script, "A", "B")
			reached, release := make(chan struct{}, 2), make(chan struct{})
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached <- struct{}{}
				<-release
				w.WriteHeader(status)
			}))
			t.Cleanup(first.Close)
			i.setWebhook(t, first.URL)
			l.next(t, "fail upload-denied")
			i.backUp(t, 1)
			<-reached
			if name == "replaced" {
				i.setWebhook(t, second.address)
			} else if status := i.api(t, "DELETE", "/api/alerts/webhook", nil, nil); status != 204 {
				t.Fatalf("remove = %d", status)
			}
			close(release)
			i.backUp(t, 2) // its alert goes out after the answer to the first one was handled
			waitFor(t, "the second alert", func() bool { return len(aws.sent()) == 2 })
			if name == "removed" {
				if a := i.alerts(t); a.Webhook != nil || strings.Contains(i.attention(t), "Alerts by") {
					t.Errorf("webhook = %+v, under the bell = %s", a.Webhook, i.attention(t))
				}
				return
			}
			waitFor(t, "the new webhook", func() bool { return len(second.alerts()) == 1 })
			i.backUp(t, 1)
			waitFor(t, "the first plan's problem at the new webhook", func() bool { return len(second.alerts()) == 2 })
		})
	}
}

func TestAnUnreadableWebhookAddressDoesNotStopEmail(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, _, o, _ := launchAlerting(t, aws, newClock(), failing, "A")
	i.setWebhook(t, startReceiver(t).address)
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), "UPDATE secrets SET value = randomblob(60) WHERE name = 'webhook'")
	i.backUp(t, 1)
	waitFor(t, "the email", func() bool { return len(aws.sent()) == 1 })
	waitFor(t, "the webhook's failure", func() bool { a := i.alerts(t); return a.Webhook != nil && a.Webhook.Failures == 1 })
	if got := i.attention(t); !strings.Contains(got, "Alerts by webhook fail") || !strings.Contains(got, "Enter the address again") {
		t.Errorf("under the bell = %q", got)
	}
	i.setWebhook(t, startReceiver(t).address)
	if got := i.attention(t); strings.Contains(got, "Alerts by") {
		t.Errorf("under the bell with a new address = %q", got)
	}
}

func TestAnAlertThatCannotBeHandledIsTriedAgainAndHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, _, o, _ := launchAlerting(t, aws, newClock(), failing, "A", "B")
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), "CREATE TRIGGER broken BEFORE INSERT ON alert_deliveries WHEN new.run = 1 BEGIN SELECT RAISE(ABORT, 'broken'); END")
	i.backUp(t, 1)
	i.backUp(t, 2)
	waitFor(t, "the second alert", func() bool {
		return slices.ContainsFunc(aws.sent(), func(e email) bool { return strings.Contains(e.text, "Run: 2") })
	})
	time.Sleep(11 * time.Second) // longer than the pause before the next try
	if n := len(aws.sent()); n != 2 {
		t.Errorf("%d emails, want one about each run, also if an answer can't be saved", n)
	}
}

func TestADueAlertWithoutAProblemDoesNotStopTheService(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, s, o, _ := launchAlerting(t, aws, newClock(), "", "A")
	i.backUp(t, 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), "UPDATE runs SET result = 'failed', snapshot = NULL, alert_due = 1")
	again(t, o)
	waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
}
