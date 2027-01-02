package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// This file is the only one that knows rustic's command line and output. The tests run against
// the pinned version, so an upgrade that changes either is noticed.

// ownMarker is a file in the config folder. rustic skips every folder that has it, so the config
// folder is left out of backups under whatever path it appears inside the sources.
const ownMarker = ".rusticle-config-folder"

// snapshotHost is on every snapshot, because the container's own name changes.
const snapshotHost = "rusticle"

// packLimit keeps packs small enough for an upload limit's burst. See "Data model" in the spec.
const packLimit = "32MiB"

// maxUnread limits the files that are listed for one run.
// shortcut: later ones are only counted, raise it if people need longer lists.
const maxUnread = 1000

const maxOutput = 4 << 10

type rustic struct {
	program     string
	configDir   string
	awsEndpoint string
	pid         *atomic.Int64 // of the program that runs, or 0
	uploads     *uploads
	progress    *progress
}

// uploads counts since the start of the service, except for bytes, which are those of the current backup.
type uploads struct{ arrived, failed, bytes atomic.Int64 }

func (r rustic) transferred() (string, error) { return transferred(r.pid.Load()) }

// uploadLog makes rustic's log name each upload, and go to the first file that it is given besides the usual three.
var uploadLog = []string{"--log-file", "/dev/fd/3", "--log-level-logfile", "debug", "--log-level-dependencies", "debug"}

// These follow the wording of rustic 0.12.0. TestUploadsAreCountedFromRusticsLog notices when an upgrade changes it.
var (
	uploadArrived = regexp.MustCompile(`^\S+ \[DEBUG\] - service=s3 name=(\S+) path=(\S+)(?: written=(\d+))?: write close succeeded$`)
	uploadFailed  = regexp.MustCompile(`^\S+ \[(?:WARN|ERROR)\] - .*(?:retrying Write \(attempt|: write close failed)`)
)

// follow counts the uploads in rustic's log and keeps nothing of it, because it names every file and can be large.
// Bytes count if they hold backed-up data and go to the cold bucket, because the hot one only gets copies.
func (u *uploads) follow(log io.Reader, cold string) {
	lines := bufio.NewReaderSize(log, 64<<10)
	for {
		line, err := lines.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull {
			return
		}
		line = bytes.TrimSuffix(line, []byte("\n"))
		if m := uploadArrived.FindSubmatch(line); m != nil {
			u.arrived.Add(1)
			if written, err := strconv.ParseInt(string(m[3]), 10, 64); err == nil && string(m[1]) == cold && bytes.HasPrefix(m[2], []byte("data/")) {
				u.bytes.Add(written)
			}
		} else if uploadFailed.Match(line) {
			u.failed.Add(1)
		}
	}
}

// The steps of a backup.
const (
	starting = iota
	scanning // the total is not known yet
	uploading
	writingSnapshot
)

// steadyFor is how long rustic has to go at about the same speed before its estimate counts. It assumes the average
// speed so far, which is far too high after files that didn't change.
const steadyFor = 5 * time.Minute

// progress is what rustic says about the current backup.
type progress struct {
	clock          func() time.Time
	mu             sync.Mutex
	now            progressNow
	at             time.Time         // when rustic said it
	earlier, later mark              // steadyFor apart, or more
	log            *os.File          // nil if it can't be written
	logged         int               // bytes
	secrets        *strings.Replacer // hides them in the log
}

type mark struct{ elapsed, done int64 }

type progressNow struct {
	Step      int    `json:"step"`
	Done      int64  `json:"done"`      // bytes that were read or didn't have to be
	Total     *int64 `json:"total"`     // null until the scan has ended
	Uploaded  int64  `json:"uploaded"`  // bytes
	Remaining *int64 `json:"remaining"` // seconds, null unless the estimate is reliable
	Lines     int    `json:"lines"`     // in the log
}

