// Package service is the always-on Rusticle service: its HTTP API, UI files and database.
package service

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed all:web
var webFiles embed.FS

// updateInterval is how often an open page hears from the service. Pages take a longer
// silence as a lost connection (see ui/src/live.ts).
const updateInterval = 5 * time.Second

// Options holds everything the service takes from outside, so tests can replace it.
type Options struct {
	Listen         string // host:port
	ConfigDir      string // holds the database, rustic's cache and, without KeyFile, the encryption key
	SourceDir      string // holds the folders that can be backed up
	Rustic         string // rustic binary, as a path or a name on PATH
	KeyFile        string // holds the encryption key; if empty, Rusticle makes one in ConfigDir
	TrustedProxies Proxies
	AWSEndpoint    string // a stand-in for AWS in tests; if empty, the real one
	Install        string // what alerts call this install
	Container      string // Docker's ID of the container that Rusticle runs in, or empty
	Now            func() time.Time
	Log            *log.Logger
}

// Service is a running service. Stop it with Close.
type Service struct {
	now           func() time.Time
	log           *log.Logger
	rusticVersion string
	oneTimeCode   string // printed only while setup is unfinished, and never stored
	proxies       Proxies
	awsEndpoint   string
	sourceDir     string
	install       string
	container     string // its own ID, or empty
	rustic        rustic
	attempts      attempts
	sessions      sessions
	db            *store
	vault         *vault
	scanning      chan struct{} // holds one scan of folder sizes
	alertDue      chan struct{} // says that an alert was added to the database
	settingsDue   chan struct{} // says that the settings copy may have to be saved
	released      chan struct{} // closed once no containers wait to be started again from before this start, or for too long
	release       func()
	ln            net.Listener
	http          *http.Server

	runs        sync.WaitGroup
	runsContext context.Context
	stopRuns    context.CancelFunc

	mu          sync.Mutex
	problem     string // the last one that was logged
	startedLeft bool   // whether the containers that the last stop left down are being dealt with
	recovered   bool   // whether the run that was cut off by the last stop is marked as interrupted

	watch             sync.Mutex // guards the rest, see watch.go. Taken after mu if both are needed
	active            *activeRun
	notices           []*notice
	unwritable        string // why the database can't be used, or empty
	alertedUnwritable time.Time
	repeatUnwritable  time.Duration // how long after that alert there may be another
	lastWebhook       []byte        // sealed
	lastConnection    *connection
	waiting           *concern // about containers that are down because Docker doesn't answer, or nil
}

