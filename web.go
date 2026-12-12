package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"net/url"

	"golang.org/x/crypto/ssh"
)

type App struct {
	dev       *devState
	devMux    http.Handler
	tether    *tether
	console   *consoleMgr
	imageKick chan struct{}
	cfg       Config
	st        *Store
	certs     *certSource
	tmpl      map[string]*template.Template
	logins    *limiter
	running   *keyLock
}

func newApp(cfg Config, st *Store, certs *certSource) *App {
	a := &App{cfg: cfg, st: st, certs: certs, logins: newLimiter(), running: newKeyLock(), dev: newDevState(), console: newConsoleMgr(), imageKick: make(chan struct{}, 1)}
	a.tmpl = parseTemplates()
	a.devMux = a.deviceRoutes()
	a.tether = newTether(a)
	st.interruptActions()
	return a
}

var funcs = template.FuncMap{
	"pct":   func(v float64) string { return strconv.Itoa(int(math.Round(v))) },
	"short": func(ts int64) string { return time.Unix(ts, 0).Format("02 Jan") },
	"pts":   func(v float64) string { return fmt.Sprintf("−%.1f", v) },
	"clock": fmtWhen,
	"day":   func(ts int64) string { return time.Unix(ts, 0).Format("Mon 02 Jan") },
	"tier":  func(t string) string { return tierLabel[t] },
	"sev":   func(s string) string { return severityLabel[s] },
	"ago": func(ts int64) string {
		if ts == 0 {
			return "never"
		}
		return span(now()-ts) + " ago"
	},
	"credit": func(c float64) string {
		if c == 0.5 {
			return "0.5"
		}
		return strconv.Itoa(int(c))
	},
	"kindLabel": func(k string) string { return connLabel[k] },
	"add":       func(a, b int) int { return a + b },
	"mul":       func(a, b int) int { return a * b },
	"imgOf":     func(m imageFacts, name string) ImageStatus { return m[name] },
	"sub":       func(a, b int64) int64 { return a - b },
	"span":      span,
	"meterOf":   func(p float64) *Meter { return meter(p, fmt.Sprintf("%.0f%%", p)) },
}

func parseTemplates() map[string]*template.Template {
	sub, _ := fs.Sub(webFS, "web")
	out := map[string]*template.Template{}
	pages, _ := fs.Glob(sub, "*.html")
	for _, p := range pages {
		if p == "layout.html" {
			continue
		}
		out[strings.TrimSuffix(p, ".html")] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(sub, "layout.html", p))
	}
	return out
}

// fmtWhen writes a time the way the UI shows it: 06:00 today, otherwise Tue 08, 17:12.
func fmtWhen(ts int64) string {
	if ts == 0 {
		return "never"
	}
	t := time.Unix(ts, 0)
	n := clock()
	if t.YearDay() == n.YearDay() && t.Year() == n.Year() {
		return t.Format("15:04")
	}
	if n.Sub(t) < 6*24*time.Hour && t.Before(n) {
		return t.Format("Mon 15:04")
	}
	return t.Format("Mon 02 Jan, 15:04")
}

type page struct {
	Title   string
	Nav     string
	Flash   string
	Err     string
	Version string
	Data    any
}

func (a *App) render(w http.ResponseWriter, r *http.Request, name, nav string, data any) {
	t := a.tmpl[name]
	if t == nil {
		http.Error(w, "missing page", 500)
		return
	}
	p := page{Title: name, Nav: nav, Version: version, Data: data, Flash: r.URL.Query().Get("ok"), Err: r.URL.Query().Get("err")}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := t.Execute(w, p); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web/static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	mux.HandleFunc("GET /setup", a.setupPage)
	mux.HandleFunc("POST /setup", a.setupPost)
	mux.HandleFunc("GET /login", a.loginPage)
	mux.HandleFunc("POST /login", a.loginPost)
	mux.HandleFunc("POST /logout", a.requireUser(func(w http.ResponseWriter, r *http.Request) {
		a.endSession(w, r)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}))
	mux.HandleFunc("GET /{$}", a.requireUser(a.overview))
	mux.HandleFunc("GET /assets", a.requireUser(a.assetsPage))
	mux.HandleFunc("GET /glance", a.requireUser(a.glancePage))
	mux.HandleFunc("GET /assets/map.json", a.requireUser(a.mapJSON))
	mux.HandleFunc("GET /assets/by-name/{name}", a.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if as, ok := a.st.assetByName(r.PathValue("name")); ok {
			http.Redirect(w, r, fmt.Sprintf("/assets/%d", as.ID), http.StatusSeeOther)
			return
		}
		http.NotFound(w, r)
	}))
	mux.HandleFunc("POST /assets/{id}/check-updates", a.requireUser(a.assetCheckUpdates))
	mux.HandleFunc("POST /updates/check", a.requireUser(a.checkAllUpdates))
	mux.HandleFunc("GET /updates", a.requireUser(a.updatesPage))
	mux.HandleFunc("POST /updates/run", a.requireUser(a.updatesRun))
	mux.HandleFunc("POST /updates/rollback", a.requireUser(a.updatesRollback))
	mux.HandleFunc("GET /assets/{id}", a.requireUser(a.assetPage))
	mux.HandleFunc("POST /assets/{id}", a.requireUser(a.assetPost))
	mux.HandleFunc("POST /findings/{id}/risk", a.requireUser(a.riskPost))
	mux.HandleFunc("POST /review/{id}/accept", a.requireUser(a.reviewAccept))
	mux.HandleFunc("POST /review/{id}/decide", a.requireUser(a.reviewDecide))
	mux.HandleFunc("GET /policy", a.requireUser(a.policyPage))
	mux.HandleFunc("POST /policy", a.requireUser(a.policyPost))
	mux.HandleFunc("GET /settings", a.requireUser(a.settingsPage))
	mux.HandleFunc("POST /settings/conns", a.requireUser(a.connAdd))
	mux.HandleFunc("POST /settings/tokens", a.requireUser(a.tokenAdd))
	mux.HandleFunc("POST /settings/backup", a.requireUser(a.backupDownload))
	mux.HandleFunc("GET /settings/app.apk", a.requireUser(a.serveAPK))
	mux.HandleFunc("GET /console/ws", a.requireUser(a.consoleWS))
	mux.HandleFunc("GET /console/{asset}", a.requireUser(a.consolePage))
	mux.HandleFunc("POST /console/sessions/{id}/end", a.requireUser(a.consoleEnd))
	mux.HandleFunc("POST /console/screen/{asset}", a.requireUser(a.screenOpen))
	mux.HandleFunc("GET /console/screen/ws/{id}", a.requireUser(a.screenWS))
	mux.HandleFunc("GET /join/{token}", a.joinScript)
	mux.HandleFunc("POST /join/{token}", a.joinEnroll)
	mux.HandleFunc("GET /join/{token}/windows", a.joinWindows)
	mux.HandleFunc("POST /settings/join", a.requireUser(a.joinNew))
	mux.HandleFunc("POST /settings/hosts/signin", a.requireUser(a.hostSignin))
	mux.HandleFunc("POST /settings/tokens/{id}/revoke", a.requireUser(a.tokenRevoke))
	mux.HandleFunc("GET /api/v1", a.apiIndex)
	mux.HandleFunc("GET /api/v1/{tool}", a.apiTool)
	mux.HandleFunc("POST /api/v1/{tool}", a.apiTool)
	mux.HandleFunc("/mcp", a.mcpHTTP)
	mux.HandleFunc("POST /api/d/pair", a.handlePair)
	mux.HandleFunc("POST /api/d/hello", a.handleHello)
	mux.HandleFunc("POST /api/d", a.handleTunnel)
	mux.HandleFunc("POST /settings/pair", a.requireUser(a.pairPost))
	mux.HandleFunc("GET /settings/pair/{id}", a.requireUser(a.pairStatus))
	mux.HandleFunc("POST /settings/devices/{id}/remove", a.requireUser(a.deviceRemove))
	mux.HandleFunc("POST /settings/tether", a.requireUser(a.tetherPost))
	mux.HandleFunc("POST /settings/conns/{id}/run", a.requireUser(a.connRun))
	mux.HandleFunc("POST /settings/conns/{id}/delete", a.requireUser(a.connDelete))
	mux.HandleFunc("POST /muster", a.requireUser(func(w http.ResponseWriter, r *http.Request) {
		a.st.takeMuster(clock())
		http.Redirect(w, r, "/?ok=Muster+taken", http.StatusSeeOther)
	}))
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		h.ServeHTTP(w, r)
	})
}

