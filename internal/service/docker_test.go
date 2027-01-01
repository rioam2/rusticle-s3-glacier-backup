package service_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

// fakeContainer is a container of the stand-in. Network is its network mode, as Docker stores it.
type fakeContainer struct {
	Name, State, Network, IP string
	Labels                   map[string]string
}

func (c fakeContainer) id() string { return fmt.Sprintf("%x", sha256.Sum256([]byte(c.Name+c.Network))) }

// standInDocker answers as Docker 29 does to the three calls that Rusticle makes.
type standInDocker struct {
	*httptest.Server
	mu         sync.Mutex
	containers []*fakeContainer
	calls      []string       // such as "stop app", without those about containers that don't exist
	answers    map[string]int // what it answers to a call instead of doing it
	before     func(call string)
	cancel     func()
	raw        bool // also lets Rusticle create containers
}

func startDocker(t *testing.T, containers ...*fakeContainer) *standInDocker {
	t.Helper()
	d := &standInDocker{containers: containers, answers: map[string]int{}}
	d.Server = httptest.NewServer(http.HandlerFunc(d.answer))
	t.Cleanup(d.Close)
	return d
}

func (d *standInDocker) endpoint() string { return "tcp://" + d.Listener.Addr().String() }

func (d *standInDocker) set(change func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change()
}

// called returns what was stopped and started so far, in order, and forgets it.
func (d *standInDocker) called() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	calls := d.calls
	d.calls = nil
	return calls
}

func (d *standInDocker) state(name string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.containers {
		if c.Name == name {
			return c.State
		}
	}
	return "gone"
}

func (d *standInDocker) remove(name string) {
	d.containers = slices.DeleteFunc(d.containers, func(c *fakeContainer) bool { return c.Name == name })
}

