package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestServeForBrowser runs a Muster with a fake Console host for a browser
// check: MUSTER_UI_SERVE=<file> writes the address there and serves for a while.
func TestServeForBrowser(t *testing.T) {
	out := os.Getenv("MUSTER_UI_SERVE")
	if out == "" {
		t.Skip("set MUSTER_UI_SERVE")
	}
	a := testApp(t)
	ca, _ := consoleCA(a.cfg.StateDir)
	host, port, pin := fakeShellHost(t, ca.PublicKey(), "jared")
	_, _ = a.st.saveConn(Conn{Kind: "ssh", Name: "box", Host: host, Port: port, Pin: pin, ConsoleUser: "jared"})
	_, _ = a.st.ensureAsset("box", "linux", "Linux host", "", "")
	srv := httptest.NewTLSServer(a.routes())
	defer srv.Close()
	form := url.Values{"key": {a.setupKey()}, "name": {"jared"}, "password": {"correct horse battery"}, "password2": {"correct horse battery"}}
	req, _ := http.NewRequest("POST", srv.URL+"/setup", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	_, _ = c.Do(req)
	box, _ := a.st.assetByName("box")
	a.st.saveFacts(box.ID, "ssh", HostFacts{OS: "Ubuntu 24.04", CPUs: 8, Load: []float64{1, 2, 1}, MemTotal: 16000000, MemUsed: 9000000,
		Listeners:  []Listener{{Proto: "tcp", Addr: "0.0.0.0", Port: "22", Proc: "sshd"}, {Proto: "tcp", Addr: "127.0.0.1", Port: "25", Proc: "master"}, {Proto: "udp", Addr: "100.77.1.2", Port: "41641", Proc: "tailscaled"}},
		Containers: []Container{{Name: "sonarr", Image: "lscr.io/linuxserver/sonarr", State: "running", Status: "Up 2 days", Ports: "0.0.0.0:8989->8989/tcp"}, {Name: "gridfinity", Image: "ghcr.io/x/gridfinity:latest", State: "running", Status: "Up 1 day", Ports: "0.0.0.0:41999->8080/tcp"}}})
	_, _ = a.st.exec(`UPDATE assets SET tier='internet' WHERE id=?`, box.ID)
	nas, _ := a.st.ensureAsset("truenas", "truenas", "TrueNAS 27", "core", "")
	_, _ = a.st.ensureAsset("immich", "app", "TrueNAS app", "", "truenas")
	_, _ = a.st.ensureAsset("jellyfin", "app", "TrueNAS app", "", "truenas")
	arr, _ := a.st.ensureAsset("arrstack", "stack", "Stack on truenas", "", "truenas")
	a.st.saveFacts(arr.ID, "portainer", StackFacts{Host: "truenas", Managed: true, Containers: []Container{{Name: "radarr", Image: "lscr.io/linuxserver/radarr", State: "running", Status: "Up", Ports: "7878->7878/tcp"}}})
	a.st.saveFacts(arr.ID, "images", imageFacts{"radarr": {Status: "available", Image: "lscr.io/linuxserver/radarr"}})
	_, _ = a.st.ensureAsset("pve1", "proxmox", "Proxmox VE node", "core", "")
	_, _ = a.st.ensureAsset("adguard", "ct", "Container 101 on pve1", "", "pve1")
	a.st.setEdges("box", "ssh", []Edge{{On: "truenas", Why: "stores data on", Detail: "/mnt/media"}})
	_ = nas
	a.st.ObserveDrift(box, []string{"port"}, []Drift{{"port", "tcp/22", "Listening on TCP 22"}})
	a.st.ObserveDrift(box, []string{"port"}, []Drift{{"port", "tcp/22", "Listening on TCP 22"}, {"port", "udp/6881", "Listening on UDP 6881 (qbittorrent)"}, {"port", "tcp/9000", "Listening on TCP 9000 (portainer)"}})
	_ = os.WriteFile(out, []byte(srv.URL+" "+strconv.FormatInt(box.ID, 10)), 0o600)
	time.Sleep(90 * time.Second)
}
