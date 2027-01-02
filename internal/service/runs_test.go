package service_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

type run struct {
	ID       int64
	Plan     int64
	Settings plan
	Result   string

	QueuedAt, StartedAt int64
	QueuedBehind        string

	EndedAt  *int64
	Problem  *struct{ Title, Text string }
	Snapshot string
	Files    int
	Changed  int
	Added    int64
	Unread   int
	Output   string

	Retry        int
	RetryAt      *int64
	StalledSince *int64
	CancelledAt  *int64
	Step         *int
	FoundEmpty   bool
	Dropped      bool

	DropConfirmedAt *int64
	// Only when one run is read.
	UnreadFiles []struct{ Path, Reason string }
	Containers  []stoppedContainer
}

type stoppedContainer struct {
	Name, Problem string
	StoppedAt     int64
	StartedAt     *int64
}

func (c stoppedContainer) down() bool { return c.StartedAt == nil && c.Problem == "" }

// local is a hot and cold repository in local folders, which stand in for the buckets.
type local struct{ dir string }

// withRepository makes rustic use local folders. before runs first, as part of a shell script in
// which "real" is the real rustic with its arguments.
func withRepository(t *testing.T, o service.Options, before string) (service.Options, local) {
	t.Helper()
	l := local{t.TempDir()}
	o.Rustic = filepath.Join(l.dir, "rustic")
	script := fmt.Sprintf("#!/bin/sh\nexport RUSTIC_REPOSITORY='%[1]s/cold' RUSTIC_REPO_HOT='%[1]s/hot'\nreal() { '%[2]s' \"$@\"; }\n"+
		"printf '%%s\\n' \"$*\" >>'%[1]s/arguments'\ncase \"$*\" in *\" backup \"*) backup=1;; *) backup=;; esac\n%[3]s\nexec '%[2]s' \"$@\"\n", l.dir, rusticPath, before)
	writeProgram(t, o.Rustic, script)
	return o, l
}

// rustic runs the real program on the repository, the way someone without Rusticle would.
func (l local) rustic(t *testing.T, password string, args ...string) string {
	t.Helper()
	cmd := exec.Command(rusticPath, args...)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOME=/", "RUSTIC_REPOSITORY=" + l.dir + "/cold", "RUSTIC_REPO_HOT=" + l.dir + "/hot", "RUSTIC_NO_CACHE=true", "RUSTIC_PASSWORD=" + password}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("rustic %v: %v", args, err)
	}
	return string(out)
}

type snapshot struct {
	ID, Label, Hostname, Parent string
	Paths                       []string
}

func (l local) snapshots(t *testing.T, password string) (all []snapshot) {
	t.Helper()
	var groups []struct{ Snapshots []snapshot }
	if err := json.Unmarshal([]byte(l.rustic(t, password, "snapshots", "--json", "--group-by", "label")), &groups); err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		all = append(all, g.Snapshots...)
	}
	return all
}

func (l local) arguments(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(l.dir, "arguments"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// argumentsSoFar is arguments before rustic may have run.
func (l local) argumentsSoFar() string {
	data, _ := os.ReadFile(filepath.Join(l.dir, "arguments"))
	return string(data)
}

func (i *instance) startRun(t *testing.T, plan int64) int64 {
	t.Helper()
	var a planAnswer
	if status := i.api(t, "POST", fmt.Sprintf("/api/plans/%d/runs", plan), nil, &a); status != 201 {
		t.Fatalf("start a run = %d %+v", status, a)
	}
	return a.ID
}

func (i *instance) run(t *testing.T, id int64) (r run) {
	t.Helper()
	if status := i.api(t, "GET", fmt.Sprintf("/api/runs/%d", id), nil, &r); status != 200 {
		t.Fatalf("run %d = %d", id, status)
	}
	return r
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("still waiting for %s after a minute", what)
}

func (i *instance) finish(t *testing.T, id int64) (r run) {
	t.Helper()
	waitFor(t, "the run to end", func() bool { r = i.run(t, id); return r.Result != "running" })
	return r
}

// backUp runs a plan to its end.
func (i *instance) backUp(t *testing.T, plan int64) run {
	t.Helper()
	return i.finish(t, i.startRun(t, plan))
}

// planned is a finished install with one plan for the folder a.
func planned(t *testing.T, before string, paths ...string) (i *instance, l local, in func(string) string, password string) {
	t.Helper()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), append(paths, "a/file")...)
	o, l = withRepository(t, o, before)
	i = connected(t, o)
	password = i.repositoryPassword(t)
	_, res := i.download(t, "")
	i.confirmKit(t, res)
	in = func(name string) string { return filepath.Join(o.SourceDir, name) }
	i.createPlan(t, plan{Name: "Plan A", Folders: []string{in("a")}, StorageClass: "GLACIER_IR"})
	return i, l, in, password
}

