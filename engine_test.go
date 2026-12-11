package main

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := openStore(filepath.Join(t.TempDir(), "muster.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.db.Close(); clock = time.Now })
	return st
}

func setClock(at time.Time) { clock = func() time.Time { return at } }

func near(a, b float64) bool { return math.Abs(a-b) < 0.05 }

// The simulated week from DESIGN.md section 6: 15 assets (weights 5x3, 5x2, 5x1).
// Posture must change exactly four times, each time because a window ended, a fix
// landed, or an asset went silent past the limit. Drift and fixes inside their
// windows must never move it.
func TestSimulatedWeek(t *testing.T) {
	st := testStore(t)
	start := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC) // a Sunday
	setClock(start.Add(-80 * 24 * time.Hour))
	names := map[string]string{
		"tinbadger-vps": TierInternet, "public-servr": TierInternet, "ubuntu-us-central": TierInternet, "immich": TierInternet, "nextcloud": TierInternet,
		"pve1": TierCore, "pve2": TierCore, "truenas": TierCore, "craftynetworks": TierCore, "home-assistant": TierCore,
		"aivm": TierInternal, "jellyfin": TierInternal, "arr-stack": TierInternal, "dispatcharr": TierInternal, "portainer": TierInternal,
	}
	assets := map[string]Asset{}
	for n, tier := range names {
		a, err := st.ensureAsset(n, "host", "", tier, "")
		if err != nil {
			t.Fatal(err)
		}
		assets[n] = a
	}
	day := int64(86400)
	report := func(name, source string, specs ...Spec) {
		if err := st.Reconcile(assets[name], source, specs); err != nil {
			t.Fatal(err)
		}
	}
	h := func(d, hour int) time.Time { return start.Add(time.Duration(d*24+hour) * time.Hour) }

	// Before the week: a medium flaw on jellyfin, released 70 days ago (60-day window).
	setClock(start)
	report("jellyfin", "app", Spec{Key: "app:update", Category: "app", Severity: "medium", Title: "Medium flaw", Released: start.Unix() - 70*day})
	// pve2's kernel fix waits on a reboot; high on core is 14 days, so it goes overdue Wed 00:00.
	report("pve2", "ssh", Spec{Key: "reboot", Category: "reboot", Severity: "high", Title: "Reboot for kernel fix", Released: h(3, 0).Unix() - 14*day})

	aivmOff := func(at time.Time) bool { return !at.Before(h(2, 14)) && at.Before(h(5, 10)) }
	var values []float64
	changes := 0
	for hour := 0; hour < 7*24; hour++ {
		at := start.Add(time.Duration(hour) * time.Hour)
		setClock(at)
		for n, a := range assets {
			if n == "aivm" && aivmOff(at) {
				continue
			}
			st.markSeen(a.ID)
		}
		switch at {
		case h(1, 10): // drift: two new listening ports, accepted at 20:00
			st.ObserveDrift(assets["truenas"], []string{"port"}, []Drift{{"port", "tcp/22", "ssh"}})
			st.ObserveDrift(assets["truenas"], []string{"port"}, []Drift{{"port", "tcp/22", "ssh"}, {"port", "tcp/47219", "new"}, {"port", "tcp/47220", "new"}})
		case h(2, 2): // a high flaw on immich with a fix: 7-day window
			report("immich", "app", Spec{Key: "app:update", Category: "app", Severity: "high", Title: "App update, high"})
		case h(4, 6): // KEV on the NPM image: 2-day window
			report("tinbadger-vps", "docker", Spec{Key: "img:npm", Category: "app", Severity: "kev", Title: "KEV, NPM image"})
		case h(5, 20): // both fixed inside their windows
			report("immich", "app")
			report("tinbadger-vps", "docker")
		case h(6, 12): // pve2 rebooted
			report("pve2", "ssh")
		}
		v := st.posture(at.Unix()).Value
		if len(values) > 0 && !near(v, values[len(values)-1]) {
			changes++
		}
		values = append(values, v)
	}
	if changes != 4 {
		t.Fatalf("posture changed %d times, want 4: %v", changes, values)
	}
	check := func(d, hour int, want float64) {
		t.Helper()
		if v := values[d*24+hour]; !near(v, want) {
			t.Errorf("day %d %02d:00: posture %.2f, want %.2f", d, hour, v, want)
		}
	}
	check(0, 12, 98.33) // jellyfin half credit
	check(1, 11, 98.33) // drift changes nothing
	check(3, 1, 91.67)  // pve2 overdue
	check(4, 15, 88.33) // aivm silent 48 h, no maintenance entry
	check(5, 11, 91.67) // aivm reported again
	check(6, 13, 98.33) // pve2 rebooted
	if n := len(st.reviewItems()); n != 2 {
		t.Errorf("review has %d items, want 2", n)
	}
}

