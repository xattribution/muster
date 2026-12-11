package main

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestWebFlow(t *testing.T) {
	a := testApp(t)
	srv := httptest.NewTLSServer(a.routes())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	c := srv.Client()
	c.Jar = jar
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	post := func(path string, form url.Values, origin string) *http.Response {
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	get := func(path string) (int, string, string) {
		resp, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Location"), string(b)
	}

	if code, loc, _ := get("/"); code != 303 || loc != "/setup" {
		t.Fatalf("before setup: %d %s", code, loc)
	}
	if resp := post("/setup", url.Values{"key": {"wrong"}, "name": {"jared"}, "password": {"correct horse battery"}, "password2": {"correct horse battery"}}, srv.URL); !strings.Contains(resp.Header.Get("Location"), "err=") {
		t.Fatal("wrong setup key accepted")
	}
	resp := post("/setup", url.Values{"key": {a.setupKey()}, "name": {"jared"}, "password": {"correct horse battery"}, "password2": {"correct horse battery"}}, srv.URL)
	if !strings.HasPrefix(resp.Header.Get("Location"), "/settings") {
		t.Fatalf("setup: %s", resp.Header.Get("Location"))
	}
	if a.st.get("setup_key") != "" {
		t.Fatal("setup key still valid after setup")
	}
	code, _, body := get("/")
	if code != 200 || !strings.Contains(body, "Nothing connected yet") {
		t.Fatalf("empty overview: %d", code)
	}
	// a report through the engine shows up everywhere
	c2 := Conn{Kind: "ssh", Name: "pve2", Tier: TierCore}
	var r Report
	_ = jsonUnmarshal(strings.Replace(sampleReport, "%d", "0", 1), &r)
	if err := a.applyReport(&c2, r); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/assets", "/assets/1", "/policy", "/settings"} {
		code, _, body := get(p)
		if code != 200 {
			t.Fatalf("%s: %d", p, code)
		}
		if strings.Contains(body, "ZgotmplZ") {
			t.Fatalf("%s: unsafe template value", p)
		}
	}
	_, _, body = get("/")
	for _, want := range []string{"pve2", "Reboot for kernel fix", "Security update: libssl3t64", "Status board"} {
		if !strings.Contains(body, want) {
			t.Errorf("overview is missing %q", want)
		}
	}
	// a cross-site post is refused even with the session cookie
	if resp := post("/policy", url.Values{}, "https://evil.example"); resp.StatusCode != 403 {
		t.Fatalf("cross-origin post: %d", resp.StatusCode)
	}
	if resp := post("/policy", url.Values{}, ""); resp.StatusCode != 403 {
		t.Fatalf("post without origin: %d", resp.StatusCode)
	}
	// policy save recalculates due dates
	form := url.Values{"silent": {"24"}, "muster": {"07:30"}, "maxrisk": {"60"}, "backup": {"3"}, "weight_internet": {"3"}, "weight_core": {"2"}, "weight_internal": {"1"}}
	for _, s := range severities {
		for _, tr := range tiers {
			form.Set("w_"+s+"_"+tr, "10")
		}
	}
	if resp := post("/policy", form, srv.URL); !strings.Contains(resp.Header.Get("Location"), "ok=") {
		t.Fatalf("policy save: %s", resp.Header.Get("Location"))
	}
	if p := a.st.policy(); p.SilentHours != 24 || p.MusterTime != "07:30" || p.Windows["high"][TierCore] != 10 {
		t.Fatalf("policy: %+v", p)
	}
	for _, f := range a.st.findings(`f.closed=0 AND f.severity='high'`) {
		if f.Due != f.Released+10*86400 {
			t.Fatalf("due not recalculated: %+v", f)
		}
	}
	// sign out ends the session
	post("/logout", url.Values{}, srv.URL)
	if code, loc, _ := get("/"); code != 303 || !strings.HasPrefix(loc, "/login") {
		t.Fatalf("after sign-out: %d %s", code, loc)
	}
}
