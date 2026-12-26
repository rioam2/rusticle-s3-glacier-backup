package scripts_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeS3 stands in for the AWS CLI. $STATE/<bucket> holds the bucket's versions
// and delete markers, newest first. A request about a key named in $STATE/refuse
// is refused. Every change is logged in $STATE/requests, and every batch of
// deletes in $STATE/batches too. Versions are STANDARD, unless their ID starts
// with "archived" (DEEP_ARCHIVE) or "ia" (STANDARD_IA).
const fakeS3 = `#!/bin/sh
cd "$STATE"
[ "$AWS_REGION" = eu-north-1 ] || { echo "wrong region" >&2; exit 1; }
command=$2 input={}
while [ $# -gt 0 ]; do
	case $1 in --bucket) bucket=$2 ;; --cli-input-json) input=$2 ;; esac
	shift
done
case $input in file://*) input=$(cat "${input#file://}") ;; esac
if [ "$command" = list-object-versions ]; then
	jq '[foreach .[] as $v ({}; .new = (.seen[$v.Key] | not) | .seen[$v.Key] = true;
			{StorageClass: ({archived: "DEEP_ARCHIVE", ia: "STANDARD_IA"}[$v.VersionId | sub("[0-9]+$"; "")] // "STANDARD")} + $v + {IsLatest: .new})]
		| if $in.VersionIdMarker then .[(map(.Key == $in.KeyMarker and .VersionId == $in.VersionIdMarker) | index(true)) + 1:] else . end
		| {Versions: map(select(.ETag)), DeleteMarkers: map(select(.ETag | not))}' --argjson in "$input" "${bucket:-$(printf %s "$input" | jq -r .Bucket)}"
	exit
fi
until mkdir lock 2>/dev/null; do sleep 0.01; done
trap 'rmdir lock' EXIT
if [ "$command" = delete-objects ]; then
	echo batch >>batches
	bucket=$(printf %s "$input" | jq -r .Bucket)
	# XML can't carry every control character.
	printf %s "$input" | jq -e '.Delete.Objects | length <= 1000 and all(.[]; .Key | explode | all(. >= 32))' >/dev/null ||
		{ echo "An error occurred (MalformedXML)" >&2; exit 254; }
	printf %s "$input" | jq -r --rawfile refuse refuse '{Bucket} + (.Delete.Objects[] | select(.Key != $refuse)) | "delete-object \(tojson)"' >>requests
	jq --argjson in "$input" --rawfile refuse refuse '
		(reduce ($in.Delete.Objects[] | select(.Key != $refuse)) as $o ({}; .[$o | [.Key, .VersionId] | tojson] = true)) as $gone
		| map(select($gone[[.Key, .VersionId] | tojson] | not))' "$bucket" >changed || exit 254
	mv changed "$bucket"
	# Like the AWS CLI, which succeeds even if S3 refused some of the names.
	printf %s "$input" | jq --rawfile refuse refuse '[.Delete.Objects[] | select(.Key == $refuse) | {Key, Code: "AccessDenied"}] | select(. != []) | {Errors: .}'
	exit
fi
if printf %s "$input" | jq -e --rawfile refuse refuse '.Key == $refuse' >/dev/null; then
	echo "An error occurred (AccessDenied)" >&2
	exit 254
fi
printf '%s %s\n' "$command" "$(printf %s "$input" | jq -c .)" >>requests
bucket=$(printf %s "$input" | jq -r .Bucket)
jq --argjson in "$input" --arg command "$command" --arg id "new$(wc -l <requests | tr -d ' ')" '
	{Key: $in.Key, VersionId: $id, LastModified: "2030-01-01T00:00:00+00:00"} as $new
	| if $command == "copy-object" then
		# Like the AWS CLI, which ends the name at the first ?versionId= in a string.
		($in.CopySource | if type == "string" then capture("^[^/]+/(?<Key>[^\u0000]*?)[?]versionId=(?<VersionId>.*)$") else . end) as $source
		| (map(select(.Key == $source.Key and .VersionId == $source.VersionId))[0] // error("no such version")) as $from
		| [$new + {ETag: $from.ETag, Size: $from.Size, StorageClass: ($in.StorageClass // "STANDARD")}] + .
	elif $in.VersionId then map(select(.Key != $in.Key or .VersionId != $in.VersionId))
	else [$new] + . end' "$bucket" >changed || exit 254
mv changed "$bucket"
`

