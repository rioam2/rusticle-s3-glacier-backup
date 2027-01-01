package service_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	newKeyID  = "AKIAI44QH8DHBEXAMPLE"
	newSecret = "je7MtGbClwBF/2Zp9Utk/h3yCo8nvbEXAMPLEKEY"
)

// replaceKey returns the last message of the test.
func (i *instance) replaceKey(t *testing.T) testResult {
	t.Helper()
	u := i.connect(t, "/api/connection/key", body{"keyId": " " + newKeyID, "secretKey": newSecret + "\n"})
	return u[len(u)-1]
}

func (i *instance) keyID(t *testing.T) string {
	t.Helper()
	return i.send(t, "GET", "/api/connection", nil).KeyID
}

func TestAReplacementKeyThatFailsACheckLeavesTheOldOneWorking(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i := connected(t, awsOptions(t.TempDir(), aws))
	const cold = "example-ir-cold"
	for name, c := range map[string]struct {
		change        func()
		states, title string
	}{
		// AWS answers the same for another account, another install and the restore key.
		"another account":     {func() { aws.refused = []string{"List example-ir-hot"} }, "passed failed notRun notRun", "This key can’t use the repositories"},
		"the restore key":     {func() { aws.refused = []string{"List example-settings"} }, "passed failed notRun notRun", "This key can’t use the repositories"},
		"wrong secret":        {func() { aws.errors = []string{"SignatureDoesNotMatch"} }, "passed failed notRun notRun", "The secret key is wrong"},
		"an admin key":        {func() { aws.extra = []string{"ListBuckets"} }, "passed passed failed notRun", "This is not the backup key"},
		"reads archived data": {func() { aws.extra = []string{"Read " + cold} }, "passed passed passed failed", "This is not the backup key"},
	} {
		aws.set(func() {
			aws.extra, aws.refused, aws.errors, aws.holds = nil, nil, nil, map[string]string{cold: "data/00/x"}
			c.change()
		})
		if r := i.replaceKey(t); r.Passed || r.states() != c.states || r.Problem == nil || r.Problem.Title != c.title || !strings.HasPrefix(r.Problem.Text, "Rusticle keeps the current key") {
			t.Errorf("%s = %+v %+v, want %q with title %q", name, r, r.Problem, c.states, c.title)
		}
		aws.set(func() { aws.extra, aws.refused, aws.key = nil, nil, backupKeyID })
		if a := i.send(t, "GET", "/api/connection", nil); a.KeyID != backupKeyID || a.Problem != nil {
			t.Errorf("connection after %s = %+v", name, a)
		}
		if u := i.connect(t, "/api/connection/test", nil); !u[len(u)-1].Passed {
			t.Errorf("the old key after %s = %+v", name, u[len(u)-1])
		}
		aws.set(func() { aws.key = "" })
	}
	for name, c := range map[string]struct {
		body  body
		field string
	}{
		"no ID":       {body{"secretKey": newSecret}, "keyId"},
		"no secret":   {body{"keyId": newKeyID, "secretKey": " "}, "secretKey"},
		"the old key": {body{"keyId": backupKeyID, "secretKey": backupSecret}, "keyId"},
	} {
		if a := i.send(t, "POST", "/api/connection/key", c.body); a.status != 400 || a.Field != c.field || !strings.HasSuffix(a.Error, "Nothing was saved.") {
			t.Errorf("%s = %+v", name, a)
		}
	}
	if a := i.stranger().send(t, "POST", "/api/connection/key", body{"keyId": newKeyID, "secretKey": newSecret}); a.status != 401 {
		t.Errorf("without signing in = %+v", a)
	}
}

func TestAKeyCannotBeReplacedBeforeThereIsOne(t *testing.T) {
	i := start(t, options(t.TempDir(), newClock())).claim(t)
	if a := i.send(t, "POST", "/api/connection/key", body{"keyId": newKeyID, "secretKey": newSecret}); a.status != 409 {
		t.Errorf("replace = %+v, want 409", a)
	}
}