func (d *standInDocker) answer(w http.ResponseWriter, r *http.Request) {
	say := func(status int, message string) { w.WriteHeader(status); fmt.Fprintf(w, `{"message":%q}`, message) }
	if r.Method == "GET" && r.URL.Path == "/containers/json" && r.URL.Query().Get("all") == "true" {
		d.mu.Lock()
		defer d.mu.Unlock()
		if status := d.answers["list"]; status != 0 {
			say(status, "no list")
			return
		}
		list := []map[string]any{}
		for _, c := range d.containers {
			list = append(list, map[string]any{"Id": c.id(), "Names": []string{"/other/alias", "/" + c.Name}, "State": c.State, "Labels": c.Labels,
				"HostConfig": map[string]string{"NetworkMode": c.Network}, "NetworkSettings": map[string]any{"Networks": map[string]any{"home": map[string]string{"IPAddress": c.IP}}}})
		}
		json.NewEncoder(w).Encode(list)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/containers/create" && d.raw {
		say(400, "invalid JSON: EOF")
		return
	}
	id, verb, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/containers/"), "/")
	if r.Method != "POST" || verb != "start" && verb != "stop" {
		say(403, "Forbidden")
		return
	}
	d.mu.Lock()
	n := slices.IndexFunc(d.containers, func(c *fakeContainer) bool { return c.id() == id })
	if n < 0 {
		defer d.mu.Unlock()
		if status := d.answers[verb]; status != 0 {
			say(status, "Forbidden")
		} else {
			say(404, "No such container: "+id)
		}
		return
	}
	c := d.containers[n]
	call := verb + " " + c.Name
	d.calls = append(d.calls, call)
	before := d.before
	d.mu.Unlock()
	if before != nil {
		before(call)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if status := d.answers[call]; status != 0 {
		say(status, "it broke")
		return
	}
	want := map[string]string{"start": "running", "stop": "exited"}[verb]
	if c.State == want {
		w.WriteHeader(304)
		return
	}
	if parent, shares := strings.CutPrefix(c.Network, "container:"); shares && verb == "start" {
		n := slices.IndexFunc(d.containers, func(p *fakeContainer) bool { return p.id() == parent || p.Name == parent })
		if n < 0 {
			say(500, "joining network namespace of container: No such container: "+parent)
			return
		} else if d.containers[n].State != "running" {
			say(409, "cannot join network namespace of a non running container: container "+parent+" is exited")
			return
		}
	}
	c.State = want
	w.WriteHeader(204)
}

func running(name string) *fakeContainer { return &fakeContainer{Name: name, State: "running"} }

// sharing is a container with the network of another.
func sharing(name, network string) *fakeContainer {
	return &fakeContainer{Name: name, State: "running", Network: "container:" + network}
}

// stops makes a plan stop containers, through an endpoint that is supplied if it wasn't.
func (i *instance) stops(t *testing.T, d *standInDocker, plan int, names ...string) {
	t.Helper()
	if status := i.api(t, "PUT", "/api/docker", map[string]string{"endpoint": d.endpoint()}, nil); status != 204 {
		t.Fatalf("save the endpoint = %d", status)
	}
	i.edit(t, plan, map[string]any{"containers": names})
}

func TestContainersStopDependentsFirstAndStartInReverse(t *testing.T) {
	t.Parallel()
	vpn, db := running("vpn"), running("db")
	db.Labels = map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "database"}
	app := running("app")
	app.Labels = map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "app", "com.docker.compose.depends_on": "cache:service_healthy:true,database:service_started:false"}
	elsewhere := running("elsewhere")
	elsewhere.Labels = map[string]string{"com.docker.compose.project": "other", "com.docker.compose.service": "x", "com.docker.compose.depends_on": "database:service_started:false"}
	for name, c := range map[string]struct {
		containers []*fakeContainer
		stop       []string
		want       string // the calls
		log        string // part of the run's log
	}{
		"by name": {[]*fakeContainer{vpn, sharing("torrent", "vpn")}, []string{"vpn", "torrent"}, "stop torrent, stop vpn, start vpn, start torrent", "2 containers stopped"},
		"by full ID, and a chain": {[]*fakeContainer{sharing("cc", sharing("bb", running("aa").id()).id()), running("aa"), sharing("bb", running("aa").id())}, []string{"aa", "bb", "cc"},
			"stop cc, stop bb, stop aa, start aa, start bb, start cc", "3 containers stopped"},
		"by shortened ID": {[]*fakeContainer{running("aa"), sharing("bb", running("aa").id()[:12])}, []string{"aa", "bb"}, "stop bb, stop aa, start aa, start bb", ""},
		// The name comes first, also if it looks like the ID of another.
		"by a name that looks like an ID": {[]*fakeContainer{running("aa"), running(running("aa").id()[:12]), sharing("bb", running("aa").id()[:12])}, []string{"bb", running("aa").id()[:12]},
			"stop bb, stop " + running("aa").id()[:12] + ", start " + running("aa").id()[:12] + ", start bb", ""},
		// Otherwise it runs on without a network after the backup.
		"a dependent that was not chosen": {[]*fakeContainer{vpn, sharing("torrent", "vpn"), running("other")}, []string{"vpn"}, "stop torrent, stop vpn, start vpn, start torrent", "torrent"},
		"only the dependent":              {[]*fakeContainer{vpn, sharing("torrent", "vpn")}, []string{"torrent"}, "stop torrent, start torrent", "1 container stopped"},
		"of a Compose project":            {[]*fakeContainer{db, elsewhere, app}, []string{"app", "db"}, "stop app, stop db, start db, start app", ""},
		"a loop":                          {[]*fakeContainer{sharing("aa", "bb"), sharing("bb", "aa")}, []string{"aa"}, "stop aa, stop bb", ""},
		"stopped and missing ones": {[]*fakeContainer{{Name: "off", State: "exited"}, {Name: "paused", State: "paused"}, vpn}, []string{"off", "paused", "vpn", "gone"},
			"stop vpn, start vpn", "WARN gone was not found"},
		"none that runs": {[]*fakeContainer{{Name: "off", State: "exited"}}, []string{"off"}, "", "off does not run"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var own []*fakeContainer // the cases share some
			for _, c := range c.containers {
				own = append(own, new(*c))
			}
			d := startDocker(t, own...)
			i, _, _, _ := planned(t, "")
			i.stops(t, d, 1, c.stop...)
			r := i.backUp(t, 1)
			if r.Result != "succeeded" {
				t.Errorf("run = %+v", r)
			}
			if got := strings.Join(d.called(), ", "); got != c.want && name != "a loop" || name == "a loop" && len(r.Containers) != 2 {
				t.Errorf("calls = %s, want %s", got, c.want)
			}
			if _, text := i.fullLog(t, r.ID); !strings.Contains(text, c.log) {
				t.Errorf("log without %q:\n%s", c.log, text)
			}
		})
	}
}

type dockerTest struct {
	Problem, Error string
	Containers     int
	Unrestricted   bool
}

