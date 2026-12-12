package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// fakeShellHost accepts only certificates from ca for principal account, and
// runs a "shell" that echoes input back, prefixed so tests can tell.
func fakeShellHost(t *testing.T, ca ssh.PublicKey, account string) (string, int, string) {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)
	checker := &ssh.CertChecker{IsUserAuthority: func(k ssh.PublicKey) bool { return bytes.Equal(k.Marshal(), ca.Marshal()) }}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() != account {
			return nil, fmt.Errorf("wrong account")
		}
		return checker.Authenticate(c, k)
	}}
	cfg.AddHostKey(hostSigner)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, _ := nc.Accept()
					go func() {
						for r := range creqs {
							_ = r.Reply(r.Type == "pty-req" || r.Type == "shell" || r.Type == "window-change", nil)
							if r.Type == "window-change" {
								_, _ = ch.Write([]byte("[resized]"))
							}
						}
					}()
					go func() {
						_, _ = ch.Write([]byte("welcome\r\n"))
						buf := make([]byte, 1024)
						for {
							n, err := ch.Read(buf)
							if err != nil {
								return
							}
							_, _ = ch.Write(append([]byte("echo:"), buf[:n]...))
						}
					}()
				}
			}(c)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port, ssh.FingerprintSHA256(hostSigner.PublicKey())
}

