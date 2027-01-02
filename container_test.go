//go:build container

// These tests check the built image. Build it first, then:
//
//	RUSTICLE_IMAGE=<image> go test -tags container -count=1 .
package main

import (
	"bufio"
	"database/sql"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const (
	helperImage = "alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2"

	// The target from the spec. If it can't be met, return to the owner instead of raising it.
	maxIdleKiB = 50 * 1000 * 1000 / 1024
)

func image(t *testing.T) string {
	t.Helper()
	name := os.Getenv("RUSTICLE_IMAGE")
	if name == "" {
		t.Fatal("set RUSTICLE_IMAGE to the image to check")
	}
	return name
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// create makes a container with its own config volume. Both are removed after the test.
func create(t *testing.T, args ...string) string {
	t.Helper()
	id := docker(t, append([]string{"create", "--quiet", "-v", "/config"}, args...)...)
	id = id[strings.LastIndexByte(id, '\n')+1:] // without warnings, such as of a kernel that can't limit swap
	t.Cleanup(func() { docker(t, "rm", "-f", "-v", id) })
	return id
}

// inside runs a shell command that sees the container's processes and volumes.
func inside(t *testing.T, container, command string) string {
	t.Helper()
	return docker(t, "run", "--quiet", "--rm", "--pid", "container:"+container, "--cap-add", "SYS_PTRACE",
		"--volumes-from", container, helperImage, "sh", "-c", command)
}

func waitForHealth(t *testing.T, container, want string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if got = docker(t, "inspect", "-f", "{{.State.Health.Status}}", container); got == want {
			return
		}
	}
	t.Fatalf("health is %q after a minute, want %q", got, want)
}

// residentKiB is the resident memory of the container's main process.
func residentKiB(t *testing.T, container string) int {
	t.Helper()
	kib, err := strconv.Atoi(inside(t, container, "awk '/^VmRSS/ {print $2}' /proc/1/status"))
	if err != nil {
		t.Fatal(err)
	}
	return kib
}

// writesDuring names every place the container wrote to while wait ran.
func writesDuring(t *testing.T, container string, wait func()) []string {
	t.Helper()
	look := func() map[string]string {
		return map[string]string{
			"process": inside(t, container, "grep ^write_bytes /proc/1/io"),
			"config":  inside(t, container, "find /config -exec stat -c '%n %s %y %z' {} +"),
			"layer":   docker(t, "diff", container),
			"log":     docker(t, "logs", container),
		}
	}
	before := look()
	wait()
	var changed []string
	for place, now := range look() {
		if now != before[place] {
			changed = append(changed, place)
		}
	}
	slices.Sort(changed)
	return changed
}

func TestImageContents(t *testing.T) {
	out := docker(t, "run", "--rm", "--entrypoint", "rustic", image(t), "--version")
	if !regexp.MustCompile(`^rustic v?0\.12\.0$`).MatchString(out) {
		t.Errorf("rustic --version = %q, want 0.12.0", out)
	}
	id := create(t, image(t))
	docker(t, "cp", id+":/etc/ssl/certs/ca-certificates.crt", t.TempDir())

	// scripts/licenses.sh fails the build when a part has none. This checks that they reach the image.
	licenses := t.TempDir()
	docker(t, "cp", id+":/licenses/.", licenses)
	for _, file := range []string{
		"LICENSE",
		"go/LICENSE",
		"go/github.com/aws/aws-sdk-go-v2/NOTICE.txt",
		"go/github.com/aws/smithy-go/NOTICE",
		"rustic/LICENSE-MIT",
		"rustic/NO-LICENSE-FILE.txt",
		"rustic/crates/serde-*/LICENSE-MIT",
		"rustic/rust/COPYRIGHT",
		"ui/javascript.md",
		"ui/@fontsource/ibm-plex-sans/LICENSE",
		"ui/tailwindcss/LICENSE",
	} {
		if found, err := filepath.Glob(filepath.Join(licenses, file)); err != nil || len(found) == 0 {
			t.Errorf("the image has no /licenses/%s", file)
		}
	}
}

// claim sets the admin password with the code from the log and returns a signed-in client.
// It also signs in again, because hashing passwords takes the most memory.
func claim(t *testing.T, container, url string) *http.Client {
	t.Helper()
	code := regexp.MustCompile(`one-time code: (\S+)`).FindStringSubmatch(docker(t, "logs", container))
	if code == nil {
		t.Fatal("the log has no one-time code")
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	for _, request := range [][2]string{
		{"/api/setup", `{"code": "` + code[1] + `", "password": "correct horse battery"}`},
		{"/api/session", `{"password": "correct horse battery"}`},
		{"/api/session", `{"password": "correct horse battery"}`},
	} {
		res, err := client.Post(url+request[0], "application/json", strings.NewReader(request[1]))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 204 {
			t.Fatalf("POST %s = %d", request[0], res.StatusCode)
		}
	}
	return client
}

// composeUp starts the service the way compose.yaml runs it. It is removed after the test.
func composeUp(t *testing.T) (project, id string, compose func(...string) string) {
	t.Helper()
	project = fmt.Sprintf("rusticle-test-%d", time.Now().UnixNano())
	compose = func(args ...string) string {
		cmd := exec.Command("docker", append([]string{"compose", "-p", project}, args...)...)
		cmd.Env = append(os.Environ(), "RUSTICLE_IMAGE="+image(t), "RUSTICLE_PORT=0", "TZ=Asia/Tokyo")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("docker compose %s: %v", strings.Join(args, " "), err)
		}
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() { compose("down", "-v") })
	compose("up", "--no-build", "--wait", "--wait-timeout", "60") // waits until Docker calls it healthy
	return project, compose("ps", "-q", "rusticle"), compose
}

func TestComposeService(t *testing.T) {
	t.Parallel()
	_, id, compose := composeUp(t)
	if got := settings(t, id); got != exampleSettings {
		t.Errorf("compose.yaml sets\n%s, want\n%s", got, exampleSettings)
	}
	address := compose("port", "rusticle", "8080")
	if strings.HasPrefix(address, "127.") {
		t.Errorf("published on %s, so other computers can't open it", address)
	}
	url := "http://" + address
	client := claim(t, id, url)
	if key := inside(t, id, "stat -c '%u %a' /config/encryption.key"); key != "0 600" {
		t.Errorf("owner and mode of the encryption key = %s, want 0 600", key)
	}

	updates, err := client.Get(url + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	update, err := bufio.NewReader(updates.Body).ReadString('\n')
	updates.Body.Close()
	if err != nil || !regexp.MustCompile(`"time":"[^"]+\+09:00"`).MatchString(update) {
		t.Errorf("live update = %v, %s; want the time zone that was set", err, update)
	}

	status := inside(t, id, "cat /proc/1/status")
	if !regexp.MustCompile(`(?m)^Uid:\s+0\s+0\s`).MatchString(status) {
		t.Error("the service does not run as root")
	}
	// Bits 0, 1 and 3: CHOWN, DAC_OVERRIDE and FOWNER.
	for _, set := range []string{"CapEff", "CapBnd"} {
		if !strings.Contains(status, set+":\t000000000000000b\n") {
			t.Errorf("%s is not limited to the three capabilities in compose.yaml:\n%s", set, status)
		}
	}

	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{"/", "/api/health"}
	for _, m := range regexp.MustCompile(`"(/assets/[^"]+)"`).FindAllStringSubmatch(string(page), -1) {
		paths = append(paths, m[1])
	}
	if len(paths) < 4 {
		t.Fatalf("the page has no script and style:\n%s", page)
	}
	for range 500 {
		// Pages that come and go. The body is only closed, because a stream has no end.
		for _, path := range append(paths, "/api/events") {
			res, err := client.Get(url + path)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatalf("GET %s = %d", path, res.StatusCode)
			}
		}
	}

	// Long enough for two health checks at the image's 30-second interval.
	lastCheck := func() string { return docker(t, "inspect", "-f", "{{json .State.Health.Log}}", id) }
	checked := lastCheck()
	if places := writesDuring(t, id, func() { time.Sleep(65 * time.Second) }); len(places) > 0 {
		t.Errorf("idle service wrote to: %v", places)
	}
	if lastCheck() == checked {
		t.Error("no health check ran during the idle period")
	}

	kib := residentKiB(t, id)
	t.Logf("idle resident memory: %d KiB, limit %d KiB", kib, maxIdleKiB)
	if kib > maxIdleKiB {
		t.Errorf("idle resident memory is %d KiB, over the limit of %d KiB", kib, maxIdleKiB)
	}

	compose("stop")
	if code := docker(t, "inspect", "-f", "{{.State.ExitCode}}", id); code != "0" {
		t.Errorf("exit code after stop = %s, want a clean shutdown", code)
	}
}

// What both ways to install set: two minutes to stop, 2 GB of memory, and no more rights than needed.
const exampleSettings = "rusticle 120 2147483648 unless-stopped [ALL] [CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER] [no-new-privileges:true]"

func settings(t *testing.T, id string) string {
	t.Helper()
	return docker(t, "inspect", "-f", "{{.Config.Hostname}} {{.Config.StopTimeout}} {{.HostConfig.Memory}} {{.HostConfig.RestartPolicy.Name}} "+
		"{{.HostConfig.CapDrop}} {{.HostConfig.CapAdd}} {{.HostConfig.SecurityOpt}}", id)
}

// Starts the container the way Unraid does from the template, as xmlToCommand does it in
// https://github.com/unraid/webgui/blob/master/emhttp/plugins/dynamix.docker.manager/include/Helpers.php.
func TestUnraidTemplate(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("templates/rusticle.xml")
	if err != nil {
		t.Fatal(err)
	}
	var template struct {
		Repository, Network, Privileged, ExtraParams string
		Config                                       []struct {
			Type    string `xml:",attr"`
			Target  string `xml:",attr"`
			Default string `xml:",attr"`
			Mode    string `xml:",attr"`
		}
	}
	if err := xml.Unmarshal(data, &template); err != nil {
		t.Fatal(err)
	}
	if template.Network != "bridge" || template.Privileged != "false" {
		t.Errorf("network %q, privileged %q", template.Network, template.Privileged)
	}
	args := strings.Fields(template.ExtraParams)
	for _, c := range template.Config {
		host := c.Default
		switch c.Target {
		case "/config":
			if !strings.HasPrefix(host, "/mnt/user/appdata/") {
				t.Errorf("the config folder is %s", host)
			}
			continue // create gives it a volume
		case "/source/photos":
			host = t.TempDir() // the user's choice
		}
		if host == "" {
			continue // Unraid leaves out a path without a folder
		}
		if c.Type == "Port" {
			args = append(args, "-p", "0:"+c.Target+"/"+c.Mode)
			continue
		}
		args = append(args, "-v", host+":"+c.Target+":"+c.Mode)
	}
	id := create(t, append(args, image(t))...)
	docker(t, "start", id)
	waitForHealth(t, id, "healthy")
	if got := settings(t, id); got != exampleSettings {
		t.Errorf("the template sets\n%s, want\n%s", got, exampleSettings)
	}
	mounts := docker(t, "inspect", "-f", "{{range .Mounts}}{{.Destination}} {{.RW}},{{end}}", id)
	if mounts != "/config true,/source/photos false," && mounts != "/source/photos false,/config true," {
		t.Errorf("mounts = %s, want the source read-only and nothing at /restore", mounts)
	}
	if port := docker(t, "port", id); !strings.HasPrefix(port, "8080/tcp") {
		t.Errorf("published ports = %s", port)
	}

	compose := exec.Command("docker", "compose", "config", "--images")
	compose.Env = append(os.Environ(), "RUSTICLE_IMAGE=")
	if out, err := compose.Output(); err != nil || strings.TrimSpace(string(out)) != template.Repository {
		t.Errorf("compose.yaml runs %s, the template %s (%v)", out, template.Repository, err)
	}
}

// typeInto runs a command in a terminal and answers each prompt as it appears.
func typeInto(t *testing.T, command string, answers ...string) (screen string, err error) {
	t.Helper()
	const terminal = "import os, pty, sys; sys.exit(os.waitstatus_to_exitcode(pty.spawn(sys.argv[1:])))"
	cmd := exec.Command("python3", append([]string{"-c", terminal}, strings.Fields(command)...)...)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stuck := time.AfterFunc(time.Minute, func() { cmd.Process.Kill() })
	defer stuck.Stop()
	prompts := 0
	for buf := make([]byte, 4096); ; {
		n, readErr := out.Read(buf)
		screen += string(buf[:n])
		for prompts < min(strings.Count(screen, "not shown: ")+strings.Count(screen, "Repeat it: "), len(answers)) {
			io.WriteString(in, answers[prompts]+"\r")
			prompts++
		}
		if readErr != nil {
			return screen, cmd.Wait()
		}
	}
}

func signIn(t *testing.T, url, password string) int {
	t.Helper()
	res, err := http.Post(url+"/api/session", "application/json", strings.NewReader(fmt.Sprintf(`{"password": %q}`, password)))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestResettingThePassword(t *testing.T) {
	t.Parallel()
	project, id, compose := composeUp(t)
	url := "http://" + compose("port", "rusticle", "8080")
	client := claim(t, id, url)
	updates, err := client.Get(url + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer updates.Body.Close()
	const old, typed, piped = "correct horse battery", "typed at a terminal", "piped into the command"
	owners := func() string { return inside(t, id, "find /config -exec stat -c '%n %u:%g %a' {} + | sort") }
	before := owners()

	// The command from the README and the sign-in page.
	command := "docker compose -p " + project + " exec rusticle rusticle reset-password"
	if screen, err := typeInto(t, command, typed, "something different"); err == nil || !strings.Contains(screen, "was not changed") {
		t.Errorf("two different passwords = %v, %s", err, screen)
	}
	for name, args := range map[string][]string{
		"no input":    {"exec", id, "rusticle", "reset-password"},
		"an argument": {"exec", "-i", id, "rusticle", "reset-password", piped},
	} {
		if out, err := exec.Command("docker", args...).CombinedOutput(); err == nil || strings.Contains(string(out), piped) {
			t.Errorf("%s = %v, %s", name, err, out)
		}
	}
	if status := signIn(t, url, old); status != 204 {
		t.Errorf("the old password after failed resets = %d", status)
	}

	screen, err := typeInto(t, command, typed, typed)
	if err != nil || strings.Contains(screen, typed) || !strings.Contains(screen, "was changed") {
		t.Fatalf("reset = %v, %s", err, screen)
	}
	ended := make(chan struct{})
	go func() { io.Copy(io.Discard, updates.Body); close(ended) }()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Error("an open page still gets live updates")
	}
	if res, err := client.Get(url + "/api/connection"); err != nil || res.StatusCode != 401 {
		t.Errorf("the old session = %v, %v", res, err)
	}
	if was, is := signIn(t, url, old), signIn(t, url, typed); was != 401 || is != 204 {
		t.Errorf("sign in with the old password = %d, the new one = %d", was, is)
	}

	cmd := exec.Command("docker", "exec", "-i", id, "rusticle", "reset-password")
	cmd.Stdin = strings.NewReader(piped + "\n")
	if out, err := cmd.CombinedOutput(); err != nil || signIn(t, url, piped) != 204 {
		t.Errorf("piped reset = %v, %s", err, out)
	}
	if after := owners(); after != before {
		t.Errorf("owners and modes were\n%s\nand are\n%s", before, after)
	}
	log := docker(t, "logs", id)
	for _, secret := range []string{old, typed, piped} {
		if strings.Contains(log, secret) {
			t.Errorf("the log holds a password:\n%s", log)
		}
	}
	if state := docker(t, "inspect", "-f", "{{.State.Running}} {{.RestartCount}}", id); state != "true 0" {
		t.Errorf("the service was disturbed: %s", state)
	}
}

func TestResettingThePasswordAsAnotherUser(t *testing.T) {
	t.Parallel()
	// On every address, as in compose.yaml: Docker 28 picks ports for each address separately, so 127.0.0.1 can get the
	// one that another test's container is about to use.
	id := create(t, "--user", "1000:1000", "-p", "0.0.0.0:0:8080", image(t))
	docker(t, "run", "--quiet", "--rm", "--volumes-from", id, helperImage, "chown", "1000:1000", "/config")
	docker(t, "start", id)
	waitForHealth(t, id, "healthy")
	url := "http://" + docker(t, "port", id, "8080")
	claim(t, id, url)
	cmd := exec.Command("docker", "exec", "-i", id, "rusticle", "reset-password")
	cmd.Stdin = strings.NewReader("another long password")
	if out, err := cmd.CombinedOutput(); err != nil || signIn(t, url, "another long password") != 204 {
		t.Errorf("reset = %v, %s", err, out)
	}
	if others := inside(t, id, "find /config ! -user 1000"); others != "" {
		t.Errorf("not owned by the container's user: %s", others)
	}
}

func TestDockerReportsUnhealthyService(t *testing.T) {
	t.Parallel()
	id := create(t, "--health-interval=1s", image(t))
	docker(t, "start", id)
	waitForHealth(t, id, "healthy")
	inside(t, id, "rm /config/rusticle.db")
	waitForHealth(t, id, "unhealthy")
}

func TestContainerRefusesNewerDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rusticle.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA user_version = 999"); err != nil {
		t.Fatal(err)
	}
	id := create(t, image(t))
	docker(t, "cp", path, id+":/config/rusticle.db")
	out, err := exec.Command("docker", "start", "-a", id).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "newer version of Rusticle") {
		t.Errorf("start = %v, %s; want a failure that names the newer version", err, out)
	}
}

// The checks above are only worth something if they can fail.

func TestMemoryCheckCatchesLargeProcess(t *testing.T) {
	t.Parallel()
	id := create(t, helperImage, "sh", "-c", "x=$(head -c 60000000 /dev/zero | tr '\\0' a); echo ready; sleep 600; echo $x")
	docker(t, "start", id)
	for range 100 {
		if docker(t, "logs", id) == "ready" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if kib := residentKiB(t, id); kib <= maxIdleKiB {
		t.Errorf("a process holding 60 MB measured %d KiB", kib)
	}
}

func TestIdleCheckCatchesWrites(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		command string
		want    []string
	}{
		"config": {"echo x >>/config/x", []string{"config", "process"}},
		"layer":  {"echo x >/file$((n+=1))", []string{"layer", "process"}},
		"log":    {"echo x", []string{"log"}},
		"none":   {":", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			id := create(t, helperImage, "sh", "-c", "while sleep 1; do "+c.command+"; done")
			docker(t, "start", id)
			if got := writesDuring(t, id, func() { time.Sleep(3 * time.Second) }); !slices.Equal(got, c.want) {
				t.Errorf("writes found in %v, want %v", got, c.want)
			}
		})
	}
}