const rollbackSettings = `{"version":1,"region":"eu-north-1","repositories":[{"class":"GLACIER","hot":"hot","cold":"cold"}],"settings_bucket":"settings"}`

// The chosen time of every rollback here, and times around it.
const (
	chosen = "2026-12-20T10:00:00Z"
	before = "2026-12-20T09:00:00+00:00"
	equal  = "2026-12-20T10:00:00+00:00"
	after  = "2026-12-20T10:00:01+00:00"
	later  = "2026-12-20T11:00:00+00:00"
)

type version struct {
	Key, VersionId, LastModified string
	ETag                         string `json:",omitempty"` // a delete marker has none
	Size                         int
}

type storage struct {
	t   *testing.T
	dir string
}

// newStorage makes buckets with these versions, newest first.
func newStorage(t *testing.T, buckets map[string][]version) storage {
	t.Helper()
	s := storage{t, t.TempDir()}
	s.write("aws", fakeS3, 0o755)
	s.write("refuse", "", 0o644)
	s.write("requests", "", 0o644)
	s.write("batches", "", 0o644)
	s.write("settings.json", rollbackSettings, 0o644)
	for _, b := range []string{"hot", "cold", "settings"} {
		s.set(b, buckets[b])
	}
	return s
}

func (s storage) write(name, content string, mode os.FileMode) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(content), mode); err != nil {
		s.t.Fatal(err)
	}
}

func (s storage) set(bucket string, versions []version) {
	s.t.Helper()
	if versions == nil {
		versions = []version{}
	}
	b, _ := json.Marshal(versions)
	s.write(bucket, string(b), 0o644)
}

// ids returns the IDs of a bucket's versions and delete markers, newest first.
func (s storage) ids(bucket string) string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, bucket))
	var versions []version
	if err == nil {
		err = json.Unmarshal(b, &versions)
	}
	if err != nil {
		s.t.Fatal(err)
	}
	var ids []string
	for _, v := range versions {
		ids = append(ids, v.VersionId)
	}
	return strings.Join(ids, " ")
}

