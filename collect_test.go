package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

func testApp(t *testing.T) *App {
	t.Helper()
	st := testStore(t)
	dir := t.TempDir()
	return newApp(Config{StateDir: dir, DevNoTimer: true}, st, nil)
}

const sampleReport = `{"v":1,"hostname":"pve2","os":"Debian GNU/Linux 13 (trixie)","kernel_running":"6.14.8-2-pve","kernel_installed":"6.14.11-1-pve","reboot_required":true,"lists_mtime":%d,"unattended":false,"uptime_s":86400,
"packages":[{"name":"libssl3t64","from":"3.5.1-1","to":"3.5.1-1+deb13u1","origin":"Debian-Security:13/stable-security","security":true},{"name":"curl","from":"8.14.1-2","to":"8.14.1-3","origin":"Debian:13/stable","security":false}],
"listening":[{"proto":"tcp","addr":"0.0.0.0:22","proc":"sshd"},{"proto":"tcp","addr":"0.0.0.0:8006","proc":"pveproxy"},{"proto":"udp","addr":"127.0.0.1:323","proc":"chronyd"},{"proto":"tcp","addr":"0.0.0.0:41234","proc":"x"}],
"users":[{"name":"root","uid":0,"keys":"SHA256:abc|jared@klaptop"}],"admins":"jared"}`

// fakeSSH serves one command, answering with report, and only to Muster's key.
func fakeSSH(t *testing.T, want ssh.PublicKey, report func() string) (string, int) {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() == "muster" && string(k.Marshal()) == string(want.Marshal()) {
			return nil, nil
		}
		return nil, fmt.Errorf("denied")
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
							if r.Type == "exec" {
								_ = r.Reply(true, nil)
								_, _ = ch.Write([]byte(report()))
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0}))
								ch.Close()
								return
							}
							_ = r.Reply(false, nil)
						}
					}()
				}
			}(c)
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(port)
	return host, p
}

