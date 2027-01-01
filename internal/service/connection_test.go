package service_test

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

const settingsBlock = `{"version":1,"region":"eu-north-1","repositories":[` +
	`{"class":"GLACIER_IR","hot":"example-ir-hot","cold":"example-ir-cold"},` +
	`{"class":"GLACIER","hot":"example-fr-hot","cold":"example-fr-cold"},` +
	`{"class":"DEEP_ARCHIVE","hot":"example-da-hot","cold":"example-da-cold"}],` +
	`"settings_bucket":"example-settings"}`

const (
	backupKeyID  = "AKIAIOSFODNN7EXAMPLE"
	backupSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

func connection(changed ...string) body {
	b := body{"settingsBlock": settingsBlock, "keyId": backupKeyID, "secretKey": backupSecret}
	for n := 0; n < len(changed); n += 2 {
		b[changed[n]] = changed[n+1]
	}
	return b
}

// testResult is one message of a connection test. The last one is final.
type testResult struct {
	Checks  []struct{ Name, State, Detail string }
	Problem *struct{ Title, Text string }
	Passed  bool
}

func (r testResult) states() string {
	var states []string
	for _, c := range r.Checks {
		states = append(states, c.State)
	}
	return strings.Join(states, " ")
}

// connect runs a connection test and returns everything the page was told.
func (i *instance) connect(t *testing.T, path string, b body) (updates []testResult) {
	t.Helper()
	data, _ := json.Marshal(b)
	res, err := i.Post(i.url+path, "application/json", strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(res.Body)
		t.Fatalf("POST %s = %d %s", path, res.StatusCode, text)
	}
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
			var r testResult
			if err := json.Unmarshal([]byte(data), &r); err != nil {
				t.Fatal(err)
			}
			updates = append(updates, r)
		}
	}
	if len(updates) == 0 {
		t.Fatal("the connection test reported nothing")
	}
	return updates
}

func TestUnusableSettingsBlocksAreRefused(t *testing.T) {
	t.Parallel()
	i := start(t, options(t.TempDir(), newClock())).claim(t)
	edit := func(old, new string) string {
		changed := strings.Replace(settingsBlock, old, new, 1)
		if changed == settingsBlock {
			t.Fatalf("%q is not in the settings block", old)
		}
		return changed
	}
	for name, c := range map[string]struct{ block, want string }{
		"empty":              {"", "Paste the settings block"},
		"other text":         {"Apply complete!", "not a settings block"},
		"cut off":            {settingsBlock[:120], "not a settings block"},
		"another JSON":       {`{"a":1}`, "no version"},
		"newer":              {edit(`"version":1`, `"version":3`), "This settings block is version 3. This Rusticle understands version 1."},
		"no region":          {edit(`"eu-north-1"`, `""`), "no valid region"},
		"region with a host": {edit(`"eu-north-1"`, `"example.com/"`), "no valid region"},
		"no repositories":    {`{"version":1,"region":"eu-north-1","repositories":[],"settings_bucket":"example-settings"}`, "no repositories"},
		"unknown class":      {edit(`"DEEP_ARCHIVE"`, `"STANDARD"`), `"STANDARD"`},
		"class twice":        {edit(`"DEEP_ARCHIVE"`, `"GLACIER"`), "more than once"},
		"no cold bucket":     {edit(`,"cold":"example-fr-cold"`, ``), "cold bucket of GLACIER"},
		"bucket with a path": {edit(`"example-fr-hot"`, `"example/../x"`), "hot bucket of GLACIER"},
		"bucket twice":       {edit(`"example-da-hot"`, `"example-ir-hot"`), "example-ir-hot"},
		"unsafe user name":   {edit(`"version":1`, `"version":1,"user_names":{"backup":"x; rm -rf ."}`), "no valid user names"},
		"no settings bucket": {edit(`,"settings_bucket":"example-settings"`, ``), "settings bucket"},
	} {
		a := i.send(t, "POST", "/api/connection", connection("settingsBlock", c.block))
		if a.status != 400 || a.Field != "settingsBlock" || !strings.Contains(a.Error, c.want) || !strings.HasSuffix(a.Error, "Nothing was saved.") {
			t.Errorf("%s = %+v, want a refusal that says %q", name, a, c.want)
		}
	}
	for _, missing := range []string{"keyId", "secretKey"} {
		if a := i.send(t, "POST", "/api/connection", connection(missing, " ")); a.status != 400 || a.Field != missing {
			t.Errorf("no %s = %+v, want a refusal", missing, a)
		}
	}
	if a := i.stranger().send(t, "POST", "/api/connection", connection()); a.status != 401 {
		t.Errorf("without signing in = %+v, want 401", a)
	}
}

