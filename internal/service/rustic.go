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
	"strings"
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
}

// uploads counts since the start of the service.
type uploads struct{ arrived, failed atomic.Int64 }

func (r rustic) transferred() (string, error) { return transferred(r.pid.Load()) }

// uploadLog makes rustic's log name each upload, and go to the first file that it is given besides the usual three.
var uploadLog = []string{"--log-file", "/dev/fd/3", "--log-level-logfile", "debug", "--log-level-dependencies", "debug"}

// These follow the wording of rustic 0.12.0. TestUploadsAreCountedFromRusticsLog notices when an upgrade changes it.
var (
	uploadArrived = regexp.MustCompile(`^\S+ \[DEBUG\] - service=s3 .*: write close succeeded$`)
	uploadFailed  = regexp.MustCompile(`^\S+ \[(?:WARN|ERROR)\] - .*(?:retrying Write \(attempt|: write close failed)`)
)

// follow counts the uploads in rustic's log and keeps nothing of it, because it names every file and can be large.
func (u *uploads) follow(log io.Reader) {
	lines := bufio.NewReaderSize(log, 64<<10)
	for {
		line, err := lines.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull {
			return
		}
		switch line = bytes.TrimSuffix(line, []byte("\n")); {
		case uploadArrived.Match(line):
			u.arrived.Add(1)
		case uploadFailed.Match(line):
			u.failed.Add(1)
		}
	}
}

// rusticRepository is one repository with the secrets that open it.
type rusticRepository struct {
	repository
	region   string
	key      backupKey
	password string
}

type unreadFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"` // empty if rustic gave none
}

// backupResult is what a run records. Without a snapshot, the problem says why there is none.
type backupResult struct {
	snapshot              string
	files, changed, added int64
	unread                int // also counts files that are not listed
	unreadFiles           []unreadFile
	output                string // the end of it, unless a snapshot and the list say everything
	problem               *attentionItem
	final                 bool // trying again can't help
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
`, repo.region, endpoint, repo.Hot, repo.Cold, repo.Class)
	if err := os.WriteFile(profile+".toml", []byte(text), 0o600); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, r.program, append([]string{"-P", profile}, args...)...)
	cmd.Dir = r.configDir
	// Settings meant for other programs must not reach rustic.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "AWS_") || strings.HasPrefix(v, "RUSTIC_") || strings.HasPrefix(v, "OPENDAL_")
	})
	cmd.Env = append(cmd.Env, "RUSTIC_NO_PROGRESS=true", "RUSTIC_PASSWORD="+repo.password,
		"AWS_ACCESS_KEY_ID="+repo.key.ID, "AWS_SECRET_ACCESS_KEY="+repo.key.Secret)
	// rustic stops cleanly on SIGTERM. Docker allows 10 seconds for everything.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	return cmd, nil
}

// backup makes one snapshot of the folders. create is for a storage class that has no snapshot
// yet: after that, a repository that is gone must fail instead of being replaced by an empty one.
// uploading may end before ctx, when the user cancels the backup. A snapshot that rustic made by then still counts.
func (r rustic) backup(ctx, uploading context.Context, repo rusticRepository, label string, p runSettings, create bool) (backupResult, error) {
	args := []string{
		"backup", "--json", "--cache-dir", filepath.Join(r.configDir, "cache"), "--label", label, "--host", snapshotHost,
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
	go func() { r.uploads.follow(log); log.Close() }()
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	pipe, stderr := io.Pipe()
	cmd.Stderr = stderr
	var said output
	read := make(chan struct{})
	go func() { said.read(pipe); close(read) }()
	err = runLowPriority(cmd, r.pid)
	toLog.Close()
	stderr.Close()
	<-read

	// An exit code of 0 proves nothing: rustic also ends with it when it is stopped partway.
	var made struct {
		ID      string
		Summary struct {
			Files      int64 `json:"total_files_processed"`
			New        int64 `json:"files_new"`
			Changed    int64 `json:"files_changed"`
			Added      int64 `json:"data_added_packed"`
			ErrorCount int   `json:"error_count"`
		}
	}
	json.Unmarshal(stdout.Bytes(), &made)
	result := backupResult{unread: said.unread, unreadFiles: said.files, output: strings.NewReplacer(repo.password, "[hidden]", repo.key.Secret, "[hidden]").Replace(said.tail())}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return result, ctx.Err()
	case uploading.Err() != nil && made.ID == "":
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

	found := false
	if made.ID != "" {
		if found, err = r.has(ctx, repo, label, made.ID); err != nil {
			return result, err
		}
	}
	if !found {
		result.problem = &attentionItem{"No new snapshot was found",
			"rustic, which makes the backups, ended without an error, but Rusticle could not find its new snapshot in the repository, so this doesn't count as a backup. " + storedSafe + " Run the plan again."}
		return result, nil
	}
	result.snapshot = made.ID
	result.files, result.changed, result.added = made.Summary.Files, made.Summary.New+made.Summary.Changed, made.Summary.Added
	result.unread = max(result.unread, made.Summary.ErrorCount)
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
	cmd, err := r.command(ctx, repo, "snapshots", "--json", "--no-cache", "--filter-label", label)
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

// output is what rustic says while it works.
type output struct {
	unread int
	files  []unreadFile
	last   []string
}

var (
	colors     = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	unreadLine = regexp.MustCompile(`^\[WARN\] error: (?:scan|archival) (.+)$`)
	osError    = regexp.MustCompile(`([^:]+) \(os error \d+\)`)
)

func (o *output) read(from io.Reader) {
	lines := bufio.NewReaderSize(from, 64<<10)
	unread := false // whether the last message was about a file, which can go on for several lines
	for {
		// The rest of an overlong line is skipped.
		data, cut, err := lines.ReadLine()
		line := colors.ReplaceAllString(string(data), "")
		for cut && err == nil {
			_, cut, err = lines.ReadLine()
		}
		if err != nil {
			return
		}
		if m := unreadLine.FindStringSubmatch(line); m != nil {
			unread = true
			o.unread++
			if len(o.files) < maxUnread {
				path, _, _ := strings.Cut(m[1], ": Error: ")
				o.files = append(o.files, unreadFile{Path: path})
			}
		} else if strings.HasPrefix(line, "[") {
			unread = false
		}
		if unread {
			if m := osError.FindStringSubmatch(line); m != nil && o.unread <= maxUnread {
				o.files[o.unread-1].Reason = strings.TrimSpace(m[1])
			}
			continue
		}
		if line != "" {
			o.last = append(o.last, line)
			o.last = o.last[max(0, len(o.last)-40):]
		}
	}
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
