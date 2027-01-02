//go:build container

// These tests check what needs a real container: a full disk, and a service that is killed. Build the image first, then:
//
//	RUSTICLE_IMAGE=<image> go test -tags container -count=1 -run TestContainer ./internal/service
package service_test

import (
	"crypto/rand"
	"fmt"
	"net"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const helperImage = "alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2"

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// container is the image with a config folder of its own, which a second container can see too.
type container struct {
	id, helper string
	url        string
	l          local
	hook       *receiver
}

// inContainer sets up a plan as every other test does, and then moves the config folder into a container
// with the rights from compose.yaml. disk is what holds the folder there, as options for a Docker volume.
func inContainer(t *testing.T, script string, disk ...string) container {
	t.Helper()
	image := os.Getenv("RUSTICLE_IMAGE")
	if image == "" {
		t.Fatal("set RUSTICLE_IMAGE to the image to check")
	}
	aws, hook, c := startStandIn(t), startReceiver(t), newClock()
	c.Advance(time.Since(c.Now())) // the container has the real time
	i, s, o, l := launchAlerting(t, aws, c, script, "A")
	i.setWebhook(t, hook.address)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	volume := docker(t, append([]string{"volume", "create"}, disk...)...)
	// Keeps the volume mounted, because a disk in memory is empty once nobody uses it.
	helper := docker(t, "run", "--quiet", "-d", "--init", "-v", volume+":/config", "-v", l.dir+":"+l.dir, helperImage, "sleep", "infinity")
	docker(t, "cp", o.ConfigDir+"/.", helper+":/config")
	docker(t, "exec", helper, "chown", "-R", "0:0", "/config")
	// The image has no shell, which the stand-in for rustic needs.
	bin := t.TempDir()
	loader := docker(t, "exec", helper, "sh", "-c", "echo /lib/ld-musl-*.so.1")
	docker(t, "cp", helper+":/bin/busybox", bin+"/busybox")
	docker(t, "cp", helper+":"+loader, bin+"/loader")

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	free.Close()
	args := []string{"create", "--quiet", "--network", "host", "-v", volume + ":/config",
		"--cap-drop", "ALL", "--cap-add", "CHOWN", "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER", "--security-opt", "no-new-privileges:true",
		"-v", bin + "/loader:" + loader + ":ro", "-v", l.dir + ":" + l.dir, "-v", o.SourceDir + ":" + o.SourceDir + ":ro", "-v", rusticPath + ":" + rusticPath + ":ro"}
	for _, name := range []string{"sh", "sleep", "dirname"} {
		args = append(args, "-v", bin+"/busybox:/bin/"+name+":ro")
	}
	id := docker(t, append(args, image, "-listen", address, "-source", o.SourceDir, "-rustic", o.Rustic, "-aws-endpoint", aws.URL)...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log of the container:\n%s", docker(t, "logs", id))
		}
		docker(t, "rm", "-f", id)
		// The container ran as root, so its files can't be removed by this test.
		docker(t, "exec", helper, "chown", "-R", fmt.Sprint(os.Getuid()), l.dir)
		docker(t, "rm", "-f", helper)
		docker(t, "volume", "rm", volume)
	})
	return container{id, helper, "http://" + address, l, hook}
}

// start starts the container and signs in.
func (c container) start(t *testing.T) *instance {
	t.Helper()
	docker(t, "start", c.id)
	i := &instance{url: c.url, log: &logBuffer{}}
	i.Jar, _ = cookiejar.New(nil)
	waitFor(t, "the container to answer", func() bool {
		res, err := i.Get(c.url + "/api/health")
		if err == nil {
			res.Body.Close()
		}
		return err == nil
	})
	if status := i.send(t, "POST", "/api/session", body{"password": password}).status; status != 204 {
		t.Fatalf("sign in = %d", status)
	}
	return i
}

