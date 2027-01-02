package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// This file is the only one that talks to Docker. A backup needs three calls: listing containers, stopping one and
// starting one. docs/guides/stop-containers.md has a socket proxy that allows no others.

const (
	dockerWait = 10 * time.Second // for a list, or an answer that changes nothing
	startWait  = 2 * time.Minute  // disks may have to spin up
	// shortcut: Docker kills a container after its own grace period, 10 seconds unless it asks for more. One that
	// gets longer than this may stop only after Rusticle has started it again. Raise it if somebody needs that.
	stopWait     = 10 * time.Minute
	restartFor   = time.Minute // how long a backup waits for Docker when containers have to start again
	restartPause = time.Second
	stopCheck    = time.Second // between looks at how long containers have been stopped
	// dockerBoot is how long containers may wait for Docker before somebody hears of it. Until then, no backup starts
	// after a crash.
	dockerBoot = 5 * time.Minute
	// shortcut: a container that takes longer than this to stop stays down if Rusticle is killed meanwhile. Raise it
	// if somebody needs that.
	stopsEnd = 2 * time.Minute

	defaultStopHours = 2
	maxStopHours     = 7 * 24
	maxDocker        = 16 << 20 // bytes of an answer
)

// noContainer has the form of an ID, which some proxies check.
var noContainer = strings.Repeat("0", 64)

// containerName is what Docker accepts.
var containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

type docker struct {
	http.Client
	address string
	port    int // 0 for a socket
	host    string
}

func newDocker(endpoint string) (*docker, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("enter an address such as tcp://socket-proxy:2375")
	}
	// Every call gets a connection of its own, because the proxy may restart between them.
	transport := &http.Transport{DisableKeepAlives: true}
	d := &docker{Client: http.Client{Transport: transport, CheckRedirect: direct.CheckRedirect}}
	d.port, _ = strconv.Atoi(u.Port())
	switch {
	case (u.Scheme == "tcp" || u.Scheme == "http") && u.Hostname() != "" && d.port > 0 && strings.Trim(u.Path, "/") == "":
		d.address, d.host = "http://"+u.Host, u.Hostname()
	case u.Scheme == "unix" && u.Host == "" && filepath.IsAbs(u.Path):
		d.address = "http://docker"
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", u.Path)
		}
	default:
		return nil, errors.New("enter an address with its port, such as tcp://socket-proxy:2375")
	}
	return d, nil
}

// ask makes one call. err is only set if Docker did not answer, also if a proxy says so.
func (d *docker) ask(ctx context.Context, wait time.Duration, method, path string) (status int, body []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, d.address+path, nil)
	if err != nil {
		return 0, nil, err
	}
	res, err := d.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	if body, err = io.ReadAll(io.LimitReader(res.Body, maxDocker)); err != nil {
		return 0, nil, err
	}
	switch res.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return 0, nil, fmt.Errorf("the proxy answered %d", res.StatusCode)
	}
	return res.StatusCode, body, nil
}

const refusedByProxy = "the endpoint refuses to %s containers. Allow that in your socket proxy"

// dockerSays is why a call to do something failed.
func dockerSays(do string, status int, body []byte) string {
	var said struct{ Message string }
	if status == http.StatusForbidden {
		return fmt.Sprintf(refusedByProxy, do)
	}
	if json.Unmarshal(body, &said) == nil && said.Message != "" {
		return "Docker says: " + said.Message
	}
	return fmt.Sprintf("Docker answered %d", status)
}

// noDocker is why there was no answer, in words that the user can act on.
func noDocker(err error) string {
	if timeout := net.Error(nil); errors.As(err, &timeout) && timeout.Timeout() {
		return "Docker did not answer in time"
	}
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err
	}
	return fmt.Sprintf("Docker could not be reached: %v", err)
}

// mayRestart says why containers could not be started again once they are stopped, or is empty. It asks for a
// container that doesn't exist, so it changes nothing.
func (d *docker) mayRestart(ctx context.Context) (problem string) {
	for _, do := range []string{"start", "stop"} {
		status, body, err := d.ask(ctx, dockerWait, "POST", "/containers/"+noContainer+"/"+do)
		if err != nil {
			return noDocker(err)
		}
		if status != http.StatusNotFound {
			return dockerSays(do, status, body)
		}
	}
	return ""
}