func TestSSHCollector(t *testing.T) {
	a := testApp(t)
	signer, err := sshSigner(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	report := fmt.Sprintf(sampleReport, time.Now().Unix())
	host, port := fakeSSH(t, signer.PublicKey(), func() string { return report })
	c := Conn{Kind: "ssh", Name: "pve2", Host: host, Port: port, Tier: TierCore}
	id, _ := a.st.saveConn(c)
	c.ID = id
	if err := a.runConn(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	saved, _ := a.st.conn(id)
	if !strings.HasPrefix(saved.Pin, "SHA256:") {
		t.Fatalf("host key not pinned: %q", saved.Pin)
	}
	as, ok := a.st.assetByName("pve2")
	if !ok || as.Kind != "proxmox" || as.Tier != TierCore {
		t.Fatalf("asset: %+v", as)
	}
	got := map[string]Finding{}
	for _, f := range a.st.findings(`f.closed=0`) {
		got[f.Key] = f
	}
	if got["pkg:libssl3t64"].Severity != "high" || got["reboot"].Severity != "high" || got["pkg:other"].Severity != "low" {
		t.Fatalf("findings: %+v", got)
	}
	// first report is the baseline: nothing in review
	if n := len(a.st.reviewItems()); n != 0 {
		t.Fatalf("review after first report: %d", n)
	}
	// a new listener, then the fix: the security finding closes, review gets the port
	report = strings.Replace(report, `{"name":"libssl3t64","from":"3.5.1-1","to":"3.5.1-1+deb13u1","origin":"Debian-Security:13/stable-security","security":true},`, "", 1)
	report = strings.Replace(report, `"listening":[`, `"listening":[{"proto":"tcp","addr":"0.0.0.0:2375","proc":"dockerd"},`, 1)
	if err := a.runConn(context.Background(), saved); err != nil {
		t.Fatal(err)
	}
	for _, f := range a.st.findings(`f.closed=0`) {
		if f.Key == "pkg:libssl3t64" {
			t.Fatal("fixed package still open")
		}
	}
	rv := a.st.reviewItems()
	if len(rv) != 1 || rv[0].Key != "tcp/2375" {
		t.Fatalf("review: %+v", rv)
	}
	// a changed host key is refused
	host2, port2 := fakeSSH(t, signer.PublicKey(), func() string { return report })
	saved.Host, saved.Port = host2, port2
	if err := a.runConn(context.Background(), saved); err == nil || !strings.Contains(err.Error(), "host key changed") {
		t.Fatalf("changed host key accepted: %v", err)
	}
}

func TestProxmoxCollector(t *testing.T) {
	a := testApp(t)
	old := time.Now().Add(-10 * 24 * time.Hour).Unix()
	fresh := time.Now().Add(-6 * time.Hour).Unix()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=muster@pve!m=s3cret" {
			http.Error(w, "no", 401)
			return
		}
		var data any
		switch {
		case r.URL.Path == "/api2/json/nodes":
			data = []map[string]any{{"node": "pve1", "status": "online"}, {"node": "pve2", "status": "online"}}
		case r.URL.Path == "/api2/json/cluster/resources":
			data = []map[string]any{
				{"vmid": 214, "name": "aivm", "node": "pve2", "type": "qemu", "status": "running"},
				{"vmid": 150, "name": "docker", "node": "pve1", "type": "qemu", "status": "running"},
				{"vmid": 101, "name": "adguard1", "node": "pve1", "type": "lxc", "status": "running"},
				{"vmid": 210, "name": "old", "node": "pve2", "type": "qemu", "status": "stopped"},
			}
		case strings.HasSuffix(r.URL.Path, "/storage"):
			data = []map[string]any{{"storage": "nas-backup"}}
		case strings.HasSuffix(r.URL.Path, "/content"):
			data = []map[string]any{
				{"volid": "nas-backup:backup/vzdump-qemu-150-a.vma.zst", "vmid": 150, "ctime": fresh, "size": 100},
				{"volid": "nas-backup:backup/vzdump-qemu-214-a.vma.zst", "vmid": 214, "ctime": old, "size": 100},
			}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()
	c := Conn{Kind: "proxmox", Name: "cluster", URL: srv.URL, TokenID: "muster@pve!m", Secret: "s3cret"}
	c.ID, _ = a.st.saveConn(c)
	if err := a.runConn(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for _, f := range a.st.findings(`f.closed=0`) {
		keys[f.Asset] = f.Title
	}
	if keys["aivm"] != "Backup past target" || keys["adguard1"] != "No backup found" || keys["docker"] != "" {
		t.Fatalf("backup findings: %v", keys)
	}
	if _, ok := a.st.assetByName("old"); ok {
		t.Fatal("stopped guest became an asset")
	}
	if as, _ := a.st.assetByName("aivm"); as.Parent != "pve2" || as.Label != "VM 214 on pve2" {
		t.Fatalf("guest asset: %+v", as)
	}
	// the certificate was pinned on first use; a different server is refused
	saved, _ := a.st.conn(c.ID)
	if saved.Pin == "" {
		t.Fatal("certificate not pinned")
	}
	saved.Pin = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" // as if the server's certificate had been replaced
	if err := a.runConn(context.Background(), saved); err == nil || !strings.Contains(err.Error(), "certificate changed") {
		t.Fatalf("changed certificate accepted: %v", err)
	}
}

func TestTrueNASCollector(t *testing.T) {
	a := testApp(t)
	last := time.Now().Add(-9 * 24 * time.Hour).UnixMilli()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/current" {
			http.NotFound(w, r)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		authed := false
		for {
			_, msg, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
				Params []any  `json:"params"`
			}
			_ = json.Unmarshal(msg, &req)
			var result any
			var rerr any
			switch {
			case req.Method == "auth.login_with_api_key":
				authed = len(req.Params) == 1 && req.Params[0] == "key-1"
				result = authed
			case !authed:
				rerr = map[string]any{"code": 13, "message": "not authenticated"}
			case req.Method == "system.info":
				result = map[string]any{"version": "25.10.0", "hostname": "truenas"}
			case req.Method == "update.status":
				rerr = map[string]any{"code": -32601, "message": "Method not found"}
			case req.Method == "update.check_available":
				result = map[string]any{"status": "AVAILABLE", "version": "25.10.1"}
			case req.Method == "replication.query":
				result = []map[string]any{{"name": "offsite", "enabled": true, "state": map[string]any{"state": "FINISHED", "datetime": map[string]any{"$date": last}}}}
			case req.Method == "app.query":
				result = []map[string]any{{"name": "immich", "state": "RUNNING", "upgrade_available": true, "human_version": "v2.3.1"}, {"name": "jellyfin", "state": "RUNNING", "upgrade_available": false, "human_version": "10.11"}}
			}
			resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
			if rerr != nil {
				resp["error"] = rerr
			} else {
				resp["result"] = result
			}
			b, _ := json.Marshal(resp)
			_ = ws.Write(r.Context(), websocket.MessageText, b)
		}
	}))
	defer srv.Close()
	c := Conn{Kind: "truenas", Name: "truenas", URL: srv.URL, Secret: "key-1"}
	c.ID, _ = a.st.saveConn(c)
	if err := a.runConn(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range a.st.findings(`f.closed=0`) {
		got[f.Asset+"/"+f.Key] = f.Detail
	}
	if got["truenas/release"] != "25.10.0 → 25.10.1" || got["immich/app:update"] == "" || got["truenas/replication"] == "" {
		t.Fatalf("findings: %v", got)
	}
	if _, ok := got["jellyfin/app:update"]; ok {
		t.Fatal("jellyfin has no update")
	}
	if as, _ := a.st.assetByName("immich"); as.Parent != "truenas" || as.Kind != "app" {
		t.Fatalf("app asset: %+v", as)
	}
	// a wrong key is reported as such
	bad := c
	bad.Secret = "nope"
	bad.Pin = ""
	if err := collectTrueNAS(context.Background(), a, &bad); err == nil {
		t.Fatal("wrong key accepted")
	}
}
