package service_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

// copied is what the settings copy holds, as far as these tests look at it.
type copied struct {
	Save     string
	SavedAt  time.Time
	Settings struct {
		SnapshotHost, TimeZone string
		UploadLimitMbit        *int64
		DockerEndpoint         string
		Plans                  []struct {
			Label string
			plan
			UnconfirmedDrop *struct{ Snapshot, Reference string }
		}
	}
}

// settingsCopy opens the copy on AWS with the repository password.
func (a *standIn) settingsCopy(t *testing.T, password string) (c copied) {
	t.Helper()
	a.mu.Lock()
	data := a.settings.data
	a.mu.Unlock()
	text, err := service.OpenSettingsCopy(data, password)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(text), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func (a *standIn) saves() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings.saves
}

type copyStatus struct {
	SavedAt *int64
	Status  string
}

// copyStatus is what the overview shows.
func (i *instance) copyStatus(t *testing.T) copyStatus {
	t.Helper()
	u, _ := i.follow(t)()
	return u.SettingsCopy
}

func (i *instance) waitForCopy(t *testing.T, status string) {
	t.Helper()
	waitFor(t, "the settings copy to be "+status, func() bool { return i.copyStatus(t).Status == status })
}

// copying is an install with a saved settings copy. Its plans and webhook are like those of nightlies.
func copying(t *testing.T, letters string) (c *clock, n *nightlyInstall, i *instance, password string) {
	t.Helper()
	c = newClock()
	n, i = nightlies(t, c, "", letters)
	return c, n, i, repositoryPasswordOf(t, i)
}

// repositoryPasswordOf reads it from the recovery kit, which is the only place that shows it after setup.
func repositoryPasswordOf(t *testing.T, i *instance) string {
	t.Helper()
	kit, _ := i.download(t, password)
	return strings.TrimSpace(kitBlocks(kit, "repository-password"))
}

func TestEveryChangeOfPlansAndSettingsIsSaved(t *testing.T) {
	t.Parallel()
	c, n, i, secret := copying(t, "AB")
	before := n.aws.settingsCopy(t, secret)
	if s := before.Settings; s.SnapshotHost != "rusticle" || s.TimeZone != "UTC" || s.UploadLimitMbit != nil || len(s.Plans) != 2 || s.Plans[0].Name != "A" || !strings.HasPrefix(s.Plans[0].Label, "plan-") {
		t.Errorf("copy = %+v", before)
	}
	for _, change := range []struct {
		what, method, path string
		body               any
		arrived            func(copied) bool
	}{
		{"a name", "PUT", "/api/plans/1", map[string]any{"name": "A2"}, func(c copied) bool { return c.Settings.Plans[0].Name == "A2" }},
		{"exclusions", "PUT", "/api/plans/2", map[string]any{"exclusions": []string{"*.tmp"}}, func(c copied) bool { return len(c.Settings.Plans[1].Exclusions) == 1 }},
		{"a schedule", "PUT", "/api/plans/1", map[string]any{"schedule": schedule{new(3), "04:30"}}, func(c copied) bool { return c.Settings.Plans[0].Schedule.Day != nil }},
		{"a disabled plan", "PUT", "/api/plans/2", map[string]any{"enabled": false}, func(c copied) bool { return !*c.Settings.Plans[1].Enabled }},
		{"an upload limit", "PUT", "/api/upload-limit", map[string]any{"mbit": 40}, func(c copied) bool { return c.Settings.UploadLimitMbit != nil && *c.Settings.UploadLimitMbit == 40 }},
		{"a Docker endpoint", "PUT", "/api/docker", map[string]any{"endpoint": "tcp://socket-proxy:2375"}, func(c copied) bool { return c.Settings.DockerEndpoint == "tcp://socket-proxy:2375" }},
		{"containers", "PUT", "/api/plans/1", map[string]any{"containers": []string{"database", "app"}}, func(c copied) bool { return slices.Equal(c.Settings.Plans[0].Containers, []string{"app", "database"}) }},
		{"a late start", "PUT", "/api/plans/1", map[string]any{"runLate": true}, func(c copied) bool { return c.Settings.Plans[0].RunLate }},
		{"a time limit", "PUT", "/api/plans/1", map[string]any{"stopHours": 6}, func(c copied) bool { return c.Settings.Plans[0].StopHours == 6 }},
		{"no Docker endpoint", "PUT", "/api/docker", map[string]any{"endpoint": nil}, func(c copied) bool { return c.Settings.DockerEndpoint == "" }},
		{"no upload limit", "PUT", "/api/upload-limit", map[string]any{"mbit": nil}, func(c copied) bool { return c.Settings.UploadLimitMbit == nil }},
	} {
		c.Advance(time.Second)
		if status := i.api(t, change.method, change.path, change.body, nil); status != 204 {
			t.Fatalf("%s = %d", change.what, status)
		}
		waitFor(t, change.what, func() bool { return change.arrived(n.aws.settingsCopy(t, secret)) })
		i.waitForCopy(t, "saved")
		after := n.aws.settingsCopy(t, secret)
		if after.Save == before.Save || after.Save == "" || !after.SavedAt.Equal(c.Now()) || *i.copyStatus(t).SavedAt != c.Now().Unix() {
			t.Errorf("after %s = %+v, want another ID and the time", change.what, after)
		}
		before = after
	}
	// Nothing changed, so there is nothing to save, also after a restart.
	saves := n.aws.saves()
	i.advance(t, c, time.Hour)
	i = n.restart(time.Hour)
	i.edit(t, 1, map[string]any{"name": "A2"})
	time.Sleep(1500 * time.Millisecond)
	if got := n.aws.saves(); got != saves {
		t.Errorf("%d saves without a change", got-saves)
	}
}

