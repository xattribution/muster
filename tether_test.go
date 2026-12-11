package main

import (
	"bufio"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The bridged listener serves the phone channel and nothing else.
func TestTetherRoutesOnlyServeTheChannel(t *testing.T) {
	a := testApp(t)
	srv := httptest.NewServer(a.tetherRoutes())
	defer srv.Close()
	for _, p := range []string{"/", "/settings", "/api/v1/posture", "/mcp"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 && resp.StatusCode != 405 {
			t.Fatalf("%s through the bridge: %d", p, resp.StatusCode)
		}
	}
}

// TestTetherBridge runs the real bridge, with MUSTER_TEST_TETHER_BIN (a built muster-tether).
func TestTetherBridge(t *testing.T) {
	bin := os.Getenv("MUSTER_TEST_TETHER_BIN")
	if bin == "" {
		t.Skip("MUSTER_TEST_TETHER_BIN not set")
	}
	t.Setenv("MUSTER_TETHER_BIN", bin)
	t.Setenv("MUSTER_TETHER_LOCAL", "1")
	a, srv, hc, p := channelEnv(t)
	certs, err := newCertSource(a.cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.certs = certs
	a.tether = newTether(a)
	t.Cleanup(a.tether.stop)
	d, code, err := pairWith(t, hc, srv.URL, p.Link, "Phone")
	if err != nil || code != 200 {
		t.Fatalf("pair: %d %v", code, err)
	}
	a.tether.set(true)
	var id string
	for i := 0; i < 200 && id == ""; i++ {
		time.Sleep(100 * time.Millisecond)
		id = a.tether.running()
	}
	if id == "" {
		t.Fatalf("the bridge didn't start: %+v", a.tether.status())
	}
	if d.hello() != 200 || d.info["tether"] != id {
		t.Fatalf("server info: %v", d.info["tether"])
	}
	r := d.do("POST", "/api/device/tether", nil, nil)
	var inv struct{ ID, Invite string }
	if r.status != 200 || json.Unmarshal(r.body, &inv) != nil || inv.ID != id || inv.Invite == "" {
		t.Fatalf("invite: %d %s", r.status, r.body)
	}
	cmd := exec.Command(bin, "connect", "--local", "--data", t.TempDir())
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Wait() })
	b, _ := json.Marshal(map[string]string{"invite": inv.Invite})
	_, _ = in.Write(append(b, '\n'))
	got := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(out).ReadString('\n')
		got <- line
		_, _ = io.Copy(io.Discard, out)
	}()
	var fwd struct{ Port int }
	select {
	case line := <-got:
		if json.Unmarshal([]byte(line), &fwd) != nil || fwd.Port == 0 {
			t.Fatalf("connect said %q", line)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("connect didn't finish")
	}
	pin := d.info["pins"].([]any)[0].(string)
	tc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if base64.RawURLEncoding.EncodeToString(sum[:]) != pin {
				return fmt.Errorf("certificate doesn't match the pin")
			}
			return nil
		},
	}, DisableKeepAlives: true}}
	d.base, d.c = fmt.Sprintf("https://127.0.0.1:%d", fwd.Port), tc
	if d.hello() != 200 {
		t.Fatal("hello through tethersys")
	}
	if r := d.do("GET", "/api/v1/posture", nil, nil); r.status != 200 || !strings.Contains(string(r.body), "posture") {
		t.Fatalf("posture through tethersys: %+v", r)
	}
	if st := a.tether.status(); !st.Running || st.Devices != 1 {
		t.Fatalf("status: %+v", st)
	}
	var via string
	_ = a.st.db.QueryRow(`SELECT last_via FROM devices`).Scan(&via)
	if via != "tether" {
		t.Fatalf("via %q", via)
	}
	a.removeDevice(hex.EncodeToString(d.devID))
	cut := false
	for i := 0; i < 50 && !cut; i++ {
		time.Sleep(100 * time.Millisecond)
		cut = d.hello() != 200
	}
	if !cut {
		t.Fatal("a removed phone still reaches Muster through tethersys")
	}
	a.tether.set(false)
	for i := 0; i < 50 && a.tether.running() != ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if a.tether.running() != "" {
		t.Fatal("the bridge is still running")
	}
}
