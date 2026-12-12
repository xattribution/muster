package main

// Proxmox VE and TrueNAS over their APIs. Both are read-only here: a Proxmox token
// with the PVEAuditor role, a TrueNAS API key. Certificates are pinned on first
// contact unless the system already trusts them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// ---- Proxmox ----

type pveGuest struct {
	VMID     int     `json:"vmid"`
	Name     string  `json:"name"`
	Node     string  `json:"node"`
	Type     string  `json:"type"` // qemu or lxc
	Status   string  `json:"status"`
	Template int     `json:"template"`
	CPU      float64 `json:"cpu"` // share of its cores, 0-1
	MaxCPU   float64 `json:"maxcpu"`
	Mem      int64   `json:"mem"`
	MaxMem   int64   `json:"maxmem"`
	Uptime   int64   `json:"uptime"`
}

type GuestFacts struct {
	VMID       int     `json:"vmid"`
	Node       string  `json:"node"`
	Type       string  `json:"type"`
	LastBackup int64   `json:"last_backup"`
	Backups    int     `json:"backups"`
	Size       int64   `json:"size"`
	CPUPct     float64 `json:"cpu_pct"`
	Cores      float64 `json:"cores"`
	MemPct     float64 `json:"mem_pct"`
	MaxMem     int64   `json:"max_mem"`
	Uptime     int64   `json:"uptime"`
}

// NodeFacts is a Proxmox node's load as the API reports it.
type NodeFacts struct {
	CPUPct float64 `json:"cpu_pct"`
	MemPct float64 `json:"mem_pct"`
	MaxMem int64   `json:"max_mem"`
	Uptime int64   `json:"uptime"`
	Guests int     `json:"guests"`
}

func pveGet(ctx context.Context, hc *http.Client, c *Conn, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+"/api2/json"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "PVEAPIToken="+c.TokenID+"="+c.Secret)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s: %s %s", path, resp.Status, strings.TrimSpace(string(b)))
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return err
	}
	return json.Unmarshal(env.Data, out)
}

