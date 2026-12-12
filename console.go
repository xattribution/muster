package main

// The Console: live terminals (and, in console_pve.go, Proxmox screens) in the
// browser, served from the same process and port as the rest of Muster.
//
// A terminal session is an SSH shell opened with a five-minute certificate
// (console_ca.go). It belongs to Muster, not to a browser window: the first
// window to open it controls it, later ones watch, any can take control, and a
// reload or pop-out reattaches to the same shell. New windows get the recent
// output first, so they show the screen as it is. Sessions close after 15
// minutes without input (with a warning at 13), after 8 hours in any case, and
// 60 seconds after the last window closes.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

const (
	consoleIdleWarn = 13 * time.Minute
	consoleIdle     = 15 * time.Minute
	consoleHard     = 8 * time.Hour
	consoleGrace    = 60 * time.Second
	consoleScroll   = 256 << 10
)

const consoleSchema = `CREATE TABLE IF NOT EXISTS console_log (id TEXT PRIMARY KEY, asset TEXT NOT NULL, kind TEXT NOT NULL, account TEXT NOT NULL, client TEXT NOT NULL, started INTEGER NOT NULL, ended INTEGER NOT NULL DEFAULT 0, why TEXT NOT NULL DEFAULT '');`

type consoleMgr struct {
	mu       sync.Mutex
	sessions map[string]*consoleSession
	timing   struct{ idleWarn, idle, hard, grace time.Duration } // shortened in tests
}

func newConsoleMgr() *consoleMgr {
	m := &consoleMgr{sessions: map[string]*consoleSession{}}
	m.timing.idleWarn, m.timing.idle, m.timing.hard, m.timing.grace = consoleIdleWarn, consoleIdle, consoleHard, consoleGrace
	return m
}

type consoleMsg struct {
	text bool
	data []byte
}

type viewer struct {
	out    chan consoleMsg
	client string
	since  int64
	gone   chan struct{}
	poll   bool      // a window that reads by polling (the app, agents), not a websocket
	seen   time.Time // its last poll
}

type consoleSession struct {
	ID      string `json:"id"`
	Asset   string `json:"asset"`
	Kind    string `json:"kind"` // terminal or desktop
	Account string `json:"account"`
	Client  string `json:"client"`
	Started int64  `json:"started"`

	m          *consoleMgr
	a          *App
	mu         sync.Mutex
	lastInput  time.Time
	warned     bool
	viewers    map[*viewer]bool
	controller *viewer
	scroll     []byte
	total      int64         // bytes of output so far; scroll holds the last len(scroll) of them
	changed    chan struct{} // closed and replaced on new output, for polling windows
	polls      map[string]*viewer
	stdin      io.Writer
	resize     func(cols, rows int)
	closer     func()
	done       chan struct{}
	once       sync.Once
	grace      *time.Timer
}

func newSessionID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SessionView is what lists and tools show of a session.
type SessionView struct {
	ID       string `json:"id"`
	Asset    string `json:"asset"`
	Kind     string `json:"kind"`
	Account  string `json:"account"`
	Client   string `json:"client"`
	Started  string `json:"started"`
	StartTS  int64  `json:"-"`
	Viewers  int    `json:"viewers"`
	IdleSecs int    `json:"idle_seconds"`
}

func (m *consoleMgr) list() []SessionView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SessionView{}
	for _, s := range m.sessions {
		s.mu.Lock()
		out = append(out, SessionView{ID: s.ID, Asset: s.Asset, Kind: s.Kind, Account: s.Account, Client: s.Client, Started: ts(s.Started), StartTS: s.Started, Viewers: len(s.viewers), IdleSecs: int(time.Since(s.lastInput).Seconds())})
		s.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartTS < out[j].StartTS })
	return out
}

func (m *consoleMgr) get(id string) *consoleSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

// forAsset is the live terminal on an asset, if there is one, so a second
// window joins it instead of opening another shell.
func (m *consoleMgr) forAsset(asset, kind string) *consoleSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if strings.EqualFold(s.Asset, asset) && s.Kind == kind {
			return s
		}
	}
	return nil
}

