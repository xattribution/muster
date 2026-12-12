package main

import "testing"

func TestSocketsAndMap(t *testing.T) {
	a := testApp(t)
	h, _ := a.st.ensureAsset("docker", "linux", "Ubuntu", TierInternet, "")
	a.st.saveFacts(h.ID, "ssh", HostFacts{
		Listeners:  []Listener{{Proto: "tcp", Addr: "0.0.0.0", Port: "22", Proc: "sshd"}, {Proto: "tcp", Addr: "0.0.0.0", Port: "8989", Proc: "docker-proxy"}, {Proto: "tcp", Addr: "127.0.0.1", Port: "25", Proc: "master"}, {Proto: "udp", Addr: "100.77.1.2", Port: "41641", Proc: "tailscaled"}},
		Containers: []Container{{Name: "sonarr", Image: "lscr.io/linuxserver/sonarr", Ports: "0.0.0.0:8989->8989/tcp, :::8989->8989/tcp"}},
	})
	st, _ := a.st.ensureAsset("arr", "stack", "Stack on docker", "", "docker")
	a.st.saveFacts(st.ID, "portainer", StackFacts{Containers: []Container{{Name: "radarr", Image: "radarr", Ports: "7878->7878/tcp"}}})
	got := map[int]Socket{}
	for _, s := range a.st.sockets() {
		got[s.Port] = s
	}
	if len(got) != 5 {
		t.Fatalf("sockets: %+v", got)
	}
	if s := got[8989]; s.Container != "sonarr" || s.Target != 8989 || s.Reach != "all addresses" {
		t.Fatalf("container port should stand in for docker-proxy: %+v", s)
	}
	if s := got[7878]; s.Asset != "docker" || s.Container != "radarr" {
		t.Fatalf("a stack's port opens on its host: %+v", s)
	}
	if got[25].Reach != "this host only" || got[41641].Reach != "tailnet" {
		t.Fatalf("reach: %+v %+v", got[25], got[41641])
	}
	nodes, edges := a.st.mapGraph()
	if len(nodes) != 3 {
		t.Fatalf("nodes: %+v", nodes)
	}
	var internet, runs bool
	for _, e := range edges {
		internet = internet || (e.From == internetNode && e.To == "docker")
		runs = runs || (e.From == "arr" && e.To == "docker" && e.Why == "runs on")
	}
	if !internet || !runs {
		t.Fatalf("edges: %+v", edges)
	}
}