func collectProxmox(ctx context.Context, a *App, c *Conn) error {
	hc := pinnedClient(c)
	var nodes []struct {
		Node   string  `json:"node"`
		Status string  `json:"status"`
		CPU    float64 `json:"cpu"`
		Mem    int64   `json:"mem"`
		MaxMem int64   `json:"maxmem"`
		Uptime int64   `json:"uptime"`
	}
	if err := pveGet(ctx, hc, c, "/nodes", &nodes); err != nil {
		return err
	}
	var guests []pveGuest
	if err := pveGet(ctx, hc, c, "/cluster/resources?type=vm", &guests); err != nil {
		return err
	}
	// Backups that exist on any backup storage, newest per guest. Shared storage
	// shows up on every node, so volumes are counted once.
	type bk struct {
		ctime, size int64
		n           int
	}
	backups := map[int]*bk{}
	seenVol := map[string]bool{}
	for _, n := range nodes {
		if n.Status != "online" {
			continue
		}
		var stores []struct {
			Storage string `json:"storage"`
		}
		if err := pveGet(ctx, hc, c, "/nodes/"+url.PathEscape(n.Node)+"/storage?content=backup&enabled=1", &stores); err != nil {
			return err
		}
		for _, s := range stores {
			var items []struct {
				VolID string `json:"volid"`
				VMID  int    `json:"vmid"`
				CTime int64  `json:"ctime"`
				Size  int64  `json:"size"`
			}
			if err := pveGet(ctx, hc, c, "/nodes/"+url.PathEscape(n.Node)+"/storage/"+url.PathEscape(s.Storage)+"/content?content=backup", &items); err != nil {
				continue // a storage that is offline shouldn't stop the rest
			}
			for _, it := range items {
				if seenVol[it.VolID] {
					continue
				}
				seenVol[it.VolID] = true
				b := backups[it.VMID]
				if b == nil {
					b = &bk{}
					backups[it.VMID] = b
				}
				b.n++
				b.size += it.Size
				if it.CTime > b.ctime {
					b.ctime = it.CTime
				}
			}
		}
	}
	// shared storage on another system: VM disks there go down with it, backups
	// there stop
	var storage []struct {
		Storage string `json:"storage"`
		Type    string `json:"type"`
		Server  string `json:"server"`
		Content string `json:"content"`
		Nodes   string `json:"nodes"`
		Disable int    `json:"disable"`
	}
	_ = pveGet(ctx, hc, c, "/storage", &storage) // needs Datastore.Audit; without it there are just no storage links
	nodeEdges := map[string][]Edge{}
	for _, st := range storage {
		on, ok := a.st.assetAt(st.Server)
		if st.Server == "" || st.Disable == 1 || !ok {
			continue
		}
		why := "backs up to"
		if strings.Contains(st.Content, "images") || strings.Contains(st.Content, "rootdir") {
			why = "stores data on"
		} else if !strings.Contains(st.Content, "backup") {
			continue
		}
		for _, n := range nodes {
			if st.Nodes == "" || strings.Contains(","+st.Nodes+",", ","+n.Node+",") {
				nodeEdges[n.Node] = append(nodeEdges[n.Node], Edge{On: on, Why: why, Detail: st.Type + " storage " + st.Storage})
			}
		}
	}
	p := a.st.policy()
	target := int64(p.BackupDays) * 86400
	for _, n := range nodes {
		a.st.setEdges(n.Node, "proxmox", nodeEdges[n.Node])
		node, err := a.st.ensureAsset(n.Node, "proxmox", "Proxmox VE node", firstNonEmpty(c.Tier, TierCore), "")
		if err != nil {
			return err
		}
		if n.Status == "online" {
			a.st.markSeen(node.ID)
		}
		nf := NodeFacts{CPUPct: 100 * n.CPU, MaxMem: n.MaxMem, Uptime: n.Uptime}
		if n.MaxMem > 0 {
			nf.MemPct = 100 * float64(n.Mem) / float64(n.MaxMem)
		}
		for _, g := range guests {
			if g.Node == n.Node && g.Status == "running" && g.Template == 0 {
				nf.Guests++
			}
		}
		a.st.saveFacts(node.ID, "pvenode", nf)
	}
	sort.Slice(guests, func(i, j int) bool { return guests[i].VMID < guests[j].VMID })
	for _, g := range guests {
		if g.Template == 1 || g.Status != "running" || g.Name == "" {
			continue
		}
		kind, word := "vm", "VM"
		if g.Type == "lxc" {
			kind, word = "ct", "Container"
		}
		asset, err := a.st.ensureAsset(g.Name, kind, fmt.Sprintf("%s %d on %s", word, g.VMID, g.Node), "", g.Node)
		if err != nil {
			return err
		}
		f := GuestFacts{VMID: g.VMID, Node: g.Node, Type: g.Type, CPUPct: 100 * g.CPU, Cores: g.MaxCPU, MaxMem: g.MaxMem, Uptime: g.Uptime}
		if g.MaxMem > 0 {
			f.MemPct = 100 * float64(g.Mem) / float64(g.MaxMem)
		}
		var specs []Spec
		if b := backups[g.VMID]; b != nil {
			f.LastBackup, f.Backups, f.Size = b.ctime, b.n, b.size
			if now()-b.ctime > target {
				specs = append(specs, Spec{Key: "backup", Category: "backup", Severity: "hygiene", Title: "Backup past target",
					Detail: "last good backup " + time.Unix(b.ctime, 0).Format("Mon 02 Jan"), Released: b.ctime + target})
			}
		} else {
			specs = append(specs, Spec{Key: "backup", Category: "backup", Severity: "hygiene", Title: "No backup found"})
		}
		if err := a.st.Reconcile(asset, "proxmox", specs); err != nil {
			return err
		}
		a.st.saveFacts(asset.ID, "proxmox", f)
	}
	return nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// ---- TrueNAS (JSON-RPC 2.0 over WebSocket, /api/current) ----

type rpc struct {
	ws *websocket.Conn
	id atomic.Int64
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

func (r *rpc) call(ctx context.Context, method string, params []any, out any) error {
	if params == nil {
		params = []any{}
	}
	id := r.id.Add(1)
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err := r.ws.Write(ctx, websocket.MessageText, b); err != nil {
		return err
	}
	for {
		_, msg, err := r.ws.Read(ctx)
		if err != nil {
			return err
		}
		var resp struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
		}
		if json.Unmarshal(msg, &resp) != nil || resp.ID != id {
			continue // notifications and other replies
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(resp.Result, out)
	}
}

type NASFacts struct {
	Version   string `json:"version"`
	Hostname  string `json:"hostname"`
	NewVer    string `json:"new_version"`
	Apps      int    `json:"apps"`
	LastRepl  int64  `json:"last_replication"`
	ReplTasks int    `json:"replication_tasks"`
	Pools     []Pool `json:"pools"`
}

type Pool struct {
	Name    string `json:"name"`
	Healthy bool   `json:"healthy"`
	Status  string `json:"status"`
	Size    int64  `json:"size"`
	Used    int64  `json:"used"`
}

func (p Pool) Pct() float64 {
	if p.Size == 0 {
		return 0
	}
	return 100 * float64(p.Used) / float64(p.Size)
}

type AppFacts struct {
	Version string `json:"version"`
	// the catalog version (what app.rollback takes) and the newest one, when TrueNAS says
	AppVersion string `json:"app_version,omitempty"`
	Latest     string `json:"latest,omitempty"`
	State      string `json:"state"`
	Upgrade    bool   `json:"upgrade_available"`
	Host       string `json:"host"`
	CatalogV   string `json:"catalog_version"`
}

func collectTrueNAS(ctx context.Context, a *App, c *Conn) error {
	u, err := url.Parse(strings.TrimRight(c.URL, "/"))
	if err != nil {
		return err
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	default:
		return errors.New("use an https:// address; Muster won't send the API key over plain http")
	}
	u.Path = "/api/current"
	ws, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: pinnedClient(c)})
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(32 << 20)
	r := &rpc{ws: ws}
	var ok bool
	if err := r.call(ctx, "auth.login_with_api_key", []any{c.Secret}, &ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("TrueNAS refused the API key")
	}
	var info struct {
		Version  string `json:"version"`
		Hostname string `json:"hostname"`
	}
	if err := r.call(ctx, "system.info", nil, &info); err != nil {
		return err
	}
	facts := NASFacts{Version: info.Version, Hostname: info.Hostname}
	facts.NewVer = trueNASNewVersion(ctx, r)

	p := a.st.policy()
	nas, err := a.st.ensureAsset(c.Name, "truenas", "TrueNAS "+info.Version, firstNonEmpty(c.Tier, TierCore), "")
	if err != nil {
		return err
	}
	a.st.markSeen(nas.ID)
	var specs []Spec
	if facts.NewVer != "" {
		specs = append(specs, Spec{Key: "release", Category: "packages", Severity: "medium", Title: "TrueNAS release update", Detail: info.Version + " → " + facts.NewVer})
	}

	var repl []struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
		State   struct {
			State    string `json:"state"`
			Datetime struct {
				Date int64 `json:"$date"`
			} `json:"datetime"`
		} `json:"state"`
	}
	if err := r.call(ctx, "replication.query", nil, &repl); err == nil {
		for _, t := range repl {
			if !t.Enabled {
				continue
			}
			facts.ReplTasks++
			if t.State.State == "FINISHED" && t.State.Datetime.Date/1000 > facts.LastRepl {
				facts.LastRepl = t.State.Datetime.Date / 1000
			}
		}
		target := int64(p.BackupDays) * 86400
		if facts.ReplTasks > 0 && now()-facts.LastRepl > target {
			var rel int64
			detail := "no successful run recorded"
			if facts.LastRepl > 0 {
				rel = facts.LastRepl + target
				detail = "last good run " + time.Unix(facts.LastRepl, 0).Format("Mon 02 Jan")
			}
			specs = append(specs, Spec{Key: "replication", Category: "backup", Severity: "hygiene", Title: "Replication past target", Detail: detail, Released: rel})
		}
	}

	var pools []struct {
		Name      string `json:"name"`
		Status    string `json:"status"`
		Healthy   bool   `json:"healthy"`
		Size      int64  `json:"size"`
		Allocated int64  `json:"allocated"`
	}
	if err := r.call(ctx, "pool.query", nil, &pools); err == nil {
		for _, pl := range pools {
			facts.Pools = append(facts.Pools, Pool{Name: pl.Name, Healthy: pl.Healthy, Status: pl.Status, Size: pl.Size, Used: pl.Allocated})
			if !pl.Healthy {
				specs = append(specs, Spec{Key: "pool:" + pl.Name, Category: "backup", Severity: "high", Title: "Pool " + pl.Name + " is " + strings.ToLower(pl.Status)})
			}
			if p := (Pool{Size: pl.Size, Used: pl.Allocated}); p.Pct() >= 90 {
				specs = append(specs, Spec{Key: "poolfull:" + pl.Name, Category: "backup", Severity: "hygiene", Title: fmt.Sprintf("Pool %s at %.0f%%", pl.Name, p.Pct())})
			}
		}
	}

	var apps []struct {
		Name             string `json:"name"`
		State            string `json:"state"`
		UpgradeAvailable bool   `json:"upgrade_available"`
		HumanVersion     string `json:"human_version"`
		Version          string `json:"version"`
		LatestVersion    string `json:"latest_version"`
		LatestAppVersion string `json:"latest_app_version"`
	}
	if err := r.call(ctx, "app.query", nil, &apps); err != nil {
		return err
	}
	facts.Apps = len(apps)
	for _, ap := range apps {
		asset, err := a.st.ensureAsset(ap.Name, "app", "TrueNAS app", "", c.Name)
		if err != nil {
			return err
		}
		if strings.EqualFold(ap.State, "RUNNING") {
			a.st.markSeen(asset.ID)
		}
		var aspecs []Spec
		if ap.UpgradeAvailable {
			aspecs = append(aspecs, Spec{Key: "app:update", Category: "app", Severity: "medium", Title: "App update available", Detail: "running " + firstNonEmpty(ap.HumanVersion, ap.Version)})
		}
		if err := a.st.Reconcile(asset, "truenas", aspecs); err != nil {
			return err
		}
		a.st.saveFacts(asset.ID, "truenas", AppFacts{Version: firstNonEmpty(ap.HumanVersion, ap.Version), AppVersion: ap.Version, Latest: firstNonEmpty(ap.LatestAppVersion, ap.LatestVersion), State: ap.State, Upgrade: ap.UpgradeAvailable, Host: c.Name})
	}
	if err := a.st.Reconcile(nas, "truenas", specs); err != nil {
		return err
	}
	a.st.saveFacts(nas.ID, "truenas", facts)
	return nil
}

// trueNASNewVersion asks for an available release. Newer TrueNAS has update.status,
// older has update.check_available; either answer is accepted, and a failure just
// means no release is reported.
func trueNASNewVersion(ctx context.Context, r *rpc) string {
	var st struct {
		Status struct {
			NewVersion *struct {
				Version string `json:"version"`
			} `json:"new_version"`
		} `json:"status"`
	}
	if err := r.call(ctx, "update.status", nil, &st); err == nil {
		if st.Status.NewVersion != nil {
			return st.Status.NewVersion.Version
		}
		return ""
	}
	var av struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := r.call(ctx, "update.check_available", nil, &av); err == nil && av.Status == "AVAILABLE" {
		return av.Version
	}
	return ""
}
