package main

// Updates: everything waiting to be updated, in the order that keeps things
// working (apps first, then guests, then hosts, then what everything runs on),
// run one at a time with a safety net first and a health check after, and
// every one of them written to the actions table with a way back where the
// platform has one (DESIGN.md sections 8 and 9).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

const actionsSchema = `CREATE TABLE IF NOT EXISTS actions (
  id INTEGER PRIMARY KEY, run INTEGER NOT NULL DEFAULT 0, started INTEGER NOT NULL DEFAULT 0, finished INTEGER NOT NULL DEFAULT 0,
  source TEXT NOT NULL DEFAULT '', asset TEXT NOT NULL, kind TEXT NOT NULL, target TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '', old TEXT NOT NULL DEFAULT '', new TEXT NOT NULL DEFAULT '',
  undo TEXT NOT NULL DEFAULT '', log TEXT NOT NULL DEFAULT '', of INTEGER NOT NULL DEFAULT 0);`

// UpdateItem is one thing waiting to be updated.
type UpdateItem struct {
	Order     int       `json:"order"`
	Asset     string    `json:"asset"`
	Kind      string    `json:"kind"`             // packages, container, stack, app
	Target    string    `json:"target,omitempty"` // the container, the stack's project or the app
	Host      string    `json:"host,omitempty"`   // where a container or app runs
	Current   string    `json:"current,omitempty"`
	Available string    `json:"available,omitempty"`
	Count     int       `json:"count,omitempty"`    // packages, or containers with a newer image in a stack
	Security  int       `json:"security,omitempty"` // security packages
	Packages  []PkgFact `json:"packages,omitempty"`
	Items     []string  `json:"items,omitempty"` // a stack's containers with newer images, "name current → new"
	Undo      string    `json:"undo"`            // snapshot, previous image, previous version, or "" when there's no way back
	Can       bool      `json:"can"`
	Why       string    `json:"why,omitempty"`           // why it can't be updated from Muster
	Note      string    `json:"note,omitempty"`          // what to know before it runs
	SetupAt   string    `json:"setup_address,omitempty"` // a host to set up again first: its address`
	level     int
	deps      int
	tier      int
}

// key names an item across calls, for "update just this one".
func (u UpdateItem) key() string { return u.Asset + "\x00" + u.Kind + "\x00" + u.Target }

// Action is one update or rollback Muster ran, as the history shows it.
type Action struct {
	ID       int64  `json:"id"`
	Run      int64  `json:"run"`
	Started  string `json:"started,omitempty"`
	Finished string `json:"finished,omitempty"`
	Source   string `json:"source"`
	Asset    string `json:"asset"`
	Kind     string `json:"kind"`
	Target   string `json:"target,omitempty"`
	State    string `json:"state"` // queued, running, ok, failed, skipped, rolled_back, interrupted
	Detail   string `json:"detail,omitempty"`
	Old      string `json:"old,omitempty"`
	New      string `json:"new,omitempty"`
	CanUndo  bool   `json:"can_undo"`
	Log      string `json:"log,omitempty"`
	Of       int64  `json:"of,omitempty"` // for a rollback, the action it undid
}

// undoInfo is how an action is undone; kept with the action, never shown.
type undoInfo struct {
	How    string            `json:"how"` // snapshot, images, stack, app
	Node   string            `json:"node,omitempty"`
	Type   string            `json:"type,omitempty"`
	VMID   int               `json:"vmid,omitempty"`
	Snap   string            `json:"snap,omitempty"`
	Images map[string]string `json:"images,omitempty"` // container -> earlier image id
	Refs   map[string]string `json:"refs,omitempty"`   // container -> image reference
	Stack  int               `json:"stack,omitempty"`
	EP     int               `json:"endpoint,omitempty"`
	Conn   string            `json:"conn,omitempty"`
	App    string            `json:"app,omitempty"`
	Ver    string            `json:"version,omitempty"`
}

type sourceKey struct{}

func withSource(ctx context.Context, s string) context.Context {
	return context.WithValue(ctx, sourceKey{}, s)
}

func sourceOf(ctx context.Context) string {
	if s, ok := ctx.Value(sourceKey{}).(string); ok && s != "" {
		return s
	}
	return "Muster"
}

// updateMgr runs one update at a time.
type updateMgr struct {
	mu      sync.Mutex
	run     int64
	steps   []int64 // the run's actions in order
	current int64
}

var updates = &updateMgr{}

// interruptActions marks actions a restart cut off.
func (s *Store) interruptActions() {
	_, _ = s.exec(`UPDATE actions SET state='interrupted', finished=?, detail=CASE WHEN detail='' THEN 'Muster restarted while this ran; check the asset' ELSE detail END WHERE state IN ('running','queued')`, now())
}

// ---- what is waiting ----

var tierRank = map[string]int{TierInternal: 0, TierCore: 1, TierInternet: 2}