func (s storage) requests() []string {
	b, _ := os.ReadFile(filepath.Join(s.dir, "requests"))
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

func (s storage) run(args ...string) (string, error) {
	cmd := exec.Command("sh", append([]string{"./rollback.sh"}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+s.dir+":"+os.Getenv("PATH"), "STATE="+s.dir, "TZ=Asia/Tokyo")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (s storage) file() string { return filepath.Join(s.dir, "preview") }

// preview returns the previewed changes as "<change> <bucket> <key> <version>".
func (s storage) preview() []string {
	s.t.Helper()
	os.Remove(s.file())
	out, err := s.run("preview", filepath.Join(s.dir, "settings.json"), chosen, s.file())
	if err != nil {
		s.t.Fatalf("preview = %v\n%s", err, out)
	}
	if sent := s.requests(); len(sent) != 0 {
		s.t.Fatalf("the preview changed the storage: %q", sent)
	}
	if strings.Contains(out, "\u009b") {
		s.t.Error("a name reached the terminal unescaped")
	}
	b, _ := os.ReadFile(s.file())
	var changes []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var c struct{ Change, Bucket, Key, Version string }
		if json.Unmarshal([]byte(line), &c); c.Change == "" {
			continue
		}
		if !strings.Contains(out, line) {
			s.t.Errorf("the preview didn't show %s", line)
		}
		changes = append(changes, strings.Join([]string{c.Change, c.Bucket, c.Key, c.Version}, " "))
	}
	slices.Sort(changes)
	return changes
}

func (s storage) apply() string {
	s.t.Helper()
	out, err := s.run("apply", s.file())
	if err != nil {
		s.t.Fatalf("apply = %v\n%s", err, out)
	}
	return out
}

func TestRollbackReturnsEachFileToTheChosenTime(t *testing.T) {
	v := func(id, at, content string) version { return version{"k", id, at, content, 1} }
	marker := func(id, at string) version { return version{"k", id, at, "", 0} }
	for name, c := range map[string]struct {
		versions          []version // newest first
		hotPlan, coldPlan string    // comma-separated "<change> <version>"
		hot, cold         string    // the versions left, newest first
	}{
		"unchanged":                                     {[]version{v("v1", before, "a")}, "", "", "v1", "v1"},
		"deleted":                                       {[]version{marker("m1", later), v("v1", before, "a")}, "remove delete marker m1", "remove delete marker m1", "v1", "v1"},
		"deleted twice":                                 {[]version{marker("m2", later), marker("m1", after), v("v1", before, "a")}, "remove delete marker m1,remove delete marker m2", "remove delete marker m1,remove delete marker m2", "v1", "v1"},
		"overwritten":                                   {[]version{v("v2", later, "b"), v("v1", before, "a")}, "copy back v1", "DELETE FOREVER v2", "new v2 v1", "v1"},
		"overwritten twice, deleted":                    {[]version{marker("m1", later), v("v3", later, "c"), v("v2", after, "b"), v("v1", before, "a")}, "copy back v1,remove delete marker m1", "DELETE FOREVER v2,DELETE FOREVER v3,remove delete marker m1", "new v3 v2 v1", "v1"},
		"deleted, then written anew":                    {[]version{v("v2", later, "b"), marker("m1", after), v("v1", before, "a")}, "copy back v1,remove delete marker m1", "DELETE FOREVER v2,remove delete marker m1", "new v2 v1", "v1"},
		"overwritten before and after":                  {[]version{v("v3", later, "c"), v("v2", before, "b"), v("v1", before, "a")}, "copy back v2", "DELETE FOREVER v3", "new v3 v2 v1", "v2 v1"},
		"identical upload":                              {[]version{v("v2", later, "a"), v("v1", before, "a")}, "", "", "v2 v1", "v2 v1"},
		"identical upload, deleted":                     {[]version{marker("m1", later), v("v2", after, "a"), v("v1", before, "a")}, "remove delete marker m1", "remove delete marker m1", "v2 v1", "v2 v1"},
		"same content, other size":                      {[]version{{"k", "v2", later, "a", 2}, v("v1", before, "a")}, "copy back v1", "DELETE FOREVER v2", "new v2 v1", "v1"},
		"created later":                                 {[]version{v("v1", after, "a")}, "hide v1", "hide v1", "new v1", "new v1"},
		"created later, overwritten":                    {[]version{v("v2", later, "b"), v("v1", after, "a")}, "hide v2", "hide v2", "new v2 v1", "new v2 v1"},
		"created later, deleted":                        {[]version{marker("m1", later), v("v1", after, "a")}, "", "", "m1 v1", "m1 v1"},
		"deleted before":                                {[]version{marker("m1", before), v("v1", before[:11]+"08:00:00+00:00", "a")}, "", "", "m1 v1", "m1 v1"},
		"deleted before, written anew":                  {[]version{v("v2", later, "b"), marker("m1", before), v("v1", before[:11]+"08:00:00+00:00", "a")}, "hide v2", "hide v2", "new v2 m1 v1", "new v2 m1 v1"},
		"written at the chosen time":                    {[]version{v("v2", equal, "b"), v("v1", before, "a")}, "", "", "v2 v1", "v2 v1"},
		"overwritten a second later":                    {[]version{v("v3", after, "c"), v("v2", equal, "b"), v("v1", before, "a")}, "copy back v2", "DELETE FOREVER v3", "new v3 v2 v1", "v2 v1"},
		"deleted at the chosen time":                    {[]version{v("v2", after, "b"), marker("m1", equal), v("v1", before, "a")}, "hide v2", "hide v2", "new v2 m1 v1", "new v2 m1 v1"},
		"two versions in one second":                    {[]version{v("v3", later, "c"), v("v2", equal, "b"), v("v1", equal, "a")}, "copy back v2", "DELETE FOREVER v3", "new v3 v2 v1", "v2 v1"},
		"deleted as soon as written":                    {[]version{v("v2", later, "b"), marker("m1", before), v("v1", before, "a")}, "hide v2", "hide v2", "new v2 m1 v1", "new v2 m1 v1"},
		"written as soon as deleted":                    {[]version{v("v2", later, "b"), v("v1", before, "a"), marker("m1", before)}, "copy back v1", "DELETE FOREVER v2", "new v2 v1 m1", "v1 m1"},
		"identical upload, archived":                    {[]version{v("archived2", later, "a"), v("v1", before, "a")}, "copy back v1", "", "new archived2 v1", "archived2 v1"},
		"identical upload, archived, deleted":           {[]version{marker("m1", later), v("archived2", after, "a"), v("v1", before, "a")}, "copy back v1,remove delete marker m1", "remove delete marker m1", "new archived2 v1", "archived2 v1"},
		"identical upload, archived, overwritten":       {[]version{v("v3", later, "b"), v("archived2", after, "a"), v("v1", before, "a")}, "copy back v1", "DELETE FOREVER v3", "new v3 archived2 v1", "archived2 v1"},
		"overwritten, in another class":                 {[]version{v("v2", later, "b"), v("ia1", before, "a")}, "copy back ia1", "DELETE FOREVER v2", "new v2 ia1", "ia1"},
		"identical upload deleted at once, overwritten": {[]version{v("v3", later, "b"), marker("m1", after), v("v2", after, "a"), v("v1", before, "a")}, "copy back v2,remove delete marker m1", "DELETE FOREVER v3,remove delete marker m1", "new v3 v2 v1", "v2 v1"},
		"deleted, uploaded at once, overwritten":        {[]version{v("v3", later, "b"), v("v2", after, "a"), marker("m1", after), v("v1", before, "a")}, "copy back v2,remove delete marker m1", "DELETE FOREVER v3,remove delete marker m1", "new v3 v2 v1", "v2 v1"},
		"deleted, uploaded at once":                     {[]version{v("v2", after, "a"), marker("m1", after), v("v1", before, "a")}, "", "", "v2 m1 v1", "v2 m1 v1"},
		"deleted, uploaded later, overwritten":          {[]version{v("v3", later, "b"), v("v2", before[:11]+"10:30:00+00:00", "a"), marker("m1", after), v("v1", before, "a")}, "copy back v2", "DELETE FOREVER v3", "new v3 v2 m1 v1", "v2 m1 v1"},
		"uploaded without versioning":                   {[]version{v("v2", later, "b"), v("null", before, "a")}, "copy back null", "DELETE FOREVER v2", "new v2 null", "null"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStorage(t, map[string][]version{"hot": c.versions, "cold": c.versions, "settings": c.versions})
			var want []string
			for bucket, plan := range map[string]string{"hot": c.hotPlan, "cold": c.coldPlan, "settings": c.hotPlan} {
				for _, change := range strings.FieldsFunc(plan, func(r rune) bool { return r == ',' }) {
					i := strings.LastIndex(change, " ")
					want = append(want, change[:i]+" "+bucket+" k "+change[i+1:])
				}
			}
			slices.Sort(want)
			if got := s.preview(); !slices.Equal(got, want) {
				t.Fatalf("preview = %q, want %q", got, want)
			}
			if len(want) == 0 {
				if _, err := os.Stat(s.file()); err == nil {
					t.Error("a preview without changes left a file to apply")
				}
				return
			}
			s.apply()
			for bucket, want := range map[string]string{"hot": c.hot, "cold": c.cold, "settings": c.hot} {
				got := s.ids(bucket)
				if strings.HasPrefix(want, "new ") && strings.HasPrefix(got, "new") {
					want, got = want[4:], got[strings.Index(got, " ")+1:]
				}
				if got != want {
					t.Errorf("%s has %q left, want %q", bucket, got, want)
				}
			}
			if sent := s.requests(); len(sent) != len(want) {
				t.Errorf("%d requests, want one for each of the %d previewed changes: %q", len(sent), len(want), sent)
			}
			for _, r := range s.requests() {
				if strings.Contains(r, "BypassGovernanceRetention") != (strings.Contains(r, `"Bucket":"cold"`) && strings.Contains(r, `"VersionId":"v`)) {
					t.Errorf("the lock must be bypassed for overwriting cold versions only: %s", r)
				}
			}

			// Once more with the same preview, and with a new one.
			sent := len(s.requests())
			if out := s.apply(); len(s.requests()) != sent || !strings.Contains(out, "Nothing") {
				t.Errorf("applying again changed something: %q\n%s", s.requests()[sent:], out)
			}
			s.write("requests", "", 0o644)
			if got := s.preview(); len(got) != 0 {
				t.Errorf("a second preview still lists %q", got)
			}
		})
	}
}

// tampered is a cold bucket with an overwritten file, a deleted one and a new one.
func tampered() []version {
	return []version{
		{"a", "a2", later, "bad", 1}, {"a", "a1", before, "good", 1},
		{"b", "b-marker", later, "", 0}, {"b", "b1", before, "good", 1},
		{"c", "c1", later, "bad", 1},
	}
}

func TestRollbackChangesNothingIfTheStorageChangedSinceThePreview(t *testing.T) {
	for name, change := range map[string]func([]version) []version{
		"overwritten again": func(v []version) []version { return append([]version{{"a", "a3", later, "worse", 1}}, v...) },
		"another file overwritten": func(v []version) []version {
			return append([]version{{"d", "d2", later, "bad", 1}, {"d", "d1", before, "good", 1}}, v...)
		},
		"a new file overwritten":  func(v []version) []version { return append([]version{{"c", "c2", later, "worse", 1}}, v...) },
		"the old version expired": func(v []version) []version { return slices.Delete(v, 1, 2) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newStorage(t, map[string][]version{"cold": tampered()})
			s.preview()
			s.set("cold", change(tampered()))
			out, err := s.run("apply", s.file())
			if err == nil || !strings.Contains(out, "changed since the preview") || len(s.requests()) != 0 {
				t.Errorf("apply = %v, requests = %q, want a refusal before the first change\n%s", err, s.requests(), out)
			}
		})
	}
}

