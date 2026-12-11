package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeVault is a Local REST API stand-in: notes by path, frontmatter parsed from "key: value" lines.
type fakeVault struct {
	mu    sync.Mutex
	notes map[string]string
	puts  []string
}

func (v *fakeVault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer vault-key" {
		http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/vault/")
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(p, "/"):
		files := []string{}
		for k := range v.notes {
			if rest, ok := strings.CutPrefix(k, p); ok && !strings.Contains(rest, "/") {
				files = append(files, rest)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
	case r.Method == http.MethodGet:
		body, ok := v.notes[p]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fm := map[string]any{}
		if parts := strings.SplitN(body, "---", 3); len(parts) == 3 {
			for _, line := range strings.Split(parts[1], "\n") {
				if k, val, ok := strings.Cut(line, ":"); ok {
					fm[strings.TrimSpace(k)] = strings.TrimSpace(val)
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"path": p, "frontmatter": fm, "content": body})
	case r.Method == http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		v.notes[p] = string(b)
		v.puts = append(v.puts, p)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "no", http.StatusMethodNotAllowed)
	}
}

func TestObsidianSync(t *testing.T) {
	a := testApp(t)
	setClock(time.Now())
	defer setClock(time.Time{})
	var r Report
	if err := jsonUnmarshal(fmt.Sprintf(sampleReport, time.Now().Unix()), &r); err != nil {
		t.Fatal(err)
	}
	host := Conn{Kind: "ssh", Name: "pve2", Host: "192.168.5.200", Tier: "core"}
	host.ID, _ = a.st.saveConn(host)
	if err := a.applyReport(&host, r); err != nil {
		t.Fatal(err)
	}
	other := Report{V: 1, Hostname: "aivm", OS: "Ubuntu 24.04", KernelRunning: "6.8"}
	if err := a.applyReport(&Conn{Kind: "ssh", Name: "aivm", Tier: "internal"}, other); err != nil {
		t.Fatal(err)
	}
	hosts := "03 Areas/Homelab/Hosts/"
	v := &fakeVault{notes: map[string]string{
		hosts + "pve2.md":      "---\ntype: host\nhostname: pve2\nip: 192.168.5.201\nrole: Proxmox node\nstatus: active\n---\n# pve2\n",
		hosts + "Old VM.md":    "---\ntype: host\nmuster: aivm\nstatus: retired\n---\n",
		hosts + "linode.md":    "---\ntype: host\nstatus: active\n---\n",
		hosts + "ha-old.md":    "---\ntype: host\nstatus: retired\n---\n",
		"Homelab Changelog.md": "human note",
	}}
	srv := httptest.NewTLSServer(v)
	defer srv.Close()
	c := Conn{Kind: "obsidian", Name: "wiki", URL: srv.URL, Secret: "vault-key", Folder: "03 Areas/Homelab/Hosts", Out: "03 Areas/Homelab/Muster", Vault: "Vault"}
	c.ID, _ = a.st.saveConn(c)
	if err := a.runConn(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	as, _ := a.st.assetByName("pve2")
	var wf WikiFacts
	if _, ok := a.st.facts(as.ID, "wiki", &wf); !ok || wf.Role != "Proxmox node" || wf.IP != "192.168.5.201" {
		t.Fatalf("wiki facts: %+v", wf)
	}
	var sync WikiSync
	a.st.getJSON("wiki_sync", &sync)
	if sync.Matched != 2 || strings.Join(sync.WikiOnly, ",") != "linode" {
		t.Fatalf("sync: %+v", sync)
	}
	review := map[string]bool{}
	for _, it := range a.st.reviewItems() {
		review[it.Asset+"/"+it.Key] = true
	}
	if !review["pve2/ip:192.168.5.201>192.168.5.200"] || !review["aivm/status:retired"] {
		t.Fatalf("review: %v", review)
	}
	// Muster writes only inside its own folder, and the human notes are untouched
	for _, p := range v.puts {
		if !strings.HasPrefix(p, "03 Areas/Homelab/Muster/") {
			t.Fatalf("wrote outside its folder: %s", p)
		}
	}
	note := v.notes["03 Areas/Homelab/Muster/pve2 status.md"]
	if !strings.Contains(note, "Host note: [[pve2]]") || !strings.Contains(note, "libssl3t64") || !strings.Contains(note, "| 8006 |") {
		t.Fatalf("status note:\n%s", note)
	}
	if !strings.Contains(v.notes["03 Areas/Homelab/Muster/Muster.md"], "[[pve2 status\\|pve2]]") {
		t.Fatal("index missing")
	}
	// an unchanged sync rewrites nothing
	n := len(v.puts)
	if err := a.runConn(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(v.puts) != n {
		t.Fatalf("rewrote %d unchanged notes", len(v.puts)-n)
	}
	// the wiki's IP fixed: the review item goes away
	v.notes[hosts+"pve2.md"] = strings.Replace(v.notes[hosts+"pve2.md"], "192.168.5.201", "192.168.5.200", 1)
	_ = a.runConn(context.Background(), c)
	for _, it := range a.st.reviewItems() {
		if it.Kind == "wiki" && it.Asset == "pve2" {
			t.Fatalf("stale review item: %+v", it)
		}
	}
	// folders that escape the vault, or overlap, are refused
	for _, bad := range []Conn{{Folder: "../x", Out: "M"}, {Folder: "H", Out: "H"}, {Folder: "H/M", Out: "H"}} {
		bc := c
		bc.Folder, bc.Out = bad.Folder, bad.Out
		if err := collectObsidian(context.Background(), a, &bc); err == nil {
			t.Fatalf("accepted folders %q %q", bad.Folder, bad.Out)
		}
	}
	bk := c
	bk.Secret = "nope"
	if err := collectObsidian(context.Background(), a, &bk); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("wrong key: %v", err)
	}
}
