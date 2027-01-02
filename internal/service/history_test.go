package service_test

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type runLog struct {
	Lines []struct {
		Time        *int64
		Level, Text string
	}
	More bool
}

func (i *instance) runLog(t *testing.T, run int64) (l runLog, text string) {
	t.Helper()
	if status := i.api(t, "GET", fmt.Sprintf("/api/runs/%d/log", run), nil, &l); status != 200 {
		t.Fatalf("log of run %d = %d", run, status)
	}
	for _, line := range l.Lines {
		text += strings.TrimSpace(line.Level+" "+line.Text) + "\n"
	}
	return l, text
}

func (i *instance) fullLog(t *testing.T, run int64) (status int, text string) {
	t.Helper()
	res, err := i.Get(fmt.Sprintf("%s/api/runs/%d/log.txt", i.url, run))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode == 200 && (!strings.Contains(res.Header.Get("Content-Disposition"), fmt.Sprintf("rusticle-run-%d.txt", run)) || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain")) {
		t.Errorf("headers of the log = %v", res.Header)
	}
	return res.StatusCode, string(data)
}

func TestTheLogOfARunCanBeReadWhileItRunsAndAfterwards(t *testing.T) {
	t.Parallel()
	c := newClock()
	i, l := alerting(t, startStandIn(t), c, `if [ $backup ]; then
		echo '[INFO] using no parent' >&2
		printf '%s\n' '{"message_type":"error","error":{"message":"Error: x: caused by: Permission denied (os error 13)"},"during":"archival","item":"/source/line\nbreak"}' >&2
		echo '[WARN] something is odd' >&2
		while [ -e "$(dirname "$0")/hold" ]; do sleep 0.02; done
		n=0; while [ $n -lt 300 ]; do n=$((n+1)); echo "[INFO] message $n" >&2; done
		echo 'error: it broke' >&2; exit 1; fi`, "A")
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	var log runLog
	var text string
	waitFor(t, "the log of a backup that runs", func() bool { log, text = i.runLog(t, id); return strings.Contains(text, "is odd") })
	if want := "The backup of A started\nusing no parent\nWARN Could not read /source/line\\nbreak: Permission denied\nWARN something is odd\n"; text != want || log.More {
		t.Errorf("log =\n%s\nwant\n%s", text, want)
	}
	if at := log.Lines[0].Time; at == nil || *at != c.Now().Unix() {
		t.Errorf("time of a line = %v, want %d", at, c.Now().Unix())
	}
	waitFor(t, "the live updates to count the lines", func() bool { return i.progress(t).Lines == 4 })
	release()
	i.finish(t, id)
	log, text = i.runLog(t, id)
	if len(log.Lines) != 200 || !log.More || strings.Contains(text, "is odd") || !strings.HasSuffix(text, "message 300\nERROR it broke\nERROR The backup failed\n") {
		t.Errorf("%d lines, more: %v, that end with\n%s", len(log.Lines), log.More, text[max(0, len(text)-200):])
	}
	status, all := i.fullLog(t, id)
	if n := strings.Count(all, "\n"); status != 200 || n != 306 || !strings.HasPrefix(all, c.Now().UTC().Format(time.RFC3339)+" The backup of A started\n") || !strings.Contains(all, "Z WARN something is odd\n") {
		t.Errorf("%d, %d lines: %.300s", status, n, all)
	}
	if status, _ := i.fullLog(t, 99); status != 404 {
		t.Errorf("the log of no run = %d", status)
	}
}

func TestTheLogSaysThatARunWasCancelled(t *testing.T) {
	t.Parallel()
	i, l := alerting(t, startStandIn(t), newClock(), wait, "A")
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	i.cancel(t, id)
	i.finish(t, id)
	if _, text := i.runLog(t, id); text != "The backup of A started\nYou cancelled it\nThe backup was cancelled\n" {
		t.Errorf("log =\n%s", text)
	}
}

// Without its log, a backup is still a backup.
func TestALogThatCannotBeWrittenStopsNothing(t *testing.T) {
	t.Parallel()
	i, _, o, _ := launchAlerting(t, startStandIn(t), newClock(), "", "A")
	if err := os.WriteFile(filepath.Join(o.ConfigDir, "logs"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id := i.startRun(t, 1)
	if r := i.finish(t, id); r.Result != "succeeded" {
		t.Errorf("run = %+v", r)
	}
	if status := i.api(t, "GET", fmt.Sprintf("/api/runs/%d/log", id), nil, nil); status != 404 {
		t.Errorf("log = %d", status)
	}
}

// Something that goes wrong for every file must not fill the disk with the log.
func TestALogStopsGrowing(t *testing.T) {
	t.Parallel()
	i, _ := alerting(t, startStandIn(t), newClock(), `if [ $backup ]; then yes "$(head -c 1000 /dev/zero | tr '\0' x)" | head -n 15000 >&2; exit 1; fi`, "A")
	r := i.backUp(t, 1)
	_, all := i.fullLog(t, r.ID)
	if len(all) > 11_000_000 || !strings.HasSuffix(all, "ERROR The backup failed\n") || !strings.Contains(all, "WARN The log is full") {
		t.Errorf("%d bytes that end with %s", len(all), all[max(0, len(all)-300):])
	}
}

type history struct {
	Runs  []run
	Total int
}

func (i *instance) history(t *testing.T, query string) (h history, ids []int64) {
	t.Helper()
	if status := i.api(t, "GET", "/api/runs?"+query, nil, &h); status != 200 {
		t.Fatalf("history = %d", status)
	}
	for _, r := range h.Runs {
		ids = append(ids, r.ID)
	}
	return h, ids
}

func TestTheHistoryIsPagedAndFiltered(t *testing.T) {
	t.Parallel()
	i, _, o, l := launchAlerting(t, startStandIn(t), newClock(), script, "A", "B")
	l.next(t, "work")
	first := i.backUp(t, 1)
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), `WITH RECURSIVE n(n) AS (SELECT 2 UNION ALL SELECT n+1 FROM n WHERE n < 60)
		INSERT INTO runs (id, plan, name, folders, exclusions, storage_class, started_at, ended_at, result) SELECT n, 1 + n%2, 'x', '[]', '[]', 'GLACIER', 1893553400, 1893553500, iif(n%3, 'interrupted', 'failed') FROM n`)
	h, ids := i.history(t, "")
	if h.Total != 60 || len(ids) != 25 || ids[0] != 60 || ids[24] != 36 {
		t.Errorf("%d in all, page = %v", h.Total, ids)
	}
	if h, ids := i.history(t, "before=36"); h.Total != 60 || len(ids) != 25 || ids[0] != 35 {
		t.Errorf("next page = %v of %d", ids, h.Total)
	}
	if h, ids := i.history(t, "before=11"); len(ids) != 10 || !slices.Equal(ids[9:], []int64{1}) || h.Runs[9].Added != first.Added || h.Runs[9].Result != "succeeded" || h.Runs[9].EndedAt == nil {
		t.Errorf("last page = %+v", h)
	}
	if h, ids := i.history(t, "plan=2&result=failed"); h.Total != 10 || len(ids) != 10 || ids[0] != 57 || h.Runs[0].Plan != 2 || h.Runs[0].Result != "failed" {
		t.Errorf("B's failures = %v of %d", ids, h.Total)
	}
	if h, ids := i.history(t, "result=cancelled"); h.Total != 0 || ids != nil {
		t.Errorf("cancelled = %v", ids)
	}
}