func TestRollbackCarriesOnAfterAFailurePartway(t *testing.T) {
	s := newStorage(t, map[string][]version{"hot": tampered(), "cold": tampered()})
	want := s.preview()
	for _, key := range []string{"b", "a"} {
		s.write("refuse", key, 0o644)
		if out, err := s.run("apply", s.file()); err == nil || !strings.Contains(out, "AccessDenied") || !strings.Contains(out, "stopped partway") {
			t.Fatalf("apply = %v, want a failure with AWS's reason\n%s", err, out)
		}
	}
	s.write("refuse", "", 0o644)
	if out := s.apply(); !strings.Contains(out, "Done") {
		t.Errorf("the last run didn't finish:\n%s", out)
	}
	if got := s.ids("cold"); strings.Contains(got, "a2") || strings.Contains(got, "b-marker") || !strings.Contains(got, "a1 b1 c1") {
		t.Errorf("cold has %q left", got)
	}
	if sent := s.requests(); len(sent) != len(want) {
		t.Errorf("%d requests, want each of the %d changes made once: %q", len(sent), len(want), sent)
	}
}

func TestRollbackHandlesUnusualNames(t *testing.T) {
	names := []string{
		" lead and trail ", "new\nline", "tab\t", "quote's \"two\" `three` $(four)", `back\slash\n`, "file://settings.json", "-n", "--key",
		"é/日本/🗄", "a+b%20c&d=e?f#g", "*", "k?versionId=v1", "\u009b31m", "x\r", "line\n",
	}
	var versions, deleted []version
	for _, n := range names {
		versions = append(versions, version{n, "v2", later, "bad", 1}, version{n, "v1", before, "good", 1})
		deleted = append(deleted, version{n, "m1", later, "", 0}, version{n, "v1", before, "good", 1})
	}
	s := newStorage(t, map[string][]version{"hot": versions, "cold": versions, "settings": deleted})
	if got := s.preview(); len(got) != 3*len(names) {
		t.Fatalf("%d changes previewed, want %d: %q", len(got), 3*len(names), got)
	}
	s.apply()
	for _, bucket := range []string{"cold", "settings"} {
		if got := s.ids(bucket); got != strings.TrimSpace(strings.Repeat("v1 ", len(names))) {
			t.Errorf("%s has %q left, want only the old versions", bucket, got)
		}
	}
}

