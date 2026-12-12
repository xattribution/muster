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
	a.st.ObserveDrift(box, []string{"port"}, []Drift{{"port", "tcp/22", "Listening on TCP 22"}})
	a.st.ObserveDrift(box, []string{"port"}, []Drift{{"port", "tcp/22", "Listening on TCP 22"}, {"port", "udp/6881", "Listening on UDP 6881 (qbittorrent)"}, {"port", "tcp/9000", "Listening on TCP 9000 (portainer)"}})
	_ = os.WriteFile(out, []byte(srv.URL+" "+strconv.FormatInt(box.ID, 10)), 0o600)
	time.Sleep(90 * time.Second)
}
