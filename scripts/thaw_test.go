package scripts_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeAWS stands in for the AWS CLI. Each file in $STATE/objects is a pack,
// holding its storage class, whether it is thawing and when it expires, as a
// listing shows them. A thaw is still going on in the first listing after its
// request and finished in the second.
const fakeAWS = `#!/bin/sh
cd "$STATE"
command=$2
while [ $# -gt 0 ]; do
	case $1 in --key) key=$2 ;; --restore-request) request=$2 ;; esac
	shift
done
case $command in
list-objects-v2)
	printf 'data/00/\tGLACIER\tNone\tNone\t0\n'
	for f in objects/*; do
		id=${f#objects/}
		printf 'data/%.2s/%s\t%s\t1000000000\n' "$id" "$id" "$(cat "$f")"
		if grep -q True "$f"; then printf 'GLACIER\tFalse\t2999-01-02T00:00:00+00:00' >"$f"; fi
	done
	;;
restore-object)
	id=${key##*/}
	mkdir "running/$id"
	echo "$(ls running | wc -l) $request $key" >>requests
	sleep 0.2
	rmdir "running/$id"
	if grep -q AlreadyInProgress errors; then printf 'GLACIER\tTrue\tNone' >"objects/$id"; fi
	if [ -s errors ] && mkdir "failed/$id" 2>/dev/null; then
		echo "An error occurred ($(cat errors)) when calling the RestoreObject operation: refused" >&2
		exit 254
	fi
	printf 'GLACIER\tTrue\tNone' >"objects/$id"
	;;
*) echo "unexpected: $command" >&2; exit 1 ;;
esac
`

const (
	flexible = "GLACIER\tNone\tNone"
	deep     = "DEEP_ARCHIVE\tNone\tNone"
	instant  = "GLACIER_IR\tNone\tNone"
	thawing  = "GLACIER\tTrue\tNone"
	readable = "GLACIER\tFalse\t2999-01-01T00:00:00+00:00"
	expired  = "GLACIER\tFalse\t2001-01-01T00:00:00+00:00"
)

func pack(i int) string { id := fmt.Sprintf("%064x", i); return "data/" + id[:2] + "/" + id }