func TestRollbackRemovesMarkersInBatches(t *testing.T) {
	names := []string{`a&<b>"c'`, "new\nline"}
	for i := range 1001 {
		names = append(names, fmt.Sprintf("data/%d", i))
	}
	var versions []version
	for _, n := range names {
		versions = append(versions, version{n, "m1", later, "", 0}, version{n, "v1", before, "good", 1})
	}
	s := newStorage(t, map[string][]version{"cold": versions})
	s.preview()
	s.apply()
	batches, _ := os.ReadFile(filepath.Join(s.dir, "batches"))
	if got := strings.Count(string(batches), "\n"); got != 2 {
		t.Errorf("%d batches, want 2", got)
	}
	if got := len(s.requests()); got != len(names) {
		t.Errorf("%d markers removed, want %d", got, len(names))
	}
	if strings.Contains(s.ids("cold"), "m1") {
		t.Error("a delete marker is left")
	}
}

func TestRollbackNeverTakesAMissingListForAnEmptyBucket(t *testing.T) {
	s := newStorage(t, map[string][]version{"cold": tampered()})
	s.preview()
	s.write("cold", "", 0o644) // the AWS CLI succeeds, but prints nothing
	if out, err := s.run("apply", s.file()); err == nil || len(s.requests()) != 0 {
		t.Errorf("apply = %v, want a failure\n%s", err, out)
	}
}