func TestAnInstallFromBeforeTheSettingsCopySavesOneAtStart(t *testing.T) {
	t.Parallel()
	c := newClock()
	aws := startStandIn(t)
	i, s, o, _ := launchAlerting(t, aws, c, "", "A")
	secret := repositoryPasswordOf(t, i)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), undoCopy+"PRAGMA user_version = 13")
	aws.set(func() { aws.settings = settingsObject{} })
	i = again(t, o)
	i.waitForCopy(t, "saved")
	if got := aws.settingsCopy(t, secret); len(got.Settings.Plans) != 1 || got.Settings.Plans[0].Name != "A" {
		t.Errorf("copy = %+v", got)
	}
}

func TestAFailedSaveBlocksNothingIsRetriedAndThenAlerts(t *testing.T) {
	t.Parallel()
	c, n, i, secret := copying(t, "A")
	savedAt := *i.copyStatus(t).SavedAt
	n.aws.set(func() { n.aws.settings.refuses = "AccessDenied" })
	c.Advance(time.Minute)
	i.edit(t, 1, map[string]any{"name": "A2"}) // is accepted
	i.waitForCopy(t, "failed")
	if got := i.copyStatus(t); *got.SavedAt != savedAt {
		t.Errorf("saved at %d, want the last good copy from %d", *got.SavedAt, savedAt)
	}
	for _, want := range []string{"The settings copy is not saved", "AWS does not let this key use example-settings. Your stored backups are not affected.", "Test the connection to AWS"} {
		if got := i.attention(t); !strings.Contains(got, want) {
			t.Errorf("under the bell = %s, want %q", got, want)
		}
	}
	if r := i.backUp(t, 1); r.Result != "succeeded" {
		t.Errorf("backup = %+v", r)
	}
	i.advance(t, c, 58*time.Minute)
	time.Sleep(1500 * time.Millisecond)
	if got := n.hook.events("settings"); len(got) != 0 {
		t.Error("an alert was sent before an hour passed")
	}
	// Also if it was restarted meanwhile.
	i = n.restart(3 * time.Minute)
	waitFor(t, "the alert", func() bool { return len(n.hook.events("settings")) == 1 })
	waitFor(t, "the email", func() bool {
		sent := n.aws.sent()
		return len(sent) > 0 && sent[len(sent)-1].subject == "Rusticle: the settings copy is not saved"
	})

	// Nobody does anything, and it goes on by itself.
	n.aws.set(func() { n.aws.settings.refuses = "" })
	i.advance(t, c, time.Hour)
	i.waitForCopy(t, "saved")
	if got := n.aws.settingsCopy(t, secret); got.Settings.Plans[0].Name != "A2" {
		t.Errorf("copy = %+v", got)
	}
	if got := i.attention(t); strings.Contains(got, "settings copy") {
		t.Errorf("under the bell = %s", got)
	}
	i.advance(t, c, time.Minute)
	time.Sleep(1500 * time.Millisecond)
	if got := n.hook.events("settings"); len(got) != 1 {
		t.Errorf("%d alerts, want 1", len(got))
	}
}

// A test that passes may mean that the cause is gone.
func TestAConnectionTestTriesTheSaveAgain(t *testing.T) {
	t.Parallel()
	_, n, i, _ := copying(t, "A")
	n.aws.set(func() { n.aws.settings.refuses = "AccessDenied" })
	i.edit(t, 1, map[string]any{"name": "A2"})
	i.waitForCopy(t, "failed")
	n.aws.set(func() { n.aws.settings.refuses = "" })
	i.connect(t, "/api/connection/test", nil)
	i.waitForCopy(t, "saved")
}

