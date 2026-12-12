package main

// The Connections view and the map. Connections lists every socket Muster knows
// of: what each host listens on (with the process), and what each container
// publishes (from a host's report or from Portainer), with how far it reaches.
// The map is the same knowledge as a graph: assets, what runs on what, what
// depends on what, and which assets face the internet.

import (
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Socket is one row of the Connections view.
type Socket struct {
	Asset     string `json:"asset"`
	Proto     string `json:"proto"`
	Port      int    `json:"port"`
	Address   string `json:"address"`
	Reach     string `json:"reach"`   // this host only, tailnet, LAN, all addresses
	Service   string `json:"service"` // the process, or the container
	Container string `json:"container,omitempty"`
	Image     string `json:"image,omitempty"`
	Target    int    `json:"target,omitempty"` // the port inside the container
}

// reachOf says how far a listening address reaches.
func reachOf(addr string) string {
	h := strings.Trim(strings.SplitN(addr, "%", 2)[0], "[]")
	switch {
	case h == "" || h == "*" || h == "0.0.0.0" || h == "::":
		return "all addresses"
	case strings.HasPrefix(h, "127.") || h == "::1":
		return "this host only"
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return "LAN"
	}
	if _, cgnat, _ := net.ParseCIDR("100.64.0.0/10"); cgnat.Contains(ip) || strings.HasPrefix(h, "fd7a:115c:a1e0") {
		return "tailnet"
	}
	if ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return "LAN"
	}
	return "public address"
}

// "0.0.0.0:8989->8989/tcp, :::8989->8989/tcp" or "8989->8989/tcp"
var publishRe = regexp.MustCompile(`(?:([0-9a-fA-F.:\[\]]*):)?(\d+)->(\d+)/(tcp|udp)`)

func publishedPorts(spec string) []Socket {
	var out []Socket
	seen := map[string]bool{}
	for _, m := range publishRe.FindAllStringSubmatch(spec, -1) {
		host, _ := strconv.Atoi(m[2])
		target, _ := strconv.Atoi(m[3])
		addr := m[1]
		if addr == "::" || addr == "[::]" {
			addr = "0.0.0.0"
		}
		k := m[4] + "/" + m[2] + "/" + addr
		if seen[k] || (addr == "0.0.0.0" && seen[m[4]+"/"+m[2]+"/"]) {
			continue
		}
		seen[k] = true
		out = append(out, Socket{Proto: m[4], Port: host, Target: target, Address: firstNonEmpty(addr, "0.0.0.0"), Reach: reachOf(addr)})
	}
	return out
}

// sockets is the Connections view, sorted by asset and port.
func (s *Store) sockets() []Socket {
	out := []Socket{}
	for _, as := range s.assets() {
		published := map[string]Socket{} // proto/port -> the container that publishes it
		for _, c := range s.containersOf(as) {
			for _, p := range publishedPorts(c.Ports) {
				p.Asset, p.Container, p.Image, p.Service = as.Name, c.Name, c.Image, c.Name
				if as.Kind == "stack" && as.Parent != "" {
					p.Asset = as.Parent // a stack's ports open on the host it runs on
				}
				published[p.Proto+"/"+strconv.Itoa(p.Port)] = p
				out = append(out, p)
			}
		}
		var hf HostFacts
		if _, ok := s.facts(as.ID, "ssh", &hf); !ok {
			continue
		}
		for _, l := range hf.Listeners {
			port, _ := strconv.Atoi(l.Port)
			proto := strings.TrimSuffix(strings.TrimSuffix(l.Proto, "6"), "4")
			if _, ok := published[proto+"/"+l.Port]; ok {
				continue // the container row already says it
			}
			seen := map[string]bool{} // ss lists a port once per socket, so SO_REUSEPORT services repeat
			for _, a := range strings.Split(l.Addr, ", ") {
				if seen[a] {
					continue
				}
				seen[a] = true
				out = append(out, Socket{Asset: as.Name, Proto: proto, Port: port, Address: a, Reach: reachOf(a), Service: firstNonEmpty(l.Proc, "unknown")})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Asset != out[j].Asset {
			return out[i].Asset < out[j].Asset
		}
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		return out[i].Proto < out[j].Proto
	})
	return out
}

// MapNode is an asset on the map.
type MapNode struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Kind       string `json:"kind"`
	Tier       string `json:"tier"`
	Parent     string `json:"parent,omitempty"`
	State      string `json:"state"` // in, out, silent, maint
	Findings   int    `json:"findings"`
	Containers int    `json:"containers"`
	Ports      int    `json:"ports"`
}

type MapEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Why  string `json:"why"` // runs on, stores data on, managed by, faces the internet, ...
}

const internetNode = "internet"

func (s *Store) mapGraph() ([]MapNode, []MapEdge) {
	state := map[string]string{}
	for _, ac := range s.posture(now()).Assets {
		state[ac.Asset.Name] = ac.State
	}
	open := map[string]int{}
	for _, f := range s.findings(`f.closed=0`) {
		open[f.Asset]++
	}
	ports := map[string]int{}
	for _, so := range s.sockets() {
		if so.Reach != "this host only" {
			ports[so.Asset]++
		}
	}
	nodes := []MapNode{{ID: internetNode, Label: "Internet", Kind: "internet", State: "in"}}
	var edges []MapEdge
	for _, as := range s.assets() {
		if as.Hidden {
			continue
		}
		nodes = append(nodes, MapNode{ID: as.Name, Label: firstNonEmpty(as.Label, as.Kind), Kind: as.Kind, Tier: as.Tier, Parent: as.Parent,
			State: firstNonEmpty(state[as.Name], "in"), Findings: open[as.Name], Containers: len(s.containersOf(as)), Ports: ports[as.Name]})
		if as.Parent != "" {
			edges = append(edges, MapEdge{From: as.Name, To: as.Parent, Why: "runs on"})
		}
		if as.Tier == TierInternet {
			edges = append(edges, MapEdge{From: internetNode, To: as.Name, Why: "faces the internet"})
		}
	}
	for _, e := range s.edges() {
		edges = append(edges, MapEdge{From: e.Asset, To: e.On, Why: e.Why})
	}
	return nodes, edges
}