func back(w http.ResponseWriter, r *http.Request, to, key, msg string) {
	http.Redirect(w, r, to+"?"+key+"="+strings.ReplaceAll(template.URLQueryEscaper(msg), "%20", "+"), http.StatusSeeOther)
}

// ---- setup and sign-in ----

func (a *App) setupPage(w http.ResponseWriter, r *http.Request) {
	if a.setupDone() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	a.render(w, r, "setup", "", nil)
}

func (a *App) setupPost(w http.ResponseWriter, r *http.Request) {
	if a.setupDone() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !a.logins.take("setup", 10, 10*time.Minute) {
		back(w, r, "/setup", "err", "Too many tries. Wait ten minutes.")
		return
	}
	if !hmacEqual(r.FormValue("key"), a.setupKey()) {
		back(w, r, "/setup", "err", "That setup key is wrong. It is in the log: docker logs muster")
		return
	}
	if r.FormValue("password") != r.FormValue("password2") {
		back(w, r, "/setup", "err", "The passwords don't match.")
		return
	}
	if err := a.st.createOwner(r.FormValue("name"), r.FormValue("password")); err != nil {
		back(w, r, "/setup", "err", err.Error())
		return
	}
	a.st.set("setup_key", "")
	id, _ := a.st.checkLogin(r.FormValue("name"), r.FormValue("password"))
	a.newSession(w, r, id)
	http.Redirect(w, r, "/settings?ok=Welcome.+Connect+your+first+system.", http.StatusSeeOther)
}

func (a *App) loginPage(w http.ResponseWriter, r *http.Request) {
	if !a.setupDone() {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	a.render(w, r, "login", "", r.URL.Query().Get("next"))
}

func (a *App) loginPost(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "This request did not come from Muster's own page.", http.StatusForbidden)
		return
	}
	if !a.logins.take(clientIP(r), 8, 10*time.Minute) {
		back(w, r, "/login", "err", "Too many tries. Wait ten minutes.")
		return
	}
	id, ok := a.st.checkLogin(r.FormValue("name"), r.FormValue("password"))
	if !ok {
		back(w, r, "/login", "err", "Wrong username or password.")
		return
	}
	a.newSession(w, r, id)
	next := r.FormValue("next")
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		next = "/"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// ---- overview ----

type Tag struct {
	Class string // k-ok, k-open, k-soon, k-over, k-unk, k-na
	Text  string
}

// Color and Border are fixed token references chosen in Go, never user input.
type Seg struct {
	Left, Width   string
	Color, Border template.CSS
}

type SuspenseRow struct {
	Asset, What, Due, Label string
	DueColor                template.CSS
	Segs                    []Seg
	Now                     string
	order                   float64
}

type Tick struct {
	Left, Label string
	Now, Minor  bool
}

type BoardRow struct {
	Asset      Asset
	Cells      []Tag
	Worst      Tag // the phone layout shows only this
	Reported   string
	Silent     bool
	Credit     string
	CreditBad  bool
	ExcludedBy string
}

type BoardTier struct {
	Name, Summary string
	Weight        float64
	Rows          []BoardRow
}

type Overview struct {
	P          Posture
	Value      string
	Prev       *MusterDay
	Target     int
	Path       string
	Y95        string
	HasTrend   bool
	TrendFrom  string
	Costing    []AssetCredit
	Suspense   []SuspenseRow
	Ticks      []Tick
	Board      []BoardTier
	Columns    []string
	DueNext    []DueRow
	Review     []ReviewRow
	Dash       Dashboard
	Conns      int
	LastRun    int64
	Errors     int
	BarIn      int
	BarOut     int
	BarSilent  int
	NextMuster string
}

type DueRow struct {
	F   Finding
	Tag Tag
	Win string
}

