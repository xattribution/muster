package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAPIAndMCP(t *testing.T) {
	a := testApp(t)
	setClock(time.Now())
	defer setClock(time.Time{})
	var r Report
	_ = jsonUnmarshal(fmt.Sprintf(sampleReport, time.Now().Unix()), &r)
	if err := a.applyReport(&Conn{Kind: "ssh", Name: "pve2", Tier: "core"}, r); err != nil {
		t.Fatal(err)
	}
	c := Conn{Kind: "truenas", Name: "nas", URL: "https://192.0.2.1", Secret: "super-secret-key"}
	c.ID, _ = a.st.saveConn(c)
	readTok, _ := a.st.createToken("reader", "read")
	fullTok, _ := a.st.createToken("claude", "full")
	srv := httptest.NewTLSServer(a.routes())
	defer srv.Close()
	hc := srv.Client()
	do := func(method, path, tok, body string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := do("GET", "/api/v1/posture", "", ""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := do("GET", "/api/v1/posture", "mst_wrong", ""); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	code, body := do("GET", "/api/v1/posture", readTok, "")
	if code != 200 || !strings.Contains(body, `"pve2"`) {
		t.Fatalf("posture: %d %s", code, body)
	}
	code, body = do("GET", "/api/v1/get_asset?asset=pve2", readTok, "")
	if code != 200 || !strings.Contains(body, "libssl3t64") || !strings.Contains(body, `"listeners"`) {
		t.Fatalf("get_asset: %d %s", code, body)
	}
	code, body = do("GET", "/api/v1/list_connections", readTok, "")
	if code != 200 || strings.Contains(body, "super-secret-key") || !strings.Contains(body, `"nas"`) {
		t.Fatalf("connections leak or missing: %s", body)
	}
	if code, _ := do("POST", "/api/v1/set_tier", readTok, `{"asset":"pve2","tier":"internet"}`); code != 403 {
		t.Fatalf("read token wrote: %d", code)
	}
	if code, _ := do("GET", "/api/v1/set_tier?asset=pve2&tier=internet", fullTok, ""); code != 405 {
		t.Fatalf("write over GET: %d", code)
	}
	if code, body := do("POST", "/api/v1/set_tier", fullTok, `{"asset":"pve2","tier":"bogus"}`); code != 400 {
		t.Fatalf("bad tier: %d %s", code, body)
	}
	if code, body := do("POST", "/api/v1/set_tier", fullTok, `{"asset":"pve2","tier":"internet"}`); code != 200 {
		t.Fatalf("set_tier: %d %s", code, body)
	}
	if as, _ := a.st.assetByName("pve2"); as.Tier != "internet" {
		t.Fatalf("tier not saved: %s", as.Tier)
	}
	_, body = do("GET", "/api/v1", readTok, "")
	if strings.Contains(body, "add_connection") || !strings.Contains(body, "glance") {
		t.Fatal("read catalog should hide write tools")
	}

	// MCP over HTTP
	rpc := func(tok, body string) map[string]any {
		code, out := do("POST", "/mcp", tok, body)
		if code == 202 {
			return nil
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("mcp %d: %s", code, out)
		}
		return m
	}
	init := rpc(fullTok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if init["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize: %v", init)
	}
	if rpc(fullTok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`) != nil {
		t.Fatal("notification answered")
	}
	list := rpc(readTok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	names := []string{}
	for _, tl := range list["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if strings.Contains(strings.Join(names, ","), "add_connection") {
		t.Fatal("read token lists write tools")
	}
	call := rpc(readTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"set_counted","arguments":{"asset":"pve2","counted":false}}}`)
	if call["result"].(map[string]any)["isError"] != true {
		t.Fatalf("read token ran a write tool: %v", call)
	}
	call = rpc(fullTok, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"glance","arguments":{}}}`)
	res := call["result"].(map[string]any)
	if res["isError"] == true || res["structuredContent"] == nil {
		t.Fatalf("glance: %v", call)
	}
	if code, _ := do("POST", "/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != 401 {
		t.Fatal("mcp without token")
	}

	// MCP over stdio
	var out bytes.Buffer
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_connections","arguments":{}}}` + "\n")
	if err := a.mcpStdio(context.Background(), in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "2025-03-26") || !strings.Contains(lines[1], "nas") || strings.Contains(out.String(), "super-secret-key") {
		t.Fatalf("stdio: %s", out.String())
	}
}
