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
	sessionIdle     = 12 * time.Hour
	minPasswordSize = 12 // characters; the setup page says so too
)

// newOneTimeCode returns 40 random bits in letters and digits that are hard to mix up.
func newOneTimeCode() string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[b[i]%32]
	}
	return string(b[:4]) + "-" + string(b[4:])
}

var typedCode = strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1")

func (s *Service) isOneTimeCode(typed string) bool {
	clean := func(code string) []byte { return []byte(typedCode.Replace(strings.ToUpper(code))) }
	return subtle.ConstantTimeCompare(clean(typed), clean(s.oneTimeCode)) == 1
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

// keepAlive counts as activity, but doesn't bring back a session that is over.
func (s *sessions) keepAlive(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if used, known := s.lastUsed[token]; known && s.now().Sub(used) < sessionIdle {
		s.lastUsed[token] = s.now()
	}
}

// check also says whether a session that is over ended by inactivity.
func (s *sessions) check(token string) (signedIn, inactive bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	used, known := s.lastUsed[token]
	if !known {
		return false, false
	}
	if s.now().Sub(used) >= sessionIdle {
		return false, true
	}
	return true, false
}

// sessionCookie names the cookie. Browsers refuse to replace a secure cookie over plain HTTP, so HTTPS has its own.
func (s *Service) sessionCookie(r *http.Request) string {
	if s.proxies.https(r) {
		return "__Host-rusticle_session"
	}
	return "rusticle_session"
}

func (s *Service) sessionToken(r *http.Request) string {
	c, err := r.Cookie(s.sessionCookie(r))
	if err != nil {
		return ""
	}
	return c.Value
}

// signedInOnly guards the API. Only actions are activity here, because pages also read by
// themselves. They report through session that someone opened them.
func (s *Service) signedInOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := s.sessionToken(r)
		if r.Method != http.MethodGet {
			s.sessions.keepAlive(token)
		}
		if signedIn, _ := s.sessions.check(token); !signedIn {
			refuse(w, http.StatusUnauthorized, "sign in first")
			return
		}
		h.ServeHTTP(w, r)
	})
}

// session is what the page asks when someone opens it or returns to it, which is activity.
// It adds "passive" when it asks by itself, because its live updates stopped.
func (s *Service) session(w http.ResponseWriter, r *http.Request) {
	hash, err := s.db.adminPassword()
	if err != nil {
		s.fail(w, err)
		return
	}
	token := s.sessionToken(r)
	if !r.URL.Query().Has("passive") {
		s.sessions.keepAlive(token)
	}
	signedIn, inactive := s.sessions.check(token)
	connected, err := s.db.connected()
	if err != nil {
		s.fail(w, err)
		return
	}
	confirmed, err := s.db.kitConfirmed()
	if err != nil {
		s.fail(w, err)
		return
	}
	body := map[string]string{"state": "signedOut"}
	switch {
	case hash == "":
		body["state"] = "setup"
	case signedIn && !connected:
		body["state"] = "connect"
	case signedIn && !confirmed:
		body["state"] = "kit" // the last step of setup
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
	if _, ok := s.readCode(w, r); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

// readCode returns the password sent along with the right one-time code. It answers the request unless ok.
func (s *Service) readCode(w http.ResponseWriter, r *http.Request) (password string, ok bool) {
	var in struct{ Code, Password string }
	ok = readJSON(w, r, &in) && s.unclaimed(w) && s.attempt(w, r, func() (bool, error) { return s.isOneTimeCode(in.Code), nil })
	return in.Password, ok
}

func (s *Service) setup(w http.ResponseWriter, r *http.Request) {
	password, ok := s.readCode(w, r)
	if !ok {
		return
	}
	if utf8.RuneCountInString(password) < minPasswordSize {
		refuse(w, http.StatusBadRequest, fmt.Sprintf("the admin password needs at least %d characters", minPasswordSize))
		return
	}
	created, err := s.db.createAdmin(hashPassword(password))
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
	s.sessions.end(s.sessionToken(r))
	s.setCookie(w, r, http.Cookie{Value: s.sessions.start()})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) signOut(w http.ResponseWriter, r *http.Request) {
	s.sessions.end(s.sessionToken(r))
	s.setCookie(w, r, http.Cookie{MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) setCookie(w http.ResponseWriter, r *http.Request, c http.Cookie) {
	c.Name, c.Path, c.HttpOnly, c.SameSite, c.Secure = s.sessionCookie(r), "/", true, http.SameSiteStrictMode, s.proxies.https(r)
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
	return readJSONUpTo(w, r, into, 4096)
}

func readJSONUpTo(w http.ResponseWriter, r *http.Request, into any, size int64) bool {
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, size)).Decode(into); err != nil {
		reason := "the request could not be read"
		if tooLarge := new(http.MaxBytesError); errors.As(err, &tooLarge) {
			reason = fmt.Sprintf("what you entered is too long, and can be at most %d KB", size>>10)
		}
		refuse(w, http.StatusBadRequest, reason)
		return false
	}
	http.NewResponseController(w).SetReadDeadline(time.Time{}) // it would cancel requests that take longer
	return true
}

func refuse(w http.ResponseWriter, status int, reason string) {
	writeJSON(w, status, map[string]string{"error": reason})
}

func (s *Service) fail(w http.ResponseWriter, err error) {
	s.log.Printf("request failed: %v", err)
	if err := s.db.probe(); err != nil && s.runsContext.Err() == nil {
		s.noteDatabase(err)
	}
	refuse(w, http.StatusInternalServerError, "the service could not do this; its log says why")
}