// message is a line of JSON from rustic.
type message struct {
	Type string `json:"message_type"`

	Elapsed   int64  `json:"seconds_elapsed"`
	Remaining *int64 `json:"seconds_remaining"`
	Total     *int64 `json:"total_bytes"`
	Done      int64  `json:"bytes_done"`

	Snapshot string `json:"snapshot_id"`
	Files    int64  `json:"total_files_processed"`
	Size     int64  `json:"total_bytes_processed"`
	New      int64  `json:"files_new"`
	Changed  int64  `json:"files_changed"`
	Added    int64  `json:"data_added_packed"`

	Item  string `json:"item"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// reset is for the start and the end of a backup.
func (p *progress) reset(log *os.File) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.log != nil {
		p.log.Close()
	}
	p.now, p.earlier, p.later, p.log, p.logged = progressNow{}, mark{}, mark{}, log, 0
}

func (p *progress) reach(step int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now.Step = max(p.now.Step, step)
}

// status takes in what rustic says every few seconds, unless nothing goes on.
func (p *progress) status(m message) {
	step := scanning
	if m.Total != nil {
		step = uploading
		if m.Done >= *m.Total {
			step = writingSnapshot
		}
	}
	p.reach(step)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now.Done, p.now.Total, p.now.Remaining, p.at = m.Done, m.Total, nil, p.clock()
	if m.Elapsed-p.later.elapsed >= int64(steadyFor.Seconds()) {
		p.earlier, p.later = p.later, mark{m.Elapsed, m.Done}
	}
	if p.earlier.elapsed == 0 {
		return
	}
	lately := float64(m.Done-p.earlier.done) / float64(m.Elapsed-p.earlier.elapsed)
	average := float64(m.Done) / float64(m.Elapsed)
	if lately > average/1.5 && lately < average*1.5 {
		p.now.Remaining = m.Remaining
	}
}

func (r rustic) progressNow() progressNow {
	r.progress.mu.Lock()
	defer r.progress.mu.Unlock()
	now := r.progress.now
	now.Uploaded = r.uploads.bytes.Load()
	if r.progress.clock().Sub(r.progress.at) > steadyFor {
		now.Remaining = nil // it is as old as the last progress
	}
	return now
}

// read takes in what rustic writes to its output, and returns the message about the snapshot that it made, if any.
func (p *progress) read(from io.Reader) (made message) {
	readLines(from, func(line []byte) {
		var m message
		if json.Unmarshal(line, &m) != nil {
			return
		}
		switch m.Type {
		case "status":
			p.status(m)
		case "summary":
			made = m
			p.reach(writingSnapshot)
		}
	})
	return made
}

// readLines goes through lines of any length, but gives only the start of an overlong one.
func readLines(from io.Reader, each func(line []byte)) {
	lines := bufio.NewReaderSize(from, 64<<10)
	for {
		line, cut, err := lines.ReadLine()
		if err != nil {
			return
		}
		each(line)
		for cut && err == nil {
			_, cut, err = lines.ReadLine()
		}
	}
}

// rusticRepository is one repository with the secrets that open it.
type rusticRepository struct {
	repository
	region   string
	key      backupKey
	password string
	limit    int64 // of uploads in Mbit/s, or 0 for none
}

type unreadFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"` // empty if rustic gave none
}

// backupResult is what a run records. Without a snapshot, the problem says why there is none.
type backupResult struct {
	snapshot                    string
	files, size, changed, added int64
	unread                      int // also counts files that are not listed
	unreadFiles                 []unreadFile
	output                      string // the end of it, unless a snapshot and the list say everything
	problem                     *attentionItem
	final                       bool // trying again can't help
	step                        int  // how far it got
	foundEmpty                  bool // a folder is empty that had files
	startedEarly                bool // containers had to start again before the snapshot was complete
}

const (
	storedSafe = "Your stored backups are not affected."
	exitUnread = 3 // the snapshot was written, but some files could not be read
)