var columns = []string{"packages", "reboot", "app", "backup"}
var columnLabel = map[string]string{"packages": "Packages", "reboot": "Reboot", "app": "App or images", "backup": "Backup"}

func (a *App) overview(w http.ResponseWriter, r *http.Request) {
	t := now()
	p := a.st.posture(t)
	ov := Overview{P: p, Value: strconv.Itoa(int(math.Floor(p.Value + 0.5))), Target: 95, Columns: []string{}}
	for _, c := range columns {
		ov.Columns = append(ov.Columns, columnLabel[c])
	}
	ov.BarIn, ov.BarOut, ov.BarSilent = p.In, p.Out, p.Silent
	ov.NextMuster = nextMuster(clock(), a.st.policy()).Format("Mon 15:04")

	// trend: the official daily values
	ms := a.st.musters(30)
	if len(ms) >= 2 {
		ov.HasTrend, ov.TrendFrom = true, time.Unix(ms[0].TS, 0).Format("02 Jan")
		ov.Path, ov.Y95 = stepPath(ms, 340, 90)
		for i := len(ms) - 2; i >= 0; i-- {
			if math.Abs(ms[i].Value-ms[len(ms)-1].Value) >= 0.5 {
				m := ms[i]
				ov.Prev = &m
				break
			}
		}
	}
	for _, ac := range p.Assets {
		if ac.Points > 0.05 {
			ov.Costing = append(ov.Costing, ac)
		}
	}
	sort.Slice(ov.Costing, func(i, j int) bool { return ov.Costing[i].Points > ov.Costing[j].Points })

	open := a.st.findings(`f.closed=0 AND a.hidden=0`)
	ov.Suspense, ov.Ticks = suspense(open, p, t)
	ov.Board = a.board(p, open, t)
	for _, f := range open {
		if f.Due > t && !f.Excepted {
			ov.DueNext = append(ov.DueNext, DueRow{F: f, Tag: dueTag(f, t), Win: span(f.Due - f.Released)})
		}
	}
	sort.Slice(ov.DueNext, func(i, j int) bool { return ov.DueNext[i].F.Due < ov.DueNext[j].F.Due })
	if len(ov.DueNext) > 8 {
		ov.DueNext = ov.DueNext[:8]
	}
	for _, r := range a.st.reviewItems() {
		d := a.st.reviewDetail(r)
		ov.Review = append(ov.Review, ReviewRow{ReviewItem: r, Detail: d, Prompt: reviewPrompt(d)})
	}
	ov.Dash = a.dashboard()
	for _, c := range a.st.conns() {
		ov.Conns++
		if c.LastErr != "" {
			ov.Errors++
		}
		if c.LastRun > ov.LastRun {
			ov.LastRun = c.LastRun
		}
	}
	a.render(w, r, "overview", "overview", ov)
}

// stepPath draws the daily values as steps in a w×h box over 80-100%.
func stepPath(ms []MusterDay, w, h float64) (string, string) {
	lo, hi := 80.0, 100.0
	for _, m := range ms {
		if m.Value < lo {
			lo = math.Floor(m.Value/10) * 10
		}
	}
	y := func(v float64) float64 { return h - 3 - (v-lo)/(hi-lo)*(h-8) }
	var b strings.Builder
	fmt.Fprintf(&b, "M0 %.1f", y(ms[0].Value))
	for i := 1; i < len(ms); i++ {
		fmt.Fprintf(&b, " H%.1f V%.1f", float64(i)/float64(len(ms)-1)*w, y(ms[i].Value))
	}
	return b.String(), fmt.Sprintf("%.1f", y(95))
}

func dueTag(f Finding, t int64) Tag {
	switch {
	case f.Excepted:
		return Tag{"k-open", "Accepted to " + time.Unix(f.Until, 0).Format("02 Jan")}
	case f.Due == 0:
		return Tag{"k-open", "Watching"}
	case f.Due <= t:
		return Tag{"k-over", span(t-f.Due) + " over"}
	case f.Due-t <= 72*3600:
		return Tag{"k-soon", fmtDue(f.Due)}
	default:
		return Tag{"k-open", fmtDue(f.Due)}
	}
}

func fmtDue(ts int64) string {
	d := time.Unix(ts, 0)
	if d.Sub(clock()) < 72*time.Hour {
		return d.Format("Mon 02, 15:04")
	}
	return d.Format("Mon 02 Jan")
}

// suspense lays findings out on an axis from 21 days back to 28 days ahead.
func suspense(open []Finding, p Posture, t int64) ([]SuspenseRow, []Tick) {
	const A, SPAN = -21.0, 49.0
	day := func(ts int64) float64 { return float64(ts-t) / 86400 }
	pos := func(d float64) float64 { return math.Max(0, math.Min(SPAN, d-A)) / SPAN * 100 }
	pc := func(d float64) string { return fmt.Sprintf("%.2f%%", pos(d)) }
	seg := func(a, b float64, color, border string) Seg {
		return Seg{Left: pc(a), Width: fmt.Sprintf("%.2f%%", math.Max(0, pos(b)-pos(a))), Color: template.CSS(color), Border: template.CSS(border)}
	}
	var rows []SuspenseRow
	for _, ac := range p.Assets {
		if ac.State == "silent" {
			since := day(max64(ac.Asset.LastSeen, ac.Asset.Created))
			rows = append(rows, SuspenseRow{Asset: ac.Asset.Name, What: "Not answering", Due: span(t - max64(ac.Asset.LastSeen, ac.Asset.Created)), DueColor: "var(--unk)",
				Segs: []Seg{seg(since, 0, "transparent", "1px dashed var(--unk)")}, Now: pc(0), Label: pc(0), order: -1e6})
		}
	}
	for _, f := range open {
		if f.Due == 0 || f.Excepted || day(f.Due) > 28 {
			continue
		}
		start, due := day(f.Released), day(f.Due)
		soon := due - 3
		r := SuspenseRow{Asset: f.Asset, What: f.Title, Now: pc(0), Label: pc(math.Max(due, 0)), order: due}
		if start < soon {
			r.Segs = append(r.Segs, seg(start, soon, "var(--open)", "0"))
		}
		r.Segs = append(r.Segs, seg(math.Max(start, soon), due, "var(--soon)", "0"))
		switch {
		case due <= 0:
			r.Segs = append(r.Segs, seg(due, 0, "var(--bad)", "0"))
			r.Due, r.DueColor = span(t-f.Due)+" over", "var(--bad)"
		case due <= 3:
			r.Due, r.DueColor = time.Unix(f.Due, 0).Format("Mon 02"), "var(--soon)"
		default:
			r.Due, r.DueColor = time.Unix(f.Due, 0).Format("Mon 02"), "var(--ink-2)"
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].order < rows[j].order })
	if len(rows) > 12 {
		rows = rows[:12]
	}
	var ticks []Tick
	for d := -21; d <= 21; d += 7 {
		lab := time.Unix(t+int64(d)*86400, 0).Format("02 Jan")
		if d == 0 {
			lab = "Today"
		}
		ticks = append(ticks, Tick{Left: pc(float64(d)), Label: lab, Now: d == 0, Minor: d%14 != 0})
	}
	return rows, ticks
}