func (c container) backups(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(c.l.dir, "arguments"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count(string(data), " backup ")
}

// fill leaves no byte free in the config folder.
func (c container) fill(t *testing.T) (free func()) {
	t.Helper()
	docker(t, "exec", c.helper, "sh", "-c", "! cat /dev/zero >/config/fill 2>/dev/null && ! echo x >>/config/fill")
	return func() { docker(t, "exec", c.helper, "rm", "/config/fill") }
}

// waitForAlert waits longer than the minute after which the service looks at its database during a run.
func (c container) waitForAlert(t *testing.T, event string) webhookAlert {
	t.Helper()
	for deadline := time.Now().Add(100 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		for _, a := range c.hook.alerts() {
			if a.Event == event {
				return a
			}
		}
	}
	t.Fatalf("alerts = %+v, want one about %s", c.hook.alerts(), event)
	return webhookAlert{}
}

func TestContainerKilledDuringABackupCatchesUp(t *testing.T) {
	t.Parallel()
	c := inContainer(t, wait)
	release := c.l.hold(t)
	defer release()
	i := c.start(t)
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return c.backups(t) == 1 })
	docker(t, "kill", "--signal", "KILL", c.id)
	i = c.start(t)
	if a := c.waitForAlert(t, "run"); a.Run != id || a.Result != "interrupted" {
		t.Errorf("alert = %+v", a)
	}
	if r := i.run(t, id); r.Result != "interrupted" || r.Snapshot != "" {
		t.Errorf("run that was cut off = %+v", r)
	}
	waitFor(t, "the plan to run again", func() bool { return c.backups(t) == 2 })
	// Long enough to look at the progress, which needs the right to read what rustic has read and written.
	time.Sleep(65 * time.Second)
	if log := docker(t, "logs", c.id); strings.Contains(log, "can't tell whether it goes on") {
		t.Errorf("the service can't see progress:\n%s", log)
	}
	release()
	if r := i.finish(t, id+1); r.Result != "succeeded" || r.Snapshot == "" {
		t.Errorf("run that catches up = %+v", r)
	}
	if n := c.backups(t); n != 2 {
		t.Errorf("%d backups, want one more", n)
	}
}

var smallDisk = []string{"--opt", "type=tmpfs", "--opt", "device=tmpfs", "--opt", "o=size=4m,mode=700"}

func TestContainerWithAFullDiskStartsNoBackup(t *testing.T) {
	t.Parallel()
	c := inContainer(t, wait, smallDisk...)
	free := c.fill(t)
	i := c.start(t)
	if status := i.api(t, "POST", "/api/plans/1/runs", nil, nil); status != 500 {
		t.Errorf("run = %d, want a refusal", status)
	}
	if a := c.waitForAlert(t, "database"); !strings.Contains(a.Text, "full") {
		t.Errorf("alert = %+v", a)
	}
	if status := i.health(t); status != 503 {
		t.Errorf("health = %d", status)
	}
	if n := c.backups(t); n != 0 {
		t.Errorf("%d backups without a record", n)
	}
	free()
	waitFor(t, "the service to go on", func() bool { return i.health(t) == 200 })
	if r := i.finish(t, i.startRun(t, 1)); r.Result != "succeeded" {
		t.Errorf("run afterwards = %+v", r)
	}
	if n := len(c.hook.alerts()); n != 1 {
		t.Errorf("%d alerts, want one", n)
	}
}

func TestContainerWhoseDiskFillsDuringABackup(t *testing.T) {
	t.Parallel()
	c := inContainer(t, wait, smallDisk...)
	release := c.l.hold(t)
	defer release()
	i := c.start(t)
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return c.backups(t) == 1 })
	free := c.fill(t)
	c.waitForAlert(t, "database") // while it runs
	if status := i.health(t); status != 503 {
		t.Errorf("health = %d", status)
	}
	release()
	waitFor(t, "the end of the run", func() bool { return strings.Contains(docker(t, "logs", c.id), "but this can't be saved") })
	if r := i.run(t, id); r.Result != "running" || r.Snapshot != "" {
		t.Errorf("run that can't be saved = %+v", r)
	}
	free()
	if r := i.finish(t, id); r.Result == "running" {
		t.Errorf("run once it can be saved = %+v", r)
	}
	waitFor(t, "a healthy service", func() bool { return i.health(t) == 200 })
}

