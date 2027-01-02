package service_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

type plan struct {
	ID           int64    `json:"id,omitempty"`
	Name         string   `json:"name"`
	Folders      []string `json:"folders"`
	Exclusions   []string `json:"exclusions"`
	StorageClass string   `json:"storageClass"`

	// Left out, a new plan gets the default and an edited one keeps what it has.
	Schedule *schedule `json:"schedule,omitempty"`
	Enabled  *bool     `json:"enabled,omitempty"`

	Containers []string `json:"containers,omitempty"`
	RunLate    bool     `json:"runLate,omitempty"`
	StopHours  int      `json:"stopHours,omitempty"`

	Runs      []run      `json:"runs,omitempty"`
	QueuedAt  *int64     `json:"queuedAt,omitempty"`
	SkipsAt   *int64     `json:"skipsAt,omitempty"`
	NextRunAt *time.Time `json:"nextRunAt,omitempty"`

	LastSnapshotAt *int64 `json:"lastSnapshotAt,omitempty"`
	Drop           *int64 `json:"drop,omitempty"`
	Health         string `json:"health,omitempty"`
}

// schedule repeats weekly on a day, where 0 is Sunday, or every night without one.
type schedule struct {
	Day  *int   `json:"day"`
	Time string `json:"time"`
}

type planAnswer struct {
	ID      int64
	Error   string
	Errors  map[string]string
	Missing string
}

// api makes one request, reads the answer into out and returns the status.
func (i *instance) api(t *testing.T, method, path string, in, out any) int {
	t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, i.url+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	res, err := i.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	text, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		if err := json.Unmarshal(text, out); err != nil {
			t.Fatalf("%s %s = %d %s", method, path, res.StatusCode, text)
		}
	}
	return res.StatusCode
}

func (i *instance) plans(t *testing.T) []plan {
	t.Helper()
	var out struct{ Plans []plan }
	if status := i.api(t, "GET", "/api/plans", nil, &out); status != 200 {
		t.Fatalf("plans = %d", status)
	}
	return out.Plans
}

func (i *instance) createPlan(t *testing.T, p plan) int64 {
	t.Helper()
	var a planAnswer
	if status := i.api(t, "POST", "/api/plans", p, &a); status != 201 {
		t.Fatalf("create %+v = %d %+v", p, status, a)
	}
	return a.ID
}

// ready is an install that finished setup.
func ready(t *testing.T, o service.Options) *instance {
	t.Helper()
	i := connected(t, o)
	_, res := i.download(t, "")
	if status := i.confirmKit(t, res); status != 204 {
		t.Fatalf("confirm the kit = %d", status)
	}
	return i
}

// files makes files from their paths, with the path as content.
func files(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(path), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// withSources adds a source folder with some files to the options.
func withSources(t *testing.T, o service.Options, paths ...string) service.Options {
	t.Helper()
	// A path without links, as in the container.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	o.SourceDir = filepath.Join(dir, "source")
	files(t, o.SourceDir, paths...)
	return o
}

func TestThePickerShowsOnlySources(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "documents/a", "photos/2024/b", "stray file")
	if err := os.Symlink("/etc", filepath.Join(o.SourceDir, "link")); err != nil {
		t.Fatal(err)
	}
	i := ready(t, o)
	in := func(name string) string { return filepath.Join(o.SourceDir, name) }
	i.createPlan(t, plan{Name: "Photos", Folders: []string{in("photos/2024")}, StorageClass: "GLACIER_IR"})
	var got struct {
		Folders []struct {
			Path, Reason string
			Plan         int64
		}
		Classes []string
	}
	i.api(t, "GET", "/api/sources", nil, &got)
	if len(got.Folders) != 2 || got.Folders[0].Path != in("documents") || got.Folders[1].Path != in("photos") {
		t.Fatalf("folders = %+v, want only the two folders", got.Folders)
	}
	if got.Folders[0].Reason != "" || !strings.Contains(got.Folders[1].Reason, "plan Photos") || got.Folders[1].Plan == 0 {
		t.Errorf("reasons = %+v, want photos to name its plan", got.Folders)
	}
	if !slices.Equal(got.Classes, []string{"GLACIER_IR", "GLACIER", "DEEP_ARCHIVE"}) {
		t.Errorf("classes = %v", got.Classes)
	}

	o = awsOptions(t.TempDir(), startStandIn(t))
	o.SourceDir = filepath.Join(t.TempDir(), "nothing mounted")
	got.Folders = nil
	if status := ready(t, o).api(t, "GET", "/api/sources", nil, &got); status != 200 || got.Folders == nil || len(got.Folders) != 0 {
		t.Errorf("without a mount = %d %+v, want an empty list", status, got.Folders)
	}
}