func TestBackupsOfAPlanStayOneHistory(t *testing.T) {
	t.Parallel()
	i, l, in, password := planned(t, "", "b/file", "c/file", "a/skip.tmp")
	i.createPlan(t, plan{Name: "Plan C", Folders: []string{in("c")}, StorageClass: "GLACIER_IR"})
	edit := func(p plan) {
		p.StorageClass = "GLACIER_IR"
		if status := i.api(t, "PUT", "/api/plans/1", p, nil); status != 204 {
			t.Fatalf("edit = %d", status)
		}
	}
	first := i.backUp(t, 1)
	if first.Result != "succeeded" || first.Problem != nil || first.Files != 2 || first.Changed != 2 || first.Added == 0 || first.EndedAt == nil {
		t.Fatalf("first run = %+v", first)
	}
	i.backUp(t, 2)
	edit(plan{Name: "Renamed", Folders: []string{in("a"), in("b")}, Exclusions: []string{"*.tmp"}})
	second := i.backUp(t, 1)
	edit(plan{Name: "Renamed", Folders: []string{in("b")}})
	third := i.backUp(t, 1)

	all := l.snapshots(t, password)
	if len(all) != 4 {
		t.Fatalf("%d snapshots, want one for each run", len(all))
	}
	byID := map[string]snapshot{}
	for _, s := range all {
		byID[s.ID] = s
		if s.Hostname != "rusticle" {
			t.Errorf("host = %q, want the fixed one", s.Hostname)
		}
	}
	a, b, c := byID[first.Snapshot], byID[second.Snapshot], byID[third.Snapshot]
	if a.Label == "" || a.Label != b.Label || b.Label != c.Label || strings.Contains(a.Label, "Plan A") {
		t.Errorf("labels = %q, %q, %q, want the same one, which isn't the name", a.Label, b.Label, c.Label)
	}
	if b.Parent != a.ID || c.Parent != b.ID {
		t.Errorf("parents = %q, %q, want the plan's previous snapshots", b.Parent, c.Parent)
	}
	if second.Files != 2 || !slices.Equal(b.Paths, []string{in("a"), in("b")}) {
		t.Errorf("second run = %+v of %v, want both folders without the excluded file", second, b.Paths)
	}
	if list := i.plans(t); len(list[0].Runs) != 3 || list[0].Runs[0].ID != third.ID || len(list[1].Runs) != 1 {
		t.Errorf("runs in the list = %+v", list)
	}
	// The class and the limit that keeps packs small enough for an upload limit.
	if config := l.rustic(t, password, "cat", "config"); !strings.Contains(strings.ReplaceAll(config, " ", ""), `"datapack_size_limit":33554432`) {
		t.Errorf("repository config = %s", config)
	}
	profile := l.profile(t)
	for _, want := range []string{`default_storage_class = "GLACIER_IR"`, `bucket = "example-ir-cold"`, `bucket = "example-ir-hot"`, `checksum_algorithm = "crc32c"`} {
		if !strings.Contains(profile, want) {
			t.Errorf("profile without %s:\n%s", want, profile)
		}
	}
	// Once there is a snapshot, a repository that is gone is a failure and never replaced by a new one.
	if err := os.Rename(l.dir+"/cold", l.dir+"/cold.gone"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(l.dir+"/hot", l.dir+"/hot.gone"); err != nil {
		t.Fatal(err)
	}
	if r := i.backUp(t, 1); r.Result != "failed" {
		t.Errorf("run without the repository = %+v", r)
	}
	if _, err := os.Stat(l.dir + "/cold/config"); err == nil {
		t.Error("a new repository was made in its place")
	}
}

// profile is the last one that rustic was started with.
func (l local) profile(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`-P (\S+)`).FindAllStringSubmatch(l.arguments(t), -1)
	if m == nil {
		t.Fatal("rustic was started without a profile")
	}
	data, err := os.ReadFile(m[len(m)-1][1] + ".toml")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRusticlesOwnFolderIsNeverBackedUp(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions("", startStandIn(t)), "appdata/other/file")
	// Two paths to one folder, as when /config and part of /source are the same folder on the NAS.
	o.ConfigDir = filepath.Join(o.SourceDir, "appdata", "[rusticle]")
	files(t, o.ConfigDir, "cache/old")
	other := filepath.Join(t.TempDir(), "config")
	if err := os.Symlink(o.ConfigDir, other); err != nil {
		t.Fatal(err)
	}
	o.ConfigDir = other
	o, l := withRepository(t, o, "")
	i := connected(t, o)
	password := i.repositoryPassword(t)
	_, res := i.download(t, "")
	i.confirmKit(t, res)
	i.createPlan(t, plan{Name: "Appdata", Folders: []string{filepath.Join(o.SourceDir, "appdata")}, StorageClass: "GLACIER"})
	r := i.backUp(t, 1)
	if r.Result != "succeeded" || r.Files != 1 {
		t.Errorf("run = %+v, want only the other file", r)
	}
	if list := l.rustic(t, password, "ls", r.Snapshot); !strings.Contains(list, "appdata/other/file") || strings.Contains(list, "[rusticle]") {
		t.Errorf("the snapshot holds:\n%s", list)
	}
}

