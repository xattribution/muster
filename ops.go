package main

// The tool catalog. Every operation an agent or script can run is defined here
// once, and served three ways: the REST API (/api/v1/<tool>), the MCP server
// (/mcp over HTTP, `muster mcp` over stdio) and the CLI (`muster call <tool>`).
// A tool that changes anything is marked Write and needs a full-access token.
// No tool returns a secret.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

type Tool struct {
	Name        string
	Description string
	Write       bool
	Params      []Param
	Run         func(ctx context.Context, a *App, in Args) (any, error)
}

type Param struct {
	Name, Type, Description string // Type: string, integer, boolean
	Required                bool
}

type Args map[string]any

func (in Args) str(k string) string {
	switch v := in[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return fmt.Sprint(v)
	case nil:
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(in[k]))
}

func (in Args) int(k string) int {
	switch v := in[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		var n int
		fmt.Sscan(v, &n)
		return n
	}
	return 0
}

func (in Args) boolean(k string) (bool, bool) {
	switch v := in[k].(type) {
	case bool:
		return v, true
	case string:
		return v == "true" || v == "1", v != ""
	}
	return false, false
}

// errInput is a caller mistake; the API answers it with 400 and MCP with a tool error.
type errInput struct{ msg string }

func (e errInput) Error() string { return e.msg }

func bad(format string, a ...any) error { return errInput{fmt.Sprintf(format, a...)} }

func (a *App) assetNamed(name string) (Asset, error) {
	if name == "" {
		return Asset{}, bad("asset is required")
	}
	as, ok := a.st.assetByName(name)
	if !ok {
		return Asset{}, bad("no asset named %q", name)
	}
	return as, nil
}

func (a *App) connNamed(name string) (Conn, error) {
	for _, c := range a.st.conns() {
		if strings.EqualFold(c.Name, name) {
			return c, nil
		}
	}
	return Conn{}, bad("no connection named %q", name)
}

// ---- views returned by tools: plain JSON, times as RFC 3339 ----

func ts(t int64) string {
	if t == 0 {
		return ""
	}
	return time.Unix(t, 0).Format(time.RFC3339)
}

type assetOut struct {
	Name        string  `json:"name"`
	Kind        string  `json:"kind"`
	Label       string  `json:"label,omitempty"`
	Tier        string  `json:"tier"`
	Parent      string  `json:"parent,omitempty"`
	LastSeen    string  `json:"last_seen,omitempty"`
	State       string  `json:"state,omitempty"`
	Credit      float64 `json:"credit"`
	Why         string  `json:"why,omitempty"`
	Points      float64 `json:"points_lost,omitempty"`
	Maintenance string  `json:"maintenance_until,omitempty"`
	Counted     bool    `json:"counted"`
}

func asOut(as Asset) assetOut {
	o := assetOut{Name: as.Name, Kind: as.Kind, Label: as.Label, Tier: as.Tier, Parent: as.Parent, LastSeen: ts(as.LastSeen), Counted: !as.Hidden}
	if as.inMaintenance(now()) {
		o.Maintenance = ts(as.MaintUntil)
	}
	return o
}

