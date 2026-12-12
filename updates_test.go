package main

import (
	"context"
	"strings"
	"testing"
)

// The waiting list runs apps and containers first, then guests, then other
// hosts, then what everything runs on, and says what it can't run and why.
func TestUpdatesOrder(t *testing.T) {
	a := testApp(t)
	for _, c := range []Conn{{Kind: "ssh", Name: "pve1", Host: "10.0.0.1"}, {Kind: "ssh", Name: "aivm", Host: "10.0.0.2"}, {Kind: "ssh", Name: "box", Host: "10.0.0.3"},
		{Kind: "ssh", Name: "old", Host: "10.0.0.4"}, {Kind: "proxmox", Name: "pve", URL: "https://10.0.0.1:8006"}, {Kind: "truenas", Name: "truenas", URL: "https://10.0.0.5"}} {
		if _, err := a.st.saveConn(c); err != nil {
			t.Fatal(err)
		}
	}
	pkgs := []PkgFact{{Name: "openssl", From: "3.0.1", To: "3.0.2", Security: true}, {Name: "curl", From: "8.1", To: "8.2"}}
	pve, _ := a.st.ensureAsset("pve1", "proxmox", "Proxmox", "core", "")
	a.st.saveFacts(pve.ID, "ssh", HostFacts{Packages: pkgs, Actions: true})
	vm, _ := a.st.ensureAsset("aivm", "linux", "Ubuntu", "internal", "pve1")
	a.st.saveFacts(vm.ID, "ssh", HostFacts{Packages: pkgs[:1], Actions: true})
	a.st.saveFacts(vm.ID, "proxmox", GuestFacts{VMID: 214, Node: "pve1", Type: "qemu"})
	box, _ := a.st.ensureAsset("box", "linux", "Debian", "internet", "")
	a.st.saveFacts(box.ID, "ssh", HostFacts{Packages: pkgs, Actions: true, Containers: []Container{
		{Name: "web", Image: "nginx:alpine", Compose: "web", ImageID: "sha256:aaaaaaaaaaaaaaaa", Version: "1.27"},
		{Name: "loose", Image: "redis:7", ImageID: "sha256:bbbbbbbbbbbbbbbb"},
	}})
	a.st.saveFacts(box.ID, "images", imageFacts{
		"web":   {Container: "web", Status: "available", Latest: "1.28", Digest: "sha256:cccccccccccccccc"},
		"loose": {Container: "loose", Status: "available"},
	})
	old, _ := a.st.ensureAsset("old", "linux", "Debian", "internal", "")
	a.st.saveFacts(old.ID, "ssh", HostFacts{Packages: pkgs})
	app, _ := a.st.ensureAsset("jellyfin", "app", "TrueNAS app", "internal", "truenas")
	a.st.saveFacts(app.ID, "truenas", AppFacts{Version: "10.10.3_1.2.0", AppVersion: "1.2.0", Latest: "1.2.1", Upgrade: true, Host: "truenas"})

	got := a.updatesWaiting()
	var order []string
	byKey := map[string]UpdateItem{}
	for _, it := range got {
		order = append(order, it.Asset+"/"+it.Kind+"/"+it.Target)
		byKey[it.Asset+"/"+it.Target] = it
	}
	want := []string{"jellyfin/app/jellyfin", "box/container/loose", "box/container/web", "aivm/packages/", "old/packages/", "box/packages/", "pve1/packages/"}
	if strings.Join(order, " ") != strings.Join(want, " ") {
		t.Fatalf("order:\n%v\nwant\n%v", order, want)
	}
	if it := byKey["box/web"]; !it.Can || it.Undo != "previous image" || it.Current != "1.27 (aaaaaaaaaaaa)" || it.Available != "1.28 (cccccccccccc)" {
		t.Errorf("web: %+v", it)
	}
	if it := byKey["box/loose"]; it.Can || !strings.Contains(it.Why, "Compose") {
		t.Errorf("a container Compose didn't start: %+v", it)
	}
	if it := byKey["aivm/"]; it.Undo != "snapshot" || it.Security != 1 {
		t.Errorf("a guest has a snapshot as its way back: %+v", it)
	}
	if it := byKey["old/"]; it.Can || !strings.Contains(it.Why, "Set this host up again") {
		t.Errorf("a host with the old script: %+v", it)
	}
	if it := byKey["jellyfin/jellyfin"]; !it.Can || it.Undo != "previous version" || it.Available != "1.2.1" {
		t.Errorf("app: %+v", it)
	}

	// running needs something Muster can run, and only one run at a time
	if _, _, err := a.startUpdates("test", func(it UpdateItem) bool { return it.Asset == "old" }); err == nil {
		t.Fatal("nothing runnable there")
	}
	out, err := a.callTool(withSource(context.Background(), "test"), "updates", Args{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if v := out.(map[string]any); v["can"] != 5 {
		t.Fatalf("can: %v", v["can"])
	}
	if _, err := a.callTool(context.Background(), "update", Args{"all": true}, false); err == nil {
		t.Fatal("update needs full access")
	}
}
