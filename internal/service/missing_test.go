package service_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// clearFolder empties a folder and keeps it, as when the disk that was mounted there is gone.
func clearFolder(t *testing.T, folder string) {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(folder, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnEmptyFolderFailsTheRunOnlyIfThePreviousSnapshotHasFilesInIt(t *testing.T) {
	t.Parallel()
	i, l, in, _ := planned(t, "", "b/deep/file", "excluded/x.tmp", "never/x")
	clearFolder(t, in("never"))
	i.edit(t, 1, map[string]any{"folders": []string{in("a"), in("b"), in("excluded"), in("never")}, "exclusions": []string{"*.tmp"}})
	if r := i.backUp(t, 1); r.Result != "succeeded" || r.Files != 2 {
		t.Fatalf("first run, with a folder that was always empty = %+v", r)
	}
	clearFolder(t, in("excluded"))
	if r := i.backUp(t, 1); r.Result != "succeeded" {
		t.Errorf("run without files that were never backed up = %+v", r)
	}
	backups := strings.Count(l.arguments(t), " backup ")
	clearFolder(t, in("b"))
	r := i.backUp(t, 1)
	if r.Result != "failed" || r.RetryAt != nil || !r.FoundEmpty || r.Problem.Title != "Nothing was backed up: a folder is empty" ||
		!strings.Contains(r.Problem.Text, in("b")) || strings.Contains(r.Problem.Text, in("a")) || strings.Contains(r.Problem.Text, in("never")) {
		t.Errorf("run with an empty folder = %+v", r)
	}
	if n := strings.Count(l.arguments(t), " backup "); n != backups {
		t.Error("rustic made a backup")
	}
	// A folder that is new to the plan has nothing to miss.
	if err := os.Mkdir(in("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	i.edit(t, 1, map[string]any{"folders": []string{in("a"), in("new")}})
	if r := i.backUp(t, 1); r.Result != "succeeded" {
		t.Errorf("run with a new, empty folder = %+v", r)
	}
}

// allowEmpty runs a plan without the check for empty folders.
func (i *instance) allowEmpty(t *testing.T, plan int) (status int, run int64) {
	t.Helper()
	var a planAnswer
	status = i.api(t, "POST", fmt.Sprintf("/api/plans/%d/runs?allowEmpty=true", plan), nil, &a)
	return status, a.ID
}

func TestLettingAnEmptyFolderThroughCountsForOneRun(t *testing.T) {
	t.Parallel()
	c := newClock()
	i, s, o, l := launchAlerting(t, startStandIn(t), c, script, "A", "B")
	l.next(t, "work")
	i.backUp(t, 1)
	i.backUp(t, 2)
	clearFolder(t, o.SourceDir+"/A")
	refused := func(what string, r run) {
		t.Helper()
		if r.Result != "failed" || !r.FoundEmpty || r.RetryAt != nil {
			t.Errorf("%s = %+v, want it refused because the folder is empty", what, r)
		}
	}
	refused("first run", i.backUp(t, 1))

	// It fails for another reason, so it is tried again, and that is another run.
	l.next(t, "break")
	_, id := i.allowEmpty(t, 1)
	if r := i.finish(t, id); r.FoundEmpty || r.RetryAt == nil {
		t.Errorf("run that was let through = %+v, want another failure", r)
	}
	refused("its retry", i.expect(t, c, 5*time.Minute, 1, 4))

	// The same after a restart cut it off.
	release := l.hold(t)
	defer release()
	l.next(t, "hold work")
	i.allowEmpty(t, 1)
	i, _ = restart(t, s, o, c, 0)
	release()
	i.settle(t, 1)
	refused("run after a restart", i.runsOf(t, 1)[0])

	// It keeps its place in the queue, and a scheduled run after it is checked again.
	defer l.hold(t)()
	l.next(t, "hold work")
	i.startRun(t, 2)
	if status, _ := i.allowEmpty(t, 1); status != 202 {
		t.Fatalf("run behind another one = %d", status)
	}
	l.next(t, "break")
	os.Remove(filepath.Join(l.dir, "hold"))
	i.settle(t, 1)
	if r := i.runsOf(t, 1)[0]; r.FoundEmpty || r.Result != "failed" {
		t.Errorf("run from the queue = %+v, want it let through", r)
	}
	i.edit(t, 1, map[string]any{"schedule": schedule{nil, c.Now().Add(time.Minute).Format("15:04")}})
	refused("scheduled run", i.expect(t, c, time.Minute, 1, 8))

	l.next(t, "work")
	_, id = i.allowEmpty(t, 1)
	if r := i.finish(t, id); r.Snapshot == "" {
		t.Errorf("run that was let through = %+v", r)
	}
	if r := i.backUp(t, 1); r.Snapshot == "" {
		t.Errorf("run after it = %+v, want none of it refused, because the previous snapshot has no files either", r)
	}
}

// numbered makes files of the same size, whose names end in a number.
func numbered(t *testing.T, folder string, from, to int) {
	t.Helper()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for n := from; n <= to; n++ {
		if err := os.WriteFile(filepath.Join(folder, fmt.Sprint(n)), []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// drop is the run whose drop in files keeps the plan's retention from running, or 0.
func (i *instance) drop(t *testing.T, plan int) int64 {
	t.Helper()
	if d := i.plans(t)[plan-1].Drop; d != nil {
		return *d
	}
	return 0
}

func TestALargeDropInFilesStopsRetentionUntilTheyAreBack(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, _, o, _ := launchAlerting(t, aws, newClock(), "", "A")
	// A disk that is mounted inside the plan's folder.
	disk := o.SourceDir + "/A/disk"
	numbered(t, disk, 1, 20)
	if r := i.backUp(t, 1); r.Result != "succeeded" || r.Dropped || i.drop(t, 1) != 0 {
		t.Fatalf("first run = %+v, want nothing to compare it with", r)
	}
	clearFolder(t, disk)
	r := i.backUp(t, 1)
	if r.Result != "succeededWithWarnings" || !r.Dropped || r.Snapshot == "" || r.Problem == nil || r.Problem.Title != "Large drop in files" {
		t.Fatalf("run without the disk = %+v", r)
	}
	for _, want := range []string{"1 file ", "21 files ", "stored backups are not affected", "mounted", "confirm"} {
		if !strings.Contains(r.Problem.Text, want) {
			t.Errorf("text = %q, want %q in it", r.Problem.Text, want)
		}
	}
	if got := i.drop(t, 1); got != r.ID {
		t.Errorf("retention is stopped by run %d, want %d", got, r.ID)
	}
	waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
	if e := aws.sent()[0]; e.subject != "Rusticle: a backup has warnings" || !strings.Contains(e.text, "Large drop in files") {
		t.Errorf("alert = %+v", e)
	}
	// The same files are missing again, which must not become normal.
	if r = i.backUp(t, 1); !r.Dropped || r.Result != "succeededWithWarnings" || i.drop(t, 1) != r.ID {
		t.Errorf("second run without the disk = %+v, and run %d stops retention", r, i.drop(t, 1))
	}
	numbered(t, disk, 1, 20)
	if r = i.backUp(t, 1); r.Dropped || r.Result != "succeeded" || i.drop(t, 1) != 0 {
		t.Errorf("run with the disk = %+v, and run %d stops retention", r, i.drop(t, 1))
	}
	if n := len(aws.sent()); n != 1 {
		t.Errorf("%d alerts, want one about the same drop", n)
	}
}

func TestATenthOfTheFilesOrTheirSizeIsALargeDrop(t *testing.T) {
	t.Parallel()
	i, _, in, _ := planned(t, "")
	if err := os.Remove(in("a/file")); err != nil {
		t.Fatal(err)
	}
	numbered(t, in("a"), 1, 100)
	step := func(what string, want bool) {
		t.Helper()
		if r := i.backUp(t, 1); r.Dropped != want || r.Snapshot == "" {
			t.Errorf("%s = %+v, want a large drop: %v", what, r, want)
		}
	}
	step("100 files", false)
	for n := 1; n <= 9; n++ {
		os.Remove(in(fmt.Sprintf("a/%d", n)))
	}
	step("91 of 100 files", false) // and the next one is compared with this one
	for n := 10; n <= 18; n++ {
		os.Remove(in(fmt.Sprintf("a/%d", n)))
	}
	step("82 of 91 files", false)
	for n := 19; n <= 27; n++ {
		os.Remove(in(fmt.Sprintf("a/%d", n)))
	}
	step("73 of 82 files", true)
	numbered(t, in("a"), 1, 100)
	step("100 files again", false)
	// As many files as before, with less in them.
	if err := os.WriteFile(in("a/big"), make([]byte, 200), 0o644); err != nil {
		t.Fatal(err)
	}
	step("1200 bytes", false)
	if err := os.WriteFile(in("a/big"), make([]byte, 80), 0o644); err != nil {
		t.Fatal(err)
	}
	step("1080 of 1200 bytes", true)
	if err := os.WriteFile(in("a/big"), make([]byte, 81), 0o644); err != nil {
		t.Fatal(err)
	}
	step("1081 of 1200 bytes", false)
}

func (i *instance) confirmDrop(t *testing.T, run int64) (status int, refusal string) {
	t.Helper()
	a := i.send(t, "POST", fmt.Sprintf("/api/runs/%d/confirm-drop", run), nil)
	return a.status, a.Error
}

func TestConfirmingADropCountsForTheBackupThatTheUserSaw(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, _, o, l := launchAlerting(t, aws, newClock(), script, "A")
	folder := o.SourceDir + "/A"
	l.next(t, "work")
	numbered(t, folder, 1, 40)
	first := i.backUp(t, 1)
	for run, want := range map[int64]int{first.ID: 409, 99: 404} {
		if status, _ := i.confirmDrop(t, run); status != want {
			t.Errorf("confirm run %d = %d, want %d", run, status, want)
		}
	}
	remove := func(from, to int) {
		for n := from; n <= to; n++ {
			os.Remove(filepath.Join(folder, fmt.Sprint(n)))
		}
	}
	remove(1, 10)
	seen := i.backUp(t, 1)
	remove(11, 30)
	larger := i.backUp(t, 1)
	waitFor(t, "an alert about each, because the second one is larger", func() bool { return len(aws.sent()) == 2 })
	if status, refusal := i.confirmDrop(t, seen.ID); status != 409 || !strings.Contains(refusal, "newer backup") {
		t.Errorf("confirming the older drop = %d %q", status, refusal)
	}
	if got := i.drop(t, 1); got != larger.ID {
		t.Fatalf("retention is stopped by run %d, want %d", got, larger.ID)
	}
	// A backup without a snapshot changes nothing.
	l.next(t, "fail open-denied")
	i.backUp(t, 1)
	if got := i.drop(t, 1); got != larger.ID {
		t.Errorf("after a failure, retention is stopped by run %d, want %d", got, larger.ID)
	}
	if status, _ := i.confirmDrop(t, larger.ID); status != 204 {
		t.Fatalf("confirm = %d", status)
	}
	if r := i.run(t, larger.ID); r.DropConfirmedAt == nil || i.drop(t, 1) != 0 {
		t.Errorf("confirmed run = %+v", r)
	}
	if status, _ := i.confirmDrop(t, larger.ID); status != 204 {
		t.Errorf("confirm again = %d", status)
	}
	// It is what later backups are compared with, also if the next one began before.
	l.next(t, "work")
	if r := i.backUp(t, 1); r.Dropped || r.Result != "succeeded" {
		t.Errorf("run after confirming = %+v", r)
	}
	remove(31, 35)
	if r := i.backUp(t, 1); !r.Dropped || !strings.Contains(r.Problem.Text, "11 files") {
		t.Errorf("another drop = %+v", r)
	}
	waitFor(t, "an alert about the new drop", func() bool { return len(aws.sent()) == 4 }) // the failure had one too
}

func TestTheFirstBackupAfterItsFoldersOrExclusionsChangeIsNotCompared(t *testing.T) {
	t.Parallel()
	i, _, in, _ := planned(t, "", "b/file")
	numbered(t, in("a"), 1, 20)
	numbered(t, in("b/tmp"), 1, 20)
	step := func(what string, want bool) {
		t.Helper()
		if r := i.backUp(t, 1); r.Dropped != want || r.Snapshot == "" || (i.drop(t, 1) != 0) != want {
			t.Errorf("%s = %+v, want a large drop: %v", what, r, want)
		}
	}
	i.edit(t, 1, map[string]any{"folders": []string{in("a"), in("b")}, "exclusions": []string{"*.x", "*.y"}})
	step("42 files", false)
	clearFolder(t, in("b/tmp"))
	i.edit(t, 1, map[string]any{"name": "Renamed", "schedule": schedule{new(2), "02:00"}, "folders": []string{in("b"), in("a")}, "exclusions": []string{"*.y", "*.x"}})
	step("other settings and another order", true)
	i.edit(t, 1, map[string]any{"exclusions": []string{"tmp"}})
	step("an exclusion", false)
	i.edit(t, 1, map[string]any{"folders": []string{in("b")}})
	step("fewer folders", false)
	numbered(t, in("b"), 1, 20)
	step("more files", false)
	for n := 1; n <= 20; n++ {
		os.Remove(in(fmt.Sprintf("b/%d", n)))
	}
	step("a drop since the change", true)
}

func TestADropBesideFilesThatCannotBeRead(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, _, o, l := launchAlerting(t, aws, newClock(), script, "A")
	numbered(t, o.SourceDir+"/A", 1, 20)
	l.next(t, "work")
	i.backUp(t, 1)
	l.next(t, "skip x")
	if r := i.backUp(t, 1); r.Dropped || r.Unread != 1 || i.drop(t, 1) != 0 {
		t.Errorf("run with an unreadable file = %+v, want no drop", r)
	}
	waitFor(t, "the alert about the file", func() bool { return len(aws.sent()) == 1 })
	clearFolder(t, o.SourceDir+"/A")
	numbered(t, o.SourceDir+"/A", 1, 2)
	r := i.backUp(t, 1)
	if !r.Dropped || r.Unread != 1 || len(r.UnreadFiles) != 1 || !strings.Contains(r.Problem.Text, "1 file or folder could not be read") {
		t.Errorf("run with both = %+v", r)
	}
	waitFor(t, "an alert about the drop, although the file is known", func() bool { return len(aws.sent()) == 2 })
}

// Runs that made no snapshot are no reference, and a drop outlives a restart and the year that runs are kept.
func TestADropIsRememberedUntilItIsSettled(t *testing.T) {
	t.Parallel()
	c := newClock()
	i, s, o, l := launchAlerting(t, startStandIn(t), c, script, "A")
	folder := o.SourceDir + "/A"
	numbered(t, folder, 1, 20)
	l.next(t, "work")
	first := i.backUp(t, 1)
	i.edit(t, 1, map[string]bool{"enabled": false})
	i, s = restart(t, s, o, c, 400*24*time.Hour)
	i.edit(t, 1, map[string]bool{"enabled": true})
	for n := 1; n <= 10; n++ {
		os.Remove(filepath.Join(folder, fmt.Sprint(n)))
	}
	dropped := i.backUp(t, 1)
	i, _ = restart(t, s, o, c, time.Minute)
	if got := i.drop(t, 1); !dropped.Dropped || got != dropped.ID {
		t.Fatalf("after a restart, retention is stopped by run %d, want %+v", got, dropped)
	}
	if at := i.plans(t)[0].LastSnapshotAt; *at != *first.EndedAt {
		t.Errorf("last good backup = %d, want %d, before the drop", *at, *first.EndedAt)
	}
	release := l.hold(t)
	defer release()
	l.next(t, "hold work")
	cancelled := i.startRun(t, 1)
	i.cancel(t, cancelled)
	if r := i.finish(t, cancelled); r.Result != "cancelled" || i.drop(t, 1) != dropped.ID {
		t.Errorf("cancelled run = %+v, and run %d stops retention", r, i.drop(t, 1))
	}
	release()
	// A retry is compared like any other run.
	l.next(t, "break")
	i.backUp(t, 1)
	l.next(t, "work")
	if r := i.backUp(t, 1); r.Retry != 1 || !r.Dropped {
		t.Errorf("retry = %+v, want a drop from run %d, which is older than a year", r, first.ID)
	}
	if status := i.api(t, "GET", fmt.Sprintf("/api/runs/%d", first.ID), nil, nil); status != 200 {
		t.Errorf("the run that later ones are compared with = %d", status)
	}
}

func TestPlansFromBeforeTheChecksAreComparedWithTheirLastSnapshot(t *testing.T) {
	t.Parallel()
	c := newClock()
	i, s, o, l := launchAlerting(t, startStandIn(t), c, script, "A", "B", "C")
	db := filepath.Join(o.ConfigDir, "rusticle.db")
	for n, name := range []string{"A", "B", "C"} {
		numbered(t, o.SourceDir+"/"+name, 1, 20)
		l.next(t, "work")
		i.backUp(t, int64(n+1))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, db, undoMissing+"PRAGMA user_version = 10")
	i = again(t, o)
	if v := schemaVersion(t, db+".v10.bak"); v != 10 {
		t.Errorf("copy version = %d", v)
	}
	if r := i.run(t, 1); r.Result != "succeeded" || r.Files != 21 || r.Dropped || i.drop(t, 1) != 0 {
		t.Errorf("run from before = %+v", r)
	}
	clearFolder(t, o.SourceDir+"/A")
	if r := i.backUp(t, 1); r.Result != "failed" || !r.FoundEmpty {
		t.Errorf("run with an empty folder = %+v", r)
	}
	for n := 1; n <= 10; n++ {
		os.Remove(o.SourceDir + fmt.Sprintf("/B/%d", n))
	}
	if r := i.backUp(t, 2); !r.Dropped || strings.Contains(r.Problem.Text, "has 21 files (") {
		t.Errorf("run with half of the files = %+v, want a drop from a size that nobody knows", r)
	}
	if r := i.backUp(t, 3); r.Result != "succeeded" {
		t.Errorf("run with every file = %+v", r)
	}
}

func TestAnEmptyFolderFailsTheRunIfThePreviousSnapshotCannotBeRead(t *testing.T) {
	t.Parallel()
	i, l, in, _ := planned(t, `case "$*" in *" ls "*) [ -e "$(dirname "$0")/hold" ] && { echo 'error: no network' >&2; exit 1; };; esac`)
	i.backUp(t, 1)
	clearFolder(t, in("a"))
	defer l.hold(t)()
	r := i.backUp(t, 1)
	if r.Result != "failed" || !r.FoundEmpty || r.RetryAt == nil || !strings.Contains(r.Problem.Text, "could not read whether the previous snapshot has files") {
		t.Errorf("run = %+v, want a failure that is tried again", r)
	}
	if !strings.Contains(i.log.String(), "no network") {
		t.Error("the log doesn't say why")
	}
}

// The files on the NAS are the same, so only where the previous snapshot is differs.
func TestAPlanThatChangedItsStorageClassIsStillCompared(t *testing.T) {
	t.Parallel()
	c := newClock()
	o, l, i, s := installed(t, t.TempDir(), c, "", "A")
	numbered(t, o.SourceDir+"/A", 1, 20)
	i.backUp(t, 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), "UPDATE plans SET storage_class = 'DEEP_ARCHIVE'")
	i = again(t, o)
	kept := o.SourceDir + "/kept"
	if err := os.Rename(o.SourceDir+"/A", kept); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(o.SourceDir+"/A", 0o755); err != nil {
		t.Fatal(err)
	}
	if r := i.backUp(t, 1); !r.FoundEmpty || !strings.Contains(l.arguments(t), "rustic-GLACIER ls ") {
		t.Errorf("run with an empty folder = %+v, after\n%s", r, l.arguments(t))
	}
	numbered(t, o.SourceDir+"/A", 1, 2)
	if r := i.backUp(t, 1); !r.Dropped || r.Settings.StorageClass != "DEEP_ARCHIVE" {
		t.Errorf("run with fewer files = %+v", r)
	}
}
