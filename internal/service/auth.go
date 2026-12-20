package service

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	sessionCookie   = "rusticle_session"
	sessionIdle     = 12 * time.Hour
	minPasswordSize = 12 // characters; the setup page says so too
)

// newSetupCode returns 40 random bits in letters and digits that are hard to mix up.
func newSetupCode() string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[b[i]%32]
	}
	return string(b[:4]) + "-" + string(b[4:])
}

var typedCode = strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1")

func (s *Service) isSetupCode(typed string) bool {
	clean := func(code string) []byte { return []byte(typedCode.Replace(strings.ToUpper(code))) }
	return subtle.ConstantTimeCompare(clean(typed), clean(s.setupCode)) == 1
}

// hashing lets one password be hashed at a time, because each takes 19 MiB.
var hashing sync.Mutex

func argon2id(password string, salt []byte, time, memory uint32, threads uint8) []byte {
	hashing.Lock()
	defer hashing.Unlock()
	defer debug.FreeOSMemory() // otherwise an idle service keeps the 19 MiB for minutes
	return argon2.IDKey([]byte(password), salt, time, memory, threads, 32)
}

const hashFormat = "$argon2id$v=19$m=%d,t=%d,p=%d$"

func hashPassword(password string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	hash := argon2id(password, salt, 2, 19*1024, 1)
	b64 := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf(hashFormat, 19*1024, 2, 1) + b64(salt) + "$" + b64(hash)
}

func passwordMatches(password, stored string) (bool, error) {
	var memory, time uint32
	var threads uint8
	parts := strings.Split(stored, "$")
	if len(parts) != 6 {
		return false, errors.New("the stored admin password is damaged")
	}
	_, err := fmt.Sscanf(strings.Join(parts[:4], "$")+"$", hashFormat, &memory, &time, &threads)
	salt, saltErr := base64.RawStdEncoding.DecodeString(parts[4])
	hash, hashErr := base64.RawStdEncoding.DecodeString(parts[5])
	if err := errors.Join(err, saltErr, hashErr); err != nil {
		return false, fmt.Errorf("the stored admin password is damaged: %w", err)
	}
	return subtle.ConstantTimeCompare(argon2id(password, salt, time, memory, threads), hash) == 1, nil
}

// sessions are kept in memory only, so that using the UI doesn't wake the disks.
type sessions struct {
	now      func() time.Time
	mu       sync.Mutex
	lastUsed map[string]time.Time // by token; ended ones stay until the next sign-in
}

func (s *sessions) start() (token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, used := range s.lastUsed {
		if s.now().Sub(used) >= sessionIdle {
			delete(s.lastUsed, token)
		}
	}
	token = rand.Text()
	s.lastUsed[token] = s.now()
	return token
}

func (s *sessions) end(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.lastUsed, token)
}

// check also says whether a session that is over ended by inactivity. Only active use keeps it alive.
func (s *sessions) check(token string, active bool) (signedIn, inactive bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	used, known := s.lastUsed[token]
	if !known {
		return false, false
	}
	if s.now().Sub(used) >= sessionIdle {
		return false, true
	}
	if active {
		s.lastUsed[token] = s.now()
	}
	return true, false
}

func sessionToken(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

// signedInOnly guards the API. An open stream of live updates is not activity.
func (s *Service) signedInOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if signedIn, _ := s.sessions.check(sessionToken(r), r.URL.Path != "/api/events"); !signedIn {
			refuse(w, http.StatusUnauthorized, "sign in first")
			return
		}
		h.ServeHTTP(w, r)
	})
}

// opensPage counts opening the page as activity.
func (s *Service) opensPage(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.sessions.check(sessionToken(r), true)
		h.ServeHTTP(w, r)
	})
}