// Start returns once the service accepts requests.
func Start(ctx context.Context, o Options) (*Service, error) {
	web, err := fs.Sub(webFiles, "web/dist")
	if err != nil {
		return nil, err
	}
	if _, err := fs.Stat(web, "index.html"); err != nil {
		return nil, errors.New("the UI was not built into this program: run \"pnpm install --frozen-lockfile && pnpm run build\" in ui/, then build again")
	}
	// Runs start rustic in another folder.
	program, err := exec.LookPath(o.Rustic)
	if err == nil {
		program, err = filepath.Abs(program)
	}
	if err != nil {
		return nil, fmt.Errorf("find rustic: %w", err)
	}
	configDir, err := filepath.Abs(o.ConfigDir)
	if err != nil {
		return nil, err
	}
	out, err := exec.CommandContext(ctx, program, "--version").Output()
	if err != nil {
		return nil, fmt.Errorf("run rustic: %w", err)
	}
	// Some builds print "rustic 0.12.0" and others "rustic v0.12.0".
	version := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(string(out)), "rustic "), "v")
	s := &Service{
		now: o.Now, log: o.Log, rusticVersion: version, oneTimeCode: newOneTimeCode(), proxies: o.TrustedProxies, awsEndpoint: o.AWSEndpoint, sourceDir: o.SourceDir, install: o.Install, container: o.Container,
		rustic:      rustic{program, configDir, o.AWSEndpoint, &atomic.Int64{}, &uploads{}, &progress{clock: o.Now}},
		attempts:    attempts{now: o.Now, clients: map[netip.Prefix]wrongAttempts{}},
		sessions:    sessions{now: o.Now, byToken: map[string]session{}},
		scanning:    make(chan struct{}, 1),
		alertDue:    make(chan struct{}, 1),
		settingsDue: make(chan struct{}, 1),
		released:    make(chan struct{}),
	}
	s.release = sync.OnceFunc(func() { close(s.released) })
	if s.db, err = openStore(o.ConfigDir); err != nil {
		return nil, err
	}
	s.sessions.db, s.sessions.attempts = s.db, &s.attempts
	// Only once, so that a full disk doesn't keep Rusticle from starting and saying so.
	marker := filepath.Join(o.ConfigDir, ownMarker)
	if _, err := os.Stat(marker); err != nil {
		if err := os.WriteFile(marker, []byte("Rusticle never backs up a folder with this file.\n"), 0o600); err != nil {
			return nil, errors.Join(err, s.db.Close())
		}
	}
	if s.vault, err = openVault(s.db, o.ConfigDir, o.KeyFile); err != nil {
		return nil, errors.Join(err, s.db.Close())
	}
	hash, err := s.db.adminPassword()
	if err != nil {
		return nil, errors.Join(err, s.db.Close())
	}
	if s.ln, err = net.Listen("tcp", o.Listen); err != nil {
		s.db.Close()
		return nil, err
	}
	s.runsContext, s.stopRuns = context.WithCancel(context.Background())
	// After listening, so that starting Rusticle twice by mistake doesn't end the other one's run. If this
	// fails, the service still starts, because only then can it say what is wrong. The schedule tries again.
	s.startNext(false)
	if _, problem := s.vault.exposure(); problem != "" {
		s.log.Print(problem)
	}
	if hash == "" {
		s.log.Printf("To set up Rusticle, open its page and enter this one-time code: %s", s.oneTimeCode)
	}
	signedIn := http.NewServeMux()
	streams, endStreams := context.WithCancel(context.Background())
	signedIn.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) { s.events(w, r, streams.Done()) })
	signedIn.HandleFunc("POST /api/password", s.changePassword)
	signedIn.HandleFunc("GET /api/connection", s.connection)
	signedIn.HandleFunc("POST /api/connection", s.connect)
	signedIn.HandleFunc("POST /api/connection/test", s.retest)
	signedIn.HandleFunc("POST /api/connection/key", s.replaceKey)
	signedIn.HandleFunc("POST /api/connection/refresh", s.refresh)
	signedIn.HandleFunc("POST /api/repository-password", s.repositoryPassword)
	signedIn.HandleFunc("POST /api/recovery-kit", s.recoveryKit)
	signedIn.HandleFunc("POST /api/recovery-kit/confirmation", s.confirmKit)
	signedIn.HandleFunc("GET /api/sources", s.sources)
	signedIn.HandleFunc("GET /api/sources/size", s.sourceSize)
	signedIn.HandleFunc("GET /api/plans", s.plans)
	signedIn.HandleFunc("POST /api/plans", s.createPlan)
	signedIn.HandleFunc("PUT /api/plans/{id}", s.editPlan)
	signedIn.HandleFunc("POST /api/plans/{id}/runs", s.startRun)
	signedIn.HandleFunc("DELETE /api/plans/{id}/queue", s.leaveQueue)
	signedIn.HandleFunc("GET /api/runs", s.history)
	signedIn.HandleFunc("GET /api/runs/{id}", s.run)
	signedIn.HandleFunc("GET /api/runs/{id}/log", s.runLog)
	signedIn.HandleFunc("GET /api/runs/{id}/log.txt", s.fullLog)
	signedIn.HandleFunc("POST /api/runs/{id}/cancel", s.cancelRun)
	signedIn.HandleFunc("POST /api/runs/{id}/confirm-drop", s.confirmDrop)
	signedIn.HandleFunc("GET /api/upload-limit", s.uploadLimit)
	signedIn.HandleFunc("PUT /api/upload-limit", s.setUploadLimit)
	signedIn.HandleFunc("GET /api/docker", s.dockerSettings)
	signedIn.HandleFunc("PUT /api/docker", s.setDocker)
	signedIn.HandleFunc("POST /api/docker/test", s.testDocker)
	signedIn.HandleFunc("GET /api/containers", s.offeredContainers)
	signedIn.HandleFunc("GET /api/alerts", s.alerts)
	signedIn.HandleFunc("POST /api/alerts/test", s.testAlert)
	signedIn.HandleFunc("PUT /api/alerts/webhook", s.setWebhook)
	signedIn.HandleFunc("DELETE /api/alerts/webhook", s.removeWebhook)
	mux := http.NewServeMux()
	mux.Handle("/api/", s.signedInOnly(signedIn))
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/session", s.session)
	mux.HandleFunc("POST /api/session", s.signIn)
	mux.HandleFunc("DELETE /api/session", s.signOut)
	mux.HandleFunc("POST /api/setup/code", s.checkCode)
	mux.HandleFunc("POST /api/setup", s.setup)
	mux.Handle("/", http.FileServerFS(web))
	for _, page := range []string{"/settings", "/settings/{section}", "/plans", "/plans/{page...}", "/runs", "/runs/{id}"} {
		mux.HandleFunc("GET "+page, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, web, "index.html") })
	}
	mux.Handle("GET /assets/", cacheForever(http.FileServerFS(web)))
	s.http = &http.Server{Handler: ownSiteOnly(http.NewCrossOriginProtection().Handler(mux)), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	s.http.RegisterOnShutdown(endStreams) // otherwise an open page holds up shutdown
	go func() {
		if err := s.http.Serve(s.ln); err != http.ErrServerClosed {
			s.log.Fatalf("serve: %v", err)
		}
	}()
	s.runs.Go(s.followSchedules)
	s.runs.Go(s.followAlerts)
	s.runs.Go(s.followAWS)
	s.runs.Go(s.followSettings)
	return s, nil
}

