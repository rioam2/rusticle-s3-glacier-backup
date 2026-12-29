//go:build container

// These tests check the built image. Build it first, then:
//
//	RUSTICLE_IMAGE=<image> go test -tags container -count=1 .
package main

import (
	"bufio"
	"database/sql"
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

// TestComposeService checks the container the way compose.yaml runs it.
func TestComposeService(t *testing.T) {
	t.Parallel()
	project := fmt.Sprintf("rusticle-test-%d", time.Now().UnixNano())
	compose := func(args ...string) string {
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
	id := compose("ps", "-q", "rusticle")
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