func TestUnreadableFilesAreNamed(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	i, _, in, _ := planned(t, "", "a/secret", "a/locked/x")
	for _, name := range []string{"a/secret", "a/locked"} {
		if err := os.Chmod(in(name), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(in(name), 0o700) })
	}
	r := i.backUp(t, 1)
	if r.Result != "succeededWithWarnings" || r.Snapshot == "" || r.Unread != 2 || r.Problem == nil || !strings.HasPrefix(r.Problem.Title, "2 files or folders") {
		t.Fatalf("run = %+v", r)
	}
	var paths []string
	for _, f := range r.UnreadFiles {
		paths = append(paths, f.Path)
		if f.Reason != "Permission denied" {
			t.Errorf("reason = %q", f.Reason)
		}
	}
	slices.Sort(paths)
	if !slices.Equal(paths, []string{in("a/locked"), in("a/secret")}) {
		t.Errorf("files = %q", paths)
	}
}

// None of these made a backup that can be trusted, whatever rustic's exit code says.
func TestRunsThatDidNotWorkAreNeverHealthy(t *testing.T) {
	t.Parallel()
	const madeUp = `{"message_type":"summary","total_files_processed":5,"snapshot_id":"0123456789012345678901234567890123456789012345678901234567890123"}`
	for name, c := range map[string]struct{ script, title string }{
		"clean exit without a snapshot":    {`exit 0`, "No new snapshot was found"},
		"a snapshot that isn't there":      {`echo '` + madeUp + `'; exit 0`, "No new snapshot was found"},
		"warnings without a snapshot":      {`echo '{"message_type":"error","error":{"message":"Error: x"},"during":"archival","item":"/source/a"}' >&2; exit 3`, "No new snapshot was found"},
		"output that is cut off":           {`real "$@" | head -c 40; exit 0`, "No new snapshot was found"},
		"snapshot missing in the cold":     {`real "$@"; rm -f "$RUSTIC_REPOSITORY"/snapshots/*; exit 0`, "No new snapshot was found"},
		"snapshot missing in the hot":      {`real "$@"; rm -f "$RUSTIC_REPO_HOT"/snapshots/*; exit 0`, "No new snapshot was found"},
		"stopped partway with exit code 0": {`echo '[INFO] Ctrl-C received, shutting down...' >&2; exit 0`, "No new snapshot was found"},
		"an error":                         {`echo 'error: it broke' >&2; exit 1`, "The backup failed"},
		"an error after a snapshot":        {`real "$@"; exit 1`, "The backup failed"},
		"a crash":                          {`echo 'thread panicked' >&2; kill -ABRT $$`, "The backup failed"},
		"out of memory":                    {`kill -KILL $$`, "The backup probably ran out of memory"},
		"out of memory with much to say":   {`head -c 3000000 /dev/zero | tr '\0' x >&2; kill -KILL $$`, "The backup probably ran out of memory"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			i, _, _, _ := planned(t, "if [ $backup ]; then "+c.script+"; fi")
			r := i.backUp(t, 1)
			if r.Result != "failed" || r.Snapshot != "" || r.Problem == nil || r.Problem.Title != c.title {
				t.Fatalf("run = %+v, want a failure titled %q", r, c.title)
			}
			if !strings.Contains(r.Problem.Text, "stored backups are not affected") {
				t.Errorf("text = %q, want it to say that stored data is safe", r.Problem.Text)
			}
			if m := regexp.MustCompile(`echo '(error: it broke|thread panicked)'`).FindStringSubmatch(c.script); m != nil && !strings.Contains(r.Output, m[1]) {
				t.Errorf("output = %q, want what rustic said", r.Output)
			}
			if len(r.Output) > 5000 {
				t.Errorf("%d bytes of output were kept", len(r.Output))
			}
			if p := i.plans(t)[0]; p.Runs[0].Result != "failed" || p.LastSnapshotAt != nil {
				t.Errorf("plan = %+v", p)
			}
		})
	}
}