func (m *consoleMgr) add(s *consoleSession) {
	m.mu.Lock()
	m.sessions[s.ID] = s
	m.mu.Unlock()
	_, _ = s.a.st.exec(`INSERT INTO console_log(id, asset, kind, account, client, started) VALUES(?,?,?,?,?,?)`, s.ID, s.Asset, s.Kind, s.Account, s.Client, s.Started)
	log.Printf("console: %s session %s on %s as %s from %s", s.Kind, s.ID[:8], s.Asset, s.Account, s.Client)
	go s.watch()
}

// end closes a session for why, telling every window.
func (s *consoleSession) end(why string) {
	s.once.Do(func() {
		// the closed message is queued before done closes, so every window's writer
		// still has it to send when it sees done
		msg, _ := json.Marshal(map[string]any{"t": "closed", "why": why})
		s.mu.Lock()
		for v := range s.viewers {
			select {
			case v.out <- consoleMsg{text: true, data: msg}:
			default:
			}
		}
		s.mu.Unlock()
		close(s.done)
		if s.closer != nil {
			s.closer()
		}
		s.m.mu.Lock()
		delete(s.m.sessions, s.ID)
		s.m.mu.Unlock()
		_, _ = s.a.st.exec(`UPDATE console_log SET ended=?, why=? WHERE id=?`, now(), why, s.ID)
		log.Printf("console: session %s on %s ended: %s", s.ID[:8], s.Asset, why)
	})
}

func (s *consoleSession) watch() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	start := time.Now()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
		}
		s.mu.Lock()
		for _, p := range s.polls {
			if time.Since(p.seen) > 45*time.Second {
				s.dropLocked(p)
			}
		}
		idle := time.Since(s.lastInput)
		warn := idle >= s.m.timing.idleWarn && !s.warned
		if warn {
			s.warned = true
		}
		s.mu.Unlock()
		switch {
		case time.Since(start) >= s.m.timing.hard:
			s.end("It reached the 8-hour limit.")
			return
		case idle >= s.m.timing.idle:
			s.end("Closed after 15 minutes without input.")
			return
		case warn:
			s.broadcast(true, mustJSON(map[string]any{"t": "warn", "in": int((s.m.timing.idle - idle).Seconds())}))
		}
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// output records terminal output and sends it to every window.
func (s *consoleSession) output(b []byte) {
	s.mu.Lock()
	s.total += int64(len(b))
	if s.changed != nil {
		close(s.changed)
	}
	s.changed = make(chan struct{})
	s.scroll = append(s.scroll, b...)
	if len(s.scroll) > consoleScroll {
		s.scroll = append([]byte(nil), s.scroll[len(s.scroll)-consoleScroll*3/4:]...)
	}
	s.mu.Unlock()
	s.broadcast(false, b)
}

func (s *consoleSession) broadcast(text bool, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for v := range s.viewers {
		if v.poll {
			continue
		}
		select {
		case v.out <- consoleMsg{text: text, data: append([]byte(nil), b...)}:
		default:
			// a window that can't keep up is dropped; it can reconnect
			s.dropLocked(v)
		}
	}
}

func (s *consoleSession) roleOf(v *viewer) string {
	if s.controller == v {
		return "control"
	}
	return "view"
}

func (s *consoleSession) announceLocked() {
	for v := range s.viewers {
		if v.poll {
			continue
		}
		msg := mustJSON(map[string]any{"t": "role", "role": s.roleOf(v), "viewers": len(s.viewers)})
		select {
		case v.out <- consoleMsg{text: true, data: msg}:
		default:
		}
	}
}

