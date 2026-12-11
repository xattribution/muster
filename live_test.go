package main

import (
	"bufio"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestLiveTether checks Reach from anywhere against a running Muster: a device
// made with `muster device add` says hello at home, gets an invite, joins the
// bridge with muster-tether, and says hello again through the forward.
//
//	MUSTER_LIVE_BASE=https://192.168.5.30:39417 MUSTER_LIVE_DEVICE='{"id":..,"key":..}' \
//	MUSTER_TETHER_BIN=./muster-tether ./muster.test -test.run TestLiveTether -test.v
func TestLiveTether(t *testing.T) {
	base, dev, bin := os.Getenv("MUSTER_LIVE_BASE"), os.Getenv("MUSTER_LIVE_DEVICE"), os.Getenv("MUSTER_TETHER_BIN")
	if base == "" || dev == "" || bin == "" {
		t.Skip("MUSTER_LIVE_BASE, MUSTER_LIVE_DEVICE and MUSTER_TETHER_BIN not set")
	}
	var creds struct{ ID, Key string }
	if err := json.Unmarshal([]byte(dev), &creds); err != nil {
		t.Fatal(err)
	}
	id, _ := base64.RawURLEncoding.DecodeString(creds.ID)
	key, _ := base64.RawURLEncoding.DecodeString(creds.Key)
	insecure := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	d := &devClient{t: t, base: base, c: insecure, devID: id, dk: key}
	if code := d.hello(); code != 200 {
		t.Fatalf("hello at home: %d", code)
	}
	t.Logf("server info: tether=%v pins=%v", d.info["tether"], d.info["pins"])
	if d.info["tether"] == "" || d.info["tether"] == nil {
		t.Fatal("Reach from anywhere is off on this Muster")
	}
	r := d.do("POST", "/api/device/tether", nil, nil)
	var inv struct{ ID, Invite string }
	if r.status != 200 || json.Unmarshal(r.body, &inv) != nil {
		t.Fatalf("invite: %d %s", r.status, r.body)
	}
	t.Logf("bridge %s", inv.ID)
	args := []string{"connect", "--data", t.TempDir()}
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "MUSTER_TETHER_LOG=info")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	b, _ := json.Marshal(map[string]string{"invite": inv.Invite})
	start := time.Now()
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
	case <-time.After(90 * time.Second):
		t.Fatal("connect didn't finish in 90 s")
	}
	t.Logf("forward ready on %d after %s", fwd.Port, time.Since(start).Round(time.Millisecond))
	pin := d.info["pins"].([]any)[0].(string)
	tc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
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
	start = time.Now()
	if code := d.hello(); code != 200 {
		t.Fatalf("hello through the bridge: %d", code)
	}
	t.Logf("hello through the bridge took %s", time.Since(start).Round(time.Millisecond))
	if r := d.do("GET", "/api/v1/posture", nil, nil); r.status != 200 || !strings.Contains(string(r.body), "posture") {
		t.Fatalf("posture through the bridge: %+v", r)
	}
	t.Log("posture through the bridge: ok")

	// steady state: one connection kept open, as the app's OkHttp pool does
	keep := tc.Transport.(*http.Transport).Clone()
	keep.DisableKeepAlives = false
	bench := func(label, base string) {
		d.base, d.c = base, &http.Client{Timeout: 30 * time.Second, Transport: keep.Clone()}
		var times []time.Duration
		for i := 0; i < 15; i++ {
			s := time.Now()
			if r := d.do("GET", "/api/device/me", nil, nil); r.status != 200 {
				t.Fatalf("%s request %d: %d", label, i, r.status)
			}
			times = append(times, time.Since(s))
		}
		t.Logf("%s: first %s, then %s", label, times[0].Round(time.Millisecond), fmtTimes(times[1:]))
	}
	bench("bridge", fmt.Sprintf("https://127.0.0.1:%d", fwd.Port))
	bench("home address", base)
}

func fmtTimes(ts []time.Duration) string {
	var parts []string
	for _, x := range ts {
		parts = append(parts, x.Round(time.Millisecond).String())
	}
	return strings.Join(parts, " ")
}