func TestWarningsWithASnapshot(t *testing.T) {
	t.Parallel()
	// More than are kept, one name with a line break and one without a reason.
	i, _, _, _ := planned(t, `if [ $backup ]; then real "$@"; {
		printf '%s\n' '{"message_type":"error","error":{"message":"Error: Failed\ncaused by: Permission denied (os error 13)"},"during":"scan","item":"/source/a/line\nbreak"}'
		n=0; while [ $n -lt 1200 ]; do n=$((n+1)); echo '{"message_type":"error","error":{"message":"Error: Failed"},"during":"archival","item":"/source/a/'$n'"}'; done; } >&2; exit 3; fi`)
	r := i.backUp(t, 1)
	if r.Result != "succeededWithWarnings" || r.Unread < 1200 || len(r.UnreadFiles) != 1000 {
		t.Errorf("run = %s with %d of %d files", r.Result, len(r.UnreadFiles), r.Unread)
	}
	if !strings.Contains(r.Problem.Text, "in the run's list") || r.Output != "" {
		t.Errorf("text = %q with output %q, want it to point to the list", r.Problem.Text, r.Output)
	}
	if first := r.UnreadFiles[0]; first.Path != "/source/a/line\nbreak" || first.Reason != "Permission denied" {
		t.Errorf("first file = %+v", first)
	}
	if last := r.UnreadFiles[len(r.UnreadFiles)-1]; !strings.HasPrefix(last.Path, "/source/a/") || last.Reason != "" {
		t.Errorf("last file = %+v", last)
	}
}

// A later rustic may word its warnings differently.
func TestWarningsThatNameNoFileKeepWhatRusticSaid(t *testing.T) {
	t.Parallel()
	i, _, _, _ := planned(t, `if [ $backup ]; then real "$@"; echo '[WARN] skipped something' >&2; exit 3; fi`)
	r := i.backUp(t, 1)
	if r.Result != "succeededWithWarnings" || r.Unread != 1 || len(r.UnreadFiles) != 0 {
		t.Fatalf("run = %+v", r)
	}
	if strings.Contains(r.Problem.Text, "in the run's list") || !strings.Contains(r.Problem.Text, "last messages") || !strings.Contains(r.Output, "skipped something") {
		t.Errorf("text = %q with output %q, want it to point to what rustic said", r.Problem.Text, r.Output)
	}
}

// wait makes the backup wait until the test removes the file "hold".
const wait = `if [ $backup ]; then while [ -e "$(dirname "$0")/hold" ]; do sleep 0.02; done; fi`

func (l local) hold(t *testing.T) (release func()) {
	t.Helper()
	files(t, l.dir, "hold")
	return func() { os.Remove(filepath.Join(l.dir, "hold")) }
}