func TestAReplacementKeyIsUsedEverywhereAtOnce(t *testing.T) {
	t.Parallel()
	c := newClock()
	hook, aws := startReceiver(t), startStandIn(t)
	// Notes which key rustic gets.
	const note = `[ $backup ] && echo "$AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY" >>"$(dirname "$0")/keys"; `
	i, l := alerting(t, aws, c, note+wait, "A", "B")
	i.setWebhook(t, hook.address)
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { _, err := os.Stat(filepath.Join(l.dir, "keys")); return err == nil })
	i.queue(t, 2)

	i.waitForCopy(t, "saved")              // so that no save with the old key is on its way
	aws.set(func() { aws.key = newKeyID }) // a stolen key is turned off in AWS first
	if r := i.replaceKey(t); !r.Passed || r.states() != "passed passed passed notRun" {
		t.Fatalf("replace = %+v", r)
	}
	if got := i.keyID(t); got != newKeyID {
		t.Errorf("key = %q", got)
	}
	if email, webhook := i.testAlert(t); email != "" || webhook != "" {
		t.Errorf("test alert = %q, %q", email, webhook)
	}
	if u := i.connect(t, "/api/connection/test", nil); !u[len(u)-1].Passed {
		t.Errorf("test with the new key = %+v", u[len(u)-1])
	}
	// The one that was running ends as it began. The one that waited begins with the new key.
	release()
	for n := range int64(2) {
		if r := i.finish(t, id+n); r.Result != "succeeded" {
			t.Errorf("run %d = %+v", id+n, r)
		}
	}
	want := backupKeyID + " " + backupSecret + "\n" + newKeyID + " " + newSecret + "\n"
	if got, _ := os.ReadFile(filepath.Join(l.dir, "keys")); string(got) != want {
		t.Errorf("rustic got the keys %q, want %q", got, want)
	}
}

func TestAlertsWithoutADatabaseUseTheReplacementKey(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, _, o, _ := launchAlerting(t, aws, newClock(), "", "A")
	i.waitForCopy(t, "saved") // so that no save with the old key is on its way
	aws.set(func() { aws.key = newKeyID })
	if r := i.replaceKey(t); !r.Passed {
		t.Fatalf("replace = %+v", r)
	}
	if err := os.WriteFile(filepath.Join(o.ConfigDir, "rusticle.db"), []byte(strings.Repeat("rubbish ", 10_000)), 0o600); err != nil {
		t.Fatal(err)
	}
	i.api(t, "POST", "/api/plans/1/runs", nil, nil)
	waitFor(t, "the alert about the database", func() bool { return len(aws.sent()) == 1 })
}

func TestAReplacementThatCannotBeSavedLeavesTheOldKey(t *testing.T) {
	t.Parallel()
	o := awsOptions(t.TempDir(), startStandIn(t))
	i := connected(t, o)
	unlock := lock(t, o)
	if r := i.replaceKey(t); r.Passed || r.Problem == nil || r.Problem.Title != "Rusticle could not save the result" {
		t.Errorf("replace = %+v", r)
	}
	unlock()
	if got := i.keyID(t); got != backupKeyID {
		t.Errorf("key = %q, want the old one", got)
	}
}

// Two tabs can test at the same time. A slow result about the old key must not replace what is known of the new one.
func TestATestOfTheOldKeyThatEndsLaterDoesNotCount(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i := connected(t, awsOptions(t.TempDir(), aws))
	replaced, began := make(chan struct{}), make(chan struct{}, 100)
	aws.set(func() {
		aws.before = func(r *http.Request) {
			if signedWith(r, backupKeyID) {
				began <- struct{}{}
				<-replaced
			}
		}
	})
	var slow sync.WaitGroup
	slow.Go(func() {
		if u := i.connect(t, "/api/connection/test", nil); u[len(u)-1].Passed {
			t.Errorf("test of the old key = %+v", u[len(u)-1])
		}
	})
	<-began
	if r := i.replaceKey(t); !r.Passed {
		t.Errorf("replace = %+v", r)
	}
	aws.set(func() { aws.errors = []string{"SignatureDoesNotMatch"} })
	close(replaced)
	slow.Wait()
	if a := i.send(t, "GET", "/api/connection", nil); a.KeyID != newKeyID || a.Problem != nil {
		t.Errorf("connection = %+v", a)
	}
}

func TestARefreshWithTheOldKeyThatEndsLaterDoesNotCount(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i := connected(t, awsOptions(t.TempDir(), aws))
	replaced, began := make(chan struct{}), make(chan struct{}, 100)
	aws.set(func() {
		aws.before = func(r *http.Request) {
			if signedWith(r, backupKeyID) {
				began <- struct{}{}
				<-replaced
			}
		}
	})
	var slow sync.WaitGroup
	slow.Go(func() { i.refresh(t) })
	<-began
	if r := i.replaceKey(t); !r.Passed {
		t.Errorf("replace = %+v", r)
	}
	aws.set(func() { aws.refused = []string{"DescribeAlarms"} })
	close(replaced)
	slow.Wait()
	if l := i.send(t, "GET", "/api/connection", nil).Limits["missedBackupAlarm"]; l.Failed || len(l.Values) == 0 {
		t.Errorf("alarm = %+v, want what the new key read", l)
	}
}
