package main

// The engine turns what collectors saw into findings, and findings into posture.
//
// A collector reports, per asset and per source, the complete set of things that
// are currently wrong (a Spec each). Reconcile opens what is new, keeps what is
// still there and closes what is gone. Nobody closes a finding by hand: the next
// report that no longer contains it is the evidence that closes it.
//
// Posture is the weighted share of assets inside their fix windows (DESIGN.md
// section 6). It moves only when a window ends, a fix lands, an asset goes silent
// past the limit, or the owner changes the policy. Drift never touches it.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"
)

// Spec is one thing a collector says is wrong right now.
type Spec struct {
	Key      string // stable within the asset and source, e.g. "pkg:openssl"
	Category string // board column: packages, reboot, app, firmware, certs, backup
	Severity string // kev, critical, high, medium, low, hygiene
	Title    string
	Detail   string
	Released int64 // when the fix became available; 0 means now
}

type Asset struct {
	ID         int64
	Name       string
	Kind       string
	Label      string
	Tier       string
	Parent     string
	Created    int64
	LastSeen   int64
	MaintFrom  int64
	MaintUntil int64
	MaintNote  string
	Hidden     bool
}

type Finding struct {
	ID       int64
	AssetID  int64
	Asset    string
	Tier     string
	Key      string
	Source   string
	Category string
	Severity string
	Title    string
	Detail   string
	Released int64
	Opened   int64
	Due      int64 // 0: not scored (no window for this severity and tier)
	Closed   int64
	Excepted bool // an accepted risk covers it
	Reason   string
	Until    int64
}

func (f Finding) Overdue(at int64) bool {
	return f.Closed == 0 && f.Due > 0 && f.Due <= at && !f.Excepted
}

func (f Finding) Watching() bool { return f.Due == 0 }

const assetCols = `id, name, kind, label, tier, parent, created, last_seen, maint_from, maint_until, maint_note, hidden`

func scanAsset(row interface{ Scan(...any) error }) (Asset, error) {
	var a Asset
	var hidden int
	err := row.Scan(&a.ID, &a.Name, &a.Kind, &a.Label, &a.Tier, &a.Parent, &a.Created, &a.LastSeen, &a.MaintFrom, &a.MaintUntil, &a.MaintNote, &hidden)
	a.Hidden = hidden != 0
	return a, err
}