// unrestricted says whether the endpoint lets Rusticle create containers, and so do anything to the NAS. Docker
// refuses this request, because it doesn't describe one.
func (d *docker) unrestricted(ctx context.Context) bool {
	status, _, err := d.ask(ctx, dockerWait, "POST", "/containers/create")
	return err == nil && status == http.StatusBadRequest
}

// container is what Docker's list says about one.
type container struct {
	ID              string `json:"Id"`
	Names           []string
	State           string
	Labels          map[string]string
	HostConfig      struct{ NetworkMode string }
	NetworkSettings struct {
		Networks map[string]struct{ IPAddress, GlobalIPv6Address string }
	}
	Ports []struct{ PublicPort int }
}

type containers []container

func (d *docker) containers(ctx context.Context) (all containers, problem string) {
	status, body, err := d.ask(ctx, dockerWait, "GET", "/containers/json?all=true")
	if err != nil {
		return nil, noDocker(err)
	}
	if status != http.StatusOK {
		return nil, dockerSays("list", status, body)
	}
	if err := json.Unmarshal(body, &all); err != nil {
		return nil, "the endpoint doesn't answer like Docker"
	}
	return all, ""
}

func (c container) running() bool { return c.State == "running" }

// name leaves out the names that other containers link to it by, such as /app/database.
func (c container) name() string {
	for _, name := range c.Names {
		if name = strings.TrimPrefix(name, "/"); !strings.Contains(name, "/") {
			return name
		}
	}
	return c.ID[:min(12, len(c.ID))]
}

// named finds a container, or returns -1.
func (all containers) named(name string) int {
	return slices.IndexFunc(all, func(c container) bool { return c.name() == name })
}

// networkOf finds the container whose network another one shares, or returns -1. Docker refers to it by name, ID or
// the start of its ID.
func (all containers) networkOf(n int) int {
	ref, shares := strings.CutPrefix(all[n].HostConfig.NetworkMode, "container:")
	if !shares || ref == "" {
		return -1
	}
	if found := all.named(ref); found >= 0 {
		return found
	}
	return all.withID(ref)
}

// withID prefers a full ID to the start of one.
func (all containers) withID(id string) int {
	if found := slices.IndexFunc(all, func(c container) bool { return c.ID == id }); found >= 0 {
		return found
	}
	return slices.IndexFunc(all, func(c container) bool { return id != "" && strings.HasPrefix(c.ID, id) })
}

// network follows a container to the one that has its network. The number of steps is limited in case of a loop.
func (all containers) network(n int) int {
	for range all {
		next := all.networkOf(n)
		if next < 0 {
			break
		}
		n = next
	}
	return n
}

const composeLabel = "com.docker.compose."

// needs lists the containers that have to run before another one does: the one whose network it shares, and those
// that its Compose file names.
func (all containers) needs(n int) (needed []int) {
	if network := all.networkOf(n); network >= 0 {
		needed = append(needed, network)
	}
	labels := all[n].Labels
	for dependency := range strings.SplitSeq(labels[composeLabel+"depends_on"], ",") { // such as db:service_started:false
		service, _, _ := strings.Cut(dependency, ":")
		for other, c := range all {
			if service != "" && other != n && !slices.Contains(needed, other) && c.Labels[composeLabel+"service"] == service && c.Labels[composeLabel+"project"] == labels[composeLabel+"project"] {
				needed = append(needed, other)
			}
		}
	}
	return needed
}

// proxy finds the container that answers at the endpoint, or returns -1.
// shortcut: a proxy that uses the host's network or makes a socket is not found. Ask for its name if people need that.
func (all containers) proxy(ctx context.Context, d *docker) int {
	if d.host == "" {
		return -1
	}
	ctx, cancel := context.WithTimeout(ctx, dockerWait)
	defer cancel()
	addresses, _ := net.DefaultResolver.LookupHost(ctx, d.host)
	for n, c := range all {
		for _, network := range c.NetworkSettings.Networks {
			if slices.Contains(addresses, network.IPAddress) || slices.Contains(addresses, network.GlobalIPv6Address) {
				return n
			}
		}
	}
	for n, c := range all {
		for _, port := range c.Ports {
			if port.PublicPort == d.port {
				return n
			}
		}
	}
	return -1
}