type findingOut struct {
	ID       int64  `json:"id"`
	Asset    string `json:"asset"`
	Key      string `json:"key"`
	Category string `json:"category"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Released string `json:"fix_released,omitempty"`
	Opened   string `json:"opened"`
	Due      string `json:"due,omitempty"`
	Overdue  bool   `json:"overdue"`
	Closed   string `json:"closed,omitempty"`
	Accepted string `json:"risk_accepted_until,omitempty"`
	Reason   string `json:"risk_reason,omitempty"`
}

func fOut(f Finding, t int64) findingOut {
	o := findingOut{ID: f.ID, Asset: f.Asset, Key: f.Key, Category: f.Category, Severity: f.Severity, Title: f.Title, Detail: f.Detail,
		Released: ts(f.Released), Opened: ts(f.Opened), Due: ts(f.Due), Overdue: f.Closed == 0 && !f.Excepted && f.Overdue(t), Closed: ts(f.Closed)}
	if f.Excepted {
		o.Accepted, o.Reason = ts(f.Until), f.Reason
	}
	return o
}

type connOut struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Tier    string `json:"tier,omitempty"`
	LastRun string `json:"last_run,omitempty"`
	LastOK  string `json:"last_ok,omitempty"`
	LastErr string `json:"last_error,omitempty"`
	Pinned  bool   `json:"pinned"`
}

func cOut(c Conn) connOut {
	target := c.URL
	if c.Kind == "ssh" {
		target = c.Host
		if c.Port != 0 && c.Port != 22 {
			target = fmt.Sprintf("%s:%d", c.Host, c.Port)
		}
	}
	return connOut{Name: c.Name, Kind: c.Kind, Target: target, Tier: c.Tier, LastRun: ts(c.LastRun), LastOK: ts(c.LastOK), LastErr: c.LastErr, Pinned: c.Pin != ""}
}

// ---- the catalog ----

var tools []Tool

func toolByName(name string) (Tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// callTool checks required parameters and access, then runs the tool.
func (a *App) callTool(ctx context.Context, name string, in Args, full bool) (any, error) {
	t, ok := toolByName(name)
	if !ok {
		return nil, bad("no tool named %q", name)
	}
	if t.Write && !full {
		return nil, errForbidden
	}
	if in == nil {
		in = Args{}
	}
	for _, p := range t.Params {
		if p.Required && in.str(p.Name) == "" {
			return nil, bad("%s is required", p.Name)
		}
	}
	return t.Run(ctx, a, in)
}

var errForbidden = errors.New("this token can only read; use a full-access token")

func init() {
	sp := func(name, desc string, req bool) Param { return Param{name, "string", desc, req} }
	ip := func(name, desc string, req bool) Param { return Param{name, "integer", desc, req} }
	tierDesc := "internet, core or internal"
	tools = []Tool{
		{Name: "posture", Description: "The posture number (weighted share of assets inside their fix windows), counts, every asset's credit and the reason it lost any, the next official muster and the last 30 days of musters.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				t := now()
				p := a.st.posture(t)
				out := map[string]any{"posture": round1(p.Value), "at": ts(t), "in_policy": p.In, "out_of_policy": p.Out, "not_answering": p.Silent, "in_maintenance": p.Maint,
					"next_muster": ts(nextMuster(clock(), a.st.policy()).Unix())}
				list := []assetOut{}
				for _, ac := range p.Assets {
					o := asOut(ac.Asset)
					o.State, o.Credit, o.Why, o.Points = ac.State, ac.Credit, ac.Why, round1(ac.Points)
					list = append(list, o)
				}
				out["assets"] = list
				hist := []map[string]any{}
				for _, m := range a.st.musters(30) {
					hist = append(hist, map[string]any{"day": m.Day, "posture": round1(m.Value)})
				}
				out["musters"] = hist
				return out, nil
			}},
		{Name: "list_assets", Description: "Every asset Muster knows, counted or hidden, with tier, kind, parent and when it last reported.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				out := []assetOut{}
				for _, as := range a.st.assets() {
					out = append(out, asOut(as))
				}
				return out, nil
			}},
		{Name: "get_asset", Description: "One asset in full: credit, open findings, closed history, and every fact Muster holds about it (host utilization, disks, containers, sessions, listeners, Proxmox guest or node data, TrueNAS data, the wiki's host note).",
			Params: []Param{sp("asset", "asset name", true)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				as, err := a.assetNamed(in.str("asset"))
				if err != nil {
					return nil, err
				}
				t := now()
				o := asOut(as)
				for _, ac := range a.st.posture(t).Assets {
					if ac.Asset.ID == as.ID {
						o.State, o.Credit, o.Why, o.Points = ac.State, ac.Credit, ac.Why, round1(ac.Points)
					}
				}
				out := map[string]any{"asset": o, "console": a.consoleKind(as)}
				if out["console"] != "terminal" {
					// an SSH host without the Console yet: the apps offer to set it up by signing in once
					for _, c := range a.st.conns() {
						if c.Kind == "ssh" && strings.EqualFold(c.Name, as.Name) {
							out["console_why"], out["ssh_address"] = a.consoleWhy(as), c.Host
						}
					}
				}
				open, closed := []findingOut{}, []findingOut{}
				for _, f := range a.st.findings(`f.asset_id=?`, as.ID) {
					if f.Closed == 0 {
						open = append(open, fOut(f, t))
					} else if len(closed) < 20 {
						closed = append(closed, fOut(f, t))
					}
				}
				out["open_findings"], out["recently_closed"] = open, closed
				facts := map[string]any{}
				for _, src := range []string{"ssh", "proxmox", "pvenode", "truenas", "wiki", "portainer", "images"} {
					var raw json.RawMessage
					if at, ok := a.st.facts(as.ID, src, &raw); ok {
						facts[src] = map[string]any{"at": ts(at), "data": raw}
					}
				}
				out["facts"] = facts
				return out, nil
			}},
		{Name: "list_findings", Description: "Findings, newest first. By default only open ones; set include_closed to see history. Filter by asset or severity.",
			Params: []Param{sp("asset", "only this asset", false), sp("severity", "kev, critical, high, medium, low or hygiene", false), {"include_closed", "boolean", "include closed findings", false}},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				where, args := []string{"1=1"}, []any{}
				if c, _ := in.boolean("include_closed"); !c {
					where = append(where, "f.closed=0")
				}
				if n := in.str("asset"); n != "" {
					as, err := a.assetNamed(n)
					if err != nil {
						return nil, err
					}
					where, args = append(where, "f.asset_id=?"), append(args, as.ID)
				}
				if s := in.str("severity"); s != "" {
					where, args = append(where, "f.severity=?"), append(args, s)
				}
				t := now()
				out := []findingOut{}
				for _, f := range a.st.findings(strings.Join(where, " AND "), args...) {
					out = append(out, fOut(f, t))
				}
				return out, nil
			}},
		{Name: "glance", Description: "Quick-glance state of every host: CPU, memory and fullest disk, containers, signed-in sessions, failed services, uptime, GPU, plus what each host serves on the network.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				v := a.glance()
				rows := []map[string]any{}
				for _, r := range v.Rows {
					m := map[string]any{"asset": r.Asset.Name, "state": r.State, "sessions": r.Sessions, "failed_services": r.Failed, "listeners": r.Ports, "uptime": r.Uptime}
					if r.CPU != nil {
						m["cpu_pct"] = round1(r.CPU.Pct)
					}
					if r.Mem != nil {
						m["memory_pct"], m["memory"] = round1(r.Mem.Pct), r.Mem.Text
					}
					if r.Disk != nil {
						m["fullest_disk"], m["fullest_disk_pct"] = r.DiskName, round1(r.Disk.Pct)
					}
					if r.Containers != "" {
						m["containers_running"] = r.Containers
					}
					if r.GPU != "" {
						m["gpu"] = r.GPU
					}
					rows = append(rows, m)
				}
				sessions := []map[string]string{}
				for _, s := range v.Sessions {
					sessions = append(sessions, map[string]string{"asset": s.Asset, "user": s.S.User, "from": s.S.From, "since": s.S.Since})
				}
				failed := []map[string]string{}
				for _, f := range v.Failed {
					failed = append(failed, map[string]string{"asset": f.Asset, "unit": f.Unit})
				}
				served := map[string][]string{}
				for _, s := range v.Served {
					served[s.Asset] = s.Ports
				}
				return map[string]any{"hosts": rows, "sessions": sessions, "failed_services": failed, "served": served}, nil
			}},
		{Name: "list_review", Description: "The review queue: changes since each host's baseline (new listening ports, users, admins, SSH keys) and disagreements with the wiki. Review never affects the posture.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				out := []map[string]any{}
				for _, r := range a.st.reviewItems() {
					d := a.st.reviewDetail(r)
					out = append(out, map[string]any{"id": r.ID, "asset": r.Asset, "kind": r.Kind, "key": r.Key, "title": r.Title, "seen": ts(r.Seen), "flagged": r.Flagged, "note": r.Note, "detail": d, "ai_prompt": reviewPrompt(d)})
				}
				return out, nil
			}},
		{Name: "get_policy", Description: "Fix windows in days by severity and tier, tier weights, how long silence is allowed, the muster time and the longest risk acceptance.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) { return a.st.policy(), nil }},
		{Name: "list_connections", Description: "The systems Muster collects from (Linux hosts over SSH, Proxmox, TrueNAS, the Obsidian wiki), with the last run and any error. Secrets are never returned.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				out := []connOut{}
				for _, c := range a.st.conns() {
					out = append(out, cOut(c))
				}
				return out, nil
			}},
		{Name: "host_setup", Description: "How to add a Linux host. join is the one-line command to run on the host (it sets up a muster user whose key can only run the read-only report, then enrolls the host with its SSH key pinned); it is empty when no command is live, so call new_join_command. setup is the same account setup by hand, to run before adding the host yourself.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				signer, err := sshSigner(a.cfg.StateDir)
				if err != nil {
					return nil, err
				}
				pub := string(sshAuthorizedKey(signer))
				out := map[string]any{"public_key": strings.TrimSpace(pub), "setup": hostInstall(pub)}
				if j, ok := a.st.liveJoin(); ok {
					out["join"] = a.joinInfo(j)
				}
				return out, nil
			}},
		{Name: "impact", Description: "What goes down or is affected if this asset goes down or reboots, as a tree: what runs on it (VMs, apps, stacks), what stores data on it (NFS or SMB mounts, Proxmox storage), what it manages (Portainer stacks), and links set by hand. Each entry says how it hangs off the one above it.",
			Params: []Param{sp("asset", "asset name", true)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				as, err := a.assetNamed(in.str("asset"))
				if err != nil {
					return nil, err
				}
				list := a.st.impact(as.Name)
				return map[string]any{"asset": as.Name, "affected": countImpact(list), "tree": list}, nil
			}},
		{Name: "list_dependencies", Description: "Every dependency link Muster knows besides parents: asset, what it depends on, why, detail and where the link came from (a collector, or owner for links set by hand).",
			Run: func(_ context.Context, a *App, _ Args) (any, error) { return a.st.edges(), nil }},
		{Name: "dashboard", Description: "What the Home screen shows in one call: posture with counts and the last 30 musters, findings overdue, due within 72 hours and open, pending security and other package updates, container image updates, hosts, containers running of all, review items and flagged ones, failing sources, the busiest hosts (CPU, memory, fullest disk) and the next findings coming due.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) { return a.dashboard(), nil }},
		{Name: "network", Description: "Every socket Muster knows of, for the Connections view: what each host listens on (port, protocol, address, process) and what each container publishes (with its image and the port inside), and how far each reaches: this host only, tailnet, LAN, all addresses or a public address.",
			Params: []Param{sp("asset", "only this host", false)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				out := []Socket{}
				for _, so := range a.st.sockets() {
					if n := in.str("asset"); n == "" || strings.EqualFold(n, so.Asset) {
						out = append(out, so)
					}
				}
				return out, nil
			}},
		{Name: "map", Description: "The map as a graph: every counted asset with its kind, tier, state, open findings, containers and reachable ports, plus an Internet node; edges say what runs on what, what depends on what (stores data on, backs up to, managed by, depends on) and which assets face the internet.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				n, e := a.st.mapGraph()
				if e == nil {
					e = []MapEdge{}
				}
				return map[string]any{"nodes": n, "edges": e}, nil
			}},
		{Name: "console_sessions", Description: "Open Console sessions (terminals and Proxmox screens): asset, kind, account, client, start, windows attached, seconds since the last input.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) { return a.console.list(), nil }},
		{Name: "console_snapshot", Description: "The last lines of an open terminal session on an asset, as plain text, to see what is on its screen without touching it. Open one with console_open first if none is open.",
			Params: []Param{sp("asset", "asset name", true), ip("lines", "how many lines, default 40", false)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				s := a.console.forAsset(in.str("asset"), "terminal")
				if s == nil {
					return nil, errors.New("no open terminal on " + in.str("asset"))
				}
				n := in.int("lines")
				if n <= 0 || n > 400 {
					n = 40
				}
				return map[string]any{"session": s.ID, "asset": s.Asset, "text": s.snapshotText(n)}, nil
			}},
		{Name: "wiki_status", Description: "The last Obsidian sync: host notes matched, active host notes with no asset, assets with no host note, status notes written.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				var w WikiSync
				if !a.st.getJSON("wiki_sync", &w) {
					return map[string]any{"connected": false}, nil
				}
				return map[string]any{"connected": true, "at": ts(w.At), "matched": w.Matched, "wiki_only": w.WikiOnly, "undocumented": w.Undocumented, "written": w.Written}, nil
			}},

		// ---- changes ----
		{Name: "set_dependency", Write: true, Description: "Record by hand that one asset depends on another (for links Muster can't see, like a service that uses another's database), or remove that link.",
			Params: []Param{sp("asset", "the asset that depends", true), sp("on", "the asset it depends on", true), sp("note", "what the dependency is, shown in the impact view", false), {"remove", "boolean", "true to remove the link", false}},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				as, err := a.assetNamed(in.str("asset"))
				if err != nil {
					return nil, err
				}
				on, err := a.assetNamed(in.str("on"))
				if err != nil {
					return nil, err
				}
				if rm, _ := in.boolean("remove"); rm {
					_, _ = a.st.exec(`DELETE FROM deps WHERE asset=? AND on_asset=? AND source='owner'`, as.Name, on.Name)
					return map[string]any{"removed": true}, nil
				}
				_, err = a.st.exec(`INSERT OR REPLACE INTO deps(asset, on_asset, why, detail, source) VALUES(?,?,?,?,?)`, as.Name, on.Name, "depends on", trunc(in.str("note"), 200), "owner")
				return map[string]any{"asset": as.Name, "on": on.Name}, err
			}},
		{Name: "console_open", Write: true, Description: "Open a terminal on an asset (or join the one already open) and return the link for the owner to watch or take over in a browser. The terminal logs in with a five-minute certificate as the account set up by the join command. For Proxmox VMs and containers it returns the screen link instead.",
			Params: []Param{sp("asset", "asset name", true), {"attach", "boolean", "also attach as a window that takes control and reads with console_read and types with console_write; returns its viewer id", false}},
			Run: func(ctx context.Context, a *App, in Args) (any, error) {
				as, err := a.assetNamed(in.str("asset"))
				if err != nil {
					return nil, err
				}
				base := a.lanURL(nil)
				switch a.consoleKind(as) {
				case "terminal":
					s := a.console.forAsset(as.Name, "terminal")
					if s == nil {
						if s, err = a.openTerminal(ctx, as.Name, "an agent", 120, 32); err != nil {
							return nil, err
						}
					}
					out := map[string]any{"session": s.ID, "kind": "terminal", "account": s.Account, "url": base + "/console/" + url.PathEscape(as.Name) + "?session=" + s.ID, "note": "It closes after 15 minutes without input, or 60 seconds after the last window attached to it closes."}
					if b, _ := in.boolean("attach"); b {
						out["viewer"] = s.attachPoll("the app or an agent")
					}
					return out, nil
				case "desktop":
					return map[string]any{"kind": "desktop", "url": base + "/console/" + url.PathEscape(as.Name)}, nil
				}
				if why := a.consoleWhy(as); why != "" {
					return nil, errors.New(why)
				}
				return nil, errors.New("no console for " + as.Name)
			}},
		{Name: "set_console_account", Write: true, Description: "Set the account the Console logs in as on a Linux host (the join command sets it to whoever ran it with sudo). The host must trust Muster's Console certificate authority for that account, which the join command sets up; leave account empty to turn the Console off for the host.",
			Params: []Param{sp("asset", "the host's name", true), sp("account", "the login account, or empty", false)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				acct := in.str("account")
				if acct != "" && !consoleAccount.MatchString(acct) {
					return nil, errors.New("that isn't an account name")
				}
				for _, c := range a.st.conns() {
					if c.Kind == "ssh" && strings.EqualFold(c.Name, in.str("asset")) {
						c.ConsoleUser = acct
						if _, err := a.st.saveConn(c); err != nil {
							return nil, err
						}
						return map[string]any{"asset": c.Name, "account": acct}, nil
					}
				}
				return nil, errors.New("no Linux host named " + in.str("asset"))
			}},
		{Name: "console_read", Write: true, Description: "New output of a terminal for a window attached with console_open attach=true: data (base64) after the since offset, waiting up to wait_ms (default 20000) for some to arrive. Pass next back as since. A since of -1, or one too old, returns the recent screen with reset=true.",
			Params: []Param{sp("session", "session id", true), sp("viewer", "viewer id from console_open", true), ip("since", "offset from the last read's next, or -1", true), ip("wait_ms", "how long to wait for output, at most 25000", false)},
			Run: func(ctx context.Context, a *App, in Args) (any, error) {
				s, v, err := a.consoleViewer(in)
				if err != nil {
					return nil, err
				}
				wait := time.Duration(in.int("wait_ms")) * time.Millisecond
				if wait <= 0 || wait > 25*time.Second {
					wait = 20 * time.Second
				}
				return s.read(ctx, v, int64(in.int("since")), wait), nil
			}},
		{Name: "console_write", Write: true, Description: "Type into a terminal from a window attached with console_open attach=true: data is base64 bytes, or text is sent as is (add \\r for Enter). With cols and rows, resizes the terminal instead. Writing takes control back if another window had it.",
			Params: []Param{sp("session", "session id", true), sp("viewer", "viewer id from console_open", true), sp("data", "base64 bytes to send", false), sp("text", "text to send", false), ip("cols", "new width", false), ip("rows", "new height", false), {"close", "boolean", "detach this window", false}},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				s, v, err := a.consoleViewer(in)
				if err != nil {
					return nil, err
				}
				if c, _ := in.boolean("close"); c {
					s.detach(v)
					return map[string]any{"closed": true}, nil
				}
				if cols, rows := in.int("cols"), in.int("rows"); cols > 0 && rows > 0 {
					s.control(v, mustJSON(map[string]any{"t": "resize", "cols": cols, "rows": rows}))
					return map[string]any{"resized": true}, nil
				}
				b := []byte(in.str("text"))
				if d := in.str("data"); d != "" {
					if b, err = base64.StdEncoding.DecodeString(d); err != nil {
						return nil, bad("data isn't base64")
					}
				}
				s.mu.Lock()
				if s.controller != v {
					s.controller = v
					s.announceLocked()
				}
				s.mu.Unlock()
				s.input(v, b)
				return map[string]any{"sent": len(b)}, nil
			}},
		{Name: "console_end", Write: true, Description: "End an open Console session by its id (from console_sessions).",
			Params: []Param{sp("session", "session id", true)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				s := a.console.get(in.str("session"))
				if s == nil {
					return nil, errors.New("no such session")
				}
				s.end("Ended by an agent.")
				return map[string]any{"ended": true}, nil
			}},
		{Name: "add_host", Write: true, Description: "Add a Linux or Windows host by signing in to it once with an administrator's credentials: Muster connects over SSH (or WinRM on Windows without SSH), sets up its restricted muster account (turning on OpenSSH Server on Windows), turns on the Console for that administrator, signs out and runs the first check with its own key. The password is used for that sign-in and sudo only and is never stored. Takes a minute or two on Windows.",
			Params: []Param{sp("address", "host name or IP address", true), ip("port", "SSH port, default 22", false), sp("user", "an administrator account (sudo on Linux)", true), sp("password", "its password", true), sp("name", "name in Muster; default the host's own name", false), sp("tier", tierDesc, false)},
			Run: func(ctx context.Context, a *App, in Args) (any, error) {
				ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
				defer cancel()
				res, err := a.bootstrapHost(ctx, HostLogin{Address: in.str("address"), Port: in.int("port"), User: in.str("user"), Password: in.str("password"), Name: in.str("name"), Tier: in.str("tier")})
				if err != nil {
					return nil, bad("%s", err.Error())
				}
				return res, nil
			}},
		{Name: "updates", Description: "Everything waiting to be updated, in the order Muster runs it (apps and containers first, then Proxmox guests, then other hosts, then Proxmox nodes and the NAS, and the host Muster runs on last; fewer dependents first): each with its kind (packages, container, stack, app), current and available versions, package lists, how it rolls back (snapshot, previous image or images, previous version, or none), and whether Muster can run it with the reason when not. Also the update running now, step by step, and the recent history of updates and rollbacks.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) { return a.updatesView(), nil }},
		{Name: "update", Write: true, Description: "Run updates in the background, one at a time in the order `updates` shows, each with its safety net first (a Proxmox snapshot of a guest, the earlier image or version recorded) and a health check after (the host reports with no newly failed services, the container or stack is running and healthy, the app is running). Stops at the first failure and keeps its way back for `rollback`. all=true runs everything Muster can; asset alone runs everything on that asset; asset with kind and target runs one item. Never reboots.",
			Params: []Param{{"all", "boolean", "everything Muster can update", false}, sp("asset", "only this asset", false), sp("kind", "packages, container, stack or app (with asset)", false), sp("target", "the container, stack or app (with asset and kind)", false)},
			Run: func(ctx context.Context, a *App, in Args) (any, error) {
				all, _ := in.boolean("all")
				asset, kind, target := in.str("asset"), in.str("kind"), in.str("target")
				if !all && asset == "" {
					return nil, bad("say all=true, or name an asset")
				}
				run, items, err := a.startUpdates(sourceOf(ctx), func(it UpdateItem) bool {
					if all {
						return true
					}
					return strings.EqualFold(it.Asset, asset) && (kind == "" || it.Kind == kind) && (target == "" || strings.EqualFold(it.Target, target))
				})
				if err != nil {
					return nil, err
				}
				return map[string]any{"run": run, "steps": items}, nil
			}},
		{Name: "rollback", Write: true, Description: "Undo one update from the history (`updates` recent, can_undo true): a Proxmox guest goes back to the snapshot taken before (and starts), a container or stack goes back to its earlier images, a TrueNAS app to its earlier version. Runs in the background; the history shows the result.",
			Params: []Param{ip("action_id", "the update's id from the history", true)},
			Run: func(ctx context.Context, a *App, in Args) (any, error) {
				id, err := a.startRollback(sourceOf(ctx), int64(in.int("action_id")))
				if err != nil {
					return nil, err
				}
				return map[string]any{"rollback": id}, nil
			}},
		{Name: "check_updates", Write: true, Description: "Check containers for newer images in their registries now: all of them, one asset's (a host or a Portainer stack), or one container's. A newer image is a low finding, \"Update available: <container>\". Muster also checks on its own, using answers up to six hours old.",
			Params: []Param{sp("asset", "only this host or stack", false), sp("container", "only this container (with asset)", false)},
			Run: func(ctx context.Context, a *App, in Args) (any, error) {
				ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				defer cancel()
				list := a.checkImages(ctx, true, in.str("asset"), in.str("container"))
				n := 0
				for _, s := range list {
					if s.Status == "available" {
						n++
					}
				}
				return map[string]any{"checked": len(list), "updates": n, "containers": list}, nil
			}},
		{Name: "new_join_command", Write: true, Description: "Make a new one-line join command for adding Linux hosts (the old one stops working). It works on any number of hosts for 24 hours; run it on each host, and remove with the returned remove command.",
			Params: []Param{sp("tier", tierDesc+" Default internal.", false)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				j, err := a.st.currentJoin(true, in.str("tier"))
				if err != nil {
					return nil, err
				}
				return a.joinInfo(j), nil
			}},
		{Name: "add_connection", Write: true, Description: "Add or replace a connection and run its first check. kind ssh needs host (run host_setup on the host first); proxmox needs url, token_id and secret; truenas needs url and secret; portainer needs url (e.g. https://192.168.5.10:31015) and secret (an API key; a read-only user's key is enough); obsidian needs url, secret, folder (the wiki's hosts folder) and out (Muster's own folder). Certificates and SSH host keys are pinned on first contact.",
			Params: []Param{sp("kind", "ssh, proxmox, truenas, portainer or obsidian", true), sp("name", "name in Muster; for ssh, the asset name", true), sp("tier", tierDesc, false),
				sp("host", "ssh: address", false), ip("port", "ssh: port, default 22", false), sp("user", "ssh: user, default muster", false),
				sp("url", "API address, e.g. https://192.168.5.100:8006", false), sp("token_id", "proxmox: user@realm!tokenname", false), sp("secret", "API token secret or key", false),
				sp("folder", "obsidian: hosts folder", false), sp("out", "obsidian: Muster's folder", false), sp("vault", "obsidian: vault name, for links", false)},
			Run: func(ctx context.Context, a *App, in Args) (any, error) {
				c := Conn{Kind: in.str("kind"), Name: in.str("name"), Tier: in.str("tier"), Host: in.str("host"), Port: in.int("port"), User: in.str("user"),
					URL: in.str("url"), TokenID: in.str("token_id"), Secret: in.str("secret"), Folder: in.str("folder"), Out: in.str("out"), Vault: in.str("vault")}
				if c.Tier != "" && tierLabel[c.Tier] == "" {
					return nil, bad("tier must be %s", tierDesc)
				}
				if err := c.validate(); err != nil {
					return nil, bad("%s", err.Error())
				}
				if old, err := a.connNamed(c.Name); err == nil {
					if old.Kind != c.Kind {
						return nil, bad("a %s connection is already named %q", old.Kind, c.Name)
					}
					c.ID = old.ID
					if c.Secret == "" {
						c.Secret = old.Secret
					}
					if c.Host == old.Host && c.URL == old.URL {
						c.Pin = old.Pin
					}
				}
				id, err := a.st.saveConn(c)
				if err != nil {
					return nil, err
				}
				c.ID = id
				cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				defer cancel()
				runErr := a.runConn(cctx, c)
				c, _ = a.st.conn(id)
				out := map[string]any{"connection": cOut(c), "checked": runErr == nil}
				if runErr != nil {
					out["error"] = runErr.Error()
				}
				return out, nil
			}},
		{Name: "run_connection", Write: true, Description: "Run one connection's check now.",
			Params: []Param{sp("name", "connection name", true)},
			Run: func(ctx context.Context, a *App, in Args) (any, error) {
				c, err := a.connNamed(in.str("name"))
				if err != nil {
					return nil, err
				}
				if !a.running.TryLock(c.ID) {
					return nil, bad("%s is already running", c.Name)
				}
				defer a.running.Unlock(c.ID)
				runErr := a.runConn(ctx, c)
				c, _ = a.st.conn(c.ID)
				out := map[string]any{"connection": cOut(c), "checked": runErr == nil}
				if runErr != nil {
					out["error"] = runErr.Error()
				}
				return out, nil
			}},
		{Name: "delete_connection", Write: true, Description: "Remove a connection. Its assets and their history stay; hide an asset to stop counting it.",
			Params: []Param{sp("name", "connection name", true)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				c, err := a.connNamed(in.str("name"))
				if err != nil {
					return nil, err
				}
				a.st.deleteConn(c.ID)
				return map[string]string{"deleted": c.Name}, nil
			}},
		{Name: "set_tier", Write: true, Description: "Set an asset's tier, which sets its weight and fix windows. Due dates are recomputed from each fix's release.",
			Params: []Param{sp("asset", "asset name", true), sp("tier", tierDesc, true)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				as, err := a.assetNamed(in.str("asset"))
				if err != nil {
					return nil, err
				}
				tier := in.str("tier")
				if tierLabel[tier] == "" {
					return nil, bad("tier must be %s", tierDesc)
				}
				_, _ = a.st.exec(`UPDATE assets SET tier=? WHERE id=?`, tier, as.ID)
				a.st.redue()
				return map[string]string{"asset": as.Name, "tier": tier}, nil
			}},
		{Name: "set_maintenance", Write: true, Description: "Put an asset in maintenance for 1 to 90 days, which leaves it out of the posture until then. Set days to 0 to end maintenance.",
			Params: []Param{sp("asset", "asset name", true), ip("days", "1 to 90, or 0 to end", true), sp("note", "why", false)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				as, err := a.assetNamed(in.str("asset"))
				if err != nil {
					return nil, err
				}
				days := in.int("days")
				if days == 0 {
					_, _ = a.st.exec(`UPDATE assets SET maint_from=0, maint_until=0, maint_note='' WHERE id=?`, as.ID)
					return map[string]string{"asset": as.Name, "maintenance": "ended"}, nil
				}
				if days < 1 || days > 90 {
					return nil, bad("days must be 1 to 90, or 0")
				}
				until := now() + int64(days)*86400
				_, _ = a.st.exec(`UPDATE assets SET maint_from=?, maint_until=?, maint_note=? WHERE id=?`, now(), until, trunc(in.str("note"), 200), as.ID)
				return map[string]string{"asset": as.Name, "maintenance_until": ts(until)}, nil
			}},
		{Name: "set_counted", Write: true, Description: "Stop or start counting an asset in the posture (hide it, or show it again).",
			Params: []Param{sp("asset", "asset name", true), {"counted", "boolean", "true to count it, false to hide it", true}},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				as, err := a.assetNamed(in.str("asset"))
				if err != nil {
					return nil, err
				}
				counted, _ := in.boolean("counted")
				hidden := 1
				if counted {
					hidden = 0
				}
				_, _ = a.st.exec(`UPDATE assets SET hidden=? WHERE id=?`, hidden, as.ID)
				return map[string]any{"asset": as.Name, "counted": counted}, nil
			}},
		{Name: "accept_risk", Write: true, Description: "Accept the risk of one open finding for a number of days (at most the policy's limit, 90 by default), with a reason. The finding stops costing credit until then.",
			Params: []Param{ip("finding_id", "the finding's id", true), ip("days", "how long", true), sp("reason", "why it is acceptable", true)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				id, days := int64(in.int("finding_id")), in.int("days")
				if days < 1 {
					return nil, bad("days must be at least 1")
				}
				if err := a.st.acceptRisk(id, in.str("reason"), now()+int64(days)*86400); err != nil {
					return nil, bad("%s", err.Error())
				}
				return map[string]any{"finding_id": id, "accepted_until": ts(now() + int64(days)*86400)}, nil
			}},
		{Name: "decide_review", Write: true, Description: "Decide on a review item. accept: it is expected and joins the host's baseline. ignore: not approved, but not worth acting on; it leaves the list and stays on the asset page under Ignored with the note. flag: keep it at the top of the list, marked, with the note. unflag: take the mark off. Every decision is recorded with its note.",
			Params: []Param{ip("id", "the review item's id", true), sp("decision", "accept, ignore, flag or unflag", true), sp("note", "why, kept with the decision", false)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				id := int64(in.int("id"))
				if err := a.st.decideReview(id, in.str("decision"), in.str("note")); err != nil {
					return nil, bad("%s", err.Error())
				}
				return map[string]any{"id": id, "decision": in.str("decision")}, nil
			}},
		{Name: "accept_review", Write: true, Description: "Accept a review item into the host's baseline so it stops being listed (decide_review with accept).",
			Params: []Param{ip("id", "the review item's id", true)},
			Run: func(_ context.Context, a *App, in Args) (any, error) {
				id := int64(in.int("id"))
				var x int
				if a.st.db.QueryRow(`SELECT 1 FROM review WHERE id=?`, id).Scan(&x) != nil {
					return nil, bad("no review item %d", id)
				}
				return map[string]any{"accepted": id}, a.st.acceptReview(id)
			}},
		{Name: "take_muster", Write: true, Description: "Record today's muster now instead of waiting for the scheduled time. Returns the posture recorded.",
			Run: func(_ context.Context, a *App, _ Args) (any, error) {
				p := a.st.takeMuster(clock())
				return map[string]any{"posture": round1(p.Value), "at": ts(p.At)}, nil
			}},
	}
	sort.SliceStable(tools, func(i, j int) bool { return !tools[i].Write && tools[j].Write })
}

func (a *App) consoleViewer(in Args) (*consoleSession, *viewer, error) {
	s := a.console.get(in.str("session"))
	if s == nil {
		return nil, nil, bad("that session has ended")
	}
	v := s.pollViewer(in.str("viewer"))
	if v == nil {
		return nil, nil, bad("that window is no longer attached; open the console again")
	}
	return s, v, nil
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }

// schema is the JSON Schema of a tool's input, for MCP and GET /api/v1.
func (t Tool) schema() map[string]any {
	props := map[string]any{}
	req := []string{}
	for _, p := range t.Params {
		props[p.Name] = map[string]any{"type": p.Type, "description": p.Description}
		if p.Required {
			req = append(req, p.Name)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": req, "additionalProperties": false}
}
