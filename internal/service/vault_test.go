package service_test

import (
	"context"
	"encoding/base64"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

func TestEncryptionKeyIsMadeOnceAndPrivate(t *testing.T) {
	o := options(t.TempDir(), newClock())
	path := filepath.Join(o.ConfigDir, "encryption.key")
	_, s := launch(t, o)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	made, _ := os.ReadFile(path)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	i := start(t, o)
	if now, _ := os.ReadFile(path); string(now) != string(made) {
		t.Error("the key changed with a restart")
	}
	if strings.Contains(i.log.String(), "encryption.key") {
		t.Errorf("a private key file was reported:\n%s", i.log)
	}
}

// forgetKey leaves a migrated database that never had a key.
func forgetKey(t *testing.T, o service.Options) {
	t.Helper()
	_, s := launch(t, o)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), "DELETE FROM secrets")
}

func TestKeyFileFromAnInterruptedFirstStartIsUsed(t *testing.T) {
	o := options(t.TempDir(), newClock())
	path := filepath.Join(o.ConfigDir, "encryption.key")
	forgetKey(t, o)
	before, _ := os.ReadFile(path)
	start(t, o)
	if now, _ := os.ReadFile(path); len(before) == 0 || string(now) != string(before) {
		t.Error("the key changed")
	}
}

func TestConcurrentFirstStartsAgreeOnOneKey(t *testing.T) {
	program, err := buildRusticle()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, program)
	}
	// run starts processes on one config folder at the same time, stops them, and returns the logs of those that started and failed.
	run := func(configDir string, processes int) (started, failed []string) {
		logs, cmds, ended := make([]*logBuffer, processes), make([]*exec.Cmd, processes), make([]chan struct{}, processes)
		for n := range cmds {
			logs[n], ended[n] = &logBuffer{}, make(chan struct{})
			cmds[n] = exec.Command(program, "-listen", "127.0.0.1:0", "-config", configDir, "-rustic", rusticPath)
			cmds[n].Stderr = logs[n]
			if err := cmds[n].Start(); err != nil {
				t.Fatal(err)
			}
			go func() { cmds[n].Wait(); close(ended[n]) }()
		}
		for n := range cmds {
			for deadline := time.Now().Add(20 * time.Second); !strings.Contains(logs[n].String(), "listening on") && time.Now().Before(deadline); {
				select {
				case <-ended[n]:
					deadline = time.Time{}
				case <-time.After(5 * time.Millisecond):
				}
			}
		}
		for n := range cmds {
			cmds[n].Process.Signal(syscall.SIGTERM)
			<-ended[n]
			if log := logs[n].String(); strings.Contains(log, "listening on") {
				started = append(started, log)
			} else {
				failed = append(failed, log)
			}
		}
		return started, failed
	}
	for round := range 40 {
		o := options(t.TempDir(), newClock())
		migrated := round%2 == 1
		if migrated { // so that the processes meet at the key instead of at the migrations
			forgetKey(t, o)
			if err := os.Remove(filepath.Join(o.ConfigDir, "encryption.key")); err != nil {
				t.Fatal(err)
			}
		}
		started, failed := run(o.ConfigDir, 4)
		if len(started) == 0 || migrated && len(failed) > 0 {
			t.Errorf("round %d: %d started; failures: %q", round, len(started), failed)
		}
		if _, failed := run(o.ConfigDir, 1); len(failed) > 0 {
			t.Fatalf("round %d: the restart failed: %s", round, failed[0])
		}
	}
}

func TestMissingOrWrongEncryptionKeyStopsTheService(t *testing.T) {
	otherKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for name, c := range map[string]struct {
		breakIt func(path string) error
		want    string
	}{
		"missing": {os.Remove, "no such file"},
		"wrong":   {func(path string) error { return os.WriteFile(path, []byte(otherKey), 0o600) }, "not the key this database was made with"},
		"damaged": {func(path string) error { return os.WriteFile(path, nil, 0o600) }, "32 random bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			o := options(t.TempDir(), newClock())
			path := filepath.Join(o.ConfigDir, "encryption.key")
			_, s := launch(t, o)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			right, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.breakIt(path); err != nil {
				t.Fatal(err)
			}
			broken, _ := os.ReadFile(path)

			o.Log = log.New(&logBuffer{}, "", 0)
			s, err = service.Start(context.Background(), o)
			if err == nil {
				s.Close()
				t.Fatal("started without the right key")
			}
			if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "put the same key back") && name != "damaged" {
				t.Errorf("error = %v", err)
			}
			if now, _ := os.ReadFile(path); string(now) != string(broken) {
				t.Error("the key file was replaced")
			}

			if err := os.WriteFile(path, right, 0o600); err != nil {
				t.Fatal(err)
			}
			start(t, o)
		})
	}
}

func TestEncryptionKeyFromADockerSecret(t *testing.T) {
	o := options(t.TempDir(), newClock())
	o.KeyFile = filepath.Join(t.TempDir(), "rusticle_key")
	if err := os.WriteFile(o.KeyFile, []byte(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))+"\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	i := start(t, o).claim(t)
	if _, err := os.Stat(filepath.Join(o.ConfigDir, "encryption.key")); !os.IsNotExist(err) {
		t.Errorf("a key file was made beside the Docker secret: %v", err)
	}
	// Docker decides the owner and mode of a secret.
	if u, _ := i.follow(t)(); len(u.Attention) != 0 {
		t.Errorf("attention = %+v", u.Attention)
	}
}

func TestMissingDockerSecretIsNotReplaced(t *testing.T) {
	o := options(t.TempDir(), newClock())
	o.KeyFile, o.Log = filepath.Join(t.TempDir(), "rusticle_key"), log.New(&logBuffer{}, "", 0)
	s, err := service.Start(context.Background(), o)
	if err == nil {
		s.Close()
		t.Fatal("started without the key it was told to use")
	}
	if text := err.Error(); strings.Contains(text, "put the same key back") || !strings.Contains(text, "openssl rand -base64 32") || !strings.Contains(text, "-key-file") {
		t.Errorf("error = %v, want how to make the first key", err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(o.KeyFile)); len(entries) != 0 {
		t.Errorf("a key was made: %v", entries)
	}
}

// Some NAS disks accept a new mode but ignore it.
func TestReadableEncryptionKeyNeedsAttention(t *testing.T) {
	o := options(t.TempDir(), newClock())
	path := filepath.Join(o.ConfigDir, "encryption.key")
	i, s := launch(t, o)
	i.claim(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}

	i = start(t, o)
	if !strings.Contains(i.log.String(), "mode 0666") {
		t.Errorf("the log doesn't explain the problem:\n%s", i.log)
	}
	if a := i.send(t, "GET", "/api/health", nil); a.status != 200 {
		t.Errorf("health = %+v, want the service to keep running", a)
	}
	i.send(t, "POST", "/api/session", body{"password": password})
	u, _ := i.follow(t)()
	if u.Status != "ok" || len(u.Attention) != 1 || u.Attention[0].Title != "The encryption key file is not private" || !strings.Contains(u.Attention[0].Text, "mode 0666") {
		t.Errorf("update = %+v, want one item about the mode", u)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if u, _ := i.follow(t)(); len(u.Attention) != 0 {
		t.Errorf("attention after the mode was corrected = %+v", u.Attention)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if u, _ := i.follow(t)(); len(u.Attention) != 1 || u.Attention[0].Title != "The encryption key file can't be checked" {
		t.Errorf("attention without a key file = %+v", u.Attention)
	}
}