func TestPlansThatCannotWorkAreRefused(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "media/photos/a", "media/films/a", "media2/a", "documents/sub/a", "music/a")
	in := func(name string) string { return filepath.Join(o.SourceDir, name) }
	outside := t.TempDir()
	for link, to := range map[string]string{"documents/out": outside, "documents/alias": in("music")} {
		if err := os.Symlink(to, in(link)); err != nil {
			t.Fatal(err)
		}
	}
	// The config folder inside a source, as appdata often has it.
	o.ConfigDir = in("appdata/rusticle")
	files(t, o.ConfigDir, "cache/x")
	i := ready(t, o)
	i.createPlan(t, plan{Name: "Media", Folders: []string{in("media")}, StorageClass: "GLACIER_IR"})
	i.createPlan(t, plan{Name: "Sub", Folders: []string{in("documents/sub")}, StorageClass: "GLACIER_IR"})

	valid := func(change func(*plan)) plan {
		p := plan{Name: "New", Folders: []string{in("music")}, StorageClass: "GLACIER_IR"}
		change(&p)
		return p
	}
	folder := func(paths ...string) plan { return valid(func(p *plan) { p.Folders = paths }) }
	exclude := func(lines ...string) plan { return valid(func(p *plan) { p.Exclusions = lines }) }
	at := func(day *int, time string) plan { return valid(func(p *plan) { p.Schedule = &schedule{day, time} }) }
	for name, c := range map[string]struct {
		plan        plan
		field, want string
	}{
		"no name":               {valid(func(p *plan) { p.Name = "  " }), "name", "Enter a plan name"},
		"name in use":           {valid(func(p *plan) { p.Name = "mEDIA" }), "name", "A plan called Media already exists"},
		"name with a newline":   {valid(func(p *plan) { p.Name = "a\nb" }), "name", "one line"},
		"no folders":            {folder(), "folders", "Pick at least one folder"},
		"same folder":           {folder(in("media")), "folders", "already in plan Media"},
		"child of a folder":     {folder(in("media/photos")), "folders", "already in plan Media"},
		"parent of a folder":    {folder(in("documents")), "folders", "already in plan Sub"},
		"parent and child":      {folder(in("music"), in("music")), "folders", "twice"},
		"outside":               {folder(outside), "folders", "not a folder inside"},
		"all sources":           {folder(o.SourceDir), "folders", "not a folder inside"},
		"dots":                  {folder(o.SourceDir + "/music/../../"), "folders", "not a folder inside"},
		"dots back in":          {folder(o.SourceDir + "/media2/../music"), "folders", "not a folder inside"},
		"relative":              {folder("music"), "folders", "not a folder inside"},
		"link out":              {folder(in("documents/out")), "folders", "link"},
		"link to a source":      {folder(in("documents/alias")), "folders", "link"},
		"a file":                {folder(in("music/a")), "folders", "not a folder"},
		"own config":            {folder(in("appdata/rusticle")), "folders", "Rusticle's own"},
		"inside own config":     {folder(in("appdata/rusticle/cache")), "folders", "Rusticle's own"},
		"no class":              {valid(func(p *plan) { p.StorageClass = "" }), "storageClass", "Choose a storage class"},
		"unknown class":         {valid(func(p *plan) { p.StorageClass = "STANDARD" }), "storageClass", "Choose a storage class"},
		"another class":         {valid(func(p *plan) { p.StorageClass = "GLACIER" }), "storageClass", "same storage class"},
		"broken pattern":        {exclude("*.tmp", "[abc"), "exclusions", "Line 2 is not a valid pattern: [abc."},
		"include pattern":       {exclude("", "!keep"), "exclusions", "Line 2"},
		"pattern never applies": {exclude("media/cache"), "exclusions", "**/media/cache"},
		"no time":               {at(nil, ""), "schedule", "Enter a time"},
		"time that isn't one":   {at(nil, "24:00"), "schedule", "Enter a time"},
		"time with seconds":     {at(nil, "02:00:30"), "schedule", "Enter a time"},
		"day that isn't one":    {at(new(7), "02:00"), "schedule", "Choose a day"},
	} {
		var a planAnswer
		if status := i.api(t, "POST", "/api/plans", c.plan, &a); status != 400 || !strings.Contains(a.Errors[c.field], c.want) || len(a.Errors) != 1 {
			t.Errorf("%s = %d %+v, want %s to say %q", name, status, a, c.field, c.want)
		}
	}
	var a planAnswer
	if status := i.api(t, "POST", "/api/plans", folder(in("gone")), &a); status != 400 || a.Missing != in("gone") {
		t.Errorf("missing folder = %d %+v", status, a)
	}
	if n := len(i.plans(t)); n != 2 {
		t.Errorf("%d plans after refusals, want 2", n)
	}
	// media2 only starts like media.
	i.createPlan(t, folder(in("media2")))
	if status := i.stranger().api(t, "GET", "/api/plans", nil, nil); status != 401 {
		t.Errorf("plans without signing in = %d", status)
	}
}