// What an install does when the copy on AWS is not the one it saved last.
func TestTheCopyOnAWSIsNeverOverwrittenBlindly(t *testing.T) {
	t.Parallel()
	edited := func(i *instance, t *testing.T) { i.edit(t, 1, map[string]any{"name": "A2"}) }
	for name, c := range map[string]struct {
		change func(t *testing.T, n *nightlyInstall, i *instance, secret string)
		want   string // what the problem says, or empty if the save goes on
	}{
		"another install with the same password": {func(t *testing.T, n *nightlyInstall, i *instance, secret string) {
			// Its config folder is a copy of this one.
			o := n.options
			o.ConfigDir = t.TempDir()
			if err := os.CopyFS(o.ConfigDir, os.DirFS(n.options.ConfigDir)); err != nil {
				t.Fatal(err)
			}
			twin := again(t, o)
			saves := n.aws.saves()
			twin.edit(t, 1, map[string]any{"name": "Twin"})
			waitFor(t, "the twin's save", func() bool { return n.aws.saves() > saves })
		}, "is from another install, or from another copy of this config folder"},
		"an older version": {func(t *testing.T, n *nightlyInstall, i *instance, secret string) {
			n.aws.mu.Lock()
			old := n.aws.settings.data
			n.aws.mu.Unlock()
			saves := n.aws.saves()
			i.edit(t, 1, map[string]any{"name": "Between"})
			waitFor(t, "a save", func() bool { return n.aws.saves() > saves })
			i.waitForCopy(t, "saved")
			n.aws.set(func() { n.aws.settings.data = old })
		}, "is from another install, or from another copy of this config folder"},
		"junk": {func(t *testing.T, n *nightlyInstall, i *instance, secret string) {
			n.aws.set(func() { n.aws.settings.data = []byte("junk") })
		}, "can't be used: it is damaged"},
		"a newer format": {func(t *testing.T, n *nightlyInstall, i *instance, secret string) {
			n.aws.set(func() { n.aws.settings.data = []byte(`{"version":9,"needs":"3.1"}` + "\n") })
		}, "needs Rusticle 3.1 or later"},
		"another repository password": {func(t *testing.T, n *nightlyInstall, i *instance, secret string) {
			sample, err := os.ReadFile("testdata/settings-copy-1")
			if err != nil {
				t.Fatal(err)
			}
			n.aws.set(func() { n.aws.settings.data = sample })
		}, "can't be used: it was made with another repository password"},
		"hidden, so there is nothing to overwrite": {func(t *testing.T, n *nightlyInstall, i *instance, secret string) {
			n.aws.set(func() { n.aws.settings.data = nil })
		}, ""},
		"its own save, whose answer got lost": {func(t *testing.T, n *nightlyInstall, i *instance, secret string) {
			n.aws.set(func() { n.aws.settings.loses = 1 })
		}, ""},
		"its own, and a conflict at the same moment": {func(t *testing.T, n *nightlyInstall, i *instance, secret string) {
			n.aws.set(func() { n.aws.settings.conflict = true })
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock, n, i, secret := copying(t, "A")
			c.change(t, n, i, secret)
			n.aws.mu.Lock()
			before := string(n.aws.settings.data)
			n.aws.mu.Unlock()
			edited(i, t)
			if c.want == "" {
				waitFor(t, "the save", func() bool {
					s := i.copyStatus(t)
					return s.Status == "saved" && n.aws.settingsCopy(t, secret).Settings.Plans[0].Name == "A2"
				})
				return
			}
			i.waitForCopy(t, "failed")
			if got := i.attention(t); !strings.Contains(got, c.want) || !strings.Contains(got, "doesn't overwrite it. Your stored backups are not affected.") {
				t.Errorf("under the bell = %s, want %q", got, c.want)
			}
			if r := i.backUp(t, 1); r.Result != "succeeded" {
				t.Errorf("backup = %+v", r)
			}
			i.advance(t, clock, time.Minute) // for the schedule to see it
			waitFor(t, "the alert", func() bool { return len(n.hook.events("settings")) == 1 })
			n.aws.mu.Lock()
			defer n.aws.mu.Unlock()
			if string(n.aws.settings.data) != before {
				t.Error("the copy was overwritten")
			}
		})
	}
}

// The ID is noted before the save is sent, so a stop in between leaves no doubt afterwards.
func TestASaveThatWasCutOffIsRecognizedAfterARestart(t *testing.T) {
	t.Parallel()
	_, n, i, secret := copying(t, "A")
	was := n.aws.settingsCopy(t, secret)
	n.aws.set(func() { n.aws.settings.loses = 1000 })
	i.edit(t, 1, map[string]any{"name": "A2"})
	waitFor(t, "the save to arrive", func() bool { return n.aws.settingsCopy(t, secret).Save != was.Save })
	arrived := n.aws.settingsCopy(t, secret)
	i = n.restart(0)
	n.aws.set(func() { n.aws.settings.loses = 0 })
	i.waitForCopy(t, "saved")
	if got := n.aws.settingsCopy(t, secret); got.Save != arrived.Save || got.Settings.Plans[0].Name != "A2" {
		t.Errorf("copy = %+v, want the save %s", got, arrived.Save)
	}
}