// Addr is the host:port the service listens on.
func (s *Service) Addr() string { return s.ln.Addr().String() }

// Close stops a backup, gives open requests five seconds to finish, then stops the service.
func (s *Service) Close() error {
	s.mu.Lock()
	s.stopRuns()
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.http.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = s.http.Close() // often only a browser's spare connection that never sent a request
	}
	s.runs.Wait()
	return errors.Join(err, s.db.Close())
}

// ownSiteOnly makes browsers refuse anything fetched from another site, and showing the UI inside one.
func ownSiteOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		h.ServeHTTP(w, r)
	})
}

// cacheForever suits the built assets, whose names change with their content.
func cacheForever(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=31536000, immutable")
		h.ServeHTTP(w, r)
	})
}

// check only reads, so regular checks let the disks sleep. It logs a problem once.
func (s *Service) check() (problem string) {
	if err := s.db.check(); err != nil {
		problem = "the database is damaged or can't be read: " + err.Error()
	}
	s.watch.Lock()
	if problem == "" && s.unwritable != "" {
		problem = "the database can't be written: " + s.unwritable
	}
	s.watch.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if problem != "" && problem != s.problem {
		s.log.Printf("unhealthy: %s", problem)
	}
	s.problem = problem
	return problem
}

// health is open to everyone, so the reason for a problem is only in the log and for a signed-in user.
func (s *Service) health(w http.ResponseWriter, r *http.Request) {
	if s.check() != "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unhealthy"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type attentionItem struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// bellItem is under the bell. Plan is the one to open, or 0.
type bellItem struct {
	attentionItem
	Plan int64 `json:"plan"`
}

func (s *Service) state() map[string]any {
	attention := []bellItem{}
	concerns, _ := s.concerns() // if they can't be read, the check below says so
	for _, c := range concerns {
		attention = append(attention, bellItem{c.attentionItem, c.plan})
	}
	if title, problem := s.vault.exposure(); problem != "" {
		attention = append(attention, bellItem{attentionItem{title, problem}, 0})
	}
	for _, a := range s.alertFailures() {
		attention = append(attention, bellItem{a, 0})
	}
	body := map[string]any{"status": "ok", "rustic": s.rusticVersion, "time": s.now(), "attention": attention, "running": []runningItem{}, "queued": []int64{}, "lastEnded": 0}
	if running, queued, lastEnded, err := s.db.runState(); err == nil {
		for n, r := range running {
			running[n].Stalled = s.stalledSince(r.ID) != nil
			running[n].Progress = s.rustic.progressNow()
		}
		body["running"], body["queued"], body["lastEnded"] = running, queued, lastEnded
	}
	if status, err := s.copyStatus(); err == nil {
		body["settingsCopy"] = status
	}
	if problem := s.check(); problem != "" {
		body["status"], body["error"] = "unhealthy", problem
	}
	return body
}

// events sends the current state at once and then regularly, until the page closes, the
// session ends or the service stops.
func (s *Service) events(w http.ResponseWriter, r *http.Request, done <-chan struct{}) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // nginx would hold updates back
	out := http.NewResponseController(w)
	tick := time.NewTicker(updateInterval)
	defer tick.Stop()
	for {
		if signedIn, _ := s.sessions.check(s.sessionToken(r)); !signedIn {
			return
		}
		data, err := json.Marshal(s.state())
		if err != nil {
			s.log.Printf("live update: %v", err)
			return
		}
		out.SetWriteDeadline(time.Now().Add(10 * time.Second)) // ends streams to computers that vanished
		fmt.Fprintf(w, "data: %s\n\n", data)
		if out.Flush() != nil {
			return
		}
		select {
		case <-tick.C:
		case <-r.Context().Done():
			return
		case <-done:
			return
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