func TestHistoryIsKeptForAYearAndLogsFor30Days(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	c := newClock()
	i, _, o, l := launchAlerting(t, startStandIn(t), c, script, "A", "B", "C")
	at := func(before time.Duration) int64 { return c.Now().Add(-before).Unix() }
	insert := `INSERT INTO runs (id, plan, name, folders, exclusions, storage_class, started_at, ended_at, result, snapshot, alert_due) VALUES (%d, %d, 'x', '[]', '[]', '%s', %d, %d, '%s', %s, 0);`
	query := ""
	add := func(id, plan int, class string, age time.Duration, result, snapshot string) {
		query += fmt.Sprintf(insert, id, plan, class, at(age), at(age), result, snapshot)
	}
	add(1, 1, "GLACIER", 400*day, "succeeded", "'a'")                                        // goes: there is a newer snapshot
	add(2, 1, "DEEP_ARCHIVE", 390*day, "succeeded", "'b'")                                   // stays: only this says that there is a repository in this class
	add(3, 1, "GLACIER", 380*day, "failed", "NULL")                                          // goes
	add(4, 2, "GLACIER", 379*day, "failed", "NULL")                                          // stays: B's latest
	add(5, 1, "GLACIER", 364*day, "failed", "NULL")                                          // stays: younger than a year
	add(6, 1, "GLACIER", 31*day, "interrupted", "NULL")                                      // its log goes
	add(7, 1, "GLACIER", 29*day, "succeeded", "'c'")                                         // its log stays
	query += fmt.Sprintf(insert, 8, 1, "GLACIER", at(40*day), at(5*day), "succeeded", "'d'") // its log stays: it took weeks, and ended only now
	query += fmt.Sprintf(`INSERT INTO unread_files VALUES (1, 0, '/x', ''), (5, 0, '/y', '');
		INSERT INTO stopped_containers (run, position, container, name, stopped_at) VALUES (1, 0, 'x', 'x', 0), (5, 0, 'y', 'y', 0);
		INSERT INTO alert_deliveries VALUES ('email', 3, %d, NULL), ('webhook', 1, %d, 'it answered 500');`, at(380*day), at(400*day))
	db := filepath.Join(o.ConfigDir, "rusticle.db")
	edit(t, db, query)
	logs := filepath.Join(o.ConfigDir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 8; n++ {
		if err := os.WriteFile(filepath.Join(logs, fmt.Sprintf("%d.log", n)), []byte("2030-01-01T00:00:00Z x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l.next(t, "work")
	id := i.backUp(t, 3).ID
	var ids []int64
	waitFor(t, "the old runs to go", func() bool { _, ids = i.history(t, ""); return len(ids) < 9 })
	if want := []int64{id, 8, 7, 6, 5, 4, 2}; !slices.Equal(ids, want) {
		t.Errorf("runs = %v, want %v", ids, want)
	}
	waitFor(t, "the old logs to go", func() bool { left, _ := os.ReadDir(logs); return len(left) == 3 })
	for run, want := range map[int64]int{6: 404, 7: 200, 8: 200, id: 200} {
		if status, _ := i.fullLog(t, run); status != want {
			t.Errorf("log of run %d = %d, want %d", run, status, want)
		}
	}
	// What hung on the runs that are gone went with them, but not when the channel last worked.
	conn := openDB(t, db)
	defer conn.Close()
	var details, deliveries int
	if err := conn.QueryRow("SELECT (SELECT count(*) FROM unread_files) + (SELECT count(*) FROM stopped_containers), (SELECT count(*) FROM alert_deliveries)").Scan(&details, &deliveries); err != nil || details != 2 || deliveries != 1 {
		t.Errorf("%d unread files and stopped containers and %d deliveries, %v", details, deliveries, err)
	}
	if a := i.alerts(t); a.Email.AcceptedAt == nil || *a.Email.AcceptedAt != at(380*day) {
		t.Errorf("email = %+v", a.Email)
	}
}
