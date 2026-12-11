package main

// Obsidian, through the Local REST API plugin. Muster and the homelab wiki keep
// each other up to date:
//
//   - Read: host notes in the hosts folder are matched to assets by their
//     `muster:` or `hostname:` frontmatter field, or else by file name. The role,
//     summary, IP and status show on the asset page, and disagreements (a
//     different IP, a host the wiki calls retired that still answers) go to Review.
//   - Write: one status note per asset, plus an index, in Muster's own folder.
//     Muster never edits the wiki's own notes; embed a status note in a host note
//     with ![[<name> status]] instead. Status notes carry " status" in their
//     name so they never share a name with a host note, which would make the
//     wiki's own [[host]] links ambiguous. A note is only rewritten when its content changes.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
)

// WikiFacts is what the wiki says about an asset.
type WikiFacts struct {
	Path    string `json:"path"`
	Role    string `json:"role"`
	Summary string `json:"summary"`
	IP      string `json:"ip"`
	Status  string `json:"status"`
	OS      string `json:"os"`
	Updated string `json:"updated"`
	Vault   string `json:"vault"`
}

// WikiSync is the last sync's outcome, shown on the Settings page.
type WikiSync struct {
	At           int64    `json:"at"`
	Matched      int      `json:"matched"`
	WikiOnly     []string `json:"wiki_only"`    // active host notes with no asset
	Undocumented []string `json:"undocumented"` // assets with no host note
	Written      int      `json:"written"`
}

type obsidian struct {
	c  *Conn
	hc *http.Client
}

