package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPortainerNestsStacksAndImpact(t *testing.T) {
	a := testApp(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "k" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/status":
			w.Write([]byte(`{"Version":"2.27.0"}`))
		case "/api/endpoints":
			w.Write([]byte(`[{"Id":1,"Name":"local","Type":1,"URL":"unix:///var/run/docker.sock","Status":1,"Snapshots":[{"DockerSnapshotRaw":{"Info":{"Name":"truenas"}}}]},
			{"Id":2,"Name":"docker-vm","Type":2,"URL":"tcp://192.0.2.30:9001","Status":1,"Snapshots":[]}]`))
		case "/api/stacks":
			w.Write([]byte(`[{"Name":"arr","EndpointId":1,"Status":1}]`))
		case "/api/endpoints/1/docker/containers/json":
			w.Write([]byte(`[{"Names":["/sonarr"],"Image":"lscr.io/linuxserver/sonarr","State":"running","Status":"Up 2 days","Labels":{"com.docker.compose.project":"arr"},"Ports":[{"PublicPort":8989,"PrivatePort":8989,"Type":"tcp"}]},
			{"Names":["/radarr"],"Image":"lscr.io/linuxserver/radarr","State":"running","Status":"Up 2 days (unhealthy)","Labels":{"com.docker.compose.project":"arr"}},
			{"Names":["/ix-immich-server-1"],"Image":"immich","State":"running","Status":"Up","Labels":{"com.docker.compose.project":"ix-immich"}}]`))
		case "/api/endpoints/2/docker/containers/json":
			w.Write([]byte(`[{"Names":["/gridfinity"],"Image":"gf","State":"running","Status":"Up","Labels":{"com.docker.compose.project":"gridfinity"}}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	// what Muster already knows: TrueNAS at the Portainer address, with apps; the docker VM over SSH
	_, _ = a.st.saveConn(Conn{Kind: "truenas", Name: "truenas", URL: "https://" + u.Hostname(), Secret: "x"})
	_, _ = a.st.saveConn(Conn{Kind: "ssh", Name: "docker", Host: "192.0.2.30"})
	_, _ = a.st.ensureAsset("truenas", "truenas", "TrueNAS", "core", "")
	_, _ = a.st.ensureAsset("immich", "app", "TrueNAS app", "", "truenas")
	_, _ = a.st.ensureAsset("burrow", "app", "TrueNAS app", "", "truenas")
	_, _ = a.st.ensureAsset("portainer", "app", "TrueNAS app", "", "truenas")
	_, _ = a.st.ensureAsset("docker", "linux", "Linux host", "", "")
	a.st.setEdges("docker", "ssh", mountEdges(a.st, []Disk{{Mount: "/mnt/media", FS: "nfs4", Source: u.Hostname() + ":/mnt/pool/media"}}))

	c := Conn{Kind: "portainer", Name: "portainer", URL: srv.URL, Secret: "k"}
	if err := collectPortainer(context.Background(), a, &c); err != nil {
		t.Fatal(err)
	}
	arr, ok := a.st.assetByName("arr")
	if !ok || arr.Parent != "truenas" || arr.Kind != "stack" {
		t.Fatalf("arr: %+v %v", arr, ok)
	}
	if as, _ := a.st.assetByName("portainer"); as.Kind != "app" {
		t.Fatal("the TrueNAS app record of Portainer should stay a TrueNAS app")
	}
	if _, ok := a.st.assetByName("ix-immich"); ok {
		t.Fatal("TrueNAS's own app containers belong to the TrueNAS connection")
	}
	if gf, _ := a.st.assetByName("gridfinity"); gf.Parent != "docker" {
		t.Fatalf("gridfinity should run on docker: %+v", gf)
	}
	if fs := a.st.findings(`f.asset_id=? AND f.closed=0`, arr.ID); len(fs) != 1 || !strings.Contains(fs[0].Title, "radarr") {
		t.Fatalf("unhealthy container finding: %+v", fs)
	}

	tree := a.st.impact("truenas")
	b, _ := json.Marshal(tree)
	got := string(b)
	for _, want := range []string{`"asset":"arr","kind":"stack","tier":"internal","why":"runs on"`, `"asset":"immich"`, `"asset":"burrow"`, `"asset":"portainer"`, `"asset":"docker","kind":"linux","tier":"internal","why":"stores data on","detail":"/mnt/media"`, `"asset":"gridfinity"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("impact missing %s:\n%s", want, got)
		}
	}
	if n := countImpact(tree); n != 6 {
		t.Fatalf("impact count %d: %s", n, got)
	}
	// Portainer going down leaves stacks running: they show, nothing below them
	pt := a.st.impact("portainer")
	if len(pt) != 2 || pt[0].Why != "managed by" {
		b, _ := json.Marshal(pt)
		t.Fatalf("portainer impact: %s", b)
	}
	if mountServer("cifs", `//truenas/share`) != "truenas" || mountServer("nfs", "10.0.0.5:/x") != "10.0.0.5" || mountServer("ext4", "/dev/sda1") != "" {
		t.Fatal("mountServer")
	}
}