// updatesWaiting lists everything with an update, in the order Muster runs them.
func (a *App) updatesWaiting() []UpdateItem {
	conns := a.st.conns()
	sshConn := map[string]Conn{}
	hasPVE, hasNAS := false, map[string]Conn{}
	for _, c := range conns {
		switch c.Kind {
		case "ssh":
			sshConn[strings.ToLower(c.Name)] = c
		case "proxmox":
			hasPVE = true
		case "truenas":
			hasNAS[strings.ToLower(c.Name)] = c
		}
	}
	// how many things depend on each asset (runs on it, stores data on it, ...)
	deps := map[string]int{}
	for _, e := range a.st.edges() {
		deps[strings.ToLower(e.On)]++
	}
	all := a.st.assets()
	byName := map[string]Asset{}
	for _, as := range all {
		byName[strings.ToLower(as.Name)] = as
		if as.Parent != "" {
			deps[strings.ToLower(as.Parent)]++
		}
	}
	self := musterHost(a.st, all)
	// Compose projects that are Portainer stacks: their containers update with the stack
	managedProj := map[string]bool{}
	for _, as := range all {
		var sf StackFacts
		if as.Kind == "stack" {
			if _, ok := a.st.facts(as.ID, "portainer", &sf); ok && sf.Managed {
				managedProj[strings.ToLower(sf.Host+"\x00"+firstNonEmpty(sf.Project, as.Name))] = true
			}
		}
	}
	var out []UpdateItem
	for _, as := range all {
		if as.Hidden {
			continue
		}
		base := UpdateItem{Asset: as.Name, deps: deps[strings.ToLower(as.Name)], tier: tierRank[as.Tier]}
		var hf HostFacts
		_, isHost := a.st.facts(as.ID, "ssh", &hf)
		images := imageFacts{}
		a.st.facts(as.ID, "images", &images)

		// packages on a host Muster reaches over SSH
		if isHost && len(hf.Packages) > 0 {
			it := base
			it.Kind, it.Count, it.Packages = "packages", len(hf.Packages), hf.Packages
			for _, p := range hf.Packages {
				if p.Security {
					it.Security++
				}
			}
			it.Current = hf.OS
			var gf GuestFacts
			_, isGuest := a.st.facts(as.ID, "proxmox", &gf)
			isGuest = isGuest && gf.VMID > 0
			switch {
			case as.Kind == "windows":
				it.Why = "Windows updates aren't run from Muster yet"
			case !hf.Actions:
				it.Why = "Set this host up again (Add a host or the join command) so Muster may update it"
				it.SetupAt = sshConn[strings.ToLower(as.Name)].Host
			default:
				it.Can = true
			}
			if isGuest && hasPVE {
				it.Undo = "snapshot"
			}
			switch {
			case strings.EqualFold(as.Name, self):
				it.level, it.Note = 5, "Muster runs here, so it goes last; Muster may restart while it runs"
			case as.Kind == "proxmox" || as.Kind == "truenas" || it.deps > 0 && !isGuest:
				it.level = 4
			case isGuest:
				it.level = 2
			default:
				it.level = 3
			}
			if as.Kind == "proxmox" {
				it.Note = strings.TrimSpace(it.Note + " Guests keep running; a new kernel waits for a reboot")
			}
			out = append(out, it)
		}

		// containers with a newer image
		var sf StackFacts
		_, isStack := a.st.facts(as.ID, "portainer", &sf)
		isStack = isStack && as.Kind == "stack"
		var stack *UpdateItem
		for _, c := range a.st.containersOf(as) {
			st, ok := images[c.Name]
			if !ok || st.Status != "available" {
				continue
			}
			if !isStack && c.Compose != "" && managedProj[strings.ToLower(as.Name+"\x00"+c.Compose)] {
				continue // listed with its Portainer stack
			}
			cur := versionText(c.Version, c.ImageID)
			nw := versionText(st.Latest, st.Digest)
			if isStack && sf.Managed {
				if stack == nil {
					it := base
					it.Kind, it.Target, it.Host, it.Undo, it.Can, it.level = "stack", firstNonEmpty(sf.Project, as.Name), sf.Host, "previous images", true, 1
					stack = &it
				}
				stack.Count++
				stack.Items = append(stack.Items, strings.TrimSpace(c.Name+" "+arrow(cur, nw)))
				continue
			}
			it := base
			it.Kind, it.Target, it.Current, it.Available, it.level = "container", c.Name, cur, nw, 1
			it.Host = as.Name
			if isStack {
				it.Host = sf.Host
			}
			_, viaSSH := sshConn[strings.ToLower(it.Host)]
			var hhf HostFacts
			if viaSSH {
				if h, ok := byName[strings.ToLower(it.Host)]; ok {
					a.st.facts(h.ID, "ssh", &hhf)
				}
			}
			switch {
			case strings.HasPrefix(c.Image, "ghcr.io/xattribution/muster"):
				it.Why = "This is Muster: update it with install.sh update"
			case !viaSSH:
				it.Why = "Muster has no SSH connection to " + firstNonEmpty(it.Host, "this host") + ", and this isn't a Portainer stack"
			case !hhf.Actions:
				it.Why = "Set " + it.Host + " up again so Muster may update its containers"
				it.SetupAt = sshConn[strings.ToLower(it.Host)].Host
			case c.Compose == "" && !isStack:
				it.Why = "Not started by Docker Compose, so Muster can't recreate it"
			default:
				it.Can, it.Undo = true, "previous image"
			}
			out = append(out, it)
		}
		if stack != nil {
			out = append(out, *stack)
		}

		// TrueNAS apps
		var af AppFacts
		if as.Kind == "app" {
			if _, ok := a.st.facts(as.ID, "truenas", &af); ok && af.Upgrade {
				it := base
				it.Kind, it.Target, it.Host, it.Current, it.Available, it.level = "app", as.Name, af.Host, af.Version, af.Latest, 1
				if _, ok := hasNAS[strings.ToLower(af.Host)]; ok {
					it.Can, it.Undo = true, "previous version"
				} else {
					it.Why = "No TrueNAS connection for " + af.Host
				}
				out = append(out, it)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.level != y.level {
			return x.level < y.level
		}
		if x.deps != y.deps {
			return x.deps < y.deps
		}
		if x.tier != y.tier {
			return x.tier < y.tier
		}
		if x.Asset != y.Asset {
			return x.Asset < y.Asset
		}
		return x.Target < y.Target
	})
	for i := range out {
		out[i].Order = i + 1
	}
	return out
}

func versionText(version, id string) string {
	d := strings.TrimPrefix(id, "sha256:")
	if len(d) > 12 {
		d = d[:12]
	}
	switch {
	case version != "" && d != "":
		return version + " (" + d + ")"
	case version != "":
		return version
	}
	return d
}

func arrow(from, to string) string {
	switch {
	case from != "" && to != "":
		return from + " → " + to
	case to != "":
		return "→ " + to
	}
	return from
}

// musterHost is the asset Muster runs on: the one whose name or address is this
// machine's (the container shares the host's network and name).
func musterHost(st *Store, all []Asset) string {
	h, _ := os.Hostname()
	if h == "" {
		return ""
	}
	if n, ok := st.assetAt(h); ok {
		return n
	}
	for _, as := range all {
		if strings.EqualFold(as.Name, h) {
			return as.Name
		}
	}
	return ""
}

// ---- running ----

// startUpdates queues the chosen items and runs them in the background, one at a
// time, stopping at the first that fails.
func (a *App) startUpdates(source string, pick func(UpdateItem) bool) (int64, []UpdateItem, error) {
	updates.mu.Lock()
	defer updates.mu.Unlock()
	if updates.current != 0 {
		return 0, nil, bad("an update is already running; wait for it to finish")
	}
	var chosen []UpdateItem
	for _, it := range a.updatesWaiting() {
		if it.Can && pick(it) {
			chosen = append(chosen, it)
		}
	}
	if len(chosen) == 0 {
		return 0, nil, bad("nothing to update there that Muster can run")
	}
	t := now()
	run := t
	var ids []int64
	for _, it := range chosen {
		res, err := a.st.exec(`INSERT INTO actions(run, source, asset, kind, target, state, old, new) VALUES(?,?,?,?,?,?,?,?)`,
			run, source, it.Asset, it.Kind, it.Target, "queued", it.Current, it.Available)
		if err != nil {
			return 0, nil, err
		}
		id, _ := res.LastInsertId()
		ids = append(ids, id)
	}
	updates.run, updates.steps, updates.current = run, ids, ids[0]
	go a.runUpdates(chosen, ids)
	return run, chosen, nil
}

func (a *App) runUpdates(items []UpdateItem, ids []int64) {
	defer func() {
		updates.mu.Lock()
		updates.current = 0
		updates.mu.Unlock()
	}()
	failed := false
	for i, it := range items {
		id := ids[i]
		if failed {
			a.finishAction(id, "skipped", "skipped: an earlier step failed", nil, "")
			continue
		}
		updates.mu.Lock()
		updates.current = id
		updates.mu.Unlock()
		_, _ = a.st.exec(`UPDATE actions SET state='running', started=? WHERE id=?`, now(), id)
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		detail, undo, logText, err := a.runItem(ctx, it)
		cancel()
		if err != nil {
			failed = true
			msg := err.Error()
			if undo != nil {
				msg += ". The way back is ready: Roll back"
			}
			a.finishAction(id, "failed", msg, undo, logText)
			log.Printf("update %s %s %s failed: %v", it.Asset, it.Kind, it.Target, err)
			continue
		}
		a.finishAction(id, "ok", detail, undo, logText)
	}
}

func (a *App) finishAction(id int64, state, detail string, undo *undoInfo, logText string) {
	u := ""
	if undo != nil {
		b, _ := json.Marshal(undo)
		u = string(b)
	}
	_, _ = a.st.exec(`UPDATE actions SET state=?, finished=?, detail=?, undo=CASE WHEN ?='' THEN undo ELSE ? END, log=? WHERE id=?`,
		state, now(), trunc(detail, 500), u, u, trunc(logText, 4000), id)
}

// runItem updates one thing and checks it after. It returns what happened, how to
// undo it (nil when there is no way back) and the tail of the output.
func (a *App) runItem(ctx context.Context, it UpdateItem) (string, *undoInfo, string, error) {
	switch it.Kind {
	case "packages":
		return a.updatePackages(ctx, it)
	case "container":
		return a.updateContainer(ctx, it)
	case "stack":
		return a.updateStack(ctx, it)
	case "app":
		return a.updateApp(ctx, it)
	}
	return "", nil, "", fmt.Errorf("unknown kind %s", it.Kind)
}

func (a *App) sshConnFor(asset string) (Conn, error) {
	for _, c := range a.st.conns() {
		if c.Kind == "ssh" && strings.EqualFold(c.Name, asset) {
			return c, nil
		}
	}
	return Conn{}, errors.New("no SSH connection for " + asset)
}

// hostAction asks a host's muster-report for one of its fixed actions and reads
// its MUSTER_ lines.
func (a *App) hostAction(ctx context.Context, c Conn, request string) (map[string]string, string, error) {
	signer, err := sshSigner(a.cfg.StateDir)
	if err != nil {
		return nil, "", err
	}
	user := firstNonEmpty(c.User, "muster")
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	client, err := sshDial(dctx, &c, user, ssh.PublicKeys(signer), false)
	cancel()
	if err != nil {
		return nil, "", err
	}
	defer client.Close()
	out, err := sshRun(ctx, client, request, nil)
	if strings.HasPrefix(strings.TrimSpace(out), `{"v":`) {
		return nil, "", errors.New(c.Name + "'s setup is from before updates: set it up again (Add a host or the join command) so Muster may update it")
	}
	res := map[string]string{}
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok && strings.HasPrefix(k, "MUSTER_") {
			res[strings.TrimPrefix(k, "MUSTER_")] = strings.TrimSpace(v)
			continue
		}
		lines = append(lines, l)
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if f := res["FAIL"]; f != "" {
		return res, text, errors.New(f)
	}
	if err != nil {
		return res, text, fmt.Errorf("%s: %v", c.Name, err)
	}
	return res, text, nil
}

func (a *App) updatePackages(ctx context.Context, it UpdateItem) (string, *undoInfo, string, error) {
	c, err := a.sshConnFor(it.Asset)
	if err != nil {
		return "", nil, "", err
	}
	as, _ := a.st.assetByName(it.Asset)
	var before HostFacts
	a.st.facts(as.ID, "ssh", &before)
	var undo *undoInfo
	// safety net: a snapshot of a Proxmox guest
	if it.Undo == "snapshot" {
		if undo, err = a.snapshotGuest(ctx, as); err != nil {
			return "", nil, "", fmt.Errorf("couldn't take a snapshot first, so nothing was changed: %v", err)
		}
	}
	res, text, err := a.hostAction(ctx, c, "update packages")
	if err != nil {
		return "", undo, text, err
	}
	// health: the host answers and reports, and nothing that ran has failed since
	if err := a.runConn(ctx, c); err != nil {
		return "", undo, text, fmt.Errorf("updated, but %s didn't report after: %v", it.Asset, err)
	}
	var after HostFacts
	a.st.facts(as.ID, "ssh", &after)
	if bad := newlyFailed(before.ServicesFailed, after.ServicesFailed); len(bad) > 0 {
		return "", undo, text, fmt.Errorf("updated, but these services failed after: %s", strings.Join(bad, ", "))
	}
	if undo != nil {
		a.pruneSnapshots(ctx, as, undo.Snap)
	}
	msg := fmt.Sprintf("%d packages updated", it.Count)
	if left := len(after.Packages); left > 0 {
		msg += fmt.Sprintf(", %d held back", left)
	}
	if res["REBOOT"] == "yes" {
		msg += "; a reboot is waiting"
	}
	return msg, undo, text, nil
}

func newlyFailed(before, after []string) []string {
	was := map[string]bool{}
	for _, s := range before {
		was[s] = true
	}
	var out []string
	for _, s := range after {
		if !was[s] {
			out = append(out, s)
		}
	}
	return out
}

func (a *App) updateContainer(ctx context.Context, it UpdateItem) (string, *undoInfo, string, error) {
	c, err := a.sshConnFor(it.Host)
	if err != nil {
		return "", nil, "", err
	}
	res, text, err := a.hostAction(ctx, c, "update container "+it.Target)
	var undo *undoInfo
	if res["OLD"] != "" && res["NEW"] != "" && res["OLD"] != res["NEW"] {
		undo = &undoInfo{How: "images", Conn: c.Name, Images: map[string]string{it.Target: res["OLD"]}, Refs: map[string]string{it.Target: res["IMAGE"]}}
	}
	if err != nil {
		return "", undo, text, err
	}
	_ = a.runConn(ctx, c)
	a.checkImages(ctx, true, it.Asset, it.Target)
	if res["STATE"] == "current" {
		return "already current", nil, text, nil
	}
	return "updated and running", undo, text, nil
}

// ---- Proxmox snapshots ----

func pveDo(ctx context.Context, c *Conn, method, path string, form url.Values, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.URL, "/")+"/api2/json"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "PVEAPIToken="+c.TokenID+"="+c.Secret)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := pinnedClient(c).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return errors.New("Muster's Proxmox token isn't allowed to: give it the VM.Snapshot privilege")
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil || out == nil {
		return err
	}
	return json.Unmarshal(env.Data, out)
}