func awsOptions(configDir string, a *standIn) service.Options {
	o := options(configDir, newClock())
	o.AWSEndpoint = a.URL
	return o
}

func TestAWorkingConnectionIsTestedStepByStepAndSaved(t *testing.T) {
	t.Parallel()
	aws, dir := startStandIn(t), t.TempDir()
	i, s := launch(t, awsOptions(dir, aws))
	i.claim(t)
	if a := i.send(t, "GET", "/api/session", nil); a.State != "connect" {
		t.Errorf("session = %+v before connecting", a)
	}
	if a := i.send(t, "GET", "/api/connection", nil); a.status != 404 {
		t.Errorf("connection = %+v before connecting", a)
	}
	// What "terraform apply" prints is quoted. "terraform output -raw" prints the JSON itself.
	quoted, _ := json.Marshal(settingsBlock)
	updates := i.connect(t, "/api/connection", connection("settingsBlock", "settings_block = "+string(quoted)+"\n", "keyId", " "+backupKeyID+"\n"))
	var states []string
	for _, u := range updates {
		states = append(states, u.states())
	}
	want := []string{
		"passed checking waiting waiting", "passed passed checking waiting", "passed passed passed checking", "passed passed passed passed",
	}
	if !slices.Equal(states, want) {
		t.Errorf("states = %q, want %q", states, want)
	}
	if last := updates[len(updates)-1]; !last.Passed || last.Problem != nil {
		t.Errorf("result = %+v, want a pass", last)
	}
	if a := i.send(t, "GET", "/api/session", nil); a.State != "kit" {
		t.Errorf("session = %+v after connecting", a)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	i = start(t, awsOptions(dir, aws))
	i.send(t, "POST", "/api/session", body{"password": password})
	a := i.send(t, "GET", "/api/connection", nil)
	if a.SettingsBlock != settingsBlock || a.KeyID != backupKeyID || !a.TestedAt.Equal(newClock().Now()) {
		t.Errorf("connection after a restart = %+v", a)
	}
	if u := i.connect(t, "/api/connection/test", nil); !u[len(u)-1].Passed {
		t.Errorf("test with the stored key = %+v", u[len(u)-1])
	}
}

func TestAFailedConnectionNamesTheCheckAndTheFixAndSavesNothing(t *testing.T) {
	t.Parallel()
	aws, dir := startStandIn(t), t.TempDir()
	i := start(t, awsOptions(dir, aws)).claim(t)
	all := []string{"ListBuckets"}
	for _, b := range []string{"example-ir-hot", "example-ir-cold", "example-fr-hot", "example-fr-cold", "example-da-hot", "example-da-cold", "example-settings"} {
		all = append(all, "Read "+b, "DeleteVersion "+b, "Thaw "+b)
	}
	const reach, limited, empty = "passed failed notRun notRun", "passed passed failed notRun", "passed passed passed failed"
	for name, c := range map[string]struct {
		change        func()
		states        string
		detail, title string
		advice        string
	}{
		"wrong secret":         {func() { aws.errors = []string{"SignatureDoesNotMatch"} }, reach, "does not belong to this key ID", "The secret key is wrong", "Paste the backup secret key again"},
		"wrong clock":          {func() { aws.errors = []string{"RequestTimeTooSkewed"} }, reach, "clock", "The clock of this NAS is wrong", "Set the clock"},
		"other region":         {func() { aws.errors = []string{"PermanentRedirect"} }, reach, "example-ir-hot is not in eu-north-1", "The region is wrong", "Print the settings block again"},
		"unknown error":        {func() { aws.errors = []string{"Surprise"} }, reach, "Surprise", "AWS could not answer", "Wait a few minutes"},
		"missing bucket":       {func() { aws.missing = "example-fr-cold" }, reach, "example-fr-cold does not exist", "A bucket is missing", "terraform apply"},
		"can't list":           {func() { aws.refused = []string{"List example-settings"} }, reach, "example-settings", "This key can’t use the repositories", "backup key"},
		"admin key":            {func() { aws.extra = all }, limited, "see every bucket", "This is not the backup key", "never paste an AWS admin key"},
		"deletes for good":     {func() { aws.extra = []string{"DeleteVersion example-settings"} }, limited, "permanently delete", "This is not the backup key", "too powerful"},
		"thaws":                {func() { aws.extra = []string{"Thaw example-da-cold"} }, limited, "thaw archived data", "This is not the backup key", "too powerful"},
		"repository in hot":    {func() { aws.holds["example-fr-hot"] = "config" }, empty, "a repository in Flexible Retrieval", "This storage is already in use", "can’t recover an earlier install or connect"},
		"repository in cold":   {func() { aws.holds["example-da-cold"] = "data/00/x" }, empty, "a repository in Deep Archive", "This storage is already in use", "new, empty"},
		"settings copy exists": {func() { aws.holds["example-settings"] = "settings" }, empty, "a settings copy", "This storage is already in use", "new, empty"},
	} {
		aws.set(func() {
			aws.extra, aws.refused, aws.errors, aws.missing, aws.holds = nil, nil, nil, "", map[string]string{}
			c.change()
		})
		updates := i.connect(t, "/api/connection", connection())
		last := updates[len(updates)-1]
		failed := slices.IndexFunc(last.Checks, func(c struct{ Name, State, Detail string }) bool { return c.State == "failed" })
		if last.states() != c.states || last.Passed || last.Problem == nil || failed < 0 {
			t.Errorf("%s: %+v, want %q", name, last, c.states)
			continue
		}
		if d := last.Checks[failed].Detail; !strings.Contains(d, c.detail) {
			t.Errorf("%s: detail %q, want %q in it", name, d, c.detail)
		}
		if p := last.Problem; p.Title != c.title || !strings.Contains(p.Text, c.advice) || !strings.HasPrefix(p.Text, "Nothing was saved") {
			t.Errorf("%s: %+v, want title %q and advice %q", name, p, c.title, c.advice)
		}
	}
	if a := i.send(t, "GET", "/api/connection", nil); a.status != 404 {
		t.Errorf("connection = %+v after failures only", a)
	}
}

func TestReadingArchivedDataIsTriedOnceThereIsSome(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i := start(t, awsOptions(t.TempDir(), aws)).claim(t)
	i.connect(t, "/api/connection", connection())
	const ir, da = "example-ir-cold", "example-da-cold"
	for name, c := range map[string]struct {
		holds  map[string]string
		extra  []string
		states string
		detail string
	}{
		"nothing stored":      {nil, nil, "passed passed passed notRun", "first backup"},
		"only config":         {map[string]string{ir: "config"}, nil, "passed passed passed notRun", "first backup"},
		"backup key":          {map[string]string{ir: "data/00/x", da: "data/00/x"}, nil, "passed passed passed passed", ""},
		"reads instant class": {map[string]string{ir: "data/00/x"}, []string{"Read " + ir}, "passed passed passed failed", "This key can read archived data"},
		"reads deep archive":  {map[string]string{ir: "data/00/x", da: "data/00/x"}, []string{"Read " + da}, "passed passed passed failed", "This key can read archived data"},
	} {
		aws.set(func() { aws.holds, aws.extra = c.holds, c.extra })
		updates := i.connect(t, "/api/connection/test", nil)
		last := updates[len(updates)-1]
		if last.states() != c.states || last.Passed != (c.extra == nil) || !strings.Contains(last.Checks[3].Detail, c.detail) {
			t.Errorf("%s: %+v, want %q with detail %q", name, last, c.states, c.detail)
		}
	}
}

func TestANewKeyGetsTimeToWork(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i := start(t, awsOptions(t.TempDir(), aws)).claim(t)
	aws.errors = []string{"InvalidAccessKeyId", "InvalidAccessKeyId", "InvalidAccessKeyId"}
	if u := i.connect(t, "/api/connection", connection()); !u[len(u)-1].Passed {
		t.Errorf("a key that works after a while = %+v", u[len(u)-1])
	}
	aws.set(func() { aws.errors = slices.Repeat([]string{"InvalidAccessKeyId"}, 1000) })
	u := i.connect(t, "/api/connection", connection())
	if last := u[len(u)-1]; last.Passed || last.Problem == nil || last.Problem.Title != "AWS does not know this key" {
		t.Errorf("a key that never works = %+v", last)
	}
}

func TestNoAnswerFromAWS(t *testing.T) {
	t.Parallel()
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(silent.Close)
	gone := httptest.NewServer(nil)
	gone.Close()
	for name, c := range map[string]struct{ url, detail string }{
		"silent": {silent.URL, "No answer from AWS in eu-north-1 after 30 seconds."},
		"gone":   {gone.URL, "This NAS could not connect to AWS in eu-north-1."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := options(t.TempDir(), newClock())
			o.AWSEndpoint = c.url
			i := start(t, o).claim(t)
			u := i.connect(t, "/api/connection", connection())
			last := u[len(u)-1]
			if last.states() != "passed failed notRun notRun" || last.Checks[1].Detail != c.detail || last.Problem.Title != "Could not reach AWS" {
				t.Errorf("result = %+v", last)
			}
		})
	}
}