// command runs with only the secrets it needs, in its environment, where other users can't see them.
func (r rustic) command(ctx context.Context, repo rusticRepository, args ...string) (*exec.Cmd, error) {
	endpoint := ""
	if r.awsEndpoint != "" {
		endpoint = fmt.Sprintf("endpoint = %q\n", r.awsEndpoint)
	}
	throttle := ""
	if repo.limit > 0 {
		// The second value is how much may go out at once. It has to be more than the largest pack.
		throttle = fmt.Sprintf("throttle = \"%dB,64MiB\"\n", repo.limit*1_000_000/8)
	}
	profile := filepath.Join(r.configDir, "rustic-"+repo.Class)
	text := fmt.Sprintf(`# Rusticle writes this file before each run. It holds no secrets.
[repository]
repository = "opendal:s3"
repo-hot = "opendal:s3"

[repository.options]
region = %q
root = "/"
%s
[repository.options-hot]
bucket = %q

[repository.options-cold]
bucket = %q
default_storage_class = %q
checksum_algorithm = "crc32c"
%s`, repo.region, endpoint, repo.Hot, repo.Cold, repo.Class, throttle)
	if err := os.WriteFile(profile+".toml", []byte(text), 0o600); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, r.program, append([]string{"-P", profile}, args...)...)
	cmd.Dir = r.configDir
	// Settings meant for other programs must not reach rustic.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "AWS_") || strings.HasPrefix(v, "RUSTIC_") || strings.HasPrefix(v, "OPENDAL_")
	})
	cmd.Env = append(cmd.Env, "RUSTIC_PASSWORD="+repo.password,
		"AWS_ACCESS_KEY_ID="+repo.key.ID, "AWS_SECRET_ACCESS_KEY="+repo.key.Secret)
	// rustic stops cleanly on SIGTERM. Docker allows 10 seconds for everything.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	return cmd, nil
}

// backup makes one snapshot of the folders. create is for a storage class that has no snapshot
// yet: after that, a repository that is gone must fail instead of being replaced by an empty one.
// uploading may end before ctx, when the user cancels the backup. A snapshot that rustic made by then still counts.
// copied is called as soon as rustic no longer reads the folders.
func (r rustic) backup(ctx, uploading context.Context, repo rusticRepository, label string, p runSettings, create bool, copied func()) (backupResult, error) {
	args := []string{
		"backup", "--json-progress", "--progress-interval", updateInterval.String(), "--cache-dir", filepath.Join(r.configDir, "cache"), "--label", label, "--host", snapshotHost,
		"--group-by", "label", // otherwise new folders would start a new history
		"--exclude-if-present", ownMarker,
	}
	args = append(args, uploadLog...)
	if create {
		args = append(args, "--init", "--set-datapack-size-limit", packLimit)
	}
	for _, pattern := range p.Exclusions {
		args = append(args, "--glob", "!"+pattern)
	}
	cmd, err := r.command(uploading, repo, append(append(args, "--"), p.Folders...)...)
	if err != nil {
		return backupResult{}, err
	}
	log, toLog, err := os.Pipe()
	if err != nil {
		return backupResult{}, err
	}
	cmd.ExtraFiles = []*os.File{toLog}
	r.uploads.bytes.Store(0)
	secrets := strings.NewReplacer(repo.password, "[hidden]", repo.key.Secret, "[hidden]")
	r.progress.mu.Lock()
	r.progress.secrets = secrets
	r.progress.mu.Unlock()
	counted := make(chan struct{})
	go func() { r.uploads.follow(log, repo.Cold); log.Close(); close(counted) }()
	var made message
	var said output
	var read sync.WaitGroup
	fromStdout, stdout := io.Pipe()
	fromStderr, stderr := io.Pipe()
	cmd.Stdout, cmd.Stderr = stdout, stderr
	read.Go(func() { made = r.progress.read(fromStdout) })
	read.Go(func() { said.read(fromStderr, r.progress) })
	err = runLowPriority(cmd, r.pid)
	copied()
	toLog.Close()
	stdout.Close()
	stderr.Close()
	read.Wait()
	select {
	case <-counted:
	case <-time.After(time.Second): // something that rustic started may still have the log open
	}

	now := r.progressNow()
	result := backupResult{step: now.Step, added: now.Uploaded, unread: said.unread, unreadFiles: said.files, output: secrets.Replace(said.tail())}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return result, ctx.Err()
	case uploading.Err() != nil && made.Snapshot == "":
		return result, uploading.Err()
	case uploading.Err() != nil:
	case err == nil || errors.As(err, &exit) && exit.ExitCode() == exitUnread:
		if exit != nil {
			result.unread = max(result.unread, 1)
		}
	case exit == nil:
		return result, err
	case exit.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL:
		result.problem = &attentionItem{"The backup probably ran out of memory",
			"The system stopped rustic, which makes the backups, and that usually means too little memory. " + storedSafe + " Raise the container's memory limit, then run the plan again."}
		return result, nil
	default:
		result.final = rejected.MatchString(lastError(result.output))
		result.problem = &attentionItem{"The backup failed",
			"rustic, which makes the backups, ended with an error. " + storedSafe + " Its last messages are with the run. Correct what they name, then run the plan again."}
		return result, nil
	}

	// An exit code of 0 proves nothing: rustic also ends with it when it is stopped partway.
	found := false
	if made.Snapshot != "" {
		if found, err = r.has(ctx, repo, label, made.Snapshot); err != nil {
			return result, err
		}
	}
	if !found {
		result.problem = &attentionItem{"No new snapshot was found",
			"rustic, which makes the backups, ended without an error, but Rusticle could not find its new snapshot in the repository, so this doesn't count as a backup. " + storedSafe + " Run the plan again."}
		return result, nil
	}
	result.snapshot = made.Snapshot
	result.files, result.size, result.changed, result.added = made.Files, made.Size, made.New+made.Changed, made.Added
	if n := result.unread; n == 0 {
		result.output = ""
	} else {
		where := "rustic's last messages are with the run, because Rusticle found no names in them."
		if len(result.unreadFiles) > 0 {
			where, result.output = "The names are in the run's list.", ""
		}
		what := fmt.Sprintf("%d files or folders could not be read and are", n)
		if n == 1 {
			what = "1 file or folder could not be read and is"
		}
		result.problem = &attentionItem{what + " not in this snapshot", "Everything else was backed up. " + where + " Correct the permissions, then run the plan again."}
	}
	return result, nil
}

