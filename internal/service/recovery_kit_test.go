package service_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

// connected is an install at the step of setup that shows the recovery kit.
func connected(t *testing.T, o service.Options) *instance {
	t.Helper()
	i := start(t, o).claim(t)
	if u := i.connect(t, "/api/connection", connection()); !u[len(u)-1].Passed {
		t.Fatalf("connect = %+v", u[len(u)-1])
	}
	return i
}

// download returns the text of the recovery kit, or of the refusal.
func (i *instance) download(t *testing.T, adminPassword string) (text string, res *http.Response) {
	t.Helper()
	res, err := i.Post(i.url+"/api/recovery-kit", "application/json", strings.NewReader(`{"password":"`+adminPassword+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), res
}

// repositoryPassword is what the setup page shows.
func (i *instance) repositoryPassword(t *testing.T) string {
	t.Helper()
	a := i.send(t, "POST", "/api/repository-password", nil)
	if a.status != 200 {
		t.Fatalf("repository password = %+v", a)
	}
	return a.Password
}

// confirmKit says that the kit from this download is saved.
func (i *instance) confirmKit(t *testing.T, download *http.Response) int {
	t.Helper()
	return i.send(t, "POST", "/api/recovery-kit/confirmation", body{"kit": download.Header.Get("Rusticle-Kit")}).status
}

// kitBlocks returns the kit's code blocks of these kinds, one after another.
func kitBlocks(kit string, kinds ...string) string {
	var out strings.Builder
	inside, wanted := false, false
	for line := range strings.Lines(kit) {
		if kind, fence := strings.CutPrefix(line, "```"); fence {
			inside = !inside
			wanted = inside && slices.Contains(kinds, strings.TrimSpace(kind))
		} else if wanted {
			out.WriteString(line)
		}
	}
	return out.String()
}

func TestTheRepositoryPasswordIsMadeOnce(t *testing.T) {
	t.Parallel()
	aws, dir := startStandIn(t), t.TempDir()
	i, s := launch(t, awsOptions(dir, aws))
	i.claim(t)
	if a := i.send(t, "POST", "/api/repository-password", nil); a.status != 409 {
		t.Errorf("before connecting = %+v, want 409", a)
	}
	i.connect(t, "/api/connection", connection())

	passwords := make([]string, 8)
	var all sync.WaitGroup
	for n := range passwords {
		all.Go(func() { passwords[n] = i.repositoryPassword(t) })
	}
	all.Wait()
	first := passwords[0]
	// 26 characters of base32 hold 130 random bits. None needs quoting in a shell.
	if !regexp.MustCompile(`^[A-Z2-7]{26}$`).MatchString(first) {
		t.Errorf("the password has an unexpected form")
	}
	for _, p := range passwords {
		if p != first {
			t.Fatal("requests at the same time got different passwords")
		}
	}
	i.connect(t, "/api/connection", connection())
	if i.repositoryPassword(t) != first {
		t.Error("connecting again changed the password")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	i = start(t, awsOptions(dir, aws))
	i.send(t, "POST", "/api/session", body{"password": password})
	if i.repositoryPassword(t) != first {
		t.Error("a restart changed the password")
	}
	if connected(t, awsOptions(t.TempDir(), aws)).repositoryPassword(t) == first {
		t.Error("two installs have the same password")
	}
}

func TestALostRepositoryPasswordIsNotReplaced(t *testing.T) {
	t.Parallel()
	aws, dir := startStandIn(t), t.TempDir()
	i, s := launch(t, awsOptions(dir, aws))
	i.claim(t)
	i.connect(t, "/api/connection", connection())
	i.download(t, "")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(dir, "rusticle.db"), "DELETE FROM secrets WHERE name = 'repository-password'")
	i = start(t, awsOptions(dir, aws))
	i.send(t, "POST", "/api/session", body{"password": password})
	// The saved kit holds the lost one, and backups may need it.
	if a := i.send(t, "POST", "/api/repository-password", nil); a.status != 500 {
		t.Errorf("a password that is gone = %+v, want 500", a.status)
	}
	if _, res := i.download(t, ""); res.StatusCode != 500 {
		t.Errorf("the kit without its password = %d, want 500", res.StatusCode)
	}
}

func TestSetupEndsOnlyOnceTheKitIsConfirmed(t *testing.T) {
	t.Parallel()
	aws, dir := startStandIn(t), t.TempDir()
	i, s := launch(t, awsOptions(dir, aws))
	i.claim(t)
	if _, res := i.download(t, ""); res.StatusCode != 409 {
		t.Errorf("kit before connecting = %d, want 409", res.StatusCode)
	}
	i.connect(t, "/api/connection", connection())
	state := func() string { return i.send(t, "GET", "/api/session", nil).State }
	if got := state(); got != "kit" {
		t.Errorf("session = %q after connecting, want kit", got)
	}
	i.repositoryPassword(t)
	if a := i.send(t, "POST", "/api/recovery-kit/confirmation", body{}); a.status != 409 {
		t.Errorf("confirming a kit nobody downloaded = %d, want 409", a.status)
	}
	for path, b := range map[string]body{"/api/repository-password": nil, "/api/recovery-kit": {"password": password}, "/api/recovery-kit/confirmation": nil} {
		if a := i.stranger().send(t, "POST", path, b); a.status != 401 {
			t.Errorf("%s without signing in = %d, want 401", path, a.status)
		}
	}

	// Connecting to other storage makes a downloaded kit wrong.
	_, outdated := i.download(t, "")
	i.connect(t, "/api/connection", connection("settingsBlock", strings.ReplaceAll(settingsBlock, "example-", "another-")))
	kit, current := i.download(t, "")
	if !strings.Contains(kit, "another-ir-hot") || strings.Contains(kit, "example-ir-hot") {
		t.Error("the new kit doesn't name the new storage")
	}
	i.download(t, "") // in another tab, which changes nothing
	if got := i.confirmKit(t, outdated); got != 409 || state() != "kit" {
		t.Errorf("confirming an outdated kit after downloading the current one = %d, want 409", got)
	}
	for range 2 {
		if got := i.confirmKit(t, current); got != 204 {
			t.Errorf("confirming = %d, want 204", got)
		}
	}
	if got := i.confirmKit(t, outdated); got != 409 {
		t.Errorf("confirming an outdated kit after setup = %d, want 409", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	i = start(t, awsOptions(dir, aws))
	i.send(t, "POST", "/api/session", body{"password": password})
	if got := state(); got != "signedIn" {
		t.Errorf("session = %q after confirming and a restart, want signedIn", got)
	}
	if a := i.send(t, "POST", "/api/repository-password", nil); a.status != 409 || a.Password != "" {
		t.Errorf("password after setup = %d, want 409 and no password", a.status)
	}
	if a := i.send(t, "POST", "/api/connection", connection()); a.status != 409 {
		t.Errorf("connecting after setup = %+v, want 409, because the saved kit would be wrong", a)
	}
}

func TestAConnectionTestedWhileTheKitIsConfirmedIsNotSaved(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i := connected(t, awsOptions(t.TempDir(), aws))
	_, kit := i.download(t, "")
	aws.mu.Lock() // holds back AWS's answers
	data, _ := json.Marshal(connection("settingsBlock", strings.ReplaceAll(settingsBlock, "example-", "another-")))
	res, err := i.Post(i.url+"/api/connection", "application/json", bytes.NewReader(data)) // returns once the test has started
	if err != nil {
		aws.mu.Unlock()
		t.Fatal(err)
	}
	defer res.Body.Close()
	confirmed := i.confirmKit(t, kit)
	aws.mu.Unlock()
	if confirmed != 204 {
		t.Errorf("confirming = %d, want 204", confirmed)
	}
	out, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	last := string(out)[strings.LastIndex(string(out), "data: "):]
	if last != `data: {"error":"the recovery kit is already confirmed"}`+"\n\n" {
		t.Errorf("the test ends with %q, want the same refusal as after setup", last)
	}
	if a := i.send(t, "GET", "/api/connection", nil); a.SettingsBlock != settingsBlock {
		t.Error("the connection changed after the kit was confirmed")
	}
}

func TestDownloadingTheKitAgainNeedsTheAdminPassword(t *testing.T) {
	t.Parallel()
	i := connected(t, awsOptions(t.TempDir(), startStandIn(t)))
	first, res := i.download(t, "")
	i.confirmKit(t, res)
	for range 6 { // a setup page left open in another tab; not an attempt
		if text, res := i.download(t, ""); res.StatusCode != 409 || strings.Contains(text, "## ") {
			t.Fatalf("without a password = %d, want 409", res.StatusCode)
		}
	}
	if _, res := i.download(t, "not the password"); res.StatusCode != 401 {
		t.Errorf("with a wrong password = %d, want 401", res.StatusCode)
	}
	if again, res := i.download(t, password); res.StatusCode != 200 || again != first {
		t.Errorf("with the admin password = %d, want the same kit", res.StatusCode)
	}
	for range 5 {
		i.download(t, "not the password")
	}
	if _, res := i.download(t, password); res.StatusCode != 429 {
		t.Errorf("after five wrong ones = %d, want 429", res.StatusCode)
	}
}

func TestTheKitHoldsEverythingButAWSKeys(t *testing.T) {
	t.Parallel()
	i := connected(t, awsOptions(t.TempDir(), startStandIn(t)))
	kit, res := i.download(t, "")
	if got := res.Header.Get("Content-Disposition"); got != `attachment; filename="rusticle-recovery-kit.txt"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := strings.TrimSpace(kitBlocks(kit, "repository-password")); got != i.repositoryPassword(t) {
		t.Error("the kit has another repository password than the setup page")
	}
	thaw, err := os.ReadFile("../../scripts/thaw.sh")
	if err != nil {
		t.Fatal(err)
	}
	if kitBlocks(kit, "thaw.sh") != string(thaw) {
		t.Error("the kit's thaw script differs from scripts/thaw.sh")
	}
	for class, bucket := range map[string]string{"GLACIER_IR": "example-ir", "GLACIER": "example-fr", "DEEP_ARCHIVE": "example-da"} {
		want := "export AWS_REGION='eu-north-1'\nhot='" + bucket + "-hot'\ncold='" + bucket + "-cold'\n"
		if got := kitBlocks(kit, "sh "+class); got != want {
			t.Errorf("%s = %q, want %q", class, got, want)
		}
	}
	for _, want := range []string{
		"## Settings block", `"settings_bucket": "example-settings"`, "password manager that runs on the NAS",
		"aws iam create-access-key --user-name rusticle-backup", "aws iam delete-access-key --user-name rusticle-backup",
		"aws iam create-access-key --user-name rusticle-restore", "aws iam delete-access-key --user-name rusticle-restore",
		"rustic restore",
	} {
		if !strings.Contains(kit, want) {
			t.Errorf("the kit doesn't contain %q", want)
		}
	}
	// Leftovers from the guide that the kit's steps come from.
	for _, unwanted := range []string{backupKeyID, backupSecret, "<!--", "-->", "{{", "<no value>", "<hot bucket>", "](../", "](guides/"} {
		if strings.Contains(kit, unwanted) {
			t.Errorf("the kit contains %q", unwanted)
		}
	}
	// A new format needs a new sample. Those of released formats stay as they are.
	format := regexp.MustCompile(`^# Rusticle recovery kit, format (\d+)\n`)
	m := format.FindStringSubmatch(kit)
	if m == nil {
		t.Fatalf("the kit starts with %.60q, want its format", kit)
	}
	if sample, err := os.ReadFile("testdata/recovery-kit-" + m[1] + ".txt"); err != nil || !strings.HasPrefix(string(sample), m[0]) {
		t.Errorf("no sample of format %s: %v", m[1], err)
	}
}

func TestTheKitUsesTheUserNamesInTheSettingsBlock(t *testing.T) {
	t.Parallel()
	i := start(t, awsOptions(t.TempDir(), startStandIn(t))).claim(t)
	block := strings.TrimSuffix(settingsBlock, "}") + `,"user_names":{"backup":"example-writer","restore":"example-reader"}}`
	i.connect(t, "/api/connection", connection("settingsBlock", block))
	kit, _ := i.download(t, "")
	for _, want := range []string{"create-access-key --user-name example-writer", "delete-access-key --user-name example-reader"} {
		if !strings.Contains(kit, want) {
			t.Errorf("the kit doesn't contain %q", want)
		}
	}
	if strings.Contains(kit, "rusticle-backup") || strings.Contains(kit, "rusticle-restore") {
		t.Error("the kit still has the default user names")
	}
}

func TestTheRepositoryPasswordStaysPrivate(t *testing.T) {
	t.Parallel()
	w := startWatched(t, "-aws-endpoint", startStandIn(t).URL)
	w.claim(t)
	w.connect(t, "/api/connection", connection())
	secret := w.repositoryPassword(t)
	_, kit := w.download(t, "")
	w.confirmKit(t, kit)
	w.download(t, "not the password")
	w.download(t, password)
	// The setup page and the kit are meant to hold it.
	if got := strings.Join(w.leaks(t, secret), " "); got != "response" {
		t.Errorf("the repository password can be read in %q, want only the responses", got)
	}
	w.responses = &logBuffer{}
	w.Transport = recorder{w.responses}
	w.send(t, "POST", "/api/repository-password", nil)
	w.send(t, "GET", "/api/session", nil)
	w.send(t, "GET", "/api/connection", nil)
	w.follow(t)()
	w.wantNoLeaks(t, secret, password, backupSecret)
}