// board builds the status board: one table per tier, a tag per column.
func (a *App) board(p Posture, open []Finding, t int64) []BoardTier {
	byAsset := map[int64][]Finding{}
	for _, f := range open {
		byAsset[f.AssetID] = append(byAsset[f.AssetID], f)
	}
	var out []BoardTier
	for _, tier := range tiers {
		bt := BoardTier{Name: tierLabel[tier], Weight: a.st.policy().weight(tier)}
		in, n := 0, 0
		for _, ac := range p.Assets {
			if ac.Asset.Tier != tier {
				continue
			}
			covers := a.covers(ac.Asset)
			row := BoardRow{Asset: ac.Asset, Credit: funcs["credit"].(func(float64) string)(ac.Credit), CreditBad: ac.Credit < 1, Reported: fmtWhen(ac.Asset.LastSeen)}
			for _, col := range columns {
				tag := Tag{"k-na", "—"}
				if ac.State == "silent" && covers[col] {
					tag = Tag{"k-unk", "No answer"}
				} else if covers[col] {
					tag = Tag{"k-ok", "OK"}
					var worst *Finding
					for i, f := range byAsset[ac.Asset.ID] {
						if f.Category == col && (worst == nil || (f.Due != 0 && (worst.Due == 0 || f.Due < worst.Due))) {
							worst = &byAsset[ac.Asset.ID][i]
						}
					}
					if worst != nil {
						tag = dueTag(*worst, t)
						if worst.Due > t && !worst.Excepted && worst.Due-t > 72*3600 {
							tag.Text = time.Unix(worst.Due, 0).Format("Mon 02 Jan")
						} else if worst.Due > t && !worst.Excepted {
							tag.Text = time.Unix(worst.Due, 0).Format("Mon 02")
						}
					}
				}
				row.Cells = append(row.Cells, tag)
			}
			row.Worst = Tag{"k-ok", "OK"}
			rank := map[string]int{"k-over": 0, "k-unk": 1, "k-soon": 2, "k-open": 3, "k-ok": 4, "k-na": 5}
			for _, c := range row.Cells {
				if rank[c.Class] < rank[row.Worst.Class] {
					row.Worst = c
				}
			}
			row.Silent = ac.State == "silent"
			if ac.Excluded {
				row.ExcludedBy = "In maintenance"
				row.Credit = "—"
				row.CreditBad = false
			} else {
				n++
				if ac.Credit == 1 {
					in++
				}
			}
			bt.Rows = append(bt.Rows, row)
		}
		if len(bt.Rows) == 0 {
			continue
		}
		bt.Summary = fmt.Sprintf("%d of %d in policy", in, n)
		out = append(out, bt)
	}
	return out
}

// covers reports which board columns an asset has a collector for.
func (a *App) covers(as Asset) map[string]bool {
	c := map[string]bool{}
	var x map[string]any
	if _, ok := a.st.facts(as.ID, "ssh", &x); ok {
		c["packages"], c["reboot"] = true, true
	}
	if _, ok := a.st.facts(as.ID, "proxmox", &x); ok {
		c["backup"] = true
	}
	var nas NASFacts
	if _, ok := a.st.facts(as.ID, "truenas", &nas); ok {
		if as.Kind == "app" {
			c["app"] = true
		} else {
			c["packages"] = true
			if nas.ReplTasks > 0 {
				c["backup"] = true
			}
		}
	}
	return c
}

// ---- assets ----

type AssetsView struct {
	Tiers  []BoardTier
	All    []string
	Labels map[string]string
}

func (a *App) assetsPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("view") == "map" {
		a.render(w, r, "map", "assets", nil)
		return
	}
	p := a.st.posture(now())
	open := a.st.findings(`f.closed=0`)
	a.render(w, r, "assets", "assets", AssetsView{Tiers: a.board(p, open, now()), All: tiers, Labels: tierLabel})
}

type AssetView struct {
	A          Asset
	Credit     AssetCredit
	Open       []DueRow
	Closed     []Finding
	Host       *HostFacts
	Guest      *GuestFacts
	App        *AppFacts
	NAS        *NASFacts
	Tiers      []string
	Labels     map[string]string
	InMaint    bool
	MaxRisk    int
	Children   []Asset
	Wiki       *WikiFacts
	WikiLink   template.URL
	Node       *NodeFacts
	Stack      *StackFacts
	Impact     []ImpactRow
	Needs      []ImpactRow // what this asset depends on
	Ignored    []Ignored
	Images     imageFacts
	Console    string // terminal, desktop or ""
	ConsoleWhy string
}

// ImpactRow is one line of the impact tree, flattened for the template.
type ImpactRow struct {
	ID     int64
	Name   string
	Why    string
	Detail string
	Depth  int
}

func (a *App) impactRows(list []*Impact, depth int, out []ImpactRow) []ImpactRow {
	for _, n := range list {
		var id int64
		if as, ok := a.st.assetByName(n.Asset); ok {
			id = as.ID
		}
		out = append(out, ImpactRow{ID: id, Name: n.Asset, Why: n.Why, Detail: n.Detail, Depth: depth})
		out = a.impactRows(n.Children, depth+1, out)
	}
	return out
}