func TestLimitsKeepTheirLastKnownValues(t *testing.T) {
	t.Parallel()
	aws, clock := startStandIn(t), newClock()
	o := awsOptions(t.TempDir(), aws)
	o.Now = clock.Now
	i := start(t, o).claim(t)
	i.connect(t, "/api/connection", connection())
	first := clock.Now()
	want := map[string][]int{"lockDays": {90, 90, 180}, "recoveryDays": {60, 60, 60}, "missedBackupHours": {30}, "massDeletion": {400, 24}}
	check := func(when string, failed ...string) {
		t.Helper()
		limits := i.send(t, "GET", "/api/connection", nil).Limits
		for name, values := range want {
			l, isFailed := limits[name], slices.Contains(failed, name)
			readAt := clock.Now()
			if isFailed {
				readAt = first
			}
			if !slices.Equal(l.Values, values) || l.Failed != isFailed || !l.ReadAt.Equal(readAt) {
				t.Errorf("%s: %s = %+v", when, name, l)
			}
		}
	}
	check("at first")
	clock.Advance(11 * time.Hour)
	// The connection still works without them.
	aws.set(func() { aws.refused = []string{"DescribeAlarms", "ReadLock example-fr-cold"} })
	if u := i.connect(t, "/api/connection/test", nil); !u[len(u)-1].Passed {
		t.Errorf("test = %+v", u[len(u)-1])
	}
	check("some reads failed", "lockDays", "missedBackupHours", "massDeletion")

	// A stored connection isn't tested for being empty, and a failure is remembered without losing the key.
	aws.set(func() { aws.refused, aws.holds["example-fr-hot"] = nil, "config" })
	if u := i.connect(t, "/api/connection/test", nil); u[len(u)-1].states() != "passed passed passed notRun" {
		t.Errorf("test of a repository in use = %+v", u[len(u)-1])
	}
	aws.set(func() { aws.extra = []string{"Thaw example-ir-cold"} })
	i.connect(t, "/api/connection/test", nil)
	a := i.send(t, "GET", "/api/connection", nil)
	if a.Problem == nil || !strings.Contains(a.Problem.Text, "stored backups are not affected") || a.KeyID != backupKeyID || !a.Limits["lockDays"].Failed {
		t.Errorf("connection after a failed test = %+v", a)
	}
}