func TestOneBackupAtATimeWithTheSettingsItStartedWith(t *testing.T) {
	t.Parallel()
	i, l, in, password := planned(t, wait, "b/file", "c/file", "d/file")
	i.createPlan(t, plan{Name: "Plan C", Folders: []string{in("c")}, StorageClass: "GLACIER_IR"})
	release := l.hold(t)
	defer release()

	// Many at once, from both plans.
	var wg sync.WaitGroup
	var mu sync.Mutex
	statuses := map[int]int{}
	var started planAnswer
	for n := range 20 {
		wg.Go(func() {
			var a planAnswer
			status := i.api(t, "POST", fmt.Sprintf("/api/plans/%d/runs", 1+n%2), nil, &a)
			mu.Lock()
			defer mu.Unlock()
			statuses[status]++
			if status == 201 {
				started = a
			} else if status == 409 && !strings.Contains(a.Error, "already running") && !regexp.MustCompile(`already queued behind the Plan [AC] backup`).MatchString(a.Error) {
				t.Errorf("refusal = %+v", a)
			}
		})
	}
	wg.Wait()
	if statuses[201] != 1 || statuses[202] != 1 || statuses[409] != 18 {
		t.Fatalf("statuses = %v, want one run and one plan in the queue", statuses)
	}
	r := i.run(t, started.ID)
	if r.Result != "running" || r.EndedAt != nil {
		t.Errorf("run = %+v", r)
	}
	other := 3 - r.Plan
	if u, _ := i.follow(t)(); len(u.Running) != 1 || u.Running[0].ID != r.ID || u.Running[0].Name != r.Settings.Name || !slices.Equal(u.Queued, []int64{other}) {
		t.Errorf("live update = %+v, %v, want the run and the plan that waits", u.Running, u.Queued)
	}
	for _, p := range i.plans(t) {
		if (p.QueuedAt != nil) != (p.ID == other) {
			t.Errorf("plan %d waits since %v", p.ID, p.QueuedAt)
		}
	}
	// Edits apply from the next run, also to a plan that waits.
	folders := r.Settings.Folders
	for id, p := range map[int64]plan{r.Plan: {Name: "Edited", Folders: []string{in("b")}}, other: {Name: "Waited", Folders: []string{in("d")}}} {
		p.StorageClass = "GLACIER_IR"
		if status := i.api(t, "PUT", fmt.Sprintf("/api/plans/%d", id), p, nil); status != 204 {
			t.Fatalf("edit during a run = %d", status)
		}
	}
	release()
	r = i.finish(t, r.ID)
	if r.Result != "succeeded" || !slices.Equal(r.Settings.Folders, folders) || r.Settings.Name == "Edited" {
		t.Errorf("run = %+v, want the settings from its start", r)
	}
	// The other one follows by itself.
	waitFor(t, "the queue to empty", func() bool { return i.plans(t)[other-1].QueuedAt == nil })
	next := i.finish(t, r.ID+1)
	if next.Plan != other || next.Result != "succeeded" || next.Settings.Name != "Waited" || next.StartedAt < *r.EndedAt {
		t.Errorf("next run = %+v, want the plan that waited, with its settings from now", next)
	}
	if all := l.snapshots(t, password); len(all) != 2 {
		t.Errorf("snapshots = %+v, want one for each plan", all)
	}
	if u, _ := i.follow(t)(); len(u.Running) != 0 || len(u.Queued) != 0 {
		t.Errorf("live update after the runs = %+v, %v", u.Running, u.Queued)
	}
}

func TestARunNeedsItsRecordAndASetUpInstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o := withSources(t, awsOptions(dir, startStandIn(t)), "a/file")
	o, l := withRepository(t, o, "")
	i, s := launch(t, o)
	i.claim(t)
	i.connect(t, "/api/connection", connection())
	if status := i.api(t, "POST", "/api/plans/1/runs", nil, nil); status != 409 {
		t.Errorf("run before the kit is confirmed = %d", status)
	}
	_, res := i.download(t, "")
	i.confirmKit(t, res)
	if status := i.api(t, "POST", "/api/plans/1/runs", nil, nil); status != 404 {
		t.Errorf("run without a plan = %d", status)
	}
	i.createPlan(t, plan{Name: "A", Folders: []string{filepath.Join(o.SourceDir, "a")}, StorageClass: "GLACIER"})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// The database refuses the record, as it does when the config folder is full.
	edit(t, filepath.Join(dir, "rusticle.db"), "CREATE TRIGGER full BEFORE INSERT ON runs BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
	i = start(t, o)
	i.send(t, "POST", "/api/session", body{"password": password})
	if status := i.api(t, "POST", "/api/plans/1/runs", nil, nil); status != 500 {
		t.Errorf("run without a record = %d", status)
	}
	if strings.Contains(l.arguments(t), "backup") {
		t.Error("rustic ran without a record")
	}
	if status := i.api(t, "GET", "/api/runs/1", nil, nil); status != 404 {
		t.Errorf("a run that never started = %d", status)
	}
}