func (s *Store) assets() []Asset {
	rows, err := s.db.Query(`SELECT ` + assetCols + ` FROM assets ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Asset
	for rows.Next() {
		if a, err := scanAsset(rows); err == nil {
			out = append(out, a)
		}
	}
	return out
}

func (s *Store) assetByName(name string) (Asset, bool) {
	a, err := scanAsset(s.db.QueryRow(`SELECT `+assetCols+` FROM assets WHERE name=?`, name))
	return a, err == nil
}

func (s *Store) assetByID(id int64) (Asset, bool) {
	a, err := scanAsset(s.db.QueryRow(`SELECT `+assetCols+` FROM assets WHERE id=?`, id))
	return a, err == nil
}

// ensureAsset returns the asset with this name, creating it with the given kind,
// label, tier and parent if it is new. An existing asset keeps the tier the owner
// chose; kind, label and parent follow the collector.
func (s *Store) ensureAsset(name, kind, label, tier, parent string) (Asset, error) {
	if a, ok := s.assetByName(name); ok {
		if a.Kind != kind || a.Label != label || a.Parent != parent {
			_, _ = s.exec(`UPDATE assets SET kind=?, label=?, parent=? WHERE id=?`, kind, label, parent, a.ID)
			a.Kind, a.Label, a.Parent = kind, label, parent
		}
		return a, nil
	}
	if tier == "" {
		tier = TierInternal
	}
	_, err := s.exec(`INSERT INTO assets(name, kind, label, tier, parent, created) VALUES(?,?,?,?,?,?)`, name, kind, label, tier, parent, now())
	if err != nil {
		return Asset{}, err
	}
	a, _ := s.assetByName(name)
	return a, nil
}

func (s *Store) markSeen(assetID int64) {
	_, _ = s.exec(`UPDATE assets SET last_seen=? WHERE id=?`, now(), assetID)
}

func (s *Store) saveFacts(assetID int64, source string, v any) {
	b, _ := json.Marshal(v)
	_, _ = s.exec(`INSERT INTO facts(asset_id, source, ts, data) VALUES(?,?,?,?) ON CONFLICT(asset_id, source) DO UPDATE SET ts=excluded.ts, data=excluded.data`, assetID, source, now(), string(b))
}

func (s *Store) facts(assetID int64, source string, out any) (int64, bool) {
	var ts int64
	var data string
	if err := s.db.QueryRow(`SELECT ts, data FROM facts WHERE asset_id=? AND source=?`, assetID, source).Scan(&ts, &data); err != nil {
		return 0, false
	}
	return ts, json.Unmarshal([]byte(data), out) == nil
}

// dueFor works out a finding's due time from its release and the asset's tier.
func dueFor(p Policy, severity, tier string, released int64) int64 {
	w, ok := p.window(severity, tier)
	if !ok {
		return 0
	}
	return released + int64(w/time.Second)
}

// Reconcile makes the open findings for (asset, source) match specs exactly.
func (s *Store) Reconcile(asset Asset, source string, specs []Spec) error {
	p := s.policy()
	t := now()
	want := map[string]Spec{}
	for _, sp := range specs {
		if sp.Released == 0 || sp.Released > t {
			sp.Released = t
		}
		want[sp.Key] = sp
	}
	rows, err := s.db.Query(`SELECT id, key, severity, released, closed FROM findings WHERE asset_id=? AND source=?`, asset.ID, source)
	if err != nil {
		return err
	}
	type have struct {
		id, released, closed int64
		severity             string
	}
	existing := map[string]have{}
	for rows.Next() {
		var h have
		var key string
		if rows.Scan(&h.id, &key, &h.severity, &h.released, &h.closed) == nil {
			existing[key] = h
		}
	}
	rows.Close()
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for key, sp := range want {
		h, ok := existing[key]
		switch {
		case !ok:
			_, err = tx.Exec(`INSERT INTO findings(asset_id, key, source, category, severity, title, detail, released, opened, due) VALUES(?,?,?,?,?,?,?,?,?,?)`,
				asset.ID, key, source, sp.Category, sp.Severity, sp.Title, sp.Detail, sp.Released, t, dueFor(p, sp.Severity, asset.Tier, sp.Released))
		case h.closed != 0:
			// came back: a new occurrence with a fresh clock
			_, err = tx.Exec(`UPDATE findings SET category=?, severity=?, title=?, detail=?, released=?, opened=?, due=?, closed=0 WHERE id=?`,
				sp.Category, sp.Severity, sp.Title, sp.Detail, sp.Released, t, dueFor(p, sp.Severity, asset.Tier, sp.Released), h.id)
			_, _ = tx.Exec(`DELETE FROM exceptions WHERE finding_id=?`, h.id)
		default:
			// still open: keep the original release, so the clock never restarts
			_, err = tx.Exec(`UPDATE findings SET category=?, severity=?, title=?, detail=?, due=? WHERE id=?`,
				sp.Category, sp.Severity, sp.Title, sp.Detail, dueFor(p, sp.Severity, asset.Tier, h.released), h.id)
		}
		if err != nil {
			return err
		}
	}
	for key, h := range existing {
		if _, ok := want[key]; !ok && h.closed == 0 {
			if _, err := tx.Exec(`UPDATE findings SET closed=? WHERE id=?`, t, h.id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// redue recomputes every open finding's due time, after the policy or a tier changes.
func (s *Store) redue() {
	p := s.policy()
	for _, f := range s.findings(`f.closed=0`) {
		if d := dueFor(p, f.Severity, f.Tier, f.Released); d != f.Due {
			_, _ = s.exec(`UPDATE findings SET due=? WHERE id=?`, d, f.ID)
		}
	}
}

// findings returns findings matching a WHERE clause over f (findings) and a (assets).
func (s *Store) findings(where string, args ...any) []Finding {
	t := now()
	q := `SELECT f.id, f.asset_id, a.name, a.tier, f.key, f.source, f.category, f.severity, f.title, f.detail, f.released, f.opened, f.due, f.closed,
	  COALESCE(e.reason, ''), COALESCE(e.until, 0)
	  FROM findings f JOIN assets a ON a.id = f.asset_id LEFT JOIN exceptions e ON e.finding_id = f.id`
	if where != "" {
		q += ` WHERE ` + where
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		var f Finding
		if rows.Scan(&f.ID, &f.AssetID, &f.Asset, &f.Tier, &f.Key, &f.Source, &f.Category, &f.Severity, &f.Title, &f.Detail, &f.Released, &f.Opened, &f.Due, &f.Closed, &f.Reason, &f.Until) == nil {
			f.Excepted = f.Reason != "" && f.Until > t
			out = append(out, f)
		}
	}
	return out
}

func (s *Store) acceptRisk(findingID int64, reason string, until int64) error {
	p := s.policy()
	max := now() + int64(p.MaxRiskDays)*86400
	if until > max {
		until = max
	}
	if reason == "" {
		return fmt.Errorf("a reason is required")
	}
	_, err := s.exec(`INSERT INTO exceptions(finding_id, reason, until, created) VALUES(?,?,?,?) ON CONFLICT(finding_id) DO UPDATE SET reason=excluded.reason, until=excluded.until`, findingID, reason, until, now())
	return err
}

// ---- posture ----

type AssetCredit struct {
	Asset    Asset
	Weight   float64
	Credit   float64 // 1, 0.5 or 0
	State    string  // in, partial, out, silent, maint
	Why      string  // the worst reason for losing credit
	Points   float64 // posture points this asset costs
	Overdue  []Finding
	Excluded bool // in maintenance: not counted at all
}

type Posture struct {
	Value     float64 // 0-100
	At        int64
	Assets    []AssetCredit
	Counted   int
	In        int
	Out       int // partial and out together
	Partial   int
	Silent    int
	Maint     int
	TotalW    float64
	HasAssets bool
}

func (a Asset) inMaintenance(at int64) bool {
	return a.MaintFrom > 0 && a.MaintFrom <= at && (a.MaintUntil == 0 || a.MaintUntil > at)
}

// silent reports whether the asset has not answered within the limit. A new asset
// gets the same limit from when it was added.
func (a Asset) silent(at int64, p Policy) bool {
	last := a.LastSeen
	if last == 0 {
		last = a.Created
	}
	return at-last > int64(p.SilentHours)*3600
}

func (s *Store) posture(at int64) Posture {
	p := s.policy()
	byAsset := map[int64][]Finding{}
	for _, f := range s.findings(`f.closed=0`) {
		if f.Overdue(at) {
			byAsset[f.AssetID] = append(byAsset[f.AssetID], f)
		}
	}
	var out Posture
	out.At = at
	var got float64
	for _, a := range s.assets() {
		if a.Hidden {
			continue
		}
		out.HasAssets = true
		ac := AssetCredit{Asset: a, Weight: p.weight(a.Tier), Credit: 1, State: "in", Overdue: byAsset[a.ID]}
		switch {
		case a.inMaintenance(at):
			ac.Excluded, ac.State, ac.Credit, ac.Why = true, "maint", 0, "In maintenance"
			out.Maint++
		case a.silent(at, p):
			ac.Credit, ac.State = 0, "silent"
			ac.Why = "Silent for " + span(at-max64(a.LastSeen, a.Created))
			out.Silent++
		default:
			sort.Slice(ac.Overdue, func(i, j int) bool { return sevRank(ac.Overdue[i].Severity) < sevRank(ac.Overdue[j].Severity) })
			for _, f := range ac.Overdue {
				if severeSeverity(f.Severity) {
					ac.Credit, ac.State = 0, "out"
					break
				}
				ac.Credit, ac.State = 0.5, "partial"
			}
			if len(ac.Overdue) > 0 {
				f := ac.Overdue[0]
				ac.Why = f.Title + ", " + span(at-f.Due) + " over"
			}
		}
		if !ac.Excluded {
			out.Counted++
			out.TotalW += ac.Weight
			got += ac.Weight * ac.Credit
			switch ac.State {
			case "in":
				out.In++
			case "partial":
				out.Partial++
				out.Out++
			case "out":
				out.Out++
			}
		}
		out.Assets = append(out.Assets, ac)
	}
	if out.TotalW > 0 {
		out.Value = 100 * got / out.TotalW
		for i := range out.Assets {
			ac := &out.Assets[i]
			if !ac.Excluded {
				ac.Points = 100 * ac.Weight * (1 - ac.Credit) / out.TotalW
			}
		}
	} else {
		out.Value = 100
	}
	return out
}

func sevRank(s string) int {
	for i, v := range severities {
		if v == s {
			return i
		}
	}
	return len(severities)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// ---- the daily muster ----

// takeMuster records the official posture for the day. It runs at the muster time;
// running it again the same day replaces that day's value.
func (s *Store) takeMuster(at time.Time) Posture {
	p := s.posture(at.Unix())
	inputs := map[string]any{"counted": p.Counted, "in": p.In, "partial": p.Partial, "out": p.Out, "silent": p.Silent, "maint": p.Maint}
	b, _ := json.Marshal(inputs)
	day := at.Format("2006-01-02")
	_, _ = s.exec(`INSERT INTO musters(day, ts, value, inputs) VALUES(?,?,?,?) ON CONFLICT(day) DO UPDATE SET ts=excluded.ts, value=excluded.value, inputs=excluded.inputs`,
		day, at.Unix(), math.Round(p.Value*10)/10, string(b))
	return p
}

type MusterDay struct {
	Day   string
	TS    int64
	Value float64
}

func (s *Store) musters(days int) []MusterDay {
	rows, err := s.db.Query(`SELECT day, ts, value FROM (SELECT day, ts, value FROM musters ORDER BY day DESC LIMIT ?) ORDER BY day`, days)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []MusterDay
	for rows.Next() {
		var m MusterDay
		if rows.Scan(&m.Day, &m.TS, &m.Value) == nil {
			out = append(out, m)
		}
	}
	return out
}

// nextMuster returns the next muster time after t.
func nextMuster(t time.Time, p Policy) time.Time {
	off, err := parseClock(p.MusterTime)
	if err != nil {
		off = 6 * time.Hour
	}
	y, m, d := t.Date()
	at := time.Date(y, m, d, 0, 0, 0, 0, t.Location()).Add(off)
	if !at.After(t) {
		at = time.Date(y, m, d+1, 0, 0, 0, 0, t.Location()).Add(off)
	}
	return at
}

// ---- review (drift) ----

// Drift is one item a collector saw that may differ from the baseline: a
// listening port, a login-capable user, an admin, an SSH key.
type Drift struct {
	Kind  string // port, user, admin, sshkey, client
	Key   string
	Title string
}

// ObserveDrift compares what is there now with the baseline. The first report for
// an asset becomes its baseline; after that, anything new goes to Review, and
// review items that are gone again are dropped. Never scored.
func (s *Store) ObserveDrift(asset Asset, kinds []string, items []Drift) {
	var n int
	_ = s.db.QueryRow(`SELECT count(*) FROM baseline WHERE asset_id=?`, asset.ID).Scan(&n)
	first := n == 0
	seen := map[string]bool{}
	for _, it := range items {
		seen[it.Kind+"\x00"+it.Key] = true
		if first {
			_, _ = s.exec(`INSERT OR IGNORE INTO baseline(asset_id, kind, key) VALUES(?,?,?)`, asset.ID, it.Kind, it.Key)
			continue
		}
		var x int
		if s.db.QueryRow(`SELECT 1 FROM baseline WHERE asset_id=? AND kind=? AND key=?`, asset.ID, it.Kind, it.Key).Scan(&x) == sql.ErrNoRows {
			_, _ = s.exec(`INSERT OR IGNORE INTO review(asset_id, kind, key, title, seen) VALUES(?,?,?,?,?)`, asset.ID, it.Kind, it.Key, it.Title, now())
		}
	}
	for _, k := range kinds {
		rows, err := s.db.Query(`SELECT id, key FROM review WHERE asset_id=? AND kind=?`, asset.ID, k)
		if err != nil {
			continue
		}
		var gone []int64
		for rows.Next() {
			var id int64
			var key string
			if rows.Scan(&id, &key) == nil && !seen[k+"\x00"+key] {
				gone = append(gone, id)
			}
		}
		rows.Close()
		for _, id := range gone {
			_, _ = s.exec(`DELETE FROM review WHERE id=?`, id)
		}
	}
}

type ReviewItem struct {
	ID    int64
	Asset string
	Kind  string
	Key   string
	Title string
	Seen  int64
}

func (s *Store) reviewItems() []ReviewItem {
	rows, err := s.db.Query(`SELECT r.id, a.name, r.kind, r.key, r.title, r.seen FROM review r JOIN assets a ON a.id=r.asset_id ORDER BY r.seen DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []ReviewItem
	for rows.Next() {
		var r ReviewItem
		if rows.Scan(&r.ID, &r.Asset, &r.Kind, &r.Key, &r.Title, &r.Seen) == nil {
			out = append(out, r)
		}
	}
	return out
}

// acceptReview moves a review item into the baseline.
func (s *Store) acceptReview(id int64) error {
	_, err := s.exec(`INSERT OR IGNORE INTO baseline(asset_id, kind, key) SELECT asset_id, kind, key FROM review WHERE id=?`, id)
	if err == nil {
		_, err = s.exec(`DELETE FROM review WHERE id=?`, id)
	}
	return err
}

// span writes a duration the way the UI shows it: 45 min, 61 h, 4 d.
func span(sec int64) string {
	switch {
	case sec < 3600:
		return fmt.Sprintf("%d min", max64(1, sec/60))
	case sec < 72*3600:
		return fmt.Sprintf("%d h", sec/3600)
	default:
		return fmt.Sprintf("%d d", sec/86400)
	}
}