func (a *App) assetPage(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	as, ok := a.st.assetByID(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	t := now()
	v := AssetView{A: as, Tiers: tiers, Labels: tierLabel, InMaint: as.inMaintenance(t), MaxRisk: a.st.policy().MaxRiskDays}
	for _, ac := range a.st.posture(t).Assets {
		if ac.Asset.ID == id {
			v.Credit = ac
		}
	}
	for _, f := range a.st.findings(`f.asset_id=? AND f.closed=0`, id) {
		v.Open = append(v.Open, DueRow{F: f, Tag: dueTag(f, t), Win: span(f.Due - f.Released)})
	}
	sort.Slice(v.Open, func(i, j int) bool { return sevRank(v.Open[i].F.Severity) < sevRank(v.Open[j].F.Severity) })
	v.Closed = a.st.findings(`f.asset_id=? AND f.closed>0 ORDER BY f.closed DESC LIMIT 12`, id)
	var hf HostFacts
	if _, ok := a.st.facts(id, "ssh", &hf); ok {
		v.Host = &hf
	}
	var gf GuestFacts
	if _, ok := a.st.facts(id, "proxmox", &gf); ok {
		v.Guest = &gf
	}
	if as.Kind == "app" {
		var af AppFacts
		if _, ok := a.st.facts(id, "truenas", &af); ok {
			v.App = &af
		}
	} else {
		var nf NASFacts
		if _, ok := a.st.facts(id, "truenas", &nf); ok {
			v.NAS = &nf
		}
	}
	var wf WikiFacts
	if _, ok := a.st.facts(id, "wiki", &wf); ok {
		v.Wiki = &wf
		if wf.Vault != "" {
			v.WikiLink = template.URL("obsidian://open?vault=" + url.QueryEscape(wf.Vault) + "&file=" + url.QueryEscape(strings.TrimSuffix(wf.Path, ".md")))
		}
	}
	var nf NodeFacts
	if _, ok := a.st.facts(id, "pvenode", &nf); ok {
		v.Node = &nf
	}
	var sf StackFacts
	if _, ok := a.st.facts(id, "portainer", &sf); ok && as.Kind == "stack" {
		v.Stack = &sf
	}
	v.Impact = a.impactRows(a.st.impact(as.Name), 0, nil)
	v.Ignored = a.st.ignoredFor(as.ID)
	a.st.facts(as.ID, "images", &v.Images)
	v.Console = a.consoleKind(as)
	if v.Console == "" {
		v.ConsoleWhy = a.consoleWhy(as)
	}
	if as.Parent != "" {
		v.Needs = a.impactRows([]*Impact{{Asset: as.Parent, Why: "runs on"}}, 0, v.Needs)
	}
	for _, e := range a.st.edges() {
		if strings.EqualFold(e.Asset, as.Name) {
			v.Needs = a.impactRows([]*Impact{{Asset: e.On, Why: e.Why, Detail: e.Detail}}, 0, v.Needs)
		}
	}
	a.render(w, r, "asset", "assets", v)
}

func (a *App) assetPost(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	as, ok := a.st.assetByID(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	to := r.FormValue("back")
	if to != "/assets" {
		to = fmt.Sprintf("/assets/%d", id)
	}
	switch r.FormValue("do") {
	case "tier":
		tier := r.FormValue("tier")
		if tierLabel[tier] == "" {
			back(w, r, to, "err", "Unknown tier.")
			return
		}
		_, _ = a.st.exec(`UPDATE assets SET tier=? WHERE id=?`, tier, id)
		a.st.redue()
		back(w, r, to, "ok", as.Name+" is now "+tierLabel[tier]+".")
	case "maint":
		days, _ := strconv.Atoi(r.FormValue("days"))
		if days < 1 || days > 90 {
			back(w, r, to, "err", "Pick 1 to 90 days.")
			return
		}
		_, _ = a.st.exec(`UPDATE assets SET maint_from=?, maint_until=?, maint_note=? WHERE id=?`, now(), now()+int64(days)*86400, trunc(r.FormValue("note"), 200), id)
		back(w, r, to, "ok", "Maintenance set.")
	case "endmaint":
		_, _ = a.st.exec(`UPDATE assets SET maint_from=0, maint_until=0, maint_note='' WHERE id=?`, id)
		back(w, r, to, "ok", "Maintenance ended.")
	case "hide":
		_, _ = a.st.exec(`UPDATE assets SET hidden=1 WHERE id=?`, id)
		back(w, r, "/assets", "ok", as.Name+" is hidden and no longer counted.")
	case "show":
		_, _ = a.st.exec(`UPDATE assets SET hidden=0 WHERE id=?`, id)
		back(w, r, to, "ok", as.Name+" is counted again.")
	default:
		back(w, r, to, "err", "Unknown action.")
	}
}

func (a *App) riskPost(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	f := a.st.findings(`f.id=?`, id)
	if len(f) == 0 {
		http.NotFound(w, r)
		return
	}
	to := fmt.Sprintf("/assets/%d", f[0].AssetID)
	days, _ := strconv.Atoi(r.FormValue("days"))
	if days < 1 {
		back(w, r, to, "err", "Pick how many days.")
		return
	}
	if err := a.st.acceptRisk(id, strings.TrimSpace(r.FormValue("reason")), now()+int64(days)*86400); err != nil {
		back(w, r, to, "err", err.Error())
		return
	}
	back(w, r, to, "ok", "Risk accepted.")
}

// ReviewRow is a review item with the text its Copy buttons copy.
type ReviewRow struct {
	ReviewItem
	Detail, Prompt string
}

func (a *App) reviewDecide(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := a.st.decideReview(id, r.FormValue("decision"), r.FormValue("note")); err != nil {
		http.Redirect(w, r, "/?err="+url.QueryEscape(err.Error())+"#review", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/#review", http.StatusSeeOther)
}

func (a *App) reviewAccept(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	_ = a.st.acceptReview(id)
	http.Redirect(w, r, "/#review", http.StatusSeeOther)
}

// ---- policy ----

type PolicyView struct {
	P          Policy
	Severities []string
	Tiers      []string
	Labels     map[string]string
	SevLabels  map[string]string
	Posture    Posture
}

func (a *App) policyPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "policy", "policy", PolicyView{P: a.st.policy(), Severities: severities, Tiers: tiers, Labels: tierLabel, SevLabels: severityLabel, Posture: a.st.posture(now())})
}

func (a *App) policyPost(w http.ResponseWriter, r *http.Request) {
	p := a.st.policy()
	for _, s := range severities {
		for _, t := range tiers {
			v := strings.TrimSpace(r.FormValue("w_" + s + "_" + t))
			if v == "" {
				p.Windows[s][t] = 0
				continue
			}
			d, err := strconv.Atoi(v)
			if err != nil || d < 0 || d > 365 {
				back(w, r, "/policy", "err", "Windows are whole days from 0 to 365.")
				return
			}
			p.Windows[s][t] = d
		}
	}
	for _, t := range tiers {
		f, err := strconv.ParseFloat(r.FormValue("weight_"+t), 64)
		if err != nil || f < 0 || f > 10 {
			back(w, r, "/policy", "err", "Weights are numbers from 0 to 10.")
			return
		}
		p.Weights[t] = f
	}
	if h, err := strconv.Atoi(r.FormValue("silent")); err == nil && h >= 1 && h <= 24*14 {
		p.SilentHours = h
	}
	if _, err := parseClock(r.FormValue("muster")); err == nil {
		p.MusterTime = strings.TrimSpace(r.FormValue("muster"))
	}
	if d, err := strconv.Atoi(r.FormValue("maxrisk")); err == nil && d >= 1 && d <= 365 {
		p.MaxRiskDays = d
	}
	if d, err := strconv.Atoi(r.FormValue("backup")); err == nil && d >= 1 && d <= 90 {
		p.BackupDays = d
	}
	a.st.setJSON("policy", p)
	a.st.redue()
	back(w, r, "/policy", "ok", "Policy saved. Due dates were recalculated.")
}

// ---- settings ----

type SettingsView struct {
	Devices     []Device
	Pair        *PairStart
	Tether      tetherStatus
	Tokens      []APIToken
	NewToken    string
	Host        string
	Wiki        WikiSync
	HasWiki     bool
	Conns       []Conn
	PubKey      string
	Install     string
	Sessions    []SessionView
	History     []ConsoleLog
	App         AppRelease
	HasApp      bool
	Join        string
	JoinWindows string
	JoinTier    string
	JoinExpires int64
	Tiers       []string
	Labels      map[string]string
}

func (a *App) settingsPage(w http.ResponseWriter, r *http.Request) {
	a.renderSettings(w, r, "")
}

func (a *App) renderSettings(w http.ResponseWriter, r *http.Request, newToken string) {
	a.renderSettingsWith(w, r, newToken, nil)
}

func (a *App) renderSettingsWith(w http.ResponseWriter, r *http.Request, newToken string, pair *PairStart) {
	v := SettingsView{Devices: a.devices(), Pair: pair, Tether: a.tether.status(), Conns: a.st.conns(), Tiers: tiers, Labels: tierLabel, Tokens: a.st.tokens(), NewToken: newToken, Host: r.Host}
	v.HasWiki = a.st.getJSON("wiki_sync", &v.Wiki)
	if s, err := sshSigner(a.cfg.StateDir); err == nil {
		v.PubKey = strings.TrimSpace(string(sshAuthorizedKey(s))) + " muster"
		v.Install = hostInstall(v.PubKey)
	}
	v.App, _, v.HasApp = latestApp(a.cfg)
	v.Sessions, v.History = a.console.list(), a.st.consoleHistory(12)
	if j, err := a.st.currentJoin(false, ""); err == nil {
		v.Join, v.JoinWindows, v.JoinTier, v.JoinExpires = a.joinCommand(r, j), a.joinCommandWindows(r, j), j.Tier, j.Expires
	}
	a.render(w, r, "settings", "settings", v)
}

func (a *App) connAdd(w http.ResponseWriter, r *http.Request) {
	c := Conn{Kind: r.FormValue("kind"), Name: strings.TrimSpace(r.FormValue("name")), Tier: r.FormValue("tier"),
		Folder: strings.TrimSpace(r.FormValue("folder")), Out: strings.TrimSpace(r.FormValue("out")), Vault: strings.TrimSpace(r.FormValue("vault")),
		Host: strings.TrimSpace(r.FormValue("host")), User: strings.TrimSpace(r.FormValue("user")),
		URL: strings.TrimSpace(r.FormValue("url")), TokenID: strings.TrimSpace(r.FormValue("token_id")), Secret: strings.TrimSpace(r.FormValue("secret"))}
	c.Port, _ = strconv.Atoi(r.FormValue("port"))
	if tierLabel[c.Tier] == "" {
		c.Tier = ""
	}
	if err := c.validate(); err != nil {
		back(w, r, "/settings", "err", err.Error())
		return
	}
	id, err := a.st.saveConn(c)
	if err != nil {
		back(w, r, "/settings", "err", "Couldn't save: a connection with that name may already exist.")
		return
	}
	c.ID = id
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := a.runConn(ctx, c); err != nil {
		back(w, r, "/settings", "err", c.Name+" was saved, but the first check failed: "+err.Error())
		return
	}
	back(w, r, "/settings", "ok", c.Name+" is connected.")
}

func (a *App) connRun(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	c, ok := a.st.conn(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !a.running.TryLock(id) {
		back(w, r, "/settings", "err", c.Name+" is already running.")
		return
	}
	defer a.running.Unlock(id)
	if err := a.runConn(r.Context(), c); err != nil {
		back(w, r, "/settings", "err", c.Name+": "+err.Error())
		return
	}
	back(w, r, "/settings", "ok", c.Name+" checked.")
}

func (a *App) connDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if c, ok := a.st.conn(id); ok && r.FormValue("confirm") == c.Name {
		a.st.deleteConn(id)
		back(w, r, "/settings", "ok", c.Name+" was removed. Its assets stay until you hide them.")
		return
	}
	back(w, r, "/settings", "err", "Type the connection's name to remove it.")
}

func hmacEqual(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func sshAuthorizedKey(s ssh.Signer) []byte { return ssh.MarshalAuthorizedKey(s.PublicKey()) }

// ---- glance ----

type Meter struct {
	Pct   float64
	Width string // CSS width
	Bad   bool   // 90% or more: the only time a meter is colored
	Text  string
}

func meter(pct float64, text string) *Meter {
	if pct < 0 {
		pct = 0
	}
	return &Meter{Pct: pct, Width: fmt.Sprintf("%.0f%%", math.Min(100, pct)), Bad: pct >= 90, Text: text}
}

type GlanceRow struct {
	Asset      Asset
	State      string
	CPU, Mem   *Meter
	Disk       *Meter
	DiskName   string
	Load       string
	Containers string
	Sessions   int
	Failed     int
	Ports      int
	Uptime     string
	GPU        string
	Silent     bool
}

type GlanceView struct {
	Rows      []GlanceRow
	Sessions  []GlanceSession
	Failed    []GlanceFailed
	Served    []GlanceServed
	Listeners int
}

type GlanceSession struct {
	Asset string
	S     Session
}

type GlanceFailed struct{ Asset, Unit string }

type GlanceServed struct {
	Asset string
	ID    int64
	Ports []string
}

func (a *App) glancePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("view") == "connections" {
		a.render(w, r, "connections", "glance", a.connectionsView(r.URL.Query().Get("by")))
		return
	}
	a.render(w, r, "glance", "glance", a.glance())
}

// ConnGroup is one heading of the Connections view and its sockets.
type ConnGroup struct {
	Name string
	Rows []Socket
}

type ConnectionsView struct {
	By     string // device, port or protocol
	Groups []ConnGroup
	Total  int
	Wide   int // reachable beyond the host
}

func (a *App) connectionsView(by string) ConnectionsView {
	if by != "port" && by != "protocol" {
		by = "device"
	}
	v := ConnectionsView{By: by}
	idx := map[string]int{}
	for _, so := range a.st.sockets() {
		v.Total++
		if so.Reach != "this host only" {
			v.Wide++
		}
		key := so.Asset
		switch by {
		case "port":
			key = fmt.Sprintf("%d/%s", so.Port, so.Proto)
		case "protocol":
			key = strings.ToUpper(so.Proto)
		}
		i, ok := idx[key]
		if !ok {
			i = len(v.Groups)
			idx[key] = i
			v.Groups = append(v.Groups, ConnGroup{Name: key})
		}
		v.Groups[i].Rows = append(v.Groups[i].Rows, so)
	}
	if by == "port" {
		sort.SliceStable(v.Groups, func(i, j int) bool { return v.Groups[i].Rows[0].Port < v.Groups[j].Rows[0].Port })
	}
	return v
}

func (a *App) mapJSON(w http.ResponseWriter, r *http.Request) {
	n, e := a.st.mapGraph()
	if e == nil {
		e = []MapEdge{}
	}
	jsonOut(w, 200, map[string]any{"nodes": n, "edges": e, "sockets": a.st.sockets()})
}

func (a *App) glance() GlanceView {
	t := now()
	p := a.st.posture(t)
	var v GlanceView
	for _, ac := range p.Assets {
		as := ac.Asset
		row := GlanceRow{Asset: as, State: ac.State, Silent: ac.State == "silent"}
		var hf HostFacts
		var gf GuestFacts
		var nf NodeFacts
		hasH, hasG, hasN := false, false, false
		if _, ok := a.st.facts(as.ID, "ssh", &hf); ok && hf.CPUs > 0 {
			hasH = true
		}
		if _, ok := a.st.facts(as.ID, "proxmox", &gf); ok {
			hasG = true
		}
		if _, ok := a.st.facts(as.ID, "pvenode", &nf); ok {
			hasN = true
		}
		switch {
		case hasH:
			row.CPU = meter(hf.CPUPct(), fmt.Sprintf("%.0f%%", hf.CPUPct()))
			row.Mem = meter(hf.MemPct(), fmt.Sprintf("%.0f%% of %s", hf.MemPct(), gib(hf.MemTotal*1024)))
			if d, ok := hf.FullestDisk(); ok {
				row.Disk, row.DiskName = meter(d.Pct(), fmt.Sprintf("%.0f%%", d.Pct())), d.Mount
			}
			if len(hf.Load) == 3 {
				row.Load = fmt.Sprintf("%.2f / %d", hf.Load[1], hf.CPUs)
			}
			if len(hf.Containers) > 0 {
				row.Containers = fmt.Sprintf("%d of %d", hf.Running(), len(hf.Containers))
			}
			row.Sessions, row.Failed, row.Ports, row.GPU = len(hf.Sessions), len(hf.ServicesFailed), len(hf.Listeners), hf.GPUText()
			row.Uptime = span(hf.Uptime)
			for _, s := range hf.Sessions {
				v.Sessions = append(v.Sessions, GlanceSession{as.Name, s})
			}
			for _, u := range hf.ServicesFailed {
				v.Failed = append(v.Failed, GlanceFailed{as.Name, u})
			}
			var ports []string
			for _, l := range hf.Listeners {
				if l.Public() && !(l.Proto == "udp" && (l.Port == "68" || l.Port == "546")) {
					p := l.Port
					if l.Proc != "" {
						p += " " + l.Proc
					}
					if l.Proto == "udp" {
						p += " (udp)"
					}
					ports = append(ports, p)
				}
			}
			if len(ports) > 0 {
				v.Served = append(v.Served, GlanceServed{Asset: as.Name, ID: as.ID, Ports: ports})
				v.Listeners += len(ports)
			}
		case hasN:
			row.CPU = meter(nf.CPUPct, fmt.Sprintf("%.0f%%", nf.CPUPct))
			row.Mem = meter(nf.MemPct, fmt.Sprintf("%.0f%% of %s", nf.MemPct, gib(nf.MaxMem)))
			row.Uptime = span(nf.Uptime)
		case hasG:
			row.CPU = meter(gf.CPUPct, fmt.Sprintf("%.0f%% of %.0f cores", gf.CPUPct, gf.Cores))
			row.Mem = meter(gf.MemPct, fmt.Sprintf("%.0f%% of %s", gf.MemPct, gib(gf.MaxMem)))
			row.Uptime = span(gf.Uptime)
		default:
			var nas NASFacts
			if _, ok := a.st.facts(as.ID, "truenas", &nas); ok && as.Kind != "app" && len(nas.Pools) > 0 {
				best := nas.Pools[0]
				for _, pl := range nas.Pools {
					if pl.Pct() > best.Pct() {
						best = pl
					}
				}
				row.Disk, row.DiskName = meter(best.Pct(), fmt.Sprintf("%.0f%% of %s", best.Pct(), gib(best.Size))), best.Name
			} else {
				continue
			}
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}

func gib(bytes int64) string {
	g := float64(bytes) / (1 << 30)
	switch {
	case g >= 1024:
		return fmt.Sprintf("%.1f TiB", g/1024)
	case g >= 10:
		return fmt.Sprintf("%.0f GiB", g)
	default:
		return fmt.Sprintf("%.1f GiB", g)
	}
}

func (a *App) tokenAdd(w http.ResponseWriter, r *http.Request) {
	tok, err := a.st.createToken(r.FormValue("name"), r.FormValue("access"))
	if err != nil {
		back(w, r, "/settings#tokens", "err", err.Error())
		return
	}
	// shown once, on this response only
	a.renderSettings(w, r, tok)
}

func (a *App) tokenRevoke(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	a.st.revokeToken(id)
	back(w, r, "/settings#tokens", "ok", "Token revoked.")
}

func (a *App) pairPost(w http.ResponseWriter, r *http.Request) {
	p, err := a.startPairing(r)
	if err != nil {
		back(w, r, "/settings#phones", "err", err.Error())
		return
	}
	a.renderSettingsWith(w, r, "", &p)
}

func (a *App) deviceRemove(w http.ResponseWriter, r *http.Request) {
	a.removeDevice(r.PathValue("id"))
	back(w, r, "/settings#phones", "ok", "Phone removed.")
}

func (a *App) tetherPost(w http.ResponseWriter, r *http.Request) {
	on := r.FormValue("on") == "1"
	if on {
		a.st.set("tether_on", "1")
	} else {
		a.st.set("tether_on", "")
	}
	a.tether.set(on)
	msg := "Reach from anywhere is off."
	if on {
		msg = "Reach from anywhere is starting."
	}
	back(w, r, "/settings#phones", "ok", msg)
}

// backupDownload sends a backup bundle to the signed-in owner. It holds every
// secret Muster keeps, so it is a POST (same-origin checked) and never cached.
func (a *App) backupDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="muster-`+time.Now().Format("20060102-1504")+`.tar.gz"`)
	w.Header().Set("Cache-Control", "no-store")
	if err := writeBackup(a.cfg, w); err != nil {
		log.Printf("backup download: %v", err)
	}
}

func (a *App) joinNew(w http.ResponseWriter, r *http.Request) {
	if _, err := a.st.currentJoin(true, r.PostFormValue("tier")); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings#hosts", http.StatusSeeOther)
}

func (a *App) hostSignin(w http.ResponseWriter, r *http.Request) {
	port, _ := strconv.Atoi(r.FormValue("port"))
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Minute)
	defer cancel()
	res, err := a.bootstrapHost(ctx, HostLogin{Address: r.FormValue("address"), Port: port, User: r.FormValue("user"), Password: r.FormValue("password"), Name: r.FormValue("name"), Tier: r.FormValue("tier")})
	if err != nil {
		http.Redirect(w, r, "/settings?err="+url.QueryEscape(err.Error())+"#hosts", http.StatusSeeOther)
		return
	}
	msg := res.Name + " added. " + res.Check + "."
	if res.Console != "" {
		msg += " Console on for " + res.Console + "."
	}
	http.Redirect(w, r, "/settings?ok="+url.QueryEscape(msg)+"#hosts", http.StatusSeeOther)
}

func (a *App) assetCheckUpdates(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	as, ok := a.st.assetByID(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	list := a.checkImages(ctx, true, as.Name, r.FormValue("container"))
	http.Redirect(w, r, fmt.Sprintf("/assets/%d?ok=%s", id, url.QueryEscape(updateSummary(list))), http.StatusSeeOther)
}

// UpdatesPage is the web's Updates page: the `updates` tool's answer.
type UpdatesPage struct {
	Waiting []UpdateItem
	Can     int
	Running *struct{ Steps []Action }
	Recent  []Action
}

func (a *App) updatesPage(w http.ResponseWriter, r *http.Request) {
	v := a.updatesView()
	p := UpdatesPage{Waiting: v["waiting"].([]UpdateItem), Can: v["can"].(int), Recent: v["recent"].([]Action)}
	if run, ok := v["running"].(map[string]any); ok {
		p.Running = &struct{ Steps []Action }{Steps: run["steps"].([]Action)}
	}
	a.render(w, r, "updates", "updates", p)
}

func (a *App) updatesRun(w http.ResponseWriter, r *http.Request) {
	in := Args{"asset": r.FormValue("asset"), "kind": r.FormValue("kind"), "target": r.FormValue("target")}
	if r.FormValue("all") == "1" {
		in["all"] = true
	}
	if _, err := a.callTool(withSource(r.Context(), "the web"), "update", in, true); err != nil {
		http.Redirect(w, r, "/updates?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/updates", http.StatusSeeOther)
}

func (a *App) updatesRollback(w http.ResponseWriter, r *http.Request) {
	if _, err := a.callTool(withSource(r.Context(), "the web"), "rollback", Args{"action_id": int(parseID(r.FormValue("id")))}, true); err != nil {
		http.Redirect(w, r, "/updates?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/updates?ok="+url.QueryEscape("Rolling back"), http.StatusSeeOther)
}

func (a *App) checkAllUpdates(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	list := a.checkImages(ctx, true, "", "")
	http.Redirect(w, r, "/?ok="+url.QueryEscape(updateSummary(list)), http.StatusSeeOther)
}

func updateSummary(list []ImageStatus) string {
	n, unknown := 0, 0
	for _, s := range list {
		switch s.Status {
		case "available":
			n++
		case "unknown":
			unknown++
		}
	}
	msg := fmt.Sprintf("Checked %d containers: %d with a newer image", len(list), n)
	if unknown > 0 {
		msg += fmt.Sprintf(", %d couldn't be checked", unknown)
	}
	return msg + "."
}
