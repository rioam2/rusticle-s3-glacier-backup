package service

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	keepLogs   = 30 * 24 * time.Hour
	keepRuns   = 365 * 24 * time.Hour
	historyLen = 25  // runs on a page
	logLen     = 200 // lines that the page of a run shows
	// shortcut: rustic can fill this only if something goes wrong for tens of thousands of files, and the rest is
	// then left out. Rotate the file if that ever hides what matters.
	maxLog = 10 << 20
)

// logPath is where a run's log is: lines with a time and a text, which begins with WARN or ERROR for problems.
func (s *Service) logPath(run int64) string {
	return filepath.Join(s.rustic.configDir, "logs", fmt.Sprintf("%d.log", run))
}

func (s *Service) createLog(run int64) *os.File {
	path := s.logPath(run)
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	var file *os.File
	if err == nil {
		file, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	}
	if err != nil {
		s.log.Printf("run %d goes on without a log of its own: %v", run, err)
		return nil
	}
	return file
}

// say adds a line to the log of the current backup, also if that is full.
func (p *progress) say(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.write(fmt.Sprintf(format, args...))
}

// write adds a line. If that fails, the backup matters more. p.mu must be locked.
func (p *progress) write(line string) {
	if p.log == nil {
		return
	}
	if p.secrets != nil {
		line = p.secrets.Replace(line)
	}
	n, err := fmt.Fprintf(p.log, "%s %s\n", p.clock().UTC().Format(time.RFC3339), strings.ReplaceAll(line, "\n", `\n`))
	p.logged += n
	if err == nil {
		p.now.Lines++
	}
}

// repeat adds what rustic said, until the log is full.
func (p *progress) repeat(line string) {
	for prefix, level := range map[string]string{"[INFO] ": "", "[WARN] ": "WARN ", "[ERROR] ": "ERROR ", "error: ": "ERROR "} {
		if rest, found := strings.CutPrefix(line, prefix); found {
			line = level + rest
			break
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.logged < maxLog {
		if p.write(line); p.logged >= maxLog {
			p.write("WARN The log is full, so it leaves out what else rustic says")
		}
	}
}

type logLine struct {
	Time  *int64 `json:"time"`  // Unix seconds, or null if it was cut off
	Level string `json:"level"` // WARN, ERROR or empty
	Text  string `json:"text"`
}

// runLog answers with the end of a run's log.
func (s *Service) runLog(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	file, err := os.Open(s.logPath(id))
	if err != nil {
		s.noLog(w, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		s.fail(w, err)
		return
	}
	const end = 256 << 10
	from := max(0, info.Size()-end)
	data, err := io.ReadAll(io.NewSectionReader(file, from, end))
	if err != nil {
		s.fail(w, err)
		return
	}
	if from > 0 { // probably in the middle of a line
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	more := from > 0 || len(lines) > logLen
	answer := []logLine{}
	for _, text := range lines[max(0, len(lines)-logLen):] {
		var line logLine
		if stamp, rest, found := strings.Cut(text, " "); found {
			if at, err := time.Parse(time.RFC3339, stamp); err == nil {
				line.Time, text = new(at.Unix()), rest
			}
		}
		if level, rest, found := strings.Cut(text, " "); found && (level == "WARN" || level == "ERROR") {
			line.Level, text = level, rest
		}
		line.Text = text
		answer = append(answer, line)
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": answer, "more": more})
}

// fullLog downloads a run's log.
func (s *Service) fullLog(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	file, err := os.Open(s.logPath(id))
	if err != nil {
		s.noLog(w, err)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="rusticle-run-%d.txt"`, id))
	w.Header().Set("Cache-Control", "no-store")
	io.Copy(w, file)
}

func (s *Service) noLog(w http.ResponseWriter, err error) {
	if !errors.Is(err, fs.ErrNotExist) {
		s.log.Print(err)
	}
	refuse(w, http.StatusNotFound, "there is no log of this run. Logs are kept for 30 days")
}

// history answers with a page of runs, newest first, and how many there are with the same filters.
func (s *Service) history(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	plan, _ := strconv.ParseInt(q.Get("plan"), 10, 64)
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	const filter = "(?1 = 0 OR plan = ?1) AND (?2 = '' OR result = ?2)"
	var total int
	if err := s.db.QueryRow("SELECT count(*) FROM runs WHERE "+filter, plan, q.Get("result")).Scan(&total); err != nil {
		s.fail(w, err)
		return
	}
	runs, err := s.db.runs(filter+" AND (?3 = 0 OR id < ?3) ORDER BY id DESC LIMIT ?4", plan, q.Get("result"), before, historyLen)
	if err != nil {
		s.fail(w, err)
		return
	}
	for n := range runs {
		s.addStall(&runs[n])
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "total": total})
}

// forgetOldRuns runs after each backup, so that it wakes no sleeping disk.
func (s *Service) forgetOldRuns() {
	now := s.now()
	err := s.db.forgetRuns(now.Add(-keepRuns).Unix())
	kept := map[string]bool{}
	if err == nil {
		kept, err = s.db.recentRuns(now.Add(-keepLogs).Unix())
	}
	if err != nil {
		s.log.Printf("old runs could not be removed: %v", err)
		return
	}
	logs, _ := os.ReadDir(filepath.Dir(s.logPath(0)))
	for _, file := range logs {
		if run, isLog := strings.CutSuffix(file.Name(), ".log"); isLog && !kept[run] {
			if err := os.Remove(filepath.Join(filepath.Dir(s.logPath(0)), file.Name())); err != nil {
				s.log.Printf("an old log could not be removed: %v", err)
			}
		}
	}
}

// recentRuns names the runs that ended after a time, or have not ended. For an interrupted one, only its start is known.
func (s *store) recentRuns(after int64) (map[string]bool, error) {
	rows, err := s.Query("SELECT id FROM runs WHERE coalesce(ended_at, started_at) >= ? OR result = 'running'", after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		runs[id] = true
	}
	return runs, rows.Err()
}

// forgetRuns removes the runs that started before a time, unless something still depends on them: an alert or a
// retry that is due, a plan's schedule, last snapshot and last one that passed, or that a storage class already has a repository.
func (s *store) forgetRuns(before int64) error {
	tx, err := s.begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range []string{
		`DELETE FROM runs WHERE started_at < ? AND result <> 'running' AND alert_due = 0 AND retry_at IS NULL
			AND id NOT IN (SELECT max(id) FROM runs GROUP BY plan)
			AND id NOT IN (SELECT max(id) FROM runs WHERE snapshot IS NOT NULL GROUP BY plan, storage_class)
			AND id NOT IN (SELECT max(id) FROM runs WHERE ` + passed + ` GROUP BY plan)`,
		"DELETE FROM unread_files WHERE run NOT IN (SELECT id FROM runs)",
		"DELETE FROM stopped_containers WHERE run NOT IN (SELECT id FROM runs)",
		"DELETE FROM alert_deliveries WHERE run NOT IN (SELECT id FROM runs) AND problem IS NOT NULL",
		"UPDATE alert_deliveries SET run = NULL WHERE run NOT IN (SELECT id FROM runs)", // still says when the channel worked
	} {
		args := []any{before}
		if !strings.Contains(query, "?") {
			args = nil
		}
		if _, err := tx.Exec(query, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