func (i *instance) testDocker(t *testing.T, endpoint string) (a dockerTest) {
	t.Helper()
	i.api(t, "POST", "/api/docker/test", map[string]string{"endpoint": endpoint}, &a)
	return a
}

type offer struct {
	On         bool
	Problem    string
	Containers []struct {
		Name, NetworkOf string
		Running, Proxy  bool
		Needs           []string
	}
}

func (i *instance) offers(t *testing.T) (o offer) {
	t.Helper()
	if status := i.api(t, "GET", "/api/containers", nil, &o); status != 200 {
		t.Fatalf("containers = %d", status)
	}
	return o
}

func TestStoppingContainersIsOffWithoutAnEndpoint(t *testing.T) {
	t.Parallel()
	d := startDocker(t, running("db"))
	i, _, _, _ := planned(t, "")
	if o := i.offers(t); o.On || len(o.Containers) != 0 {
		t.Errorf("offered without an endpoint = %+v", o)
	}
	var a planAnswer
	if status := i.api(t, "PUT", "/api/plans/1", map[string]any{"containers": []string{"db"}}, &a); status != 400 || !strings.Contains(a.Errors["containers"], "Docker access is off") {
		t.Errorf("choose a container without an endpoint = %d %+v", status, a)
	}
	i.stops(t, d, 1, "db", "db")
	if got := i.plans(t)[0].Containers; !slices.Equal(got, []string{"db"}) {
		t.Errorf("containers = %q", got)
	}
	if status := i.api(t, "PUT", "/api/plans/1", map[string]any{"containers": []string{"db/../x"}}, &a); status != 400 || a.Errors["containers"] == "" {
		t.Errorf("a name that Docker doesn't allow = %d %+v", status, a)
	}

	// Turned off again. The plan keeps its list and can be edited, but makes no backup that only seems consistent.
	if status := i.api(t, "PUT", "/api/docker", map[string]any{"endpoint": nil}, nil); status != 204 {
		t.Fatalf("turn it off = %d", status)
	}
	i.edit(t, 1, map[string]string{"name": "Renamed"})
	r := i.backUp(t, 1)
	if r.Result != "failed" || !strings.Contains(r.Problem.Text, "no access to Docker") || !strings.Contains(r.Problem.Text, "stored backups are not affected") || len(d.called()) != 0 {
		t.Errorf("run = %+v", r)
	}
	i.edit(t, 1, map[string]any{"containers": []string{}})
	if r := i.backUp(t, 1); r.Result != "succeeded" {
		t.Errorf("run that stops nothing = %+v", r)
	}
}

func TestADependentOfComposeIsListedOnce(t *testing.T) {
	t.Parallel()
	vpn, torrent := running("vpn"), sharing("torrent", "vpn")
	vpn.Labels = map[string]string{"com.docker.compose.project": "media", "com.docker.compose.service": "vpn"}
	// What Compose writes for network_mode: "service:vpn".
	torrent.Labels = map[string]string{"com.docker.compose.project": "media", "com.docker.compose.service": "torrent", "com.docker.compose.depends_on": "vpn:service_started:true"}
	i, _, _, _ := planned(t, "")
	i.stops(t, startDocker(t, vpn, torrent), 1, "vpn")
	if o := i.offers(t); len(o.Containers) != 2 || !slices.Equal(o.Containers[0].Needs, []string{"vpn"}) {
		t.Errorf("offered = %+v", o.Containers)
	}
}

func TestADockerEndpointIsTested(t *testing.T) {
	t.Parallel()
	d := startDocker(t, running("db"), running("app"))
	i, _, _, _ := planned(t, "")
	for _, endpoint := range []string{"", "socket-proxy:2375", "tcp://socket-proxy", "ssh://nas:22", "unix://docker.sock", "tcp://user:secret@proxy:2375", "tcp://proxy:2375/v1.40"} {
		if a := i.testDocker(t, endpoint); !strings.Contains(a.Error, "tcp://socket-proxy:2375") {
			t.Errorf("test %q = %+v", endpoint, a)
		}
		if status := i.api(t, "PUT", "/api/docker", map[string]string{"endpoint": endpoint}, nil); status != 400 {
			t.Errorf("save %q = %d", endpoint, status)
		}
	}
	if a := i.testDocker(t, " "+d.endpoint()+"/ "); a != (dockerTest{Containers: 2}) {
		t.Errorf("a restricted proxy = %+v", a)
	}
	d.set(func() { d.raw = true })
	if a := i.testDocker(t, d.endpoint()); !a.Unrestricted || a.Problem != "" {
		t.Errorf("the raw socket = %+v", a)
	}
	for _, do := range []string{"list", "start", "stop"} {
		d.set(func() { clear(d.answers); d.answers[do] = 403 })
		if a := i.testDocker(t, d.endpoint()); !strings.Contains(a.Problem, "refuses to "+do+" containers") {
			t.Errorf("a proxy that refuses to %s = %+v", do, a)
		}
	}
	d.Close()
	if a := i.testDocker(t, d.endpoint()); !strings.Contains(a.Problem, "could not be reached") {
		t.Errorf("nothing at the endpoint = %+v", a)
	}
	if calls := d.called(); calls != nil {
		t.Errorf("the test stopped or started containers: %q", calls)
	}
}