func TestEditingAPlan(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "a/x", "b/x", "c/x")
	in := func(name string) string { return filepath.Join(o.SourceDir, name) }
	i := ready(t, o)
	i.createPlan(t, plan{Name: "A", Folders: []string{in("a")}, StorageClass: "GLACIER"})
	i.createPlan(t, plan{Name: "B", Folders: []string{in("b")}, StorageClass: "GLACIER"})
	edited := plan{Name: "a and c", Folders: []string{in("a"), in("c")}, Exclusions: []string{" *.tmp ", ""}, StorageClass: "GLACIER"}
	if status := i.api(t, "PUT", "/api/plans/1", edited, nil); status != 204 {
		t.Fatalf("edit = %d", status)
	}
	got := i.plans(t)[0]
	if got.Name != "a and c" || !slices.Equal(got.Folders, edited.Folders) || !slices.Equal(got.Exclusions, []string{"*.tmp"}) {
		t.Errorf("plan after the edit = %+v", got)
	}
	// A folder that is not mounted right now can stay, but not be added.
	if err := os.RemoveAll(in("a")); err != nil {
		t.Fatal(err)
	}
	if status := i.api(t, "PUT", "/api/plans/1", edited, nil); status != 204 {
		t.Errorf("keep a missing folder = %d", status)
	}
	var a planAnswer
	for _, change := range []func(*plan){
		func(p *plan) { p.Folders = []string{in("b")} },
		func(p *plan) { p.StorageClass = "DEEP_ARCHIVE" },
		func(p *plan) { p.Name = "B" },
	} {
		p := edited
		change(&p)
		if status := i.api(t, "PUT", "/api/plans/1", p, &a); status != 400 {
			t.Errorf("edit to %+v = %d, want a refusal", p, status)
		}
	}
	if status := i.api(t, "PUT", "/api/plans/9", edited, &a); status != 404 {
		t.Errorf("edit a plan that doesn't exist = %d", status)
	}
}

func TestPlansNeedAConfirmedKit(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "a/x")
	i := connected(t, o)
	var a planAnswer
	p := plan{Name: "A", Folders: []string{filepath.Join(o.SourceDir, "a")}, StorageClass: "GLACIER"}
	if status := i.api(t, "POST", "/api/plans", p, &a); status != 409 {
		t.Errorf("create before the kit is confirmed = %d %+v", status, a)
	}
}