// has looks for a snapshot in the repository. Listing by label finds only what is in the cold bucket
// and then reads it from the hot one. Asking for the ID, or using the cache, would miss a lost copy.
func (r rustic) has(ctx context.Context, repo rusticRepository, label, id string) (bool, error) {
	cmd, err := r.command(ctx, repo, "snapshots", "--json", "--no-progress", "--no-cache", "--filter-label", label)
	if err != nil {
		return false, err
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := runLowPriority(cmd, r.pid); err != nil {
		return false, ctx.Err() // it could not be confirmed, which is all that counts
	}
	var groups []struct{ Snapshots []struct{ ID string } }
	if json.Unmarshal(stdout.Bytes(), &groups) != nil {
		return false, nil
	}
	for _, g := range groups {
		for _, s := range g.Snapshots {
			if s.ID == id {
				return true, nil
			}
		}
	}
	return false, nil
}

var notInSnapshot = regexp.MustCompile("Node `.*` not found in tree")

// hadFiles says whether a snapshot has files in a folder, at any depth. It stops at the first one.
func (r rustic) hadFiles(ctx context.Context, repo rusticRepository, snapshot, folder string) (had bool, err error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	cmd, err := r.command(ctx, repo, "ls", "--long", "--recursive", "--cache-dir", filepath.Join(r.configDir, "cache"), "--", snapshot+":"+folder)
	if err != nil {
		return false, err
	}
	var read sync.WaitGroup
	var stderr bytes.Buffer
	fromStdout, stdout := io.Pipe()
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	read.Go(func() {
		readLines(fromStdout, func(line []byte) {
			if len(line) > 0 && line[0] != 'd' { // as in ls -l
				had = true
				stop()
			}
		})
	})
	err = runLowPriority(cmd, r.pid)
	stdout.Close()
	read.Wait()
	if had || err != nil && notInSnapshot.Match(stderr.Bytes()) {
		return had, nil
	}
	if err != nil {
		err = fmt.Errorf("%w: %s", err, strings.NewReplacer(repo.password, "[hidden]", repo.key.Secret, "[hidden]").Replace(stderr.String()))
	}
	return false, err
}

// output is what rustic says while it works.
type output struct {
	unread int
	files  []unreadFile
	last   []string
}

var (
	colors  = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	osError = regexp.MustCompile(`([^:]+) \(os error \d+\)`)
)

// read takes in what rustic says while it works. Files that it could not read are JSON, and the rest is text.
func (o *output) read(from io.Reader, p *progress) {
	readLines(from, func(data []byte) {
		var m message
		if json.Unmarshal(data, &m) == nil {
			if m.Type == "error" {
				o.unread++
				f := unreadFile{Path: m.Item}
				if reason := osError.FindStringSubmatch(m.Error.Message); reason != nil {
					f.Reason = strings.TrimSpace(reason[1])
				}
				if len(o.files) < maxUnread {
					o.files = append(o.files, f)
				}
				p.repeat(strings.TrimSuffix("WARN Could not read "+f.Path+": "+f.Reason, ": "))
			}
			return
		}
		line := colors.ReplaceAllString(string(data), "")
		if strings.HasPrefix(line, "[INFO] starting to backup") {
			p.reach(scanning)
		}
		if line != "" {
			o.last = append(o.last, line)
			o.last = o.last[max(0, len(o.last)-40):]
			p.repeat(line)
		}
	})
}

// varies matches what differs each time that rustic reports the same error from S3: the answer's headers
// with its date and IDs, and the names and sizes of new files in the repository.
var varies = regexp.MustCompile(`headers: \{.*?\}|request_id: "[^"]*"|(\b[0-9a-f]{2}/)?\b[0-9a-f]{64}\b|- id: [0-9a-f]{8}\b|\bwritten: \d+`)

// rejected matches an answer from S3 that refuses the key, whether that is unknown or lacks a permission.
var rejected = regexp.MustCompile(`\bPermissionDenied \(persistent\) at .*\bstatus: 403\b`)

// lastError is what rustic said from the last error with a cause on. After a failed upload, that is an
// [ERROR], and the "error:" at the end only says that there was one.
func lastError(output string) string {
	start := strings.LastIndex(output, "\n[ERROR]")
	if start < 0 {
		start = max(0, strings.LastIndex(output, "\nerror:"))
	}
	return output[start:]
}

// sameError compares the output of two runs. Anything unknown counts as different.
func sameError(a, b string) bool {
	return varies.ReplaceAllString(lastError(a), "") == varies.ReplaceAllString(lastError(b), "")
}

// tail is short enough to store with the run.
func (o *output) tail() string {
	text := strings.Join(o.last, "\n")
	return strings.ToValidUTF8(text[max(0, len(text)-maxOutput):], "")
}

// patternProblem also refuses patterns that rustic accepts but that don't do what they seem to.
func patternProblem(pattern, sourceDir string) string {
	if strings.HasPrefix(pattern, "!") {
		return "Leave out the !. Every pattern here excludes files."
	}
	if strings.Contains(strings.TrimSuffix(pattern, "/"), "/") && !strings.HasPrefix(pattern, "**/") && !strings.HasPrefix(pattern, sourceDir+"/") {
		return fmt.Sprintf("It would match nothing. Write **/%s to match it in every folder, or a full path that starts with %s/.", strings.TrimPrefix(pattern, "/"), sourceDir)
	}
	return globProblem(pattern)
}

// globProblem finds the mistakes that make rustic refuse a pattern, and says how to correct them.
func globProblem(pattern string) string {
	chars := []rune(pattern)
	depth := 0
	for n := 0; n < len(chars); n++ {
		switch chars[n] {
		case '\\':
			if n++; n == len(chars) {
				return `A \ needs a character after it. Write \\ for a real backslash.`
			}
		case '{':
			depth++
		case '}':
			if depth--; depth < 0 {
				return `A } needs a { before it. Write \} for a real brace.`
			}
		case '[':
			start := n + 1
			if start < len(chars) && (chars[start] == '!' || chars[start] == '^') {
				start++
			}
			if start >= len(chars) {
				return "A [ needs a closing ]."
			}
			length := slices.Index(chars[start+1:], ']') // a ] in first place stands for itself
			if length < 0 {
				return "A [ needs a closing ]."
			}
			if badRange(chars[start : start+1+length]) {
				return "A range such as [a-z] has to go upwards."
			}
			n = start + 1 + length
		}
	}
	if depth > 0 {
		return "A { needs a closing }."
	}
	return ""
}

func badRange(class []rune) bool {
	from := class[0]
	for n := 1; n < len(class); n++ {
		if class[n] != '-' || n == len(class)-1 {
			from = class[n]
			continue
		}
		if n++; class[n] < from {
			return true
		}
	}
	return false
}