func TestRusticleAndItsProxyAreNeverStopped(t *testing.T) {
	t.Parallel()
	rusticle, proxy, vpn := running("rusticle"), running("socket-proxy"), running("vpn")
	proxy.IP = "127.0.0.1" // where the stand-in answers
	for name, c := range map[string]struct {
		containers []*fakeContainer
		own        *fakeContainer // whose /etc/hostname Rusticle sees
		offered    string
		stop, want string
	}{
		"itself":                         {[]*fakeContainer{rusticle, running("db")}, rusticle, "db", "rusticle", "Rusticle itself"},
		"a sidecar of its own":           {[]*fakeContainer{rusticle, sharing("sidecar", "rusticle"), running("db")}, rusticle, "db", "sidecar", "shares a network with it"},
		"a network that it shares":       {[]*fakeContainer{vpn, sharing("backup", "vpn"), sharing("torrent", "vpn"), running("db")}, vpn, "db", "vpn", "shares a network with it"},
		"its proxy":                      {[]*fakeContainer{rusticle, proxy, running("db")}, rusticle, "db, socket-proxy (proxy)", "socket-proxy", "reaches Docker through socket-proxy"},
		"the network that its proxy has": {[]*fakeContainer{rusticle, {Name: "vpn", State: "running", IP: "127.0.0.1"}, sharing("proxy", "vpn")}, rusticle, "proxy (proxy), vpn (proxy)", "vpn", "reaches Docker through"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := startDocker(t, c.containers...)
			o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "a/file")
			o.Container = c.own.id()
			o, l := withRepository(t, o, "")
			i := ready(t, o)
			i.createPlan(t, plan{Name: "A", Folders: []string{o.SourceDir + "/a"}, StorageClass: "GLACIER"})
			i.stops(t, d, 1, c.stop)
			var offered []string
			for _, c := range i.offers(t).Containers {
				if c.Proxy {
					c.Name += " (proxy)"
				}
				offered = append(offered, c.Name)
			}
			if got := strings.Join(offered, ", "); got != c.offered {
				t.Errorf("offered %s, want %s", got, c.offered)
			}
			r := i.backUp(t, 1)
			if r.Result != "failed" || !strings.Contains(r.Problem.Text, c.want) || d.called() != nil || strings.Contains(l.arguments(t), " backup ") {
				t.Errorf("run = %+v, want a refusal before anything is stopped", r)
			}
		})
	}
}

// The list has to be there for a later start of Rusticle before anything is down.
func TestTheListIsSavedBeforeTheFirstContainerStops(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, _, o, l := launchAlerting(t, aws, c, "", "A")
	d := startDocker(t, running("db"), sharing("app", "db"))
	i.stops(t, d, 1, "db", "app")
	saved := make(chan string, 1)
	d.set(func() {
		d.before = func(call string) {
			if call != "stop app" {
				return
			}
			db := openDB(t, o.ConfigDir+"/rusticle.db")
			defer db.Close()
			var list string
			err := db.QueryRow("SELECT group_concat(concat_ws(' ', position, name, container = ?, coalesce(network_of, '-'), coalesce(started_at, 'down')), ', ') FROM stopped_containers", running("db").id()).Scan(&list)
			saved <- fmt.Sprint(list, err)
		}
	})
	r := i.backUp(t, 1)
	if got := <-saved; got != "0 app 0 1 down, 1 db 1 - down<nil>" {
		t.Errorf("list when the first one stops = %s", got)
	}
	if r.Result != "succeeded" || len(r.Containers) != 2 || r.Containers[0].Name != "app" || r.Containers[1].Name != "db" ||
		r.Containers[1].StartedAt == nil || *r.Containers[1].StartedAt != c.Now().Unix() || r.Containers[1].StoppedAt != c.Now().Unix() {
		t.Errorf("run = %+v", r)
	}

	// The database accepts the start of the run, but not the list.
	edit(t, o.ConfigDir+"/rusticle.db", "CREATE TRIGGER full BEFORE INSERT ON stopped_containers BEGIN SELECT RAISE(ABORT, 'disk full'); END")
	d.called()
	ran := strings.Count(l.arguments(t), " backup ")
	r = i.backUp(t, 1)
	if r.Result != "failed" || d.called() != nil || strings.Count(l.arguments(t), " backup ") != ran {
		t.Errorf("run without a list = %+v, want nothing stopped or copied", r)
	}
}

func TestContainersStartAgainHoweverTheBackupEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		script       string
		during       func(t *testing.T, i *instance, s *service.Service, d *standInDocker)
		answer       func(d *standInDocker)
		result, says string
		want         string
	}{
		"a failed backup": {script: "if [ $backup ]; then exit 1; fi", result: "failed", says: "ended with an error", want: "stop app, stop db, start db, start app"},
		"a cancelled one": {script: wait, during: func(t *testing.T, i *instance, _ *service.Service, _ *standInDocker) { i.cancel(t, 1) },
			result: "cancelled", want: "stop app, stop db, start db, start app"},
		"a stop of Rusticle": {script: wait, during: func(t *testing.T, _ *instance, s *service.Service, _ *standInDocker) {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}, result: "interrupted", want: "stop app, stop db, start db, start app"},
		"a container that doesn't stop": {answer: func(d *standInDocker) { d.answers["stop db"] = 500 }, result: "failed", says: "db could not be stopped. Docker says: it broke",
			want: "stop app, stop db, start db, start app"},
		"a cancel while containers stop": {answer: func(d *standInDocker) {
			d.before = func(call string) {
				if call == "stop app" {
					d.cancel()
				}
			}
		}, result: "cancelled", want: "stop app, start app"},
		"a container that is gone": {answer: func(d *standInDocker) {
			d.before = func(call string) {
				if call == "stop app" {
					d.set(func() { d.remove("app") })
				}
			}
			d.answers["stop app"] = 404
		}, result: "succeeded", want: "stop app, stop db, start db"},
		"a container that stopped by itself": {answer: func(d *standInDocker) { d.answers["stop app"] = 304 }, result: "succeeded", want: "stop app, stop db, start db"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			i, s, o, l := launchAlerting(t, startStandIn(t), newClock(), c.script, "A")
			d := startDocker(t, running("db"), sharing("app", "db"))
			d.cancel = func() { i.cancel(t, 1) }
			if c.answer != nil {
				d.set(func() { c.answer(d) })
			}
			i.stops(t, d, 1, "db", "app")
			release := l.hold(t)
			defer release()
			i.startRun(t, 1)
			if c.during != nil {
				waitFor(t, "rustic to start", func() bool { return strings.Contains(l.argumentsSoFar(), " backup ") })
				c.during(t, i, s, d)
			}
			if c.result == "interrupted" {
				if d.state("app") != "running" || d.state("db") != "running" {
					t.Error("the containers are down after Rusticle stopped")
				}
				i = again(t, o)
			}
			r := i.finish(t, 1)
			if r.Result != c.result || c.says != "" && !strings.Contains(r.Problem.Text, c.says) {
				t.Errorf("run = %+v %+v, want it %s with %q", r, r.Problem, c.result, c.says)
			}
			if got := strings.Join(d.called(), ", "); got != c.want {
				t.Errorf("calls = %s, want %s", got, c.want)
			}
			if stopped := strings.Count(c.want, "start "); len(r.Containers) != stopped {
				t.Errorf("containers = %+v, want the %d that were stopped", r.Containers, stopped)
			}
			for _, c := range r.Containers {
				if c.StartedAt == nil || c.Problem != "" {
					t.Errorf("%+v, want it started again", c)
				}
			}
		})
	}
}