// OwnContainer is the ID of the container that this process runs in, or empty if it is in none. Docker mounts a file
// from the container's folder as /etc/hostname. With the network of another container, that is the other one's file.
func OwnContainer() string {
	mounts, _ := os.ReadFile("/proc/self/mountinfo")
	if m := ownHostname.FindSubmatch(mounts); m != nil {
		return string(m[1])
	}
	return ""
}

var ownHostname = regexp.MustCompile(`/containers/([0-9a-f]{64})/hostname /etc/hostname `)

// stoppedContainer is one that a run stops and starts again. Times are in Unix seconds.
type stoppedContainer struct {
	id        string
	Name      string `json:"name"`
	networkOf *int   // the place in the list of the one whose network it shares
	StoppedAt int64  `json:"stoppedAt"` // just before the first one was stopped
	StartedAt *int64 `json:"startedAt"`
	Problem   string `json:"problem"` // why it did not start again
	stopped   bool   // by this run, or maybe
}

// down says whether it still has to start again.
func (c stoppedContainer) down() bool { return c.stopped && c.StartedAt == nil && c.Problem == "" }

func anyDown(list []stoppedContainer) bool { return slices.ContainsFunc(list, stoppedContainer.down) }

// toStop plans which running containers stop, dependents first. Those that share the network of one in names stop
// too, because they would lose it for good.
func (all containers) toStop(names []string) (list []stoppedContainer) {
	chosen := make([]bool, len(all))
	for n, c := range all {
		chosen[n] = c.running() && slices.Contains(names, c.name())
	}
	for n, c := range all {
		network := n
		for range all { // limited in case of a loop
			if network = all.networkOf(network); network < 0 {
				break
			}
			chosen[n] = chosen[n] || c.running() && chosen[network]
		}
	}
	var order []int // those that others need first
	visited := make([]bool, len(all))
	var visit func(n int)
	visit = func(n int) {
		if visited[n] {
			return
		}
		visited[n] = true
		for _, needed := range all.needs(n) {
			visit(needed)
		}
		if chosen[n] {
			order = append(order, n)
		}
	}
	for n := range all {
		visit(n)
	}
	slices.Reverse(order)
	for _, n := range order {
		c := stoppedContainer{id: all[n].ID, Name: all[n].name()}
		if place := slices.Index(order, all.networkOf(n)); place >= 0 {
			c.networkOf = &place
		}
		list = append(list, c)
	}
	return list
}

func nothingBackedUp(what, text string) *attentionItem {
	return &attentionItem{"Nothing was backed up: " + what, text + " " + storedSafe}
}