func TestAMissingFolderFailsTheRunBeforeItStarts(t *testing.T) {
	t.Parallel()
	i, l, in, _ := planned(t, "")
	if err := os.RemoveAll(in("a")); err != nil {
		t.Fatal(err)
	}
	r := i.backUp(t, 1)
	if r.Result != "failed" || r.Problem.Title != "Nothing was backed up: a folder is missing" || !strings.Contains(r.Problem.Text, in("a")) {
		t.Errorf("run = %+v", r)
	}
	// Replaced by a link to something that isn't a source.
	if err := os.Symlink(t.TempDir(), in("a")); err != nil {
		t.Fatal(err)
	}
	if r := i.backUp(t, 1); r.Result != "failed" || !strings.Contains(r.Problem.Text, "link") {
		t.Errorf("run through a link = %+v", r)
	}
	if strings.Contains(l.arguments(t), "backup") {
		t.Error("rustic was started")
	}
}

func TestARunCutOffByARestartIsInterrupted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	aws := startStandIn(t)
	o := withSources(t, awsOptions(dir, aws), "a/file")
	o, l := withRepository(t, o, wait)
	i, s := launch(t, o)
	i.claim(t)
	i.connect(t, "/api/connection", connection())
	_, res := i.download(t, "")
	i.confirmKit(t, res)
	i.createPlan(t, plan{Name: "A", Folders: []string{filepath.Join(o.SourceDir, "a")}, StorageClass: "GLACIER"})
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	began := time.Now()
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took > 8*time.Second {
		t.Errorf("stopping took %v, and Docker allows 10 seconds", took)
	}
	release()
	i = start(t, o)
	i.send(t, "POST", "/api/session", body{"password": password})
	if r := i.run(t, id); r.Result != "interrupted" || r.Problem == nil || r.Snapshot != "" {
		t.Errorf("run after a restart = %+v", r)
	}
	if r := i.finish(t, id+1); r.Result != "succeeded" {
		t.Errorf("next run = %+v", r)
	}
}

func TestRusticRunsAtLowPriority(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the image is Linux")
	}
	i, l, _, _ := planned(t, `if [ $backup ]; then nice >"$(dirname "$0")/nice"; ionice >"$(dirname "$0")/ionice"; fi`)
	if r := i.backUp(t, 1); r.Result != "succeeded" {
		t.Fatalf("run = %+v", r)
	}
	for name, want := range map[string]string{"nice": "19", "ionice": "best-effort: prio 7"} {
		if got, _ := os.ReadFile(filepath.Join(l.dir, name)); strings.TrimSpace(string(got)) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestSecretsStayPrivateDuringABackup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files(t, dir, "source/a/file")
	w := startWatched(t, "-aws-endpoint", startStandIn(t).URL, "-source", filepath.Join(dir, "source"))
	w.claim(t)
	w.connect(t, "/api/connection", connection())
	kit, res := w.download(t, "")
	repositoryPassword := strings.TrimSpace(kitBlocks(kit, "repository-password"))
	w.confirmKit(t, res)
	// The page shows the password on purpose until the kit is confirmed.
	w.responses.b.Reset()
	folder, err := filepath.EvalSymlinks(filepath.Join(dir, "source", "a"))
	if err != nil {
		t.Fatal(err)
	}
	w.createPlan(t, plan{Name: "A", Folders: []string{folder}, StorageClass: "GLACIER"})
	if r := w.backUp(t, 1); r.Result != "succeeded" {
		t.Fatalf("run = %+v", r)
	}
	// Then one that fails while rustic prints everything it was given.
	writeProgram(t, w.rustic, "#!/bin/sh\nenv >&2\nenv | grep RUSTIC >&2\nexit 1\n")
	if r := w.backUp(t, 1); r.Result != "failed" || !strings.Contains(r.Output, "RUSTIC_PASSWORD=[hidden]") {
		t.Fatalf("failing run = %+v", r)
	}
	profiles, err := filepath.Glob(filepath.Join(w.configDir, "*.toml"))
	if err != nil || len(profiles) == 0 {
		t.Fatalf("no profile: %v", err)
	}
	for _, path := range profiles {
		text, _ := os.ReadFile(path)
		if strings.Contains(string(text), backupSecret) || strings.Contains(string(text), repositoryPassword) {
			t.Errorf("%s holds a secret", path)
		}
	}
	w.wantNoLeaks(t, backupSecret, repositoryPassword)
}