func TestContainersStartBeforeTheNextBackup(t *testing.T) {
	t.Parallel()
	i, _, _, l := launchAlerting(t, startStandIn(t), newClock(), wait, "A", "B")
	d := startDocker(t, running("db"))
	i.stops(t, d, 1, "db")
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	i.queue(t, 2)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.argumentsSoFar(), " backup ") })
	if r := i.run(t, 1); len(r.Containers) != 1 || r.Containers[0].StartedAt != nil || d.state("db") != "exited" {
		t.Errorf("while it runs = %+v, db is %s", r.Containers, d.state("db"))
	}
	var backups int
	d.set(func() { d.before = func(string) { backups = strings.Count(l.argumentsSoFar(), " backup ") } })
	release()
	waitFor(t, "B to start", func() bool { return len(i.runsOf(t, 2)) == 1 })
	i.finish(t, 2)
	if got := d.called(); !slices.Equal(got, []string{"stop db", "start db"}) || backups != 1 {
		t.Errorf("calls = %q, the last one after %d backups started, want 1", got, backups)
	}
}

func TestAContainerThatDoesNotStartIsReportedWithThoseThatNeedIt(t *testing.T) {
	t.Parallel()
	i, _, _, _ := planned(t, "")
	d := startDocker(t, running("vpn"), sharing("torrent", "vpn"), sharing("indexer", "torrent"), running("db"))
	i.stops(t, d, 1, "vpn", "db")
	d.set(func() { d.answers["start vpn"] = 500 })
	r := i.backUp(t, 1)
	if r.Result != "succeeded" || r.Problem != nil {
		t.Errorf("run = %+v, want its own result", r)
	}
	problems := map[string]string{}
	for _, c := range r.Containers {
		problems[c.Name] = c.Problem
		if (c.StartedAt == nil) != (c.Problem != "") {
			t.Errorf("%+v, want either a start or a problem", c)
		}
	}
	if len(problems) != 4 || problems["vpn"] != "Docker says: it broke." || !strings.Contains(problems["torrent"], "network of vpn") || !strings.Contains(problems["indexer"], "network of torrent") || problems["db"] != "" {
		t.Errorf("problems = %q", problems)
	}
	for _, call := range d.called() {
		if call == "start torrent" || call == "start indexer" {
			t.Errorf("%s, although its network is gone", call)
		}
	}
	if _, text := i.fullLog(t, r.ID); !strings.Contains(text, "ERROR vpn did not start again. Docker says: it broke.") {
		t.Errorf("log = %s", text)
	}
}

func TestAContainerThatWasReplacedOrWhoseDockerWasGoneStartsAgain(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		then func(d *standInDocker)
		want string // the state at the end
		says string
	}{
		// An update makes a new container with the same name.
		"replaced": {func(d *standInDocker) {
			d.remove("db")
			d.containers = append(d.containers, &fakeContainer{Name: "db", State: "created", Network: "new"})
		}, "running", ""},
		"replaced, and Docker gone briefly": {func(d *standInDocker) {
			d.remove("db")
			d.containers = append(d.containers, &fakeContainer{Name: "db", State: "created", Network: "new"})
			d.answers["list"] = 503
			time.AfterFunc(2*time.Second, func() { d.set(func() { clear(d.answers) }) })
		}, "running", ""},
		"removed": {func(d *standInDocker) { d.remove("db") }, "gone", "no longer exists"},
		"Docker gone briefly": {func(d *standInDocker) {
			d.answers["start db"] = 503
			time.AfterFunc(2*time.Second, func() { d.set(func() { clear(d.answers) }) })
		}, "running", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			i, l, _, _ := planned(t, wait)
			d := startDocker(t, running("db"))
			i.stops(t, d, 1, "db")
			release := l.hold(t)
			defer release()
			id := i.startRun(t, 1)
			waitFor(t, "rustic to start", func() bool { return strings.Contains(l.argumentsSoFar(), " backup ") })
			d.set(func() { c.then(d) })
			release()
			r := i.finish(t, id)
			if r.Result != "succeeded" || d.state("db") != c.want || len(r.Containers) != 1 || (c.says == "") != (r.Containers[0].Problem == "") || !strings.Contains(r.Containers[0].Problem, c.says) {
				t.Errorf("run = %+v, db is %s", r, d.state("db"))
			}
		})
	}
}

