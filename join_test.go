package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestJoinScriptAndEnroll(t *testing.T) {
	a := testApp(t)
	j, err := a.st.currentJoin(true, "core")
	if err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	get := func(tok string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://muster.test/join/"+tok, nil))
		return w
	}
	if w := get("nope"); w.Code != 404 {
		t.Fatalf("wrong token: %d", w.Code)
	}
	w := get(j.Token)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "muster-report") || !strings.Contains(w.Body.String(), "TIER=\"${MUSTER_TIER:-core}\"") {
		t.Fatalf("script: %d %s", w.Code, w.Body.String()[:200])
	}
	// the script must parse as POSIX sh
	f := filepath.Join(t.TempDir(), "join.sh")
	_ = os.WriteFile(f, w.Body.Bytes(), 0o600)
	if out, err := exec.Command("sh", "-n", f).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v %s", err, out)
	}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl root@host"
	form := url.Values{"name": {"newbox"}, "port": {"2222"}, "addr": {""}, "tier": {""}, "hostkey": {key}}
	req := httptest.NewRequest("POST", "https://muster.test/join/"+j.Token, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "192.0.2.44:5555"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	body, _ := io.ReadAll(w.Body)
	if w.Code != http.StatusOK || !strings.Contains(string(body), "Added newbox (192.0.2.44, core tier)") {
		t.Fatalf("enroll: %d %s", w.Code, body)
	}
	var got Conn
	for _, c := range a.st.conns() {
		if c.Name == "newbox" {
			got = c
		}
	}
	if got.Port != 2222 || got.Tier != "core" || !strings.HasPrefix(got.Pin, "SHA256:") {
		t.Fatalf("conn: %+v", got)
	}
	// joining again from a host whose name differs keeps Muster's name and tier
	_, _ = a.st.saveConn(Conn{Kind: "ssh", Name: "pve9", Host: "192.0.2.77", Tier: "internet"})
	form = url.Values{"name": {"proxmox-nine"}, "port": {"22"}, "tier": {"core"}, "hostkey": {key}}
	req = httptest.NewRequest("POST", "https://muster.test/join/"+j.Token, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "192.0.2.77:4000"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	n := 0
	for _, c := range a.st.conns() {
		if c.Host == "192.0.2.77" {
			n++
			if c.Name != "pve9" || c.Tier != "internet" {
				t.Fatalf("re-join changed the host: %+v", c)
			}
		}
	}
	if n != 1 {
		t.Fatalf("re-join made %d connections", n)
	}
	if _, err := enrollConn("bad name;rm", "", "192.0.2.1", "22", "", "internal", ""); err == nil {
		t.Fatal("took a bad name")
	}
	if c, _ := enrollConn("vps", "203.0.113.9", "10.0.0.1", "x", "internet", "internal", ""); c.Host != "203.0.113.9" || c.Port != 22 || c.Tier != "internet" {
		t.Fatalf("reported address should win: %+v", c)
	}
}