// pveWait waits for a Proxmox task to finish.
func pveWait(ctx context.Context, c *Conn, node, upid string) error {
	for {
		var st struct {
			Status     string `json:"status"`
			ExitStatus string `json:"exitstatus"`
		}
		if err := pveDo(ctx, c, http.MethodGet, "/nodes/"+node+"/tasks/"+url.PathEscape(upid)+"/status", nil, &st); err != nil {
			return err
		}
		if st.Status == "stopped" {
			if st.ExitStatus != "OK" {
				return errors.New("Proxmox: " + st.ExitStatus)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (a *App) snapshotGuest(ctx context.Context, as Asset) (*undoInfo, error) {
	c, gf, err := a.pveGuest(as)
	if err != nil {
		return nil, err
	}
	snap := "muster-" + clock().UTC().Format("20060102-150405")
	path := fmt.Sprintf("/nodes/%s/%s/%d/snapshot", gf.Node, gf.Type, gf.VMID)
	var upid string
	if err := pveDo(ctx, &c, http.MethodPost, path, url.Values{"snapname": {snap}, "description": {"Taken by Muster before updating packages"}}, &upid); err != nil {
		return nil, err
	}
	if err := pveWait(ctx, &c, gf.Node, upid); err != nil {
		return nil, err
	}
	return &undoInfo{How: "snapshot", Node: gf.Node, Type: gf.Type, VMID: gf.VMID, Snap: snap}, nil
}

// pruneSnapshots removes Muster's older snapshots of a guest, keeping the newest.
func (a *App) pruneSnapshots(ctx context.Context, as Asset, keep string) {
	c, gf, err := a.pveGuest(as)
	if err != nil {
		return
	}
	var list []struct {
		Name string `json:"name"`
	}
	base := fmt.Sprintf("/nodes/%s/%s/%d/snapshot", gf.Node, gf.Type, gf.VMID)
	if pveDo(ctx, &c, http.MethodGet, base, nil, &list) != nil {
		return
	}
	for _, s := range list {
		if strings.HasPrefix(s.Name, "muster-") && s.Name != keep {
			var upid string
			if pveDo(ctx, &c, http.MethodDelete, base+"/"+s.Name, nil, &upid) == nil {
				_ = pveWait(ctx, &c, gf.Node, upid)
			}
		}
	}
}

// ---- Portainer stacks ----

func portainerDo(ctx context.Context, c *Conn, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.URL, "/")+"/api"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.Secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := pinnedClient(c).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		return errors.New("Portainer refused: Muster's API key needs a user who can manage stacks")
	}
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("Portainer: %s %s", resp.Status, strings.TrimSpace(string(b)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}

type portainerStack struct {
	ID         int    `json:"Id"`
	Name       string `json:"Name"`
	EndpointID int    `json:"EndpointId"`
	Env        []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"Env"`
}

func (a *App) portainerConn(name string) (Conn, error) {
	for _, c := range a.st.conns() {
		if c.Kind == "portainer" && strings.EqualFold(c.Name, name) {
			return c, nil
		}
	}
	return Conn{}, errors.New("no Portainer connection named " + name)
}

// stackContainers is a stack's containers: name -> image id and reference, and state.
func stackContainers(ctx context.Context, c *Conn, ep int, project string) (map[string][3]string, error) {
	var cs []dockerContainer
	f := url.QueryEscape(fmt.Sprintf(`{"label":["com.docker.compose.project=%s"]}`, project))
	if err := portainerDo(ctx, c, http.MethodGet, fmt.Sprintf("/endpoints/%d/docker/containers/json?all=1&filters=%s", ep, f), nil, &cs); err != nil {
		return nil, err
	}
	out := map[string][3]string{}
	for _, ct := range cs {
		out[strings.TrimPrefix(firstOf(ct.Names), "/")] = [3]string{ct.ImageID, ct.Image, ct.State + " " + ct.Status}
	}
	return out, nil
}

func (a *App) updateStack(ctx context.Context, it UpdateItem) (string, *undoInfo, string, error) {
	as, _ := a.st.assetByName(it.Asset)
	var sf StackFacts
	a.st.facts(as.ID, "portainer", &sf)
	c, err := a.portainerConn(sf.Portainer)
	if err != nil {
		return "", nil, "", err
	}
	project := firstNonEmpty(sf.Project, it.Target)
	var stacks []portainerStack
	if err := portainerDo(ctx, &c, http.MethodGet, "/stacks", nil, &stacks); err != nil {
		return "", nil, "", err
	}
	var st *portainerStack
	for i := range stacks {
		if strings.EqualFold(stacks[i].Name, project) && (sf.EndpointID == 0 || stacks[i].EndpointID == sf.EndpointID) {
			st = &stacks[i]
		}
	}
	if st == nil {
		return "", nil, "", errors.New("Portainer has no stack named " + project)
	}
	before, err := stackContainers(ctx, &c, st.EndpointID, project)
	if err != nil {
		return "", nil, "", err
	}
	undo := &undoInfo{How: "stack", Conn: c.Name, Stack: st.ID, EP: st.EndpointID, Images: map[string]string{}, Refs: map[string]string{}}
	for n, v := range before {
		undo.Images[n], undo.Refs[n] = v[0], v[1]
	}
	if err := redeployStack(ctx, &c, st, true); err != nil {
		return "", undo, "", err
	}
	after, err := waitStack(ctx, &c, st.EndpointID, project, len(before))
	_ = a.runConn(ctx, c)
	a.checkImages(ctx, true, it.Asset, "")
	if err != nil {
		return "", undo, "", err
	}
	changed := 0
	for n, v := range after {
		if before[n][0] != v[0] {
			changed++
		}
	}
	return fmt.Sprintf("%d of %d containers on new images, all running", changed, len(after)), undo, "", nil
}

func redeployStack(ctx context.Context, c *Conn, st *portainerStack, pull bool) error {
	var file struct {
		StackFileContent string `json:"StackFileContent"`
	}
	if err := portainerDo(ctx, c, http.MethodGet, fmt.Sprintf("/stacks/%d/file", st.ID), nil, &file); err != nil {
		return err
	}
	env := []map[string]string{}
	for _, e := range st.Env {
		env = append(env, map[string]string{"name": e.Name, "value": e.Value})
	}
	return portainerDo(ctx, c, http.MethodPut, fmt.Sprintf("/stacks/%d?endpointId=%d", st.ID, st.EndpointID),
		map[string]any{"StackFileContent": file.StackFileContent, "Env": env, "Prune": false, "PullImage": pull}, nil)
}

// waitStack waits up to three minutes for a stack's containers to be running (and
// healthy where they have a health check).
func waitStack(ctx context.Context, c *Conn, ep int, project string, want int) (map[string][3]string, error) {
	var last map[string][3]string
	good := 0
	for range 90 {
		cs, err := stackContainers(ctx, c, ep, project)
		if err == nil {
			last = cs
			up := len(cs) >= want
			for n, v := range cs {
				switch {
				case strings.Contains(v[2], "unhealthy"):
					return cs, fmt.Errorf("%s is unhealthy after the update", n)
				case strings.HasPrefix(v[2], "running") && !strings.Contains(v[2], "health: starting"):
				default:
					up = false
				}
			}
			if up {
				if good++; good >= 5 {
					return cs, nil
				}
			} else {
				good = 0
			}
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	var down []string
	for n, v := range last {
		if !strings.HasPrefix(v[2], "running") {
			down = append(down, n)
		}
	}
	sort.Strings(down)
	return last, fmt.Errorf("not every container came back running: %s", strings.Join(down, ", "))
}

// ---- TrueNAS apps ----

func (a *App) trueNASRPC(ctx context.Context, c Conn) (*rpc, func(), error) {
	u, err := url.Parse(strings.TrimRight(c.URL, "/"))
	if err != nil {
		return nil, nil, err
	}
	if u.Scheme != "https" && u.Scheme != "wss" {
		return nil, nil, errors.New("use an https:// address for TrueNAS")
	}
	u.Scheme, u.Path = "wss", "/api/current"
	ws, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: pinnedClient(&c)})
	if err != nil {
		return nil, nil, err
	}
	ws.SetReadLimit(32 << 20)
	r := &rpc{ws: ws}
	var ok bool
	if err := r.call(ctx, "auth.login_with_api_key", []any{c.Secret}, &ok); err != nil || !ok {
		ws.CloseNow()
		if err == nil {
			err = errors.New("TrueNAS refused the API key")
		}
		return nil, nil, err
	}
	return r, func() { ws.CloseNow() }, nil
}

// trueNASJob waits for a TrueNAS job and returns its error, if any.
func trueNASJob(ctx context.Context, r *rpc, id int64) error {
	for {
		var jobs []struct {
			State string `json:"state"`
			Error string `json:"error"`
		}
		if err := r.call(ctx, "core.get_jobs", []any{[]any{[]any{"id", "=", id}}}, &jobs); err != nil {
			return err
		}
		if len(jobs) > 0 {
			switch jobs[0].State {
			case "SUCCESS":
				return nil
			case "FAILED", "ABORTED":
				return errors.New("TrueNAS: " + firstNonEmpty(jobs[0].Error, strings.ToLower(jobs[0].State)))
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func (a *App) nasConn(name string) (Conn, error) {
	for _, c := range a.st.conns() {
		if c.Kind == "truenas" && strings.EqualFold(c.Name, name) {
			return c, nil
		}
	}
	return Conn{}, errors.New("no TrueNAS connection named " + name)
}

func (a *App) updateApp(ctx context.Context, it UpdateItem) (string, *undoInfo, string, error) {
	as, _ := a.st.assetByName(it.Asset)
	var af AppFacts
	a.st.facts(as.ID, "truenas", &af)
	c, err := a.nasConn(af.Host)
	if err != nil {
		return "", nil, "", err
	}
	r, done, err := a.trueNASRPC(ctx, c)
	if err != nil {
		return "", nil, "", err
	}
	defer done()
	var undo *undoInfo
	if af.AppVersion != "" {
		undo = &undoInfo{How: "app", Conn: c.Name, App: it.Target, Ver: af.AppVersion}
	}
	var job int64
	if err := r.call(ctx, "app.upgrade", []any{it.Target, map[string]any{}}, &job); err != nil {
		return "", undo, "", fmt.Errorf("TrueNAS wouldn't start the upgrade: %v", err)
	}
	if err := trueNASJob(ctx, r, job); err != nil {
		return "", undo, "", err
	}
	if err := appRunning(ctx, r, it.Target); err != nil {
		return "", undo, "", err
	}
	_ = a.runConn(ctx, c)
	return "upgraded and running", undo, "", nil
}

// appRunning waits up to three minutes for a TrueNAS app to be running.
func appRunning(ctx context.Context, r *rpc, name string) error {
	state := ""
	for range 60 {
		var apps []struct {
			State string `json:"state"`
		}
		if err := r.call(ctx, "app.query", []any{[]any{[]any{"name", "=", name}}}, &apps); err == nil && len(apps) > 0 {
			state = apps[0].State
			if strings.EqualFold(state, "RUNNING") {
				return nil
			}
			if strings.EqualFold(state, "CRASHED") || strings.EqualFold(state, "STOPPED") {
				break
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return fmt.Errorf("%s is %s after the upgrade", name, strings.ToLower(firstNonEmpty(state, "not answering")))
}

// ---- rollback ----

func (a *App) action(id int64) (Action, undoInfo, bool) {
	var ac Action
	var started, finished int64
	var undo string
	err := a.st.db.QueryRow(`SELECT id, run, started, finished, source, asset, kind, target, state, detail, old, new, undo, log, of FROM actions WHERE id=?`, id).
		Scan(&ac.ID, &ac.Run, &started, &finished, &ac.Source, &ac.Asset, &ac.Kind, &ac.Target, &ac.State, &ac.Detail, &ac.Old, &ac.New, &undo, &ac.Log, &ac.Of)
	if err != nil {
		return ac, undoInfo{}, false
	}
	if started > 0 {
		ac.Started = ts(started)
	}
	if finished > 0 {
		ac.Finished = ts(finished)
	}
	var u undoInfo
	if undo != "" && json.Unmarshal([]byte(undo), &u) == nil && u.How != "" {
		ac.CanUndo = ac.State == "ok" || ac.State == "failed"
	}
	return ac, u, true
}

func (a *App) actions(limit int) []Action {
	rows, err := a.st.db.Query(`SELECT id FROM actions ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return []Action{}
	}
	var ids []int64
	for rows.Next() {
		var id int64
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	out := []Action{}
	for _, id := range ids {
		if ac, _, ok := a.action(id); ok {
			out = append(out, ac)
		}
	}
	return out
}

// startRollback undoes one action in the background.
func (a *App) startRollback(source string, id int64) (int64, error) {
	ac, u, ok := a.action(id)
	if !ok {
		return 0, bad("no action %d", id)
	}
	if !ac.CanUndo {
		return 0, bad("there's no way back recorded for that one")
	}
	updates.mu.Lock()
	defer updates.mu.Unlock()
	if updates.current != 0 {
		return 0, bad("an update is running; wait for it to finish")
	}
	res, err := a.st.exec(`INSERT INTO actions(run, source, asset, kind, target, state, old, new, of, started) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		now(), source, ac.Asset, "rollback", firstNonEmpty(ac.Target, ac.Kind), "running", ac.New, ac.Old, id, now())
	if err != nil {
		return 0, err
	}
	rid, _ := res.LastInsertId()
	updates.current = rid
	go func() {
		defer func() {
			updates.mu.Lock()
			updates.current = 0
			updates.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		detail, text, err := a.rollback(ctx, ac, u)
		if err != nil {
			a.finishAction(rid, "failed", err.Error(), nil, text)
			return
		}
		a.finishAction(rid, "ok", detail, nil, text)
		_, _ = a.st.exec(`UPDATE actions SET state='rolled_back' WHERE id=?`, id)
	}()
	return rid, nil
}

func (a *App) rollback(ctx context.Context, ac Action, u undoInfo) (string, string, error) {
	switch u.How {
	case "snapshot":
		as, _ := a.st.assetByName(ac.Asset)
		c, _, err := a.pveGuest(as)
		if err != nil {
			return "", "", err
		}
		var upid string
		form := url.Values{}
		if u.Type == "qemu" {
			form.Set("start", "1") // back up and running, not stopped at the snapshot
		}
		if err := pveDo(ctx, &c, http.MethodPost, fmt.Sprintf("/nodes/%s/%s/%d/snapshot/%s/rollback", u.Node, u.Type, u.VMID, u.Snap), form, &upid); err != nil {
			return "", "", err
		}
		if err := pveWait(ctx, &c, u.Node, upid); err != nil {
			return "", "", err
		}
		if u.Type == "lxc" {
			var up string
			_ = pveDo(ctx, &c, http.MethodPost, fmt.Sprintf("/nodes/%s/lxc/%d/status/start", u.Node, u.VMID), url.Values{}, &up)
		}
		if sc, err := a.sshConnFor(ac.Asset); err == nil {
			for range 20 { // the guest boots; give it a few minutes to report
				if a.runConn(ctx, sc) == nil {
					return "back on snapshot " + u.Snap, "", nil
				}
				time.Sleep(15 * time.Second)
			}
			return "", "", errors.New("rolled back, but " + ac.Asset + " hasn't reported since")
		}
		return "back on snapshot " + u.Snap, "", nil
	case "images":
		c, err := a.sshConnFor(firstNonEmpty(u.Conn, ac.Asset))
		if err != nil {
			return "", "", err
		}
		var texts []string
		for name, img := range u.Images {
			_, text, err := a.hostAction(ctx, c, "rollback container "+name+" "+img)
			texts = append(texts, text)
			if err != nil {
				return "", strings.Join(texts, "\n"), err
			}
		}
		_ = a.runConn(ctx, c)
		a.checkImages(ctx, true, ac.Asset, "")
		return "back on the earlier image", strings.Join(texts, "\n"), nil
	case "stack":
		c, err := a.portainerConn(u.Conn)
		if err != nil {
			return "", "", err
		}
		for name, img := range u.Images {
			ref, ok := parseImage(u.Refs[name])
			if !ok || img == "" {
				continue
			}
			repo := strings.TrimPrefix(ref.Registry+"/"+ref.Repo, "registry-1.docker.io/")
			repo = strings.TrimPrefix(repo, "library/")
			q := url.Values{"repo": {repo}, "tag": {ref.Tag}}
			if err := portainerDo(ctx, &c, http.MethodPost, fmt.Sprintf("/endpoints/%d/docker/images/%s/tag?%s", u.EP, url.PathEscape(img), q.Encode()), nil, nil); err != nil {
				return "", "", fmt.Errorf("couldn't put %s's earlier image back: %v", name, err)
			}
		}
		var stacks []portainerStack
		if err := portainerDo(ctx, &c, http.MethodGet, "/stacks", nil, &stacks); err != nil {
			return "", "", err
		}
		for i := range stacks {
			if stacks[i].ID == u.Stack {
				if err := redeployStack(ctx, &c, &stacks[i], false); err != nil {
					return "", "", err
				}
				if _, err := waitStack(ctx, &c, u.EP, stacks[i].Name, len(u.Images)); err != nil {
					return "", "", err
				}
				_ = a.runConn(ctx, c)
				a.checkImages(ctx, true, ac.Asset, "")
				return "back on the earlier images", "", nil
			}
		}
		return "", "", errors.New("the stack is gone from Portainer")
	case "app":
		c, err := a.nasConn(u.Conn)
		if err != nil {
			return "", "", err
		}
		r, done, err := a.trueNASRPC(ctx, c)
		if err != nil {
			return "", "", err
		}
		defer done()
		var job int64
		if err := r.call(ctx, "app.rollback", []any{u.App, map[string]any{"app_version": u.Ver, "rollback_snapshot": true}}, &job); err != nil {
			return "", "", fmt.Errorf("TrueNAS wouldn't roll back: %v", err)
		}
		if err := trueNASJob(ctx, r, job); err != nil {
			return "", "", err
		}
		if err := appRunning(ctx, r, u.App); err != nil {
			return "", "", err
		}
		_ = a.runConn(ctx, c)
		return "back on version " + u.Ver, "", nil
	}
	return "", "", errors.New("no way back recorded")
}

// updatesView is what the Updates page and the `updates` tool show.
func (a *App) updatesView() map[string]any {
	updates.mu.Lock()
	running := updates.current
	run := updates.run
	updates.mu.Unlock()
	waiting := a.updatesWaiting()
	can := 0
	for _, it := range waiting {
		if it.Can {
			can++
		}
	}
	out := map[string]any{"waiting": waiting, "can": can, "running": nil, "recent": a.actions(40)}
	if running != 0 {
		var steps []Action
		for _, ac := range a.actions(200) {
			if ac.Run == run {
				steps = append([]Action{ac}, steps...)
			}
		}
		out["running"] = map[string]any{"run": run, "current": running, "steps": steps}
	}
	return out
}

func parseID(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}