func (o obsidian) do(ctx context.Context, method, p, accept string, body []byte, out any) error {
	u := strings.TrimRight(o.c.URL, "/") + "/vault/" + escapePath(p)
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+o.c.Secret)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if body != nil {
		req.Header.Set("Content-Type", "text/markdown")
	}
	resp, err := o.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return errors.New("Obsidian refused the API key")
	}
	if resp.StatusCode == http.StatusNotFound {
		return errNotFound
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s %s: %s %s", method, p, resp.Status, strings.TrimSpace(string(b)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

var errNotFound = errors.New("not found")

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// cleanFolder accepts a vault-relative folder with no way out of the vault.
func cleanFolder(f string) (string, error) {
	f = strings.Trim(strings.TrimSpace(f), "/")
	if f == "" {
		return "", errors.New("folder is empty")
	}
	for _, s := range strings.Split(f, "/") {
		if s == "" || s == "." || s == ".." || strings.HasPrefix(s, ".") {
			return "", fmt.Errorf("folder %q isn't allowed", f)
		}
	}
	return f, nil
}

func collectObsidian(ctx context.Context, a *App, c *Conn) error {
	hosts, err := cleanFolder(c.Folder)
	if err != nil {
		return fmt.Errorf("hosts folder: %w", err)
	}
	out, err := cleanFolder(c.Out)
	if err != nil {
		return fmt.Errorf("Muster folder: %w", err)
	}
	if out == hosts || strings.HasPrefix(hosts+"/", out+"/") {
		return errors.New("the Muster folder must be separate from the hosts folder")
	}
	o := obsidian{c: c, hc: pinnedClient(c)}
	var list struct {
		Files []string `json:"files"`
	}
	if err := o.do(ctx, http.MethodGet, hosts+"/", "", nil, &list); err != nil {
		return fmt.Errorf("listing %s: %w", hosts, err)
	}
	assets := a.st.assets()
	byName := map[string]Asset{}
	for _, as := range assets {
		byName[strings.ToLower(as.Name)] = as
	}
	conns := map[string]Conn{}
	for _, cn := range a.st.conns() {
		if cn.Kind == "ssh" {
			conns[strings.ToLower(cn.Name)] = cn
		}
	}
	sync := WikiSync{At: now()}
	matched := map[int64]bool{}
	for _, f := range list.Files {
		if !strings.HasSuffix(f, ".md") || strings.HasSuffix(f, "/") {
			continue
		}
		var note struct {
			Frontmatter map[string]any `json:"frontmatter"`
		}
		p := hosts + "/" + f
		if err := o.do(ctx, http.MethodGet, p, "application/vnd.olrapi.note+json", nil, &note); err != nil {
			continue
		}
		fm := note.Frontmatter
		name := fmString(fm, "muster")
		if name == "" {
			name = fmString(fm, "hostname")
		}
		stem := strings.TrimSuffix(path.Base(f), ".md")
		as, ok := byName[strings.ToLower(name)]
		if !ok {
			as, ok = byName[strings.ToLower(stem)]
		}
		status := strings.ToLower(fmString(fm, "status"))
		if !ok {
			if t := strings.ToLower(fmString(fm, "type")); (t == "" || t == "host") && (status == "" || status == "active") {
				sync.WikiOnly = append(sync.WikiOnly, stem)
			}
			continue
		}
		matched[as.ID] = true
		wf := WikiFacts{Path: p, Role: fmString(fm, "role"), Summary: fmString(fm, "summary"), IP: fmString(fm, "ip"), Status: status, OS: fmString(fm, "os"), Updated: fmString(fm, "updated"), Vault: c.Vault}
		a.st.saveFacts(as.ID, "wiki", wf)
		var drift []Drift
		if cn, ok := conns[strings.ToLower(as.Name)]; ok && wf.IP != "" && net.ParseIP(cn.Host) != nil && net.ParseIP(wf.IP) != nil && cn.Host != wf.IP {
			drift = append(drift, Drift{"wiki", "ip:" + wf.IP + ">" + cn.Host, fmt.Sprintf("Wiki lists %s at %s, Muster reaches it at %s", as.Name, wf.IP, cn.Host)})
		}
		if (status == "retired" || status == "inactive" || status == "archived") && now()-as.LastSeen < 3600 {
			drift = append(drift, Drift{"wiki", "status:" + status, fmt.Sprintf("Wiki marks %s %s, but it is answering", as.Name, status)})
		}
		a.st.ObserveWiki(as, drift)
	}
	sync.Matched = len(matched)
	for _, as := range assets {
		if !as.Hidden && !matched[as.ID] && as.Kind != "app" {
			sync.Undocumented = append(sync.Undocumented, as.Name)
		}
	}
	sort.Strings(sync.WikiOnly)
	sort.Strings(sync.Undocumented)
	n, err := a.writeWiki(ctx, o, out)
	sync.Written = n
	a.st.setJSON("wiki_sync", sync)
	return err
}

// ObserveWiki records wiki disagreements in Review. Unlike host drift there is no
// baseline: a disagreement stays in Review until it is accepted or goes away.
func (s *Store) ObserveWiki(asset Asset, items []Drift) {
	seen := map[string]bool{}
	for _, it := range items {
		seen[it.Key] = true
		var x int
		if s.db.QueryRow(`SELECT 1 FROM baseline WHERE asset_id=? AND kind='wiki' AND key=?`, asset.ID, it.Key).Scan(&x) != nil {
			_, _ = s.exec(`INSERT OR IGNORE INTO review(asset_id, kind, key, title, seen) VALUES(?,?,?,?,?)`, asset.ID, "wiki", it.Key, it.Title, now())
		}
	}
	rows, err := s.db.Query(`SELECT id, key FROM review WHERE asset_id=? AND kind='wiki'`, asset.ID)
	if err != nil {
		return
	}
	var gone []int64
	for rows.Next() {
		var id int64
		var key string
		if rows.Scan(&id, &key) == nil && !seen[key] {
			gone = append(gone, id)
		}
	}
	rows.Close()
	for _, id := range gone {
		_, _ = s.exec(`DELETE FROM review WHERE id=?`, id)
	}
}

func fmString(fm map[string]any, k string) string {
	switch v := fm[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strings.TrimSpace(fmt.Sprint(v))
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

// writeWiki writes the index and one status note per counted asset, skipping
// notes whose content hasn't changed since the last write.
func (a *App) writeWiki(ctx context.Context, o obsidian, out string) (int, error) {
	t := now()
	p := a.st.posture(t)
	open := a.st.findings(`f.closed=0`)
	byAsset := map[int64][]Finding{}
	for _, f := range open {
		byAsset[f.AssetID] = append(byAsset[f.AssetID], f)
	}
	hashes := map[string]string{}
	a.st.getJSON("wiki_hashes", &hashes)
	written := 0
	put := func(name, body string) error {
		h := sha(body)
		if hashes[name] == h {
			return nil
		}
		if err := o.do(ctx, http.MethodPut, out+"/"+name+".md", "", []byte(body), nil); err != nil {
			return err
		}
		hashes[name] = h
		written++
		return nil
	}
	stamp := time.Unix(t, 0).Format("2006-01-02 15:04")
	var idx strings.Builder
	fmt.Fprintf(&idx, "---\ntype: muster-index\nposture: %.1f\nupdated: %s\ntags: [homelab, muster]\n---\n\n# Muster\n\n", p.Value, stamp)
	fmt.Fprintf(&idx, "**%.0f%% in policy** at %s: %d in policy, %d out, %d not answering, %d in maintenance.\n\n", p.Value, stamp, p.In, p.Out, p.Silent, p.Maint)
	idx.WriteString("| Asset | Tier | State | Why |\n|---|---|---|---|\n")
	for _, ac := range p.Assets {
		fmt.Fprintf(&idx, "| [[%s status\\|%s]] | %s | %s | %s |\n", ac.Asset.Name, ac.Asset.Name, tierLabel[ac.Asset.Tier], stateWord(ac), mdCell(ac.Why))
	}
	idx.WriteString("\n_Written by Muster. Edits here are replaced on the next sync._\n")
	if err := put("Muster", idx.String()); err != nil {
		return written, err
	}
	for _, ac := range p.Assets {
		if err := put(ac.Asset.Name+" status", a.statusNote(ac, byAsset[ac.Asset.ID], stamp, t)); err != nil {
			return written, err
		}
	}
	a.st.setJSON("wiki_hashes", hashes)
	return written, nil
}

func stateWord(ac AssetCredit) string {
	switch ac.State {
	case "in":
		return "In policy"
	case "partial":
		return "Partly out"
	case "out":
		return "Out of policy"
	case "silent":
		return "Not answering"
	case "maint":
		return "Maintenance"
	}
	return ac.State
}

func mdCell(s string) string { return strings.NewReplacer("|", "/", "\n", " ").Replace(s) }

func (a *App) statusNote(ac AssetCredit, open []Finding, stamp string, t int64) string {
	as := ac.Asset
	var b strings.Builder
	fmt.Fprintf(&b, "---\ntype: muster-status\nhost: %s\ntier: %s\nstate: %s\ncredit: %s\nlast_report: %s\nupdated: %s\ntags: [homelab, muster]\n---\n\n",
		as.Name, as.Tier, ac.State, strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.1f", ac.Credit), "0"), "."), time.Unix(as.LastSeen, 0).Format("2006-01-02 15:04"), stamp)
	var wf WikiFacts
	if _, ok := a.st.facts(as.ID, "wiki", &wf); ok {
		fmt.Fprintf(&b, "# %s status\n\nHost note: [[%s]]\n\n", as.Name, strings.TrimSuffix(path.Base(wf.Path), ".md"))
	} else {
		fmt.Fprintf(&b, "# %s status\n\n", as.Name)
	}
	fmt.Fprintf(&b, "**%s**", stateWord(ac))
	if ac.Why != "" {
		fmt.Fprintf(&b, ": %s", ac.Why)
	}
	fmt.Fprintf(&b, ". Last report %s.\n\n", fmtWhen(as.LastSeen))
	if len(open) > 0 {
		b.WriteString("## Open findings\n\n| Finding | Severity | Due |\n|---|---|---|\n")
		sort.Slice(open, func(i, j int) bool { return sevRank(open[i].Severity) < sevRank(open[j].Severity) })
		for _, f := range open {
			due := "watching"
			if f.Due > 0 {
				due = dueTag(f, t).Text
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", mdCell(f.Title), f.Severity, due)
		}
		b.WriteString("\n")
	}
	var hf HostFacts
	if _, ok := a.st.facts(as.ID, "ssh", &hf); ok {
		b.WriteString("## Host\n\n")
		fmt.Fprintf(&b, "- %s, kernel `%s`\n", hf.OS, hf.KernelRunning)
		if hf.CPUs > 0 {
			fmt.Fprintf(&b, "- CPU %.0f%% (5-min load on %d cores), memory %.0f%%", hf.CPUPct(), hf.CPUs, hf.MemPct())
			if d, ok := hf.FullestDisk(); ok {
				fmt.Fprintf(&b, ", fullest disk %s at %.0f%%", d.Mount, d.Pct())
			}
			b.WriteString("\n")
		}
		if len(hf.ServicesFailed) > 0 {
			fmt.Fprintf(&b, "- Failed services: %s\n", strings.Join(hf.ServicesFailed, ", "))
		}
		b.WriteString("\n")
		if len(hf.Containers) > 0 {
			b.WriteString("## Containers\n\n| Container | Image | State | Ports |\n|---|---|---|---|\n")
			for _, c := range hf.Containers {
				fmt.Fprintf(&b, "| `%s` | `%s` | %s | %s |\n", c.Name, c.Image, mdCell(c.Status), mdCell(c.Ports))
			}
			b.WriteString("\n")
		}
		if len(hf.Listeners) > 0 {
			b.WriteString("## Listening\n\n| Port | Protocol | Process |\n|---|---|---|\n")
			for _, l := range hf.Listeners {
				fmt.Fprintf(&b, "| %s | %s | %s |\n", l.Port, l.Proto, mdCell(l.Proc))
			}
			b.WriteString("\n")
		}
	}
	var gf GuestFacts
	if _, ok := a.st.facts(as.ID, "proxmox", &gf); ok {
		last := "none found"
		if gf.LastBackup > 0 {
			last = time.Unix(gf.LastBackup, 0).Format("2006-01-02 15:04")
		}
		fmt.Fprintf(&b, "## Proxmox\n\n- %s %d on [[%s]], %d backups, last %s\n\n", gf.Type, gf.VMID, gf.Node, gf.Backups, last)
	}
	b.WriteString("_Written by Muster. Edits here are replaced on the next sync._\n")
	return b.String()
}