// Nothing goes down in the daytime.
func TestPlansThatStopContainersRunOnlyOnSchedule(t *testing.T) {
	t.Parallel()
	c := newClock() // Wednesday 03:04
	o, l, i, s := installed(t, t.TempDir(), c, "if [ $backup ] && [ -e \"$(dirname \"$0\")/break\" ]; then exit 1; fi\n"+wait, "AB")
	d := startDocker(t, running("db"))
	i.stops(t, d, 1, "db")
	want := func(what string, want ...int) {
		t.Helper()
		if got := i.settle(t, 2); !slices.Equal(got, want) {
			t.Fatalf("%s: plans ran %v times, want %v", what, got, want)
		}
	}
	files(t, l.dir, "break")
	if r := i.backUp(t, 1); r.Result != "failed" || r.RetryAt != nil {
		t.Errorf("failed run = %+v, want no retry", r)
	}
	if r := i.backUp(t, 2); r.RetryAt == nil {
		t.Errorf("failed run of the other plan = %+v, want a retry", r)
	}
	os.Remove(filepath.Join(l.dir, "break"))
	i.advance(t, c, 10*time.Minute)
	want("only the other plan is retried", 1, 2)

	i, s = restart(t, s, o, c, 30*time.Hour) // Thursday 09:14
	want("only the other plan makes up for its time", 1, 3)

	// Cut off, or waiting in the queue, when Rusticle stops.
	release := l.hold(t)
	i.startRun(t, 1)
	i, s = restart(t, s, o, c, time.Hour)
	release()
	want("an interrupted backup isn't made again", 2, 3)
	if r := i.runsOf(t, 1)[0]; r.Result != "interrupted" || !strings.Contains(r.Problem.Text, "stops containers, so it waits for its next time") {
		t.Errorf("interrupted run = %+v %+v", r, r.Problem)
	}
	release = l.hold(t)
	i.startRun(t, 2)
	i.queue(t, 1)
	i, _ = restart(t, s, o, c, time.Hour)
	release()
	want("a backup that was started by hand still waits", 3, 5)

	d.called()
	i.advance(t, c, 15*time.Hour-15*time.Minute) // Friday 01:59
	want("not yet", 3, 5)
	i.advance(t, c, time.Minute)
	want("its time", 4, 6)
	if got := d.called(); !slices.Equal(got, []string{"stop db", "start db"}) {
		t.Errorf("calls = %q", got)
	}
	// The NAS slept through the next time.
	i.advance(t, c, 31*time.Hour)
	want("a time that was slept through", 4, 7)

	// A retry that waits is given up when the plan begins to stop containers.
	files(t, l.dir, "break")
	if r := i.backUp(t, 2); r.RetryAt == nil {
		t.Fatalf("failed run = %+v", r)
	}
	i.edit(t, 2, map[string]any{"containers": []string{"db"}})
	if r := i.runsOf(t, 2)[0]; r.RetryAt != nil {
		t.Errorf("failed run after the edit = %+v, want no retry", r)
	}
}

