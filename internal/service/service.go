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
	"os/exec"
	"strings"
	"time"
)

//go:embed all:web
var webFiles embed.FS

// updateInterval is how often an open page hears from the service. Pages take a longer
// silence as a lost connection (see ui/src/live.ts).
const updateInterval = 5 * time.Second

// Options holds everything the service takes from outside, so tests can replace it.
type Options struct {
	Listen    string // host:port
	ConfigDir string // holds the database
	Rustic    string // rustic binary, as a path or a name on PATH
	Now       func() time.Time
}

// Service is a running service. Stop it with Close.
type Service struct {
	now           func() time.Time
	rusticVersion string
	db            *store
	ln            net.Listener
	http          *http.Server
}

// Start returns once the service accepts requests.
func Start(ctx context.Context, o Options) (*Service, error) {
	web, err := fs.Sub(webFiles, "web/dist")
	if err != nil {
		return nil, err
	}
	if _, err := fs.Stat(web, "index.html"); err != nil {
		return nil, errors.New("the UI was not built into this program: run \"npm ci && npm run build\" in ui/, then build again")
	}
	out, err := exec.CommandContext(ctx, o.Rustic, "--version").Output()
	if err != nil {
		return nil, fmt.Errorf("run rustic: %w", err)
	}
	// Some builds print "rustic 0.12.0" and others "rustic v0.12.0".
	version := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(string(out)), "rustic "), "v")
	s := &Service{now: o.Now, rusticVersion: version}
	if s.db, err = openStore(o.ConfigDir); err != nil {
		return nil, err
	}
	if s.ln, err = net.Listen("tcp", o.Listen); err != nil {
		s.db.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	streams, endStreams := context.WithCancel(context.Background())
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) { s.events(w, r, streams.Done()) })
	mux.Handle("GET /", http.FileServerFS(web))
	mux.Handle("GET /assets/", cacheForever(http.FileServerFS(web)))
	s.http = &http.Server{Handler: ownSiteOnly(mux), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	s.http.RegisterOnShutdown(endStreams) // otherwise an open page holds up shutdown
	go func() {
		if err := s.http.Serve(s.ln); err != http.ErrServerClosed {
			log.Fatalf("serve: %v", err)
		}
	}()
	return s, nil
}

// Addr is the host:port the service listens on.
func (s *Service) Addr() string { return s.ln.Addr().String() }

// Close gives open requests five seconds to finish, then stops the service.
func (s *Service) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.http.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = s.http.Close() // often only a browser's spare connection that never sent a request
	}
	return errors.Join(err, s.db.Close())
}

// ownSiteOnly makes browsers refuse anything fetched from another site.
func ownSiteOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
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

// state only reads, so regular checks let the disks sleep.
func (s *Service) state() (body map[string]any, healthy bool) {
	body = map[string]any{"status": "ok", "rustic": s.rusticVersion, "time": s.now().UTC()}
	if err := s.db.check(); err != nil {
		body["status"], body["error"] = "unhealthy", "the database is damaged or can't be read: "+err.Error()
		return body, false
	}
	return body, true
}

func (s *Service) health(w http.ResponseWriter, r *http.Request) {
	body, healthy := s.state()
	code := http.StatusOK
	if !healthy {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, body)
}

// events sends the current state at once and then regularly, until the page or the service closes.
func (s *Service) events(w http.ResponseWriter, r *http.Request, done <-chan struct{}) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // nginx would hold updates back
	out := http.NewResponseController(w)
	tick := time.NewTicker(updateInterval)
	defer tick.Stop()
	for {
		body, _ := s.state()
		data, err := json.Marshal(body)
		if err != nil {
			log.Printf("live update: %v", err)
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
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