func TestCreditRules(t *testing.T) {
	st := testStore(t)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	setClock(t0)
	a, _ := st.ensureAsset("web", "host", "", TierInternet, "")
	b, _ := st.ensureAsset("nas", "host", "", TierCore, "")
	st.markSeen(a.ID)
	st.markSeen(b.ID)
	if v := st.posture(now()).Value; v != 100 {
		t.Fatalf("clean lab: %v", v)
	}
	// a low flaw on web, released 100 days ago: 90-day window, so overdue: half credit
	_ = st.Reconcile(a, "ssh", []Spec{{Key: "pkg:x", Category: "packages", Severity: "low", Title: "x", Released: now() - 100*86400}})
	if v := st.posture(now()).Value; !near(v, 100*(3*0.5+2)/5) {
		t.Fatalf("low overdue: %v", v)
	}
	// a critical flaw released 4 days ago on internet-facing (3 days): no credit
	_ = st.Reconcile(a, "ssh", []Spec{{Key: "pkg:x", Category: "packages", Severity: "low", Title: "x", Released: now() - 100*86400},
		{Key: "pkg:y", Category: "packages", Severity: "critical", Title: "y", Released: now() - 4*86400}})
	if v := st.posture(now()).Value; !near(v, 40) {
		t.Fatalf("critical overdue: %v", v)
	}
	// an accepted risk on both brings it back
	for _, f := range st.findings(`f.closed=0`) {
		if err := st.acceptRisk(f.ID, "vendor fix pending", now()+10*86400); err != nil {
			t.Fatal(err)
		}
	}
	if v := st.posture(now()).Value; v != 100 {
		t.Fatalf("accepted risk: %v", v)
	}
	// switching nas off does not help: after 48 h of silence it has no credit
	setClock(t0.Add(49 * time.Hour))
	st.markSeen(a.ID)
	if v := st.posture(now()).Value; !near(v, 60) {
		t.Fatalf("silent nas: %v", v)
	}
	// a maintenance entry takes it out of the count
	_, _ = st.exec(`UPDATE assets SET maint_from=?, maint_until=? WHERE id=?`, now()-3600, now()+3600, b.ID)
	if v := st.posture(now()).Value; v != 100 {
		t.Fatalf("maintenance: %v", v)
	}
	// when maintenance ends without a report, it counts as silent again
	setClock(t0.Add(51 * time.Hour))
	st.markSeen(a.ID)
	if v := st.posture(now()).Value; !near(v, 60) {
		t.Fatalf("maintenance over: %v", v)
	}
}

func TestReconcileKeepsClock(t *testing.T) {
	st := testStore(t)
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	setClock(t0)
	a, _ := st.ensureAsset("h", "host", "", TierCore, "")
	sp := Spec{Key: "pkg:openssl", Category: "packages", Severity: "high", Title: "openssl"}
	_ = st.Reconcile(a, "ssh", []Spec{sp})
	setClock(t0.Add(5 * 24 * time.Hour))
	_ = st.Reconcile(a, "ssh", []Spec{sp}) // seen again: the clock must not restart
	f := st.findings(`f.closed=0`)
	if len(f) != 1 || f[0].Released != t0.Unix() || f[0].Due != t0.Unix()+14*86400 {
		t.Fatalf("clock restarted: %+v", f)
	}
	_ = st.Reconcile(a, "ssh", nil) // fixed
	if n := len(st.findings(`f.closed=0`)); n != 0 {
		t.Fatalf("still open after fix")
	}
	// another source's report never closes this source's findings
	_ = st.Reconcile(a, "ssh", []Spec{sp})
	_ = st.Reconcile(a, "proxmox", nil)
	if n := len(st.findings(`f.closed=0`)); n != 1 {
		t.Fatalf("other source closed it")
	}
	// a tier change moves the due date
	_, _ = st.exec(`UPDATE assets SET tier=? WHERE id=?`, TierInternet, a.ID)
	st.redue()
	if f := st.findings(`f.closed=0`); f[0].Due != f[0].Released+7*86400 {
		t.Fatalf("redue: %+v", f[0])
	}
}

func TestNextMuster(t *testing.T) {
	p := defaultPolicy()
	loc := time.FixedZone("HST", -10*3600)
	at := nextMuster(time.Date(2026, 12, 11, 5, 59, 0, 0, loc), p)
	if at.Hour() != 6 || at.Day() != 11 {
		t.Fatalf("got %v", at)
	}
	at = nextMuster(time.Date(2026, 12, 11, 6, 0, 0, 0, loc), p)
	if at.Day() != 12 {
		t.Fatalf("got %v", at)
	}
}
