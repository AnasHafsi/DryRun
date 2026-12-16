package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// ---- passwords ----------------------------------------------------------

const (
	argonTime    = 2
	argonMemory  = 19 * 1024 // 19 MiB, the OWASP minimum for argon2id with t=2, p=1
	argonThreads = 1
)

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, 32)
	defer freeMemory()
	return fmt.Sprintf("argon2id$%d$%d$%d$%s$%s", argonTime, argonMemory, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// checkPassword verifies a hash. It also reads Django's pbkdf2_sha256 hashes, so people
// moving from the Python version keep their passwords. `upgrade` says to re-hash.
func checkPassword(password, encoded string) (ok, upgrade bool) {
	parts := strings.Split(encoded, "$")
	switch {
	case len(parts) == 6 && parts[0] == "argon2id":
		t, _ := strconv.Atoi(parts[1])
		m, _ := strconv.Atoi(parts[2])
		p, _ := strconv.Atoi(parts[3])
		salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
		want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
		if err1 != nil || err2 != nil || t < 1 || m < 8 || p < 1 {
			return false, false
		}
		got := argon2.IDKey([]byte(password), salt, uint32(t), uint32(m), uint8(p), uint32(len(want)))
		defer freeMemory()
		return subtle.ConstantTimeCompare(got, want) == 1, false
	case len(parts) == 4 && parts[0] == "pbkdf2_sha256":
		iter, err := strconv.Atoi(parts[1])
		want, err2 := base64.StdEncoding.DecodeString(parts[3])
		if err != nil || err2 != nil || iter < 1 {
			return false, false
		}
		got, err := pbkdf2.Key(sha256.New, password, []byte(parts[2]), iter, len(want))
		if err != nil {
			return false, false
		}
		return subtle.ConstantTimeCompare(got, want) == 1, true
	}
	return false, false
}

// A real hash to compare against when the username does not exist, so timing does not leak it.
var dummyHash, _ = hashPassword("not-a-real-password")

func validatePassword(password, username string) string {
	switch {
	case len(password) < 8:
		return "This password is too short. It must contain at least 8 characters."
	case strings.EqualFold(password, username):
		return "The password is too similar to the username."
	}
	digits := true
	for _, r := range password {
		if r < '0' || r > '9' {
			digits = false
			break
		}
	}
	if digits {
		return "This password is entirely numeric."
	}
	return ""
}

// ---- users --------------------------------------------------------------

func (a *App) userByID(id int64) (*User, error) {
	var u User
	var staff, active int
	var created int64
	err := a.db.QueryRow(`SELECT id, username, is_staff, is_active, created FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Username, &staff, &active, &created)
	if err != nil {
		return nil, err
	}
	u.IsStaff, u.IsActive, u.Created = staff == 1, active == 1, time.Unix(created, 0)
	return &u, nil
}

func (a *App) createUser(username, password string, staff bool) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, errors.New("username is required")
	}
	if msg := validatePassword(password, username); msg != "" {
		return nil, errors.New(msg)
	}
	hash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	res, err := a.db.Exec(`INSERT INTO users (username, password_hash, is_staff, is_active, created)
		VALUES (?, ?, ?, 1, ?)`, username, hash, b2i(staff), time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, errors.New("a user with that username already exists")
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return a.userByID(id)
}

func (a *App) setPassword(userID int64, password string) error {
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	_, err = a.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, userID)
	return err
}

func (a *App) userCount() (n int, err error) {
	err = a.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return
}

// authenticate returns the user for a correct username and password.
func (a *App) authenticate(username, password string) *User {
	var id int64
	var hash string
	var active int
	err := a.db.QueryRow(`SELECT id, password_hash, is_active FROM users WHERE username = ?`, username).
		Scan(&id, &hash, &active)
	if err != nil {
		checkPassword(password, dummyHash)
		return nil
	}
	ok, upgrade := checkPassword(password, hash)
	if !ok || active != 1 {
		return nil
	}
	if upgrade {
		a.setPassword(id, password)
	}
	u, err := a.userByID(id)
	if err != nil {
		return nil
	}
	return u
}

// ---- login rate limit ---------------------------------------------------

const (
	failureLimit  = 5
	failureWindow = 30 * time.Minute
)

// locked reports whether this address, or this username, has had too many failures lately.
func (a *App) locked(ip, username string) bool {
	since := time.Now().Add(-failureWindow).Unix()
	var byIP, byUser int
	a.db.QueryRow(`SELECT COUNT(*) FROM login_failures WHERE ip = ? AND at > ?`, ip, since).Scan(&byIP)
	a.db.QueryRow(`SELECT COUNT(*) FROM login_failures WHERE username = ? AND at > ?`, strings.ToLower(username), since).Scan(&byUser)
	return byIP >= failureLimit || byUser >= failureLimit
}

func (a *App) recordFailure(ip, username string) {
	a.db.Exec(`INSERT INTO login_failures (ip, username, at) VALUES (?, ?, ?)`, ip, strings.ToLower(username), time.Now().Unix())
}

func (a *App) clearFailures(ip, username string) {
	a.db.Exec(`DELETE FROM login_failures WHERE ip = ? AND username = ?`, ip, strings.ToLower(username))
}

// clientIP is the address used for rate limiting. Behind Nginx Proxy Manager the socket
// address is the proxy, so X-Real-IP is used; NPM sets it and overwrites any client value.
// X-Forwarded-For is not used because proxies append to it and clients can spoof it.
// Only trust it when the app is reachable solely through the proxy (HTTPS=1).
func (a *App) clientIP(r *http.Request) string {
	if a.cfg.BehindProxy {
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---- sessions -----------------------------------------------------------

const (
	cookieName = "dryrun_session"
	sessionAge = 90 * 24 * time.Hour
)

type Session struct {
	ID     string
	UserID int64
	data   map[string]json.RawMessage
	dirty  bool
}

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *App) loadSession(r *http.Request) *Session {
	s := &Session{data: map[string]json.RawMessage{}}
	cookie, err := r.Cookie(cookieName)
	if err != nil || len(cookie.Value) != 64 {
		return s
	}
	var uid sql.NullInt64
	var data string
	err = a.db.QueryRow(`SELECT user_id, data FROM sessions WHERE id = ? AND expires > ?`,
		cookie.Value, time.Now().Unix()).Scan(&uid, &data)
	if err != nil {
		return s
	}
	s.ID, s.UserID = cookie.Value, uid.Int64
	if json.Unmarshal([]byte(data), &s.data) != nil || s.data == nil {
		s.data = map[string]json.RawMessage{}
	}
	return s
}

func (s *Session) Get(key string, into any) bool {
	raw, ok := s.data[key]
	return ok && json.Unmarshal(raw, into) == nil
}

func (s *Session) Set(key string, value any) {
	b, _ := json.Marshal(value)
	s.data[key] = b
	s.dirty = true
}

// Login starts a fresh session for the user, so an old id can't be reused.
func (a *App) login(w http.ResponseWriter, old *Session, userID int64) *Session {
	if old.ID != "" {
		a.db.Exec(`DELETE FROM sessions WHERE id = ?`, old.ID)
	}
	s := &Session{ID: newToken(), UserID: userID, data: map[string]json.RawMessage{}, dirty: true}
	a.saveSession(w, s)
	return s
}

func (a *App) logout(w http.ResponseWriter, s *Session) {
	if s.ID != "" {
		a.db.Exec(`DELETE FROM sessions WHERE id = ?`, s.ID)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: a.cfg.BehindProxy, SameSite: http.SameSiteLaxMode})
}

func (a *App) saveSession(w http.ResponseWriter, s *Session) {
	if !s.dirty {
		return
	}
	if s.ID == "" {
		s.ID = newToken()
	}
	data, _ := json.Marshal(s.data)
	expires := time.Now().Add(sessionAge)
	var uid any
	if s.UserID != 0 {
		uid = s.UserID
	}
	a.db.Exec(`INSERT INTO sessions (id, user_id, data, expires) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET user_id = excluded.user_id, data = excluded.data, expires = excluded.expires`,
		s.ID, uid, string(data), expires.Unix())
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.ID, Path: "/", Expires: expires,
		HttpOnly: true, Secure: a.cfg.BehindProxy, SameSite: http.SameSiteLaxMode})
	s.dirty = false
}

// freeMemory hands memory used by password hashing back to the system.
func freeMemory() { debug.FreeOSMemory() }

func (a *App) cleanup() {
	now := time.Now()
	a.db.Exec(`DELETE FROM sessions WHERE expires < ?`, now.Unix())
	a.db.Exec(`DELETE FROM login_failures WHERE at < ?`, now.Add(-failureWindow).Unix())
}

func parseInt(s string) (int64, error) { return strconv.ParseInt(s, 10, 64) }