// The only test against the real Docker, through the proxy that the guide sets up.
func TestContainerStopsOthersThroughTheProxyFromTheGuide(t *testing.T) {
	t.Parallel()
	guide, err := os.ReadFile("../../docs/guides/stop-containers.md")
	if err != nil {
		t.Fatal(err)
	}
	image := regexp.MustCompile(`image: (\S+)`).FindSubmatch(guide)
	rules := regexp.MustCompile(`(?m)^      - (-\S+)$`).FindAllSubmatch(guide, -1)
	if image == nil || len(rules) != 4 {
		t.Fatalf("the guide has the image %q and the rules %q", image, rules)
	}
	id := strings.ToLower(rand.Text()[:8])
	run := func(name string, args ...string) {
		t.Helper()
		docker(t, append([]string{"run", "--quiet", "-d", "--init", "--name", id + name}, args...)...)
		t.Cleanup(func() { docker(t, "rm", "-f", id+name) })
	}
	proxy := []string{"--user", "0:0", "-v", "/var/run/docker.sock:/var/run/docker.sock:ro", "-p", "127.0.0.1:0:2375", string(image[1])}
	for _, rule := range rules {
		proxy = append(proxy, strings.Replace(string(rule[1]), "-allowfrom=rusticle", "-allowfrom=0.0.0.0/0", 1))
	}
	run("-proxy", proxy...)
	project := []string{"--label", "com.docker.compose.project=" + id}
	run("-db", append(project, "--label", "com.docker.compose.service=db", helperImage, "sleep", "infinity")...)
	run("-vpn", append(project, "--label", "com.docker.compose.service=vpn", "--label", "com.docker.compose.depends_on=db:service_started:false", helperImage, "sleep", "infinity")...)
	run("-torrent", "--network", "container:"+id+"-vpn", helperImage, "sleep", "infinity")
	run("-other", helperImage, "sleep", "infinity")

	c := inContainer(t, wait)
	release := c.l.hold(t)
	defer release()
	i := c.start(t)
	endpoint := "tcp://" + docker(t, "port", id+"-proxy", "2375")
	if a := i.testDocker(t, endpoint); a.Problem != "" || a.Unrestricted || a.Containers < 5 {
		t.Fatalf("test of the endpoint = %+v", a)
	}
	if status := i.api(t, "PUT", "/api/docker", map[string]string{"endpoint": endpoint}, nil); status != 204 {
		t.Fatalf("save the endpoint = %d", status)
	}
	own := strings.TrimPrefix(docker(t, "inspect", "-f", "{{.Name}}", c.id), "/")
	offered := map[string]string{}
	for _, o := range i.offers(t).Containers {
		offered[o.Name] = fmt.Sprintf("running %t, proxy %t, network of %s", o.Running, o.Proxy, strings.TrimPrefix(o.NetworkOf, id))
	}
	if _, itself := offered[own]; itself || offered[id+"-torrent"] != "running true, proxy false, network of -vpn" || offered[id+"-proxy"] != "running true, proxy true, network of " {
		t.Errorf("offered = %q, want all but %s", offered, own)
	}
	i.edit(t, 1, map[string]any{"containers": []string{id + "-db", id + "-vpn"}})

	state := func() (states string) {
		for _, name := range []string{"-db", "-vpn", "-torrent", "-other"} {
			states += docker(t, "inspect", "-f", "{{.State.Running}} ", id+name)
		}
		return strings.TrimSpace(states)
	}
	run1 := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return c.backups(t) == 1 })
	if got := state(); got != "falsefalsefalsetrue" {
		t.Errorf("running during the backup = %s, want only the last", got)
	}
	release()
	r := i.finish(t, run1)
	if got := state(); got != "truetruetruetrue" || r.Result != "succeeded" {
		t.Errorf("running after the backup = %s, run = %+v", got, r)
	}
	var order []string
	for _, c := range r.Containers {
		order = append(order, strings.TrimPrefix(c.Name, id))
	}
	if got := strings.Join(order, " "); got != "-torrent -vpn -db" {
		t.Errorf("stopped in the order %s", got)
	}

	release = c.l.hold(t)
	defer release()
	run2 := i.startRun(t, 1)
	waitFor(t, "rustic to start again", func() bool { return c.backups(t) == 2 })
	docker(t, "kill", "--signal", "KILL", c.id)
	if got := state(); got != "falsefalsefalsetrue" {
		t.Errorf("running after the crash = %s, want only the last", got)
	}
	i = c.start(t)
	waitFor(t, "all containers to run", func() bool { return state() == "truetruetruetrue" })
	if r := i.run(t, run2); r.Result != "interrupted" {
		t.Errorf("run that was cut off = %+v", r)
	}
	// It has the network of the new start, and not the one that is gone.
	if networks := docker(t, "exec", id+"-torrent", "ip", "-o", "address"); !strings.Contains(networks, "eth0") {
		t.Errorf("networks of the dependent = %s", networks)
	}
}