// attach adds a window. The recent output goes first, queued under the same
// lock as live output, so the window sees the screen in order.
func (s *consoleSession) attach(v *viewer, wantControl bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.grace != nil {
		s.grace.Stop()
		s.grace = nil
	}
	if len(s.scroll) > 0 && !v.poll {
		v.out <- consoleMsg{data: append([]byte(nil), s.scroll...)}
	}
	s.viewers[v] = true
	if wantControl && s.controller == nil {
		s.controller = v
	}
	s.announceLocked()
}

func (s *consoleSession) dropLocked(v *viewer) {
	if !s.viewers[v] {
		return
	}
	delete(s.viewers, v)
	close(v.gone)
	for id, p := range s.polls {
		if p == v {
			delete(s.polls, id)
		}
	}
	if s.controller == v {
		s.controller = nil
	}
	if len(s.viewers) == 0 {
		s.grace = time.AfterFunc(s.m.timing.grace, func() { s.end("Every window closed.") })
	} else {
		s.announceLocked()
	}
}

func (s *consoleSession) detach(v *viewer) {
	s.mu.Lock()
	s.dropLocked(v)
	s.mu.Unlock()
}

func (s *consoleSession) input(v *viewer, b []byte) {
	s.mu.Lock()
	ok := s.controller == v
	if ok {
		s.lastInput = time.Now()
		s.warned = false
	}
	w := s.stdin
	s.mu.Unlock()
	if ok && w != nil {
		_, _ = w.Write(b)
	}
}

