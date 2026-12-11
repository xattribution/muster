package main

// Proxmox screens in the Console: the VM's own virtual screen (or a container's
// console) through Proxmox's vncproxy, so it works in the BIOS, during boot and
// with no network in the guest. The browser's VNC client talks to Muster, and
// Muster carries the bytes to Proxmox's websocket with the connection's token.
// The token needs the VM.Console privilege for this.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type pendingScreen struct {
	c       Conn
	path    string // /nodes/<node>/<type>/<vmid>
	port    string
	ticket  string
	asset   string
	expires time.Time
}

var screens = struct {
	sync.Mutex
	m map[string]pendingScreen
}{m: map[string]pendingScreen{}}

// pveGuest finds the Proxmox connection and guest facts for a VM or container.
func (a *App) pveGuest(as Asset) (Conn, GuestFacts, error) {
	var gf GuestFacts
	if _, ok := a.st.facts(as.ID, "proxmox", &gf); !ok || gf.VMID == 0 {
		return Conn{}, gf, errors.New("no screen for " + as.Name)
	}
	for _, c := range a.st.conns() {
		if c.Kind == "proxmox" {
			return c, gf, nil
		}
	}
	return Conn{}, gf, errors.New("no Proxmox connection")
}

func pvePost(ctx context.Context, hc *http.Client, c *Conn, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+"/api2/json"+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "PVEAPIToken="+c.TokenID+"="+c.Secret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return errors.New("Muster's Proxmox token can't open consoles: give it the VM.Console privilege")
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s: %s %s", path, resp.Status, strings.TrimSpace(string(b)))
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return err
	}
	return json.Unmarshal(env.Data, out)
}

// screenOpen asks Proxmox for a one-use VNC ticket and returns where the
// browser connects, with the ticket as the VNC password.
func (a *App) screenOpen(w http.ResponseWriter, r *http.Request) {
	as, ok := a.st.assetByName(r.PathValue("asset"))
	if !ok {
		jsonErr(w, 404, "no such asset")
		return
	}
	c, gf, err := a.pveGuest(as)
	if err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	typ := "qemu"
	if gf.Type == "lxc" {
		typ = "lxc"
	}
	path := fmt.Sprintf("/nodes/%s/%s/%d", url.PathEscape(gf.Node), typ, gf.VMID)
	var vp struct {
		Port   json.Number `json:"port"`
		Ticket string      `json:"ticket"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := pvePost(ctx, pinnedClient(&c), &c, path+"/vncproxy", url.Values{"websocket": {"1"}}, &vp); err != nil {
		jsonErr(w, 502, err.Error())
		return
	}
	id := newSessionID()
	screens.Lock()
	for k, p := range screens.m {
		if time.Now().After(p.expires) {
			delete(screens.m, k)
		}
	}
	screens.m[id] = pendingScreen{c: c, path: path, port: vp.Port.String(), ticket: vp.Ticket, asset: as.Name, expires: time.Now().Add(30 * time.Second)}
	screens.Unlock()
	jsonOut(w, 200, map[string]any{"id": id, "password": vp.Ticket, "ws": "/console/screen/ws/" + id})
}

func (a *App) screenWS(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	screens.Lock()
	p, ok := screens.m[id]
	delete(screens.m, id)
	screens.Unlock()
	if !ok || time.Now().After(p.expires) {
		http.Error(w, "This screen link has expired.", http.StatusNotFound)
		return
	}
	browser, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}})
	if err != nil {
		return
	}
	browser.SetReadLimit(16 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	u := strings.Replace(strings.TrimRight(p.c.URL, "/"), "https://", "wss://", 1) + "/api2/json" + p.path + "/vncwebsocket?port=" + url.QueryEscape(p.port) + "&vncticket=" + url.QueryEscape(p.ticket)
	pve, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{
		HTTPClient:   pinnedClient(&p.c),
		HTTPHeader:   http.Header{"Authorization": {"PVEAPIToken=" + p.c.TokenID + "=" + p.c.Secret}},
		Subprotocols: []string{"binary"},
	})
	if err != nil {
		browser.Close(websocket.StatusInternalError, "Proxmox refused the screen")
		return
	}
	pve.SetReadLimit(16 << 20)
	s := &consoleSession{ID: newSessionID(), Asset: p.asset, Kind: "desktop", Account: "Proxmox console", Client: clientLabel(r), Started: now(),
		m: a.console, a: a, lastInput: time.Now(), viewers: map[*viewer]bool{}, done: make(chan struct{})}
	s.closer = func() { cancel() }
	v := &viewer{out: make(chan consoleMsg, 1), client: s.Client, since: now(), gone: make(chan struct{})}
	s.viewers[v] = true
	s.controller = v
	a.console.add(s)
	defer s.end("The window closed.")
	go func() {
		defer cancel()
		for {
			typ, b, err := pve.Read(ctx)
			if err != nil || browser.Write(ctx, typ, b) != nil {
				return
			}
		}
	}()
	for {
		typ, b, err := browser.Read(ctx)
		if err != nil {
			break
		}
		s.mu.Lock()
		s.lastInput = time.Now()
		s.warned = false
		s.mu.Unlock()
		if pve.Write(ctx, typ, b) != nil {
			break
		}
	}
	pve.Close(websocket.StatusNormalClosure, "")
	browser.Close(websocket.StatusNormalClosure, "")
}