// thaw runs thaw.sh on packs in the given states, and returns its output and
// the requests it sent as "<requests running> <parameters> <key>".
func thaw(t *testing.T, awsError, list string, objects []string, args ...string) (string, []string, error) {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"objects", "running", "failed"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, content string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("aws", fakeAWS, 0o755)
	write("errors", awsError, 0o644)
	for i, state := range objects {
		write("objects/"+filepath.Base(pack(i)), state, 0o644)
	}
	if list == "" {
		for i := range objects {
			list += pack(i) + "\n"
		}
	}
	write("packs.txt", list, 0o644)
	cmd := exec.Command("sh", append([]string{"./thaw.sh", "example-cold", filepath.Join(dir, "packs.txt")}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "STATE="+dir, "THAW_POLL_SECONDS=0")
	out, err := cmd.CombinedOutput()
	sent, _ := os.ReadFile(filepath.Join(dir, "requests"))
	return string(out), strings.Split(strings.TrimSpace(string(sent)), "\n"), err
}

func TestThawRequestsEveryPackAndReportsWhenAllAreReadable(t *testing.T) {
	out, sent, err := thaw(t, "", "", []string{flexible, flexible, flexible}, "--speed", "Standard", "--days", "3")
	if err != nil || !strings.Contains(out, "All 3 packs are readable until 2999-01-02") {
		t.Errorf("thaw = %v\n%s", err, out)
	}
	for i := range 3 {
		if !slices.ContainsFunc(sent, func(s string) bool {
			return strings.HasSuffix(s, " Days=3,GlacierJobParameters={Tier=Standard} "+pack(i))
		}) {
			t.Errorf("pack %d was not requested as chosen: %q", i, sent)
		}
	}
}

func TestThawLimitsRequestsAndSlowsDownWhenThrottled(t *testing.T) {
	out, sent, err := thaw(t, "SlowDown", "", slices.Repeat([]string{flexible}, 12))
	if err != nil || !strings.Contains(out, "All 12 packs are readable") {
		t.Fatalf("thaw = %v\n%s", err, out)
	}
	// The stand-in refuses each pack's first request, and logs how many are running.
	most := func(sent []string) (n int) {
		for _, s := range sent {
			var running int
			fmt.Sscan(s, &running)
			n = max(n, running)
		}
		return n
	}
	if len(sent) != 24 {
		t.Errorf("%d requests, want 24: each pack refused once, then accepted", len(sent))
	}
	if n := most(sent); n < 2 || n > 8 {
		t.Errorf("up to %d requests at once, want several but at most 8", n)
	}
	if n := most(sent[8:12]); n > 4 {
		t.Errorf("up to %d requests at once after AWS refused 8, want at most 4", n)
	}
}

func TestThawRunAgainRequestsOnlyPacksThatNeedIt(t *testing.T) {
	out, sent, err := thaw(t, "", "", []string{readable, thawing, flexible, expired})
	if err != nil || !strings.Contains(out, "All 4 packs are readable until 2999-01-01") {
		t.Errorf("thaw = %v, want the earliest expiry\n%s", err, out)
	}
	if got := strings.Join(sent, "\n"); len(sent) != 2 || !strings.Contains(got, pack(2)) || !strings.Contains(got, pack(3)) {
		t.Errorf("requests = %q, want only the archived and the expired pack", sent)
	}

	out, sent, err = thaw(t, "", "", []string{readable, readable})
	if err != nil || sent[0] != "" {
		t.Errorf("everything readable: thaw = %v, requests = %q\n%s", err, sent, out)
	}
}

func TestThawTreatsAThawAlreadyInProgressAsRequested(t *testing.T) {
	// The listing says archived, but another run's request arrives first.
	out, sent, err := thaw(t, "RestoreAlreadyInProgress", "", []string{flexible})
	if err != nil || len(sent) != 1 {
		t.Errorf("thaw = %v, %d requests, want success after 1\n%s", err, len(sent), out)
	}
}

func TestThawStopsWhenAWSRefusesARequest(t *testing.T) {
	out, _, err := thaw(t, "AccessDenied", "", []string{flexible, flexible})
	if err == nil || !strings.Contains(out, "(AccessDenied)") || strings.Contains(out, "are readable") {
		t.Errorf("thaw = %v, want a failure with AWS's reason\n%s", err, out)
	}
}

func TestThawNeedsNothingForInstantRetrieval(t *testing.T) {
	out, sent, err := thaw(t, "", "", []string{instant})
	if err != nil || sent[0] != "" || !strings.Contains(out, "need no thaw") {
		t.Errorf("thaw = %v, requests = %q\n%s", err, sent, out)
	}
}

func TestThawRefusesInvalidInputBeforeRequestingAnything(t *testing.T) {
	for name, c := range map[string]struct {
		object, list string
		args         []string
		want         string
	}{
		"Expedited on Deep Archive":   {deep, "", []string{"--speed", "Expedited"}, "Deep Archive"},
		"speed on Instant Retrieval":  {instant, "", []string{"--speed", "Bulk"}, "Instant Retrieval"},
		"window on Instant Retrieval": {instant, "", []string{"--days", "3"}, "Instant Retrieval"},
		"unknown speed":               {flexible, "", []string{"--speed", "Fast"}, "--speed"},
		"no window":                   {flexible, "", []string{"--days", "0"}, "--days"},
		"window not a number":         {flexible, "", []string{"--days", "2.5"}, "--days"},
		"missing value":               {flexible, "", []string{"--days"}, "usage"},
		"unknown option":              {flexible, "", []string{"--tier", "Bulk"}, "usage"},
		"pack not in the bucket":      {flexible, pack(0) + "\n" + pack(7) + "\n", nil, pack(7)},
		"not a pack":                  {flexible, "config\n", nil, "config"},
		"empty list":                  {flexible, "\n", nil, "no packs"},
	} {
		t.Run(name, func(t *testing.T) {
			out, sent, err := thaw(t, "", c.list, []string{c.object}, c.args...)
			if err == nil || !strings.Contains(out, c.want) || sent[0] != "" {
				t.Errorf("thaw = %v, requests = %q, want a refusal naming %q\n%s", err, sent, c.want, out)
			}
		})
	}
}
