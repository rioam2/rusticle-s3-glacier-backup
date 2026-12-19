// Package service is the always-on Rusticle service: its HTTP API, UI files and database.
package service

import (
	"context"
	"database/sql"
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

//go:embed web
var files embed.FS

// Options holds everything the service takes from outside, so tests can replace it.
type Options struct {
	Listen    string // host:port
	ConfigDir string // holds the database
	Rustic    string // rustic binary, as a path or a name on PATH
	Now       func() time.Time
}

// Service is a running service. Stop it with Close.
type Service struct {
	now    func() time.Time
	rustic string // version
	db     *sql.DB
	ln     net.Listener
	http   *http.Server
}

// Start returns once the service accepts requests.
func Start(ctx context.Context, o Options) (*Service, error) {
	web, err := fs.Sub(files, "web")
	if err != nil {
		return nil, err
	}
	out, err := exec.CommandContext(ctx, o.Rustic, "--version").Output()
	if err != nil {
		return nil, fmt.Errorf("run rustic: %w", err)
	}
	// Some builds print "rustic 0.12.0" and others "rustic v0.12.0".
	version := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(string(out)), "rustic "), "v")
	s := &Service{now: o.Now, rustic: version}
	if s.db, err = openStore(o.ConfigDir); err != nil {
		return nil, err
	}
	if s.ln, err = net.Listen("tcp", o.Listen); err != nil {
		s.db.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	mux.Handle("GET /", http.FileServerFS(web))
	s.http = &http.Server{Handler: ownSiteOnly(mux), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		if err := s.http.Serve(s.ln); err != http.ErrServerClosed {
			log.Fatalf("serve: %v", err)
		}
	}()
	return s, nil
}

// Addr is the host:port the service listens on.
func (s *Service) Addr() string { return s.ln.Addr().String() }

// Close finishes open requests and stops the service.
func (s *Service) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return errors.Join(s.http.Shutdown(ctx), s.db.Close())
}

// ownSiteOnly makes browsers refuse anything fetched from another site.
func ownSiteOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		h.ServeHTTP(w, r)
	})
}

// health only reads, so regular health checks let the disks sleep.
func (s *Service) health(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{"status": "ok", "rustic": s.rustic, "time": s.now().UTC()}
	code := http.StatusOK
	version, err := schemaVersion(s.db)
	if err == nil && version == 0 {
		err = errors.New("it is empty")
	}
	if err != nil {
		body["status"], body["error"] = "unhealthy", "the database is damaged or can't be read: "+err.Error()
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, body)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