// B stops containers, and its time comes while A is being backed up.
func TestALateStartIsSkippedUnlessThePlanRunsLate(t *testing.T) {
	t.Parallel()
	const busy, stopped = "another backup was still running", "Rusticle was stopped while it waited"
	type night struct {
		*instance
		c       *clock
		release func()
		restart func(after time.Duration)
	}
	runNow := func(t *testing.T, n *night) { n.queue(t, 2) }
	late := func(t *testing.T, n *night) { n.edit(t, 2, map[string]bool{"runLate": true}) }
	after := func(d time.Duration) func(*testing.T, *night) {
		return func(t *testing.T, n *night) { n.advance(t, n.c, d); time.Sleep(1500 * time.Millisecond) }
	}
	release := func(t *testing.T, n *night) { n.release() }
	restarted := func(d time.Duration) func(*testing.T, *night) {
		return func(t *testing.T, n *night) { n.restart(d) }
	}
	for name, c := range map[string]struct {
		before, then []func(*testing.T, *night) // B's time, and once it waits
		skipped      string                     // why, or empty if it ran
	}{
		"too late":                            {then: []func(*testing.T, *night){after(4 * time.Minute), after(time.Minute)}, skipped: busy},
		"the other ends in time":              {then: []func(*testing.T, *night){after(4 * time.Minute), release}},
		"the other ends just too late":        {then: []func(*testing.T, *night){after(5*time.Minute - 6*time.Second), func(t *testing.T, n *night) { n.c.Advance(time.Second); n.release() }}, skipped: busy},
		"it runs late":                        {before: []func(*testing.T, *night){late}, then: []func(*testing.T, *night){after(7 * time.Hour), release}},
		"edited to run late while it waits":   {then: []func(*testing.T, *night){after(4 * time.Minute), late, after(time.Hour), release}},
		"edited to be skipped while it waits": {before: []func(*testing.T, *night){late}, then: []func(*testing.T, *night){after(time.Hour), func(t *testing.T, n *night) { n.edit(t, 2, map[string]bool{"runLate": false}) }, after(time.Minute)}, skipped: busy},
		"edited to stop none while it waits":  {then: []func(*testing.T, *night){func(t *testing.T, n *night) { n.edit(t, 2, map[string]any{"containers": []string{}}) }, after(time.Hour), release}},
		"started by hand before its time":     {before: []func(*testing.T, *night){runNow}, then: []func(*testing.T, *night){after(time.Hour), release}},
		"started by hand while it waits":      {then: []func(*testing.T, *night){runNow, after(time.Hour), release}},
		"a short restart":                     {then: []func(*testing.T, *night){restarted(2 * time.Minute), release}},
		"a long restart":                      {then: []func(*testing.T, *night){restarted(6 * time.Minute), release}, skipped: stopped},
		"a long restart, and it runs late":    {before: []func(*testing.T, *night){late}, then: []func(*testing.T, *night){restarted(6 * time.Minute), release}, skipped: stopped},
		"started by hand, and a long restart": {before: []func(*testing.T, *night){runNow}, then: []func(*testing.T, *night){restarted(time.Hour), release}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := newClock() // Wednesday 03:04
			o, l, i, s := installed(t, t.TempDir(), clock, wait, "AB")
			d := startDocker(t, running("db"))
			i.stops(t, d, 2, "db")
			i.edit(t, 1, map[string]any{"schedule": schedule{new(3), "03:00"}}) // Wednesdays
			n := &night{i, clock, l.hold(t), nil}
			defer n.release()
			n.restart = func(after time.Duration) { n.instance, s = restart(t, s, o, clock, after) }
			i.advance(t, clock, 22*time.Hour+51*time.Minute) // 01:55
			i.startRun(t, 1)
			waitFor(t, "rustic to start", func() bool { return strings.Contains(l.argumentsSoFar(), " backup ") })
			for _, do := range c.before {
				do(t, n)
			}
			i.advance(t, clock, 5*time.Minute)
			waitFor(t, "B to wait", func() bool { return i.plans(t)[1].QueuedAt != nil })
			byHandOrLate := len(c.before) > 0
			if p := i.plans(t)[1]; (p.SkipsAt == nil) != byHandOrLate || p.SkipsAt != nil && *p.SkipsAt != clock.Now().Truncate(time.Minute).Add(5*time.Minute).Unix() {
				t.Errorf("waiting plan = %+v", p)
			}
			for _, do := range c.then {
				do(t, n)
			}
			waitFor(t, "B's run", func() bool { return len(n.runsOf(t, 2)) > 0 })
			if behind := n.runsOf(t, 2)[0].QueuedBehind; c.skipped == busy && behind != "A" {
				t.Errorf("skipped behind %q", behind)
			}
			n.release()
			n.settle(t, 2)
			runs := n.runsOf(t, 2)
			if len(runs) != 1 {
				t.Fatalf("runs = %+v, want one", runs)
			}
			if c.skipped == "" {
				if runs[0].Result != "succeeded" {
					t.Errorf("run = %+v %+v, want it to succeed", runs[0], runs[0].Problem)
				}
				return
			}
			if r := runs[0]; r.Result != "cancelled" || r.CancelledAt != nil || r.Problem == nil || !strings.HasSuffix(r.Problem.Title, c.skipped) || !strings.Contains(r.Problem.Text, "stored backups are not affected") || r.EndedAt == nil {
				t.Errorf("run = %+v %+v, want it skipped because %s", r, r.Problem, c.skipped)
			}
			if got := d.called(); got != nil {
				t.Errorf("calls = %q", got)
			}
		})
	}
}

// Both have the same time, as by default, and B stops containers.
func TestPlansThatStopContainersGoFirst(t *testing.T) {
	t.Parallel()
	c := newClock()
	_, _, i, _ := installed(t, t.TempDir(), c, "", "AB")
	i.stops(t, startDocker(t, running("db")), 2, "db")
	i.advance(t, c, 23*time.Hour)
	if got := i.settle(t, 2); !slices.Equal(got, []int{1, 1}) || i.runsOf(t, 2)[0].ID != 1 {
		t.Errorf("runs = %v, B's = %+v", got, i.runsOf(t, 2))
	}
}
