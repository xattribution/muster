package main

// What depends on what. Two kinds of link feed the impact view:
//   - an asset's parent: a VM on its Proxmox node, an app on TrueNAS, a stack on
//     its Docker host ("runs on");
//   - edges in the deps table: a host with an NFS or SMB mount from the NAS
//     ("stores data on"), a Proxmox node with NFS storage on it, a stack that
//     Portainer manages ("managed by"), and links the owner added ("depends on").
// Collectors replace their own edges on every run; owner edges stay until removed.

import (
	"net"
	"net/url"
	"sort"
	"strings"
)

type Edge struct {
	Asset  string `json:"asset"`  // the one that depends
	On     string `json:"on"`     // the one it depends on
	Why    string `json:"why"`    // runs on, stores data on, managed by, depends on
	Detail string `json:"detail"` // e.g. the mount, or the owner's note
	Source string `json:"source"` // collector or "owner"
}

const depsSchema = `CREATE TABLE IF NOT EXISTS deps (asset TEXT NOT NULL COLLATE NOCASE, on_asset TEXT NOT NULL COLLATE NOCASE, why TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '', source TEXT NOT NULL, PRIMARY KEY(asset, on_asset, source));`

// setEdges replaces the edges a source holds for one asset.
func (s *Store) setEdges(asset, source string, edges []Edge) {
	_, _ = s.exec(`DELETE FROM deps WHERE asset=? AND source=?`, asset, source)
	for _, e := range edges {
		if strings.EqualFold(e.On, asset) || e.On == "" {
			continue
		}
		_, _ = s.exec(`INSERT OR REPLACE INTO deps(asset, on_asset, why, detail, source) VALUES(?,?,?,?,?)`, asset, e.On, e.Why, e.Detail, source)
	}
}

func (s *Store) edges() []Edge {
	rows, err := s.db.Query(`SELECT asset, on_asset, why, detail, source FROM deps ORDER BY asset, on_asset`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []Edge{}
	for rows.Next() {
		var e Edge
		if rows.Scan(&e.Asset, &e.On, &e.Why, &e.Detail, &e.Source) == nil {
			out = append(out, e)
		}
	}
	return out
}

// softWhy links show what is affected without passing it on: Portainer going
// down leaves its stacks running, a backup target going down leaves the node up.
var softWhy = map[string]bool{"managed by": true, "backs up to": true}

// Impact is one asset that goes down or loses something when its ancestor does.
type Impact struct {
	Asset    string    `json:"asset"`
	Kind     string    `json:"kind"`
	Tier     string    `json:"tier"`
	Why      string    `json:"why"` // how it hangs off the one above it
	Detail   string    `json:"detail,omitempty"`
	Children []*Impact `json:"children"`
}

// impact is everything that depends on name, as a tree: each asset appears once,
// under the shortest path that reaches it.
func (s *Store) impact(name string) []*Impact {
	assets := s.assets()
	byName := map[string]Asset{}
	for _, a := range assets {
		byName[strings.ToLower(a.Name)] = a
	}
	type link struct{ child, why, detail string }
	down := map[string][]link{}
	for _, a := range assets {
		if a.Parent != "" {
			p := strings.ToLower(a.Parent)
			down[p] = append(down[p], link{a.Name, "runs on", ""})
		}
	}
	for _, e := range s.edges() {
		if _, ok := byName[strings.ToLower(e.Asset)]; !ok {
			continue
		}
		o := strings.ToLower(e.On)
		down[o] = append(down[o], link{e.Asset, e.Why, e.Detail})
	}
	seen := map[string]bool{strings.ToLower(name): true}
	root := &Impact{Asset: name}
	level := []*Impact{root}
	for len(level) > 0 {
		var next []*Impact
		for _, n := range level {
			ls := down[strings.ToLower(n.Asset)]
			sort.Slice(ls, func(i, j int) bool { return strings.ToLower(ls[i].child) < strings.ToLower(ls[j].child) })
			for _, l := range ls {
				k := strings.ToLower(l.child)
				if seen[k] {
					continue
				}
				seen[k] = true
				a := byName[k]
				c := &Impact{Asset: a.Name, Kind: a.Kind, Tier: a.Tier, Why: l.why, Detail: l.detail, Children: []*Impact{}}
				n.Children = append(n.Children, c)
				if !softWhy[l.why] {
					next = append(next, c)
				}
			}
		}
		level = next
	}
	if root.Children == nil {
		return []*Impact{}
	}
	return root.Children
}

func countImpact(list []*Impact) int {
	n := 0
	for _, c := range list {
		n += 1 + countImpact(c.Children)
	}
	return n
}

// assetAt finds the asset an address points at: a connection's SSH host or API
// address, or an asset with that name (or that short name).
func (s *Store) assetAt(addr string) (string, bool) {
	addr = strings.TrimSpace(strings.ToLower(addr))
	if addr == "" {
		return "", false
	}
	if h, _, err := net.SplitHostPort(addr); err == nil {
		addr = h
	}
	addr = strings.Trim(addr, "[]")
	for _, c := range s.conns() {
		host := strings.ToLower(c.Host)
		if c.URL != "" {
			if u, err := url.Parse(c.URL); err == nil {
				host = strings.ToLower(u.Hostname())
			}
		}
		if host != "" && host == addr {
			if c.Kind == "ssh" || c.Kind == "truenas" {
				return c.Name, true
			}
		}
	}
	if a, ok := s.assetByName(addr); ok {
		return a.Name, true
	}
	if i := strings.IndexByte(addr, '.'); i > 0 && net.ParseIP(addr) == nil {
		if a, ok := s.assetByName(addr[:i]); ok {
			return a.Name, true
		}
	}
	return "", false
}

// mountServer is the server part of an NFS or SMB mount source.
func mountServer(fs, source string) string {
	switch {
	case strings.HasPrefix(fs, "nfs"):
		if i := strings.LastIndex(source, ":/"); i > 0 {
			return source[:i]
		}
	case fs == "cifs" || fs == "smb" || fs == "smb3" || fs == "smbfs":
		s := strings.TrimPrefix(strings.ReplaceAll(source, `\`, "/"), "//")
		if i := strings.IndexByte(s, '/'); i > 0 {
			return s[:i]
		}
	}
	return ""
}
