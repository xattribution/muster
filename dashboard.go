package main

// The dashboard: one call with what the Home screen shows at a glance.

import (
	"sort"
	"strings"
)

type DashBusy struct {
	Asset string  `json:"asset"`
	CPU   float64 `json:"cpu_pct"`
	Mem   float64 `json:"memory_pct"`
	Disk  float64 `json:"disk_pct"`
	Top   string  `json:"top"` // which of the three is highest
}

type DashDue struct {
	Asset    string `json:"asset"`
	Title    string `json:"title"`
	Due      string `json:"due"`
	Overdue  bool   `json:"overdue"`
	Severity string `json:"severity"`
}

type Dashboard struct {
	Posture      float64          `json:"posture"`
	In           int              `json:"in_policy"`
	Out          int              `json:"out_of_policy"`
	Silent       int              `json:"not_answering"`
	Maint        int              `json:"in_maintenance"`
	NextMuster   string           `json:"next_muster"`
	Musters      []map[string]any `json:"musters"`
	Overdue      int              `json:"overdue"`
	DueSoon      int              `json:"due_soon"` // within 72 hours
	Open         int              `json:"open"`
	SecurityPkgs int              `json:"security_updates"`
	OtherPkgs    int              `json:"other_updates"`
	Images       int              `json:"image_updates"`
	Hosts        int              `json:"hosts"`
	Running      int              `json:"containers_running"`
	Containers   int              `json:"containers"`
	Review       int              `json:"review"`
	Flagged      int              `json:"flagged"`
	Sources      int              `json:"sources"`
	Failing      []string         `json:"failing_sources"`
	Busiest      []DashBusy       `json:"busiest"`
	ComingUp     []DashDue        `json:"coming_up"`
}

func (a *App) dashboard() Dashboard {
	t := now()
	p := a.st.posture(t)
	d := Dashboard{Posture: round1(p.Value), In: p.In, Out: p.Out, Silent: p.Silent, Maint: p.Maint,
		NextMuster: ts(nextMuster(clock(), a.st.policy()).Unix()), Musters: []map[string]any{}, Failing: []string{}, Busiest: []DashBusy{}, ComingUp: []DashDue{}}
	for _, m := range a.st.musters(30) {
		d.Musters = append(d.Musters, map[string]any{"day": m.Day, "posture": round1(m.Value)})
	}
	for _, f := range a.st.findings(`f.closed=0 AND a.hidden=0`) {
		d.Open++
		switch {
		case f.Overdue(t):
			d.Overdue++
		case f.Due > t && f.Due-t <= 72*3600 && !f.Excepted:
			d.DueSoon++
		}
		if strings.HasPrefix(f.Key, "img:") {
			d.Images++
		}
		if f.Due > 0 && !f.Excepted {
			d.ComingUp = append(d.ComingUp, DashDue{Asset: f.Asset, Title: f.Title, Due: ts(f.Due), Overdue: f.Overdue(t), Severity: f.Severity})
		}
	}
	sort.Slice(d.ComingUp, func(i, j int) bool { return d.ComingUp[i].Due < d.ComingUp[j].Due })
	if len(d.ComingUp) > 6 {
		d.ComingUp = d.ComingUp[:6]
	}
	for _, as := range a.st.assets() {
		var hf HostFacts
		if _, ok := a.st.facts(as.ID, "ssh", &hf); ok {
			d.Hosts++
			d.SecurityPkgs += len(hf.Security)
			d.OtherPkgs += hf.Pending - len(hf.Security)
			if hf.CPUs > 0 {
				b := DashBusy{Asset: as.Name, CPU: round1(hf.CPUPct()), Mem: round1(hf.MemPct())}
				if dk, ok := hf.FullestDisk(); ok {
					b.Disk = round1(dk.Pct())
				}
				b.Top = "cpu"
				if b.Mem >= b.CPU && b.Mem >= b.Disk {
					b.Top = "memory"
				} else if b.Disk >= b.CPU && b.Disk >= b.Mem {
					b.Top = "disk"
				}
				d.Busiest = append(d.Busiest, b)
			}
		}
		for _, c := range a.st.containersOf(as) {
			d.Containers++
			if c.State == "running" {
				d.Running++
			}
		}
	}
	peak := func(b DashBusy) float64 { return max(b.CPU, b.Mem, b.Disk) }
	sort.Slice(d.Busiest, func(i, j int) bool { return peak(d.Busiest[i]) > peak(d.Busiest[j]) })
	if len(d.Busiest) > 4 {
		d.Busiest = d.Busiest[:4]
	}
	for _, r := range a.st.reviewItems() {
		d.Review++
		if r.Flagged {
			d.Flagged++
		}
	}
	for _, c := range a.st.conns() {
		d.Sources++
		if c.LastErr != "" {
			d.Failing = append(d.Failing, c.Name)
		}
	}
	return d
}