func TestALimitThatWasNeverReadIsUnknown(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i := start(t, awsOptions(t.TempDir(), aws)).claim(t)
	aws.set(func() { aws.refused = []string{"DescribeAlarms"} })
	i.connect(t, "/api/connection", connection())
	if l, ok := i.send(t, "GET", "/api/connection", nil).Limits["massDeletion"]; !ok || !l.Failed || l.Values != nil || !l.ReadAt.IsZero() {
		t.Errorf("never read = %+v, %v", l, ok)
	}
	aws.set(func() { aws.refused = nil })
	i.connect(t, "/api/connection/test", nil)
	if l := i.send(t, "GET", "/api/connection", nil).Limits["massDeletion"]; l.Failed || !slices.Equal(l.Values, []int{400, 24}) {
		t.Errorf("read later = %+v", l)
	}
}

func TestTheBackupKeyStaysPrivate(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	w := startWatched(t, "-aws-endpoint", aws.URL)
	w.claim(t)
	const rejected = "rejected/Secret+Key/0123456789abcdefghij"
	aws.set(func() { aws.errors = []string{"SignatureDoesNotMatch"} })
	w.connect(t, "/api/connection", connection("secretKey", rejected))
	w.send(t, "POST", "/api/connection", connection("secretKey", rejected, "settingsBlock", "{}"))
	w.connect(t, "/api/connection", connection())
	w.connect(t, "/api/connection/test", nil)
	w.send(t, "GET", "/api/connection", nil)
	const refused = "refused/Replacement+Key/0123456789abcdef"
	aws.set(func() { aws.errors = []string{"SignatureDoesNotMatch"} })
	w.connect(t, "/api/connection/key", body{"keyId": newKeyID, "secretKey": refused})
	w.send(t, "POST", "/api/connection/key", body{"keyId": backupKeyID, "secretKey": refused})
	if r := w.replaceKey(t); !r.Passed {
		t.Fatalf("replace = %+v", r)
	}
	w.send(t, "GET", "/api/connection", nil)
	w.wantNoLeaks(t, backupSecret, rejected, refused, newSecret)
}