// planStops decides what a run stops, and saves it. It makes sure first that everything can start again.
func (s *Service) planStops(ctx context.Context, r *startedRun) (d *docker, problem *attentionItem, err error) {
	const unplanned = "containers can't be stopped"
	endpoint, err := s.db.dockerEndpoint()
	if err != nil {
		return nil, nil, err
	}
	// Otherwise, those could start in the middle of this backup.
	if waiting, err := s.db.stillDown(); err != nil {
		return nil, nil, err
	} else if len(waiting) > 0 {
		return nil, nothingBackedUp(unplanned, "Rusticle is still starting those that an earlier backup stopped: "+strings.Join(waiting, ", ")+". No other container was stopped. Check that Docker and your socket proxy run, then run the plan again."), nil
	}
	if endpoint == "" {
		return nil, nothingBackedUp(unplanned, "This plan stops containers, but Rusticle has no access to Docker. Turn it on in Settings, or edit the plan so that it stops none."), nil
	}
	if d, err = newDocker(endpoint); err != nil {
		return nil, nil, err
	}
	all, why := d.containers(ctx)
	if why == "" {
		why = d.mayRestart(ctx)
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if why != "" {
		return nil, nothingBackedUp(unplanned, upperFirst(why)+". No container was stopped. Test the Docker endpoint in Settings, then run the plan again."), nil
	}
	log := s.rustic.progress
	for _, name := range r.containers {
		if n := all.named(name); n < 0 {
			log.say("WARN %s was not found, so it is not stopped", name)
		} else if !all[n].running() {
			log.say("%s does not run, so it is not stopped", name)
		}
	}
	list := all.toStop(r.containers)
	own, proxy := all.withID(s.container), all.proxy(ctx, d)
	for n := range list {
		network := all.network(all.withID(list[n].id))
		if own >= 0 && network == all.network(own) {
			return nil, nothingBackedUp(unplanned, list[n].Name+" is Rusticle itself, or shares a network with it, so Rusticle can't stop it. No container was stopped. Edit the plan, then run it again."), nil
		}
		if proxy >= 0 && network == all.network(proxy) {
			return nil, nothingBackedUp(unplanned, "Rusticle reaches Docker through "+list[n].Name+", so without it no container could start again. No container was stopped. Edit the plan, then run it again."), nil
		}
		list[n].StoppedAt = s.now().Unix()
	}
	if err := s.db.saveStops(r.ID, list); err != nil {
		s.noteDatabase(err)
		return nil, nil, fmt.Errorf("save which containers to stop: %w", err)
	}
	r.Containers = list
	return d, nil, nil
}

// stopContainers stops what was planned. Whatever it returns, startContainers has to follow.
func (s *Service) stopContainers(ctx context.Context, d *docker, list []stoppedContainer) (problem *attentionItem, err error) {
	var names []string
	for n := range list {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c := &list[n]
		// A cancelled call might still stop the container after it was started again, so this one goes on.
		status, body, err := d.ask(context.Background(), stopWait, "POST", "/containers/"+c.id+"/stop")
		// Somebody else stopped or removed it just now, so it is theirs to start.
		if c.stopped = err != nil || status != http.StatusNotModified && status != http.StatusNotFound; !c.stopped {
			s.rustic.progress.say("WARN %s was stopped or removed by something else", c.Name)
			continue
		}
		why := ""
		if err != nil {
			why = noDocker(err)
		} else if status != http.StatusNoContent {
			why = dockerSays("stop", status, body)
		}
		if why != "" {
			s.rustic.progress.say("ERROR %s did not stop. %s", c.Name, upperFirst(why))
			return nothingBackedUp("a container did not stop", c.Name+" could not be stopped. "+upperFirst(why)+". Rusticle starts those again that it had stopped. Correct that, then run the plan again."), nil
		}
		names = append(names, c.Name)
	}
	if len(names) > 0 {
		what := fmt.Sprintf("%d containers", len(names))
		if len(names) == 1 {
			what = "1 container"
		}
		s.rustic.progress.say("%s stopped for a consistent copy: %s", what, strings.Join(names, ", "))
	}
	return nil, nil
}

// limitStops calls start, with the reason, once containers have to start again although rustic still reads. That is
// when their time is over, or when the database can't be written, because then nobody knows how long that will last.
func (s *Service) limitStops(ctx context.Context, stoppedAt time.Time, hours int, start func(why string)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(stopCheck):
		}
		s.watch.Lock()
		unwritable := s.unwritable != ""
		s.watch.Unlock()
		why := ""
		// Corrections of the system's clock don't matter, because both times also have a reading of the monotonic one.
		if s.now().Sub(stoppedAt) >= time.Duration(hours)*time.Hour {
			why = fmt.Sprintf("They had been stopped for %d hours, the most that this plan allows.", hours)
			if hours == 1 {
				why = "They had been stopped for 1 hour, the most that this plan allows."
			}
		} else if unwritable {
			why = "Rusticle could not write to its database, and then it leaves nothing stopped."
		}
		if why != "" {
			start(why)
			return
		}
	}
}

// noteEarlyStart makes a warning of it that rustic read files while containers ran.
func (b *backupResult) noteEarlyStart(why string) {
	text := why + " The backup went on and made its snapshot, but files that changed meanwhile may not fit together in it. " + storedSafe +
		" Run the plan again if that matters, and allow more time in the plan if its backups often need it."
	if b.problem != nil {
		text += " Also: " + b.problem.Title + "."
	}
	b.startedEarly, b.problem = true, &attentionItem{"Containers had to start again before the backup had finished", text}
}

// startAgain starts what a run stopped. What is left to do then, because Docker doesn't answer or the database can't be
// written, goes on without the run.
func (s *Service) startAgain(d *docker, r run) {
	if why := s.startContainers(d, r.Containers, s.now().Add(restartFor), true, s.rustic.progress.say); why != "" {
		s.rustic.progress.say("WARN Not all containers have started again yet. %s", why)
	}
	if err := s.saveStarts(r); err == nil && !anyDown(r.Containers) {
		s.tellDown(r)
		return
	}
	r.Containers = slices.Clone(r.Containers)
	began := s.now()
	s.runs.Go(func() { s.keepStarting(r, began, false) })
}