// A save needs the database before and after it sends the copy, and the disk may become read-only in between.
func TestASaveThatCannotBeNotedSendsAnAlertAndGoesOn(t *testing.T) {
	t.Parallel()
	c, n, i, secret := copying(t, "A")
	saves, sending, goOn := n.aws.saves(), make(chan struct{}), make(chan struct{})
	var once sync.Once
	n.aws.set(func() {
		n.aws.before = func(r *http.Request) {
			if r.Method == "PUT" && strings.HasSuffix(r.URL.Path, "/settings") {
				once.Do(func() { close(sending); <-goOn })
			}
		}
	})
	i.edit(t, 1, map[string]any{"name": "A2"})
	<-sending
	unlock := lock(t, n.options)
	close(goOn)
	waitFor(t, "the alert about the database", func() bool { return len(n.hook.events("database")) == 1 })
	if status := i.health(t); status != 503 {
		t.Errorf("health = %d, want unhealthy", status)
	}
	unlock()
	i.advance(t, c, time.Minute)
	waitFor(t, "the service to notice", func() bool { return i.health(t) == 200 })
	i.waitForCopy(t, "saved")
	// Rusticle recognizes the copy that arrived, so it doesn't send it again or take it for another install's.
	if got := n.aws.settingsCopy(t, secret); got.Settings.Plans[0].Name != "A2" || n.aws.saves() != saves+1 {
		t.Errorf("copy = %+v after %d saves, want one", got, n.aws.saves()-saves)
	}
}

// Every secret has a value that can be found, and every flow that handles the copy runs, also a refused one.
func TestTheSettingsCopyHoldsNoSecretsOrHistory(t *testing.T) {
	t.Parallel()
	aws, hook := startStandIn(t), startReceiver(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "source")
	files(t, source, "a/file-name-in-history")
	w := startWatched(t, "-aws-endpoint", aws.URL, "-source", source)
	w.setUp(t)
	w.setWebhook(t, hook.address)
	secret := repositoryPasswordOf(t, w.instance)
	w.createPlan(t, plan{Name: "Photos", Folders: []string{filepath.Join(source, "a")}, StorageClass: "GLACIER"})
	r := w.backUp(t, 1)
	if r.Result != "succeeded" {
		t.Fatalf("run = %+v", r)
	}
	// From here on, nothing is meant to show the repository password.
	w.responses = &logBuffer{}
	w.Transport = recorder{w.responses}
	aws.set(func() { aws.settings.refuses = "AccessDenied" })
	w.edit(t, 1, map[string]any{"name": "Pictures"})
	w.waitForCopy(t, "failed")
	aws.set(func() { aws.settings.refuses, aws.settings.data = "", []byte("junk") })
	w.edit(t, 1, map[string]any{"name": "Pictures 2"})
	waitFor(t, "the other problem", func() bool { return strings.Contains(w.attention(t), "damaged") })
	aws.set(func() { aws.settings.data = nil })
	w.edit(t, 1, map[string]any{"name": "Pictures 3"})
	w.waitForCopy(t, "saved")

	key, err := os.ReadFile(filepath.Join(w.configDir, "encryption.key"))
	if err != nil {
		t.Fatal(err)
	}
	aws.mu.Lock()
	sealed := string(aws.settings.data)
	aws.mu.Unlock()
	text, err := service.OpenSettingsCopy([]byte(sealed), secret)
	if err != nil || !strings.Contains(text, "Pictures 3") {
		t.Fatalf("copy = %s, %v", text, err)
	}
	for name, value := range map[string]string{
		"the repository password": secret, "the admin password": password, "the backup key's ID": backupKeyID, "the backup key": backupSecret,
		"the webhook's address": hook.address, "the webhook's path": webhookSecret, "the encryption key": strings.TrimSpace(string(key)),
		"run history": r.Snapshot, "a file": "file-name-in-history",
	} {
		inJSON, _ := json.Marshal(value)
		for _, form := range []string{value, string(inJSON[1 : len(inJSON)-1]), fmt.Sprintf("%x", value)} {
			if strings.Contains(text, form) || strings.Contains(sealed, form) {
				t.Errorf("the copy holds %s", name)
			}
		}
	}
	w.wantNoLeaks(t, secret, password, backupSecret, hook.address, webhookSecret, strings.TrimSpace(string(key)))
}