// session is what the page asks first. The page also asks when its live updates stop, so it is not activity.
func (s *Service) session(w http.ResponseWriter, r *http.Request) {
	hash, err := s.db.adminPassword()
	if err != nil {
		s.fail(w, err)
		return
	}
	token := sessionToken(r)
	signedIn, inactive := s.sessions.check(token, false)
	body := map[string]string{"state": "signedOut"}
	switch {
	case hash == "":
		body["state"] = "setup"
	case signedIn:
		body["state"] = "signedIn"
	case inactive:
		body["ended"] = "inactivity"
	case token != "":
		body["ended"] = "unknown" // a restart forgets why
	}
	writeJSON(w, http.StatusOK, body)
}

// checkCode lets the page move past its first step. Only setup itself counts.
func (s *Service) checkCode(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code string }
	if readJSON(w, r, &in) && s.unclaimed(w) && s.attempt(w, r, func() (bool, error) { return s.isSetupCode(in.Code), nil }) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) setup(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code, Password string }
	if !readJSON(w, r, &in) || !s.unclaimed(w) || !s.attempt(w, r, func() (bool, error) { return s.isSetupCode(in.Code), nil }) {
		return
	}
	if utf8.RuneCountInString(in.Password) < minPasswordSize {
		refuse(w, http.StatusBadRequest, fmt.Sprintf("the admin password needs at least %d characters", minPasswordSize))
		return
	}
	created, err := s.db.createAdmin(hashPassword(in.Password))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !created {
		refuse(w, http.StatusConflict, alreadyClaimed)
		return
	}
	s.startSession(w, r)
}

func (s *Service) signIn(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !readJSON(w, r, &in) {
		return
	}
	hash, err := s.db.adminPassword()
	if err != nil {
		s.fail(w, err)
		return
	}
	if hash == "" {
		refuse(w, http.StatusConflict, "setup is not finished")
		return
	}
	if s.attempt(w, r, func() (bool, error) { return passwordMatches(in.Password, hash) }) {
		s.startSession(w, r)
	}
}

func (s *Service) startSession(w http.ResponseWriter, r *http.Request) {
	s.sessions.end(sessionToken(r))
	s.setCookie(w, r, http.Cookie{Value: s.sessions.start()})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) signOut(w http.ResponseWriter, r *http.Request) {
	s.sessions.end(sessionToken(r))
	s.setCookie(w, r, http.Cookie{MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) setCookie(w http.ResponseWriter, r *http.Request, c http.Cookie) {
	c.Name, c.Path, c.HttpOnly, c.SameSite, c.Secure = sessionCookie, "/", true, http.SameSiteStrictMode, s.proxies.https(r)
	http.SetCookie(w, &c)
}

const alreadyClaimed = "setup is already finished"

func (s *Service) unclaimed(w http.ResponseWriter) bool {
	hash, err := s.db.adminPassword()
	if err != nil {
		s.fail(w, err)
		return false
	}
	if hash != "" {
		refuse(w, http.StatusConflict, alreadyClaimed)
		return false
	}
	return true
}

// attempt checks a code or password, unless its client got too many wrong. It answers the request unless the check passes.
func (s *Service) attempt(w http.ResponseWriter, r *http.Request, check func() (bool, error)) bool {
	client := s.proxies.client(r)
	// Counted before the check, so that attempts made at the same time can't pass the limit.
	if s.attempts.take(client) {
		passed, err := check()
		if err != nil {
			s.fail(w, err)
			return false
		}
		if passed {
			s.attempts.forget(client)
			return true
		}
	}
	reopens, paused := s.attempts.paused(client)
	if !paused {
		refuse(w, http.StatusUnauthorized, "wrong")
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(reopens.Sub(s.now()).Seconds()))))
	writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many wrong attempts", "reopensAt": reopens.UTC()})
	return false
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(into) != nil {
		refuse(w, http.StatusBadRequest, "the request could not be read")
		return false
	}
	return true
}

func refuse(w http.ResponseWriter, status int, reason string) {
	writeJSON(w, status, map[string]string{"error": reason})
}

func (s *Service) fail(w http.ResponseWriter, err error) {
	s.log.Printf("request failed: %v", err)
	refuse(w, http.StatusInternalServerError, "the service could not do this; its log says why")
}