func (s *consoleSession) control(v *viewer, msg []byte) {
	var in struct {
		T    string `json:"t"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}
	if json.Unmarshal(msg, &in) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch in.T {
	case "resize":
		if s.controller == v && s.resize != nil && in.Cols > 0 && in.Rows > 0 && in.Cols < 1000 && in.Rows < 500 {
			s.resize(in.Cols, in.Rows)
		}
	case "take":
		s.controller = v
		s.lastInput = time.Now()
		s.announceLocked()
	case "release":
		if s.controller == v {
			s.controller = nil
			s.announceLocked()
		}
	case "ping":
		if s.controller == v {
			s.lastInput = time.Now()
			s.warned = false
		}
	}
}

// ---- terminals ----

// consoleConn is the SSH connection a terminal on asset uses.
func (a *App) consoleConn(asset string) (Conn, error) {
	for _, c := range a.st.conns() {
		if c.Kind == "ssh" && strings.EqualFold(c.Name, asset) {
			if c.ConsoleUser == "" {
				return c, errors.New("the Console isn't set up on " + c.Name + " yet: run the join command from Settings on it once")
			}
			if c.Pin == "" {
				return c, errors.New("Muster hasn't checked " + c.Name + " yet")
			}
			return c, nil
		}
	}
	return Conn{}, errors.New("no terminal for " + asset)
}

func (a *App) openTerminal(ctx context.Context, asset, client string, cols, rows int) (*consoleSession, error) {
	c, err := a.consoleConn(asset)
	if err != nil {
		return nil, err
	}
	auth, err := consoleAuth(a.cfg.StateDir, c.ConsoleUser, c.Name)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	client2, err := sshDial(dctx, &c, c.ConsoleUser, auth, false)
	if err != nil {
		return nil, fmt.Errorf("couldn't log in to %s as %s: %w", c.Name, c.ConsoleUser, err)
	}
	sess, err := client2.NewSession()
	if err != nil {
		client2.Close()
		return nil, err
	}
	if cols <= 0 || cols > 1000 {
		cols = 120
	}
	if rows <= 0 || rows > 500 {
		rows = 32
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 115200, ssh.TTY_OP_OSPEED: 115200}); err != nil {
		client2.Close()
		return nil, err
	}
	stdin, _ := sess.StdinPipe()
	stdout, _ := sess.StdoutPipe()
	if err := sess.Shell(); err != nil {
		client2.Close()
		return nil, err
	}
	s := &consoleSession{ID: newSessionID(), Asset: c.Name, Kind: "terminal", Account: c.ConsoleUser, Client: client, Started: now(),
		m: a.console, a: a, lastInput: time.Now(), viewers: map[*viewer]bool{}, stdin: stdin, done: make(chan struct{})}
	s.resize = func(cols, rows int) { _ = sess.WindowChange(rows, cols) }
	s.closer = func() { sess.Close(); client2.Close() }
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				s.output(buf[:n])
			}
			if err != nil {
				s.end("The shell ended.")
				return
			}
		}
	}()
	a.console.add(s)
	return s, nil
}

func clientLabel(r *http.Request) string {
	ua := r.UserAgent()
	switch {
	case strings.Contains(ua, "Android"):
		ua = "Android"
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"):
		ua = "iOS"
	case strings.Contains(ua, "Windows"):
		ua = "Windows"
	case strings.Contains(ua, "Mac OS"):
		ua = "Mac"
	case strings.Contains(ua, "Linux"):
		ua = "Linux"
	case ua == "":
		ua = "a client"
	default:
		ua = trunc(ua, 24)
	}
	return ua + ", " + clientIP(r)
}

// consoleWS carries one window of a terminal: binary frames are terminal bytes
// both ways, text frames are small JSON control messages.
func (a *App) consoleWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	asset := q.Get("asset")
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	s := a.console.get(q.Get("session"))
	if s == nil && asset != "" {
		s = a.console.forAsset(asset, "terminal")
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)
	ctx := r.Context()
	if s == nil {
		if s, err = a.openTerminal(ctx, asset, clientLabel(r), cols, rows); err != nil {
			_ = ws.Write(ctx, websocket.MessageText, mustJSON(map[string]any{"t": "closed", "why": err.Error()}))
			ws.Close(websocket.StatusNormalClosure, "")
			return
		}
	}
	v := &viewer{out: make(chan consoleMsg, 512), client: clientLabel(r), since: now(), gone: make(chan struct{})}
	_ = ws.Write(ctx, websocket.MessageText, mustJSON(map[string]any{"t": "hello", "session": s.ID, "asset": s.Asset, "account": s.Account}))
	s.attach(v, q.Get("mode") != "view")
	defer s.detach(v)
	go func() {
		for {
			select {
			case m := <-v.out:
				typ := websocket.MessageBinary
				if m.text {
					typ = websocket.MessageText
				}
				wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				err := ws.Write(wctx, typ, m.data)
				cancel()
				if err != nil {
					ws.Close(websocket.StatusGoingAway, "")
					return
				}
			case <-v.gone:
				ws.Close(websocket.StatusNormalClosure, "")
				return
			case <-s.done:
				// let the closed message out first
				for {
					select {
					case m := <-v.out:
						_ = ws.Write(ctx, websocket.MessageText, m.data)
					default:
						ws.Close(websocket.StatusNormalClosure, "")
						return
					}
				}
			}
		}
	}()
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageBinary {
			s.input(v, b)
		} else {
			s.control(v, b)
		}
	}
}

// ---- pages and lists ----

type ConsoleView struct {
	Asset   string
	Kind    string // terminal or desktop
	Session string
}

func (a *App) consolePage(w http.ResponseWriter, r *http.Request) {
	asset := r.PathValue("asset")
	as, ok := a.st.assetByName(asset)
	if !ok {
		http.NotFound(w, r)
		return
	}
	a.render(w, r, "console", "", ConsoleView{Asset: as.Name, Kind: a.consoleKind(as), Session: r.URL.Query().Get("session")})
}

// consoleKind says how an asset is reached: a terminal over SSH, a Proxmox
// screen, or "" when it can't be.
func (a *App) consoleKind(as Asset) string {
	if _, err := a.consoleConn(as.Name); err == nil {
		return "terminal"
	}
	if _, _, err := a.pveGuest(as); err == nil {
		return "desktop"
	}
	return ""
}

// consoleWhy is why an asset has no console, for the asset page.
func (a *App) consoleWhy(as Asset) string {
	if _, err := a.consoleConn(as.Name); err != nil && !strings.HasPrefix(err.Error(), "no terminal") {
		return err.Error()
	}
	if _, _, err := a.pveGuest(as); err != nil && as.Kind != "app" && as.Kind != "stack" && as.Kind != "truenas" {
		return err.Error()
	}
	return ""
}

func (a *App) consoleEnd(w http.ResponseWriter, r *http.Request) {
	if s := a.console.get(r.PathValue("id")); s != nil {
		s.end("Ended from " + clientLabel(r) + ".")
	}
	if r.Header.Get("Accept") == "application/json" {
		jsonOut(w, 200, map[string]any{"ended": true})
		return
	}
	http.Redirect(w, r, "/settings#console", http.StatusSeeOther)
}

type ConsoleLog struct {
	Asset, Kind, Account, Client, Why string
	Started, Ended                    int64
}

func (s *Store) consoleHistory(n int) []ConsoleLog {
	rows, err := s.db.Query(`SELECT asset, kind, account, client, why, started, ended FROM console_log ORDER BY started DESC LIMIT ?`, n)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []ConsoleLog
	for rows.Next() {
		var l ConsoleLog
		if rows.Scan(&l.Asset, &l.Kind, &l.Account, &l.Client, &l.Why, &l.Started, &l.Ended) == nil {
			out = append(out, l)
		}
	}
	return out
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[()][0-9A-Za-z]|\x1b[=>]|\r`)

// snapshotText is the end of a terminal's output as plain text, for agents.
func (s *consoleSession) snapshotText(lines int) string {
	s.mu.Lock()
	b := append([]byte(nil), s.scroll...)
	s.mu.Unlock()
	txt := ansiRE.ReplaceAllString(string(b), "")
	all := strings.Split(txt, "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}

// ---- polling windows: the app and agents, through the tool catalog ----

// attachPoll adds a polling window that takes control, and returns its id.
func (s *consoleSession) attachPoll(client string) string {
	v := &viewer{out: make(chan consoleMsg, 1), client: client, since: now(), gone: make(chan struct{}), poll: true, seen: time.Now()}
	id := newSessionID()
	s.attach(v, true)
	s.mu.Lock()
	if s.polls == nil {
		s.polls = map[string]*viewer{}
	}
	s.polls[id] = v
	s.controller = v
	s.lastInput = time.Now()
	s.announceLocked()
	s.mu.Unlock()
	return id
}

func (s *consoleSession) pollViewer(id string) *viewer {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.polls[id]
	if v != nil {
		v.seen = time.Now()
	}
	return v
}

// ConsoleRead is a polling window's view of new output.
type ConsoleRead struct {
	Data   []byte `json:"data"` // base64 in JSON
	Next   int64  `json:"next"` // pass as since next time
	Reset  bool   `json:"reset,omitempty"`
	Role   string `json:"role"`
	Closed bool   `json:"closed,omitempty"`
	Why    string `json:"why,omitempty"`
}

// read returns output after since, waiting up to wait for some to arrive.
func (s *consoleSession) read(ctx context.Context, v *viewer, since int64, wait time.Duration) ConsoleRead {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		total, scroll, changed, role := s.total, s.scroll, s.changed, s.roleOf(v)
		start := total - int64(len(scroll))
		if since < 0 || since < start || since > total {
			out := ConsoleRead{Data: append([]byte(nil), scroll...), Next: total, Reset: true, Role: role}
			s.mu.Unlock()
			return out
		}
		if since < total {
			out := ConsoleRead{Data: append([]byte(nil), scroll[since-start:]...), Next: total, Role: role}
			s.mu.Unlock()
			return out
		}
		if changed == nil {
			changed = make(chan struct{})
			s.changed = changed
		}
		s.mu.Unlock()
		select {
		case <-changed:
		case <-s.done:
			return ConsoleRead{Next: total, Role: role, Closed: true, Why: "The session ended."}
		case <-deadline.C:
			return ConsoleRead{Next: total, Role: role}
		case <-ctx.Done():
			return ConsoleRead{Next: total, Role: role}
		}
	}
}