func TestConsoleTerminalSessions(t *testing.T) {
	a := testApp(t)
	a.console.timing.grace = 300 * time.Millisecond
	ca, err := consoleCA(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	host, port, pin := fakeShellHost(t, ca.PublicKey(), "jared")
	_, _ = a.st.saveConn(Conn{Kind: "ssh", Name: "box", Host: host, Port: port, Pin: pin, ConsoleUser: "jared"})
	_, _ = a.st.ensureAsset("box", "linux", "Linux host", "", "")

	srv := httptest.NewTLSServer(a.routes())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	hc := srv.Client()
	hc.Jar = jar
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	form := url.Values{"key": {a.setupKey()}, "name": {"jared"}, "password": {"correct horse battery"}, "password2": {"correct horse battery"}}
	req, _ := http.NewRequest("POST", srv.URL+"/setup", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	if resp, err := hc.Do(req); err != nil || resp.StatusCode != 303 {
		t.Fatalf("setup: %v", err)
	}

	page := func(path, want string) {
		t.Helper()
		resp, err := hc.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(b.String(), want) {
			t.Fatalf("%s: %d, no %q", path, resp.StatusCode, want)
		}
	}
	box, _ := a.st.assetByName("box")
	page("/assets/"+strconv.FormatInt(box.ID, 10), "Open terminal")
	page("/console/box", `data-kind="terminal"`)
	page("/settings", "No open sessions.")
	page("/settings", "Sign in and set up")
	a.st.ObserveDrift(box, []string{"port"}, []Drift{{"port", "tcp/22", "Listening on TCP 22"}})
	a.st.ObserveDrift(box, []string{"port"}, []Drift{{"port", "tcp/22", "Listening on TCP 22"}, {"port", "tcp/9", "Listening on TCP 9"}})
	page("/", "Copy for AI")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dial := func(q string) *websocket.Conn {
		ws, _, err := websocket.Dial(ctx, strings.Replace(srv.URL, "https", "wss", 1)+"/console/ws?"+q, &websocket.DialOptions{HTTPClient: hc, HTTPHeader: http.Header{"Origin": {srv.URL}}})
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}
	type win struct {
		ws   *websocket.Conn
		mu   chan struct{}
		out  *strings.Builder
		ctl  chan map[string]any
		data chan struct{}
	}
	open := func(q string) *win {
		w := &win{ws: dial(q), out: &strings.Builder{}, ctl: make(chan map[string]any, 64), data: make(chan struct{}, 1024), mu: make(chan struct{}, 1)}
		w.mu <- struct{}{}
		go func() {
			for {
				typ, b, err := w.ws.Read(ctx)
				if err != nil {
					return
				}
				if typ == websocket.MessageText {
					var m map[string]any
					_ = json.Unmarshal(b, &m)
					w.ctl <- m
					continue
				}
				<-w.mu
				w.out.Write(b)
				w.mu <- struct{}{}
				w.data <- struct{}{}
			}
		}()
		return w
	}
	text := func(w *win) string { <-w.mu; s := w.out.String(); w.mu <- struct{}{}; return s }
	waitText := func(w *win, want string) {
		t.Helper()
		for !strings.Contains(text(w), want) {
			select {
			case <-w.data:
			case <-ctx.Done():
				t.Fatalf("waiting for %q, saw %q", want, text(w))
			}
		}
	}
	waitCtl := func(w *win, typ string) map[string]any {
		t.Helper()
		for {
			select {
			case m := <-w.ctl:
				if m["t"] == typ {
					return m
				}
			case <-ctx.Done():
				t.Fatalf("waiting for %s", typ)
			}
		}
	}

	w1 := open("asset=box&mode=control&cols=100&rows=30")
	hello := waitCtl(w1, "hello")
	id := hello["session"].(string)
	if hello["account"] != "jared" {
		t.Fatalf("hello: %v", hello)
	}
	if r := waitCtl(w1, "role"); r["role"] != "control" {
		t.Fatalf("first window should control: %v", r)
	}
	waitText(w1, "welcome")
	_ = w1.ws.Write(ctx, websocket.MessageBinary, []byte("ls\r"))
	waitText(w1, "echo:ls")

	// a second window joins the same shell, watching, and sees what was there
	w2 := open("asset=box&mode=control")
	if h := waitCtl(w2, "hello"); h["session"] != id {
		t.Fatalf("second window opened another shell: %v", h)
	}
	if r := waitCtl(w2, "role"); r["role"] != "view" {
		t.Fatalf("second window should watch: %v", r)
	}
	waitText(w2, "echo:ls")
	_ = w2.ws.Write(ctx, websocket.MessageBinary, []byte("rm\r")) // ignored: watching
	_ = w2.ws.Write(ctx, websocket.MessageText, []byte(`{"t":"take"}`))
	if r := waitCtl(w2, "role"); r["role"] != "control" {
		t.Fatalf("take: %v", r)
	}
	_ = w2.ws.Write(ctx, websocket.MessageBinary, []byte("pwd\r"))
	waitText(w1, "echo:pwd")
	if s := a.console.get(id); s == nil || strings.Contains(s.snapshotText(20), "echo:rm") {
		t.Fatal("a watching window's keys reached the shell")
	} else if !strings.Contains(s.snapshotText(20), "echo:pwd") {
		t.Fatalf("snapshot: %q", s.snapshotText(20))
	}
	if l := a.console.list(); len(l) != 1 || l[0].Viewers != 2 || l[0].Account != "jared" {
		t.Fatalf("list: %+v", l)
	}

	// closing every window ends the session after the grace period
	w1.ws.Close(websocket.StatusNormalClosure, "")
	w2.ws.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(5 * time.Second)
	for a.console.get(id) != nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if a.console.get(id) != nil {
		t.Fatal("session outlived its windows")
	}
	if h := a.st.consoleHistory(5); len(h) != 1 || h[0].Ended == 0 || h[0].Why != "Every window closed." {
		t.Fatalf("history: %+v", h)
	}

	// ending from Settings tells the window
	w3 := open("asset=box")
	id3 := waitCtl(w3, "hello")["session"].(string)
	req, _ = http.NewRequest("POST", srv.URL+"/console/sessions/"+id3+"/end", nil)
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Accept", "application/json")
	if resp, err := hc.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("end: %v", err)
	}
	if m := waitCtl(w3, "closed"); !strings.Contains(m["why"].(string), "Ended from") {
		t.Fatalf("closed: %v", m)
	}

	// a host without the Console set up says so instead of trying
	_, _ = a.st.saveConn(Conn{Kind: "ssh", Name: "plain", Host: host, Port: port, Pin: pin})
	w4 := open("asset=plain")
	if m := waitCtl(w4, "closed"); !strings.Contains(m["why"].(string), "join command") {
		t.Fatalf("no console: %v", m)
	}
	// and a wrong account is refused by the host
	_, _ = a.st.saveConn(Conn{Kind: "ssh", Name: "other", Host: host, Port: port, Pin: pin, ConsoleUser: "root2"})
	w5 := open("asset=other")
	if m := waitCtl(w5, "closed"); !strings.Contains(m["why"].(string), "couldn't log in") {
		t.Fatalf("wrong account: %v", m)
	}
	_ = strconv.Itoa
}

func TestJoinScriptConsoleSetupParses(t *testing.T) {
	s := joinScriptText("https://m:39417", "sha256//x", "tok", "internal", "ssh-ed25519 AAAA muster", "ssh-ed25519 BBBB ca")
	for _, want := range []string{"TrustedUserCAKeys /etc/ssh/muster_ca.pub", "AuthorizedPrincipalsFile", "sshd -t", "console=$CONSOLE_ON", "rm -f /etc/ssh/sshd_config.d/10-muster.conf"} {
		if !strings.Contains(s, want) {
			t.Fatalf("join script lacks %q", want)
		}
	}
}

func TestConsolePollingTools(t *testing.T) {
	a := testApp(t)
	ca, _ := consoleCA(a.cfg.StateDir)
	host, port, pin := fakeShellHost(t, ca.PublicKey(), "jared")
	_, _ = a.st.saveConn(Conn{Kind: "ssh", Name: "box", Host: host, Port: port, Pin: pin, ConsoleUser: "jared"})
	_, _ = a.st.ensureAsset("box", "linux", "Linux host", "", "")
	ctx := context.Background()
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		out, err := a.callTool(ctx, name, Args(args), true)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var m map[string]any
		raw, _ := json.Marshal(out)
		_ = json.Unmarshal(raw, &m)
		return m
	}
	if g := call("get_asset", map[string]any{"asset": "box"}); g["console"] != "terminal" {
		t.Fatalf("get_asset console: %v", g["console"])
	}
	o := call("console_open", map[string]any{"asset": "box", "attach": true})
	sess, view := o["session"].(string), o["viewer"].(string)
	var screen strings.Builder
	since := float64(-1)
	readUntil := func(want string) {
		t.Helper()
		for i := 0; i < 20 && !strings.Contains(screen.String(), want); i++ {
			r := call("console_read", map[string]any{"session": sess, "viewer": view, "since": since, "wait_ms": 2000})
			if d, _ := r["data"].(string); d != "" {
				b, _ := base64.StdEncoding.DecodeString(d)
				screen.Write(b)
			}
			since = r["next"].(float64)
			if r["role"] != "control" {
				t.Fatalf("the app's window should control: %v", r)
			}
		}
		if !strings.Contains(screen.String(), want) {
			t.Fatalf("no %q in %q", want, screen.String())
		}
	}
	readUntil("welcome")
	call("console_write", map[string]any{"session": sess, "viewer": view, "text": "uptime\r"})
	readUntil("echo:uptime")
	call("console_write", map[string]any{"session": sess, "viewer": view, "cols": 90, "rows": 30})
	readUntil("[resized]")
	call("console_write", map[string]any{"session": sess, "viewer": view, "close": true})
	if _, err := a.callTool(ctx, "console_read", Args{"session": sess, "viewer": view, "since": 0}, true); err == nil {
		t.Fatal("a closed window can still read")
	}
}