// rustic refuses a pattern only once a backup starts, so Rusticle has to agree with it beforehand.
func TestPatternsAreCheckedLikeRusticDoes(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "a/x")
	i := ready(t, o)
	folder := filepath.Join(o.SourceDir, "a")
	i.createPlan(t, plan{Name: "A", Folders: []string{folder}, StorageClass: "GLACIER"})
	repo := filepath.Join(t.TempDir(), "repo")
	rustic := func(args ...string) error {
		cmd := exec.Command(rusticPath, args...)
		cmd.Dir, cmd.Env = t.TempDir(), []string{"RUSTIC_REPOSITORY=" + repo, "RUSTIC_PASSWORD=x", "RUSTIC_NO_CACHE=true", "HOME=/"}
		return cmd.Run()
	}
	if err := rustic("init"); err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{
		"*.tmp", "**/cache/**", "[abc", "[abc]", "[]", "[]]", "[!]", "[!]]", "[^a]", "[z-a]", "[a-z]", "[a-]", "[-a]", "[a-c-e]", `[\]`, `[\]]`,
		"{a,b}", "{a", "a}", "{a,{b,c}}", "{{a}", `\{a`, `a\`, `a\\`, "a?b", "***", "#a", "a[", "{[}]}", "{[}", "ü[ä-ö]", ",", "{}", "a/", "[[]", "[[:alpha:]]", "[a-b-a]", "[a--]",
	} {
		refused := rustic("backup", "--ls", "--glob", "!"+pattern, folder) != nil
		status := i.api(t, "PUT", "/api/plans/1", plan{Name: "A", Folders: []string{folder}, Exclusions: []string{pattern}, StorageClass: "GLACIER"}, nil)
		if (status == 400) != refused {
			t.Errorf("%q: Rusticle answers %d, but rustic refuses it: %v", pattern, status, refused)
		}
	}
}

func TestAPlanThatIsTooLargeSaysSo(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "a/file")
	i := ready(t, o)
	var a planAnswer
	large := plan{Name: "A", Folders: []string{filepath.Join(o.SourceDir, "a")}, Exclusions: []string{strings.Repeat("x", 70<<10)}, StorageClass: "GLACIER_IR"}
	if status := i.api(t, "POST", "/api/plans", large, &a); status != 400 || !strings.Contains(a.Error, "at most 64 KB") {
		t.Errorf("answer = %d %+v, want the limit", status, a)
	}
}

func TestTheSizeOfAFirstUpload(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "a/12", "a/deep/er/1", "b/x", "own/.rusticle-config-folder", "own/big")
	in := func(name string) string { return filepath.Join(o.SourceDir, name) }
	// Neither what a link leads to nor Rusticle's own folder is backed up.
	if err := os.Symlink(in("b/x"), in("a/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(in("own"), in("a/own")); err != nil {
		t.Fatal(err)
	}
	i := ready(t, o)
	size := func(folders ...string) (status int, bytes int) {
		var out struct{ Bytes int }
		status = i.api(t, "GET", "/api/sources/size?"+url.Values{"folder": folders}.Encode(), nil, &out)
		return status, out.Bytes
	}
	files := func(names ...string) (total int) { // each holds its own path
		for _, name := range names {
			total += len(in(name))
		}
		return total
	}
	if status, got := size(in("a"), in("b")); status != 200 || got != files("a/12", "a/deep/er/1", "b/x") {
		t.Errorf("size = %d, %d bytes, want %d", status, got, files("a/12", "a/deep/er/1", "b/x"))
	}
	for _, folder := range []string{"/etc", o.SourceDir, in("a/link"), in("gone")} {
		if status, _ := size(folder); status != 400 {
			t.Errorf("size of %s = %d, want a refusal", folder, status)
		}
	}
}

// Each scan reads every folder, which keeps the disks of a NAS busy.
func TestOneScanAtATime(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	paths := []string{"small/file"}
	for n := range 5000 {
		paths = append(paths, fmt.Sprintf("large/%d/file", n))
	}
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), paths...)
	i := ready(t, o)
	size := func(name string) {
		if status := i.api(t, "GET", "/api/sources/size?folder="+url.QueryEscape(filepath.Join(o.SourceDir, name)), nil, nil); status != 200 {
			t.Errorf("size of %s = %d", name, status)
		}
	}
	// The service runs in this process, so the folders that it reads show here.
	reading := func() bool {
		fds, _ := os.ReadDir("/proc/self/fd")
		return slices.ContainsFunc(fds, func(fd os.DirEntry) bool {
			to, _ := os.Readlink("/proc/self/fd/" + fd.Name())
			return strings.HasPrefix(to, filepath.Join(o.SourceDir, "large"))
		})
	}
	large := make(chan struct{}, 1)
	scan := func() { size("large"); large <- struct{}{} }
	go scan()
	for !reading() { // a folder is open only briefly, so this may miss a whole scan
		select {
		case <-large:
			go scan()
		default:
		}
	}
	size("small")
	for range 200 {
		if reading() {
			t.Error("the small scan did not wait for the large one")
			break
		}
	}
	<-large
}