func TestRollbackStopsBeforeAnyChange(t *testing.T) {
	for name, c := range map[string]struct {
		cold     []version
		settings string
		time     string
		want     string
	}{
		"a time without a zone":         {nil, rollbackSettings, "2026-12-20T10:00:00", "UTC"},
		"a time in another zone":        {nil, rollbackSettings, "2026-12-20T10:00:00+01:00", "UTC"},
		"a date that doesn't exist":     {nil, rollbackSettings, "2026-02-30T10:00:00Z", "UTC"},
		"a time in the future":          {nil, rollbackSettings, "2999-01-01T00:00:00Z", "past"},
		"no settings block":             {nil, "", chosen, "settings block"},
		"a newer settings block":        {nil, strings.Replace(rollbackSettings, ":1", ":2", 1), chosen, "settings block"},
		"a bucket that can't be listed": {nil, strings.Replace(rollbackSettings, `"cold":"cold"`, `"cold":"gone"`, 1), chosen, "can't list"},
		"a time zone it doesn't expect": {[]version{{"k", "v1", "2026-12-20T18:00:00+09:00", "good", 1}}, rollbackSettings, chosen, "unexpected time"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStorage(t, map[string][]version{"cold": c.cold})
			s.write("settings.json", c.settings, 0o644)
			out, err := s.run("preview", filepath.Join(s.dir, "settings.json"), c.time, s.file())
			if err == nil || !strings.Contains(out, c.want) {
				t.Errorf("preview = %v, want a refusal naming %q\n%s", err, c.want, out)
			}
			if _, err := os.Stat(s.file()); err == nil {
				t.Error("a failed preview left a file to apply")
			}
		})
	}

	s := newStorage(t, map[string][]version{"cold": tampered()})
	settings := filepath.Join(s.dir, "settings.json")
	if out, err := s.run("preview", settings, chosen, settings); err == nil || !strings.Contains(out, "already exists") {
		t.Errorf("preview over an existing file = %v\n%s", err, out)
	}
	if out, err := s.run("apply", settings); err == nil || !strings.Contains(out, "isn't a preview") {
		t.Errorf("apply of another file = %v\n%s", err, out)
	}
	if sent := s.requests(); len(sent) != 0 {
		t.Errorf("requests = %q, want none", sent)
	}
}