// startLeft starts what was still stopped when Rusticle was killed or Docker was gone. Until that is done, or takes
// too long, nothing else begins. s.mu must be locked.
func (s *Service) startLeft() error {
	if s.startedLeft {
		return nil
	}
	left, err := s.db.leftDown()
	if err != nil {
		return err
	}
	s.startedLeft = true
	if len(left) == 0 {
		s.release()
		return nil
	}
	began := s.now()
	s.log.Printf("run %d had stopped containers, which start again first", left[0].ID)
	s.runs.Go(func() {
		for _, r := range left {
			s.keepStarting(r, began, true)
		}
		s.release()
	})
	return nil
}

// keepStarting goes on until each container that a run stopped is started or refused by Docker, and that is saved.
//
// All of them may be started, also if Rusticle was killed before it had stopped them all: each one ran when the list
// was made, so one that is down now was stopped by Rusticle, and one that runs stays as it is. But if Rusticle was
// killed while Docker was stopping one, Docker goes on with that. So for a while, one that runs may still go down.
func (s *Service) keepStarting(r run, began time.Time, killed bool) {
	pause := func(d time.Duration) (goOn bool) {
		select {
		case <-s.runsContext.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	for anyDown(r.Containers) {
		after, before := s.now().Sub(began), slices.Clone(r.Containers)
		why := s.tryStarting(r.Containers, !killed || after >= stopsEnd)
		if !anyDown(r.Containers) {
			break
		}
		if !slices.Equal(before, r.Containers) {
			s.saveStarts(r) // the others may take long. If this fails, the last save has all of them
		}
		if after >= dockerBoot {
			s.noteWaiting(r, why)
			s.release()
		}
		if !pause(restartPause) {
			return // the next start goes on
		}
	}
	err := s.saveStarts(r)
	s.tellDown(r)
	for err != nil && pause(savePause) {
		err = s.saveStarts(r)
	}
}

// tryStarting uses the endpoint as it is now, because the user may have corrected it. It returns why Docker gave no answer.
func (s *Service) tryStarting(list []stoppedContainer, settled bool) (why string) {
	endpoint, err := s.db.dockerEndpoint()
	if err != nil {
		s.noteDatabase(err)
		return "Rusticle can't read its database."
	}
	if endpoint == "" {
		for n := range list {
			if list[n].down() {
				list[n].Problem = "Rusticle has no access to Docker anymore."
			}
		}
		return ""
	}
	d, err := newDocker(endpoint)
	if err != nil {
		return upperFirst(err.Error()) + "."
	}
	if _, why := d.containers(s.runsContext); why != "" {
		return upperFirst(why) + "."
	}
	return s.startContainers(d, list, time.Time{}, settled, s.log.Printf)
}

// startContainers starts what was stopped, in reverse. It also goes on after the run was cancelled or while Rusticle
// stops, because nobody else would start them before its next start. Those about which Docker hasn't answered until then
// stay on the list, without holding up the others, and it returns why.
// Unless settled, one that runs may still be about to stop, so that and those that share its network stay on the list.
func (s *Service) startContainers(d *docker, list []stoppedContainer, until time.Time, settled bool, say func(format string, args ...any)) (why string) {
	for n := range slices.Backward(list) {
		c := &list[n]
		if !c.down() {
			continue
		}
		if c.networkOf != nil && list[*c.networkOf].down() {
			continue
		}
		if c.networkOf != nil && list[*c.networkOf].Problem != "" {
			c.Problem = "It shares the network of " + list[*c.networkOf].Name + ", which did not start."
		} else if silent := s.startContainer(d, c, settled, until); silent != "" {
			why = silent
			continue
		}
		if c.Problem == "" {
			if c.StartedAt != nil {
				say("%s started again", c.Name)
			}
			continue
		}
		say("ERROR %s did not start again. %s", c.Name, c.Problem)
		if s.runsContext.Err() != nil {
			c.Problem = "" // Docker may be stopping too, so the next start tries again
		}
	}
	return why
}

// startContainer notes in c what Docker said, or returns why it did not answer.
func (s *Service) startContainer(d *docker, c *stoppedContainer, settled bool, until time.Time) (why string) {
	id := c.id
	for ; ; time.Sleep(restartPause) {
		over := s.runsContext.Err() != nil || s.now().After(until)
		status, body, err := d.ask(context.Background(), startWait, "POST", "/containers/"+id+"/start")
		switch {
		case err != nil:
			if over {
				return noDocker(err) + "."
			}
		case status == http.StatusNoContent, status == http.StatusNotModified:
			if settled || status == http.StatusNoContent {
				c.StartedAt = new(s.now().Unix())
			}
			return ""
		case status == http.StatusNotFound:
			// An update replaces a container by a new one with the same name.
			all, why := d.containers(context.Background())
			if why != "" {
				if over {
					return upperFirst(why) + "."
				}
				continue
			}
			n := all.named(c.Name)
			if n < 0 || all[n].ID == id {
				c.Problem = "It no longer exists. Something removed it, or Docker did because it was made with --rm."
				return ""
			}
			if all[n].State == "exited" {
				c.Problem = "A new container took its place, and something else stopped that one."
				return ""
			}
			id = all[n].ID
		default:
			c.Problem = dockerSays("start", status, body) + "."
			return ""
		}
	}
}

// saveStarts notes a problem with the database, which sends an alert of its own.
func (s *Service) saveStarts(r run) error {
	err := s.db.saveStarts(r)
	if err != nil {
		s.log.Printf("run %d: save which containers run again: %v", r.ID, err)
		s.noteDatabase(err)
	}
	return err
}

// didNotStart is about containers that Docker refused to start.
func didNotStart(plan string, list []stoppedContainer) attentionItem {
	var why []string
	title := ""
	for _, c := range list {
		if c.Problem != "" {
			why = append(why, c.Name+": "+c.Problem)
			title = "the container " + c.Name + " did not start again"
		}
	}
	if len(why) > 1 {
		title = fmt.Sprintf("%d containers did not start again", len(why))
	}
	return attentionItem{plan + ": " + title, "A backup had stopped what is down now. " + strings.Join(why, " ") + " " + storedSafe + " Correct that, then start them yourself."}
}

// tellDown sends an alert if Docker refused to start a container of r. It doesn't need the database.
func (s *Service) tellDown(r run) {
	s.watch.Lock()
	defer s.watch.Unlock()
	if s.waiting != nil {
		s.over(containersEvent, r.Plan, r.Settings.Name+": Docker answers again", fmt.Sprintf("This is over since %s. Rusticle has dealt with the containers that had waited for it. %s", utc(s.now()), storedSafe))
		s.waiting = nil
	}
	if slices.ContainsFunc(r.Containers, func(c stoppedContainer) bool { return c.Problem != "" }) {
		what := didNotStart(r.Settings.Name, r.Containers)
		s.log.Printf("run %d: %s", r.ID, what.Text)
		s.notify(alert{Event: containersEvent, Plan: r.Settings.Name, plan: r.Plan, Run: r.ID, Title: what.Title, Text: what.Text}, map[string]bool{})
	}
}

// noteWaiting makes it a concern that containers are still down because Docker doesn't answer.
func (s *Service) noteWaiting(r run, why string) {
	var names []string
	for _, c := range r.Containers {
		if c.down() {
			names = append(names, c.Name)
		}
	}
	s.watch.Lock()
	defer s.watch.Unlock()
	first := s.waiting == nil
	s.waiting = &concern{event: containersEvent, plan: r.Plan, name: r.Settings.Name, run: r.ID, attentionItem: attentionItem{r.Settings.Name + ": containers are still stopped",
		"A backup had stopped " + strings.Join(names, ", ") + ", and Rusticle can't start them again. " + why + " " + storedSafe + " Check that Docker and your socket proxy run. Rusticle keeps trying, and you can also start them yourself."}}
	if first {
		s.log.Printf("run %d: these containers are still stopped: %s. %s", r.ID, strings.Join(names, ", "), why)
		// Not left to tellConcerns, which is quiet if an alert has named another container of the plan that Docker refused.
		s.notify(alert{Event: containersEvent, Plan: s.waiting.name, plan: r.Plan, Run: r.ID, Title: s.waiting.Title, Text: s.waiting.Text}, map[string]bool{})
	}
}

// containersConcern is nil unless the last backup of the plan that stopped containers left some down.
func (s *Service) containersConcern(p plan) (*concern, error) {
	s.watch.Lock()
	waiting := s.waiting
	s.watch.Unlock()
	if waiting != nil && waiting.plan == p.ID {
		return waiting, nil
	}
	run, list, err := s.db.notStarted(p.ID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &concern{attentionItem: didNotStart(p.Name, list), event: containersEvent, plan: p.ID, name: p.Name, run: run}, nil
}

func upperFirst(text string) string { return strings.ToUpper(text[:1]) + text[1:] }

// dockerEndpoint is empty if Rusticle has no access to Docker.
func (s *store) dockerEndpoint() (endpoint string, err error) {
	err = s.QueryRow("SELECT endpoint FROM docker").Scan(&endpoint)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return endpoint, err
}

func (s *store) saveStops(run int64, list []stoppedContainer) error {
	tx, err := s.begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// If one doesn't start again this time, that is a new problem.
	if _, err := tx.Exec("DELETE FROM told WHERE event = ? AND plan = (SELECT plan FROM runs WHERE id = ?)", containersEvent, run); err != nil {
		return err
	}
	for n, c := range list {
		if _, err := tx.Exec("INSERT INTO stopped_containers (run, position, container, name, network_of, stopped_at) VALUES (?, ?, ?, ?, ?, ?)", run, n, c.id, c.Name, c.networkOf, c.StoppedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// saveStarts saves which containers run again, and forgets those that the run didn't stop after all. One that is still
// down stays on the list for the next start of Rusticle.
func (s *store) saveStarts(r run) error {
	tx, err := s.begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for n, c := range r.Containers {
		if c.down() {
			continue
		}
		query, args := "UPDATE stopped_containers SET started_at = ?, problem = nullif(?, '') WHERE run = ? AND position = ?", []any{c.StartedAt, c.Problem, r.ID, n}
		if !c.stopped {
			query, args = "DELETE FROM stopped_containers WHERE run = ? AND position = ?", args[2:]
		}
		if _, err := tx.Exec(query, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// isDown is the condition for containers that still have to start again.
const isDown = "started_at IS NULL AND problem IS NULL"

// stillDown names them.
func (s *store) stillDown() (names list, err error) {
	err = s.QueryRow("SELECT json_group_array(name) FROM stopped_containers WHERE " + isDown).Scan(&names)
	return names, err
}

// leftDown returns the runs that have any, with all containers that they stopped.
func (s *store) leftDown() (left []run, err error) {
	rows, err := s.Query("SELECT run, plan, runs.name, position, container, stopped_containers.name, network_of, stopped_at, stopped_containers.started_at, coalesce(problem, '') FROM stopped_containers JOIN runs ON runs.id = run " +
		"WHERE run IN (SELECT run FROM stopped_containers WHERE " + isDown + ") ORDER BY run, position")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r run
		var position int
		c := stoppedContainer{stopped: true}
		if err := rows.Scan(&r.ID, &r.Plan, &r.Settings.Name, &position, &c.id, &c.Name, &c.networkOf, &c.StoppedAt, &c.StartedAt, &c.Problem); err != nil {
			return nil, err
		}
		if len(left) == 0 || left[len(left)-1].ID != r.ID {
			left = append(left, r)
		}
		list := &left[len(left)-1].Containers
		for len(*list) < position { // one that the run didn't stop after all
			*list = append(*list, stoppedContainer{})
		}
		*list = append(*list, c)
	}
	return left, rows.Err()
}

// notStarted returns those that Docker refused to start after the plan's last backup that stopped any, and that run.
// A plan that stops none anymore has nothing to do with them.
func (s *store) notStarted(plan int64) (run int64, list []stoppedContainer, err error) {
	rows, err := s.Query(`SELECT run, name, problem FROM stopped_containers WHERE problem IS NOT NULL
		AND run = (SELECT max(id) FROM runs WHERE plan = ? AND id IN (SELECT run FROM stopped_containers) AND plan IN (SELECT plan FROM plan_containers)) ORDER BY position`, plan)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c stoppedContainer
		if err := rows.Scan(&run, &c.Name, &c.Problem); err != nil {
			return 0, nil, err
		}
		list = append(list, c)
	}
	return run, list, rows.Err()
}

func (s *store) stoppedContainers(run int64) (list []stoppedContainer, err error) {
	rows, err := s.Query("SELECT name, stopped_at, started_at, coalesce(problem, '') FROM stopped_containers WHERE run = ? ORDER BY position", run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c stoppedContainer
		if err := rows.Scan(&c.Name, &c.StoppedAt, &c.StartedAt, &c.Problem); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

type dockerSettings struct {
	Endpoint *string `json:"endpoint"` // null if Rusticle has no access to Docker
}

func (s *Service) dockerSettings(w http.ResponseWriter, r *http.Request) {
	endpoint, err := s.db.dockerEndpoint()
	if err != nil {
		s.fail(w, err)
		return
	}
	settings := dockerSettings{}
	if endpoint != "" {
		settings.Endpoint = &endpoint
	}
	writeJSON(w, http.StatusOK, settings)
}

// readEndpoint answers the request unless ok.
func readEndpoint(w http.ResponseWriter, r *http.Request) (endpoint *string, d *docker, ok bool) {
	var settings dockerSettings
	if !readJSON(w, r, &settings) {
		return nil, nil, false
	}
	if settings.Endpoint == nil {
		return nil, nil, true
	}
	endpoint = new(strings.TrimSpace(*settings.Endpoint))
	d, err := newDocker(*endpoint)
	if err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
	}
	return endpoint, d, err == nil
}

// setDocker doesn't need an answer from the endpoint, because the proxy may not run yet.
func (s *Service) setDocker(w http.ResponseWriter, r *http.Request) {
	endpoint, _, ok := readEndpoint(w, r)
	if !ok {
		return
	}
	query := "INSERT OR REPLACE INTO docker (id, endpoint) VALUES (1, ?)"
	if endpoint == nil {
		query = "DELETE FROM docker WHERE ? IS NULL"
	}
	if _, err := s.db.Exec(query, endpoint); err != nil {
		s.fail(w, err)
		return
	}
	s.wakeSettings()
	w.WriteHeader(http.StatusNoContent)
}

// testDocker tries an endpoint that may not be saved. It stops and starts nothing.
func (s *Service) testDocker(w http.ResponseWriter, r *http.Request) {
	endpoint, d, ok := readEndpoint(w, r)
	if !ok {
		return
	}
	if endpoint == nil {
		refuse(w, http.StatusBadRequest, "enter an address first")
		return
	}
	all, problem := d.containers(r.Context())
	if problem == "" {
		problem = d.mayRestart(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": len(all), "problem": problem, "unrestricted": problem == "" && d.unrestricted(r.Context())})
}

// offeredContainer is one that a plan can stop.
type offeredContainer struct {
	Name      string   `json:"name"`
	Running   bool     `json:"running"`
	Needs     []string `json:"needs"`     // those that stop after it
	NetworkOf string   `json:"networkOf"` // the one whose network it shares, which makes it stop too, or empty
	Proxy     bool     `json:"proxy"`     // Rusticle needs it to reach Docker, so it can't be chosen
}

// offeredContainers leaves out Rusticle itself and what shares a network with it.
func (s *Service) offeredContainers(w http.ResponseWriter, r *http.Request) {
	endpoint, err := s.db.dockerEndpoint()
	if err != nil {
		s.fail(w, err)
		return
	}
	offered, problem := []offeredContainer{}, ""
	if endpoint != "" {
		d, err := newDocker(endpoint)
		if err != nil {
			s.fail(w, err)
			return
		}
		var all containers
		all, problem = d.containers(r.Context())
		own, proxy := all.withID(s.container), all.proxy(r.Context(), d)
		for n, c := range all {
			if own >= 0 && all.network(n) == all.network(own) {
				continue
			}
			o := offeredContainer{Name: c.name(), Running: c.running(), Needs: []string{}, Proxy: proxy >= 0 && all.network(n) == all.network(proxy)}
			for _, needed := range all.needs(n) {
				o.Needs = append(o.Needs, all[needed].name())
			}
			if network := all.networkOf(n); network >= 0 {
				o.NetworkOf = all[network].name()
			}
			offered = append(offered, o)
		}
		slices.SortFunc(offered, func(a, b offeredContainer) int { return strings.Compare(a.Name, b.Name) })
	}
	writeJSON(w, http.StatusOK, map[string]any{"on": endpoint != "", "containers": offered, "problem": problem})
}
