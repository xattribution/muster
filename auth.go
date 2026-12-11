package main

// Sign-in. Muster has one owner account, made on first launch with the setup key
// printed in the container log. Sessions are random ids in a Secure, HttpOnly,
// SameSite=Strict cookie, and every state-changing request must also come from
// Muster's own origin.

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const sessionCookie = "muster_session"
const sessionTTL = 30 * 24 * time.Hour

// dummyHash is checked when a username doesn't exist, so both cases take as long.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("muster-timing"), 12)

func (a *App) setupDone() bool {
	var n int
	_ = a.st.db.QueryRow(`SELECT count(*) FROM users`).Scan(&n)
	return n > 0
}

// setupKey is made once and printed in the log until setup is done.
func (a *App) setupKey() string {
	k := a.st.get("setup_key")
	if k == "" {
		k = randToken(12)
		a.st.set("setup_key", k)
	}
	return k
}

func (s *Store) createOwner(name, pw string) error {
	if len(pw) < 12 {
		return errors.New("use a password of at least 12 characters")
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("enter a username")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), 12)
	if err != nil {
		return err
	}
	_, err = s.exec(`INSERT INTO users(name, pw_hash, created) VALUES(?,?,?)`, strings.TrimSpace(name), string(h), now())
	return err
}

func (s *Store) setPassword(pw string) error {
	if len(pw) < 12 {
		return errors.New("use a password of at least 12 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), 12)
	if err != nil {
		return err
	}
	if _, err := s.exec(`UPDATE users SET pw_hash=?`, string(h)); err != nil {
		return err
	}
	_, err = s.exec(`DELETE FROM sessions`)
	return err
}

func (s *Store) checkLogin(name, pw string) (int64, bool) {
	var id int64
	var h string
	err := s.db.QueryRow(`SELECT id, pw_hash FROM users WHERE name=?`, strings.TrimSpace(name)).Scan(&id, &h)
	if err != nil {
		// spend the same time as a real check, so timing doesn't reveal usernames
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(pw))
		return 0, false
	}
	return id, bcrypt.CompareHashAndPassword([]byte(h), []byte(pw)) == nil
}

func (a *App) newSession(w http.ResponseWriter, r *http.Request, uid int64) {
	id := randToken(32)
	_, _ = a.st.exec(`INSERT INTO sessions(id, user_id, created, expires, ip, ua) VALUES(?,?,?,?,?,?)`,
		sha(id), uid, now(), now()+int64(sessionTTL/time.Second), clientIP(r), trunc(r.UserAgent(), 200))
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL / time.Second)})
}

func (a *App) endSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_, _ = a.st.exec(`DELETE FROM sessions WHERE id=?`, sha(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

func (a *App) signedIn(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return false
	}
	var exp int64
	if a.st.db.QueryRow(`SELECT expires FROM sessions WHERE id=?`, sha(c.Value)).Scan(&exp) != nil {
		return false
	}
	return exp > now()
}

// sameOrigin rejects cross-site form posts. SameSite=Strict already keeps the
// cookie off them; this is the second lock.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		o = r.Header.Get("Referer")
	}
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

// requireUser sends visitors to setup or sign-in, and checks the origin of posts.
func (a *App) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.setupDone() {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		if !a.signedIn(r) {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			http.Error(w, "This request did not come from Muster's own page.", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ---- rate limiting for guesses (copied from Burrow's auth.go) ----

type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

// take records an attempt for key and reports whether it is within max per window.
func (l *limiter) take(key string, max int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := time.Now()
	cut := t.Add(-window)
	h := l.hits[key]
	i := 0
	for ; i < len(h) && h[i].Before(cut); i++ {
	}
	h = h[i:]
	if len(h) >= max {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, t)
	return true
}
