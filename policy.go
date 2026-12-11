package main

import (
	"fmt"
	"strings"
	"time"
)

// Tiers, in weight order. An asset's tier sets its weight and its fix windows.
const (
	TierInternet = "internet"
	TierCore     = "core"
	TierInternal = "internal"
)

var tiers = []string{TierInternet, TierCore, TierInternal}

var tierLabel = map[string]string{TierInternet: "Internet-facing", TierCore: "Core infrastructure", TierInternal: "Internal"}

// Severities, most urgent first. Hygiene covers reboots, certificates, key expiry
// and backups past their target.
var severities = []string{"kev", "critical", "high", "medium", "low", "hygiene"}

var severityLabel = map[string]string{"kev": "Known exploited (KEV)", "critical": "Critical", "high": "High", "medium": "Medium", "low": "Low", "hygiene": "Hygiene: reboot, certificate, key expiry, backup"}

// Policy is everything the owner tunes on the Policy page. Windows are days from
// the release of a fix; 0 means the severity is not scored for that tier.
type Policy struct {
	Windows     map[string]map[string]int `json:"windows"` // severity -> tier -> days
	Weights     map[string]float64        `json:"weights"` // tier -> weight
	SilentHours int                       `json:"silent_hours"`
	MusterTime  string                    `json:"muster_time"` // HH:MM, local time
	MaxRiskDays int                       `json:"max_risk_days"`
	BackupDays  int                       `json:"backup_days"` // default backup target
}

func defaultPolicy() Policy {
	return Policy{
		Windows: map[string]map[string]int{
			"kev":      {TierInternet: 2, TierCore: 3, TierInternal: 7},
			"critical": {TierInternet: 3, TierCore: 7, TierInternal: 14},
			"high":     {TierInternet: 7, TierCore: 14, TierInternal: 30},
			"medium":   {TierInternet: 30, TierCore: 30, TierInternal: 60},
			"low":      {TierInternet: 90, TierCore: 90, TierInternal: 0},
			"hygiene":  {TierInternet: 7, TierCore: 7, TierInternal: 14},
		},
		Weights:     map[string]float64{TierInternet: 3, TierCore: 2, TierInternal: 1},
		SilentHours: 48,
		MusterTime:  "06:00",
		MaxRiskDays: 90,
		BackupDays:  7,
	}
}

func (s *Store) policy() Policy {
	p := defaultPolicy()
	var saved Policy
	if s.getJSON("policy", &saved) {
		for sev, row := range saved.Windows {
			for t, d := range row {
				if _, ok := p.Windows[sev]; ok && d >= 0 {
					p.Windows[sev][t] = d
				}
			}
		}
		for t, w := range saved.Weights {
			if w >= 0 {
				p.Weights[t] = w
			}
		}
		if saved.SilentHours > 0 {
			p.SilentHours = saved.SilentHours
		}
		if _, err := parseClock(saved.MusterTime); err == nil {
			p.MusterTime = saved.MusterTime
		}
		if saved.MaxRiskDays > 0 {
			p.MaxRiskDays = saved.MaxRiskDays
		}
		if saved.BackupDays > 0 {
			p.BackupDays = saved.BackupDays
		}
	}
	return p
}

// window returns the fix window for a severity on a tier, and whether it is scored.
func (p Policy) window(severity, tier string) (time.Duration, bool) {
	d := p.Windows[severity][tier]
	if d <= 0 {
		return 0, false
	}
	return time.Duration(d) * 24 * time.Hour, true
}

func (p Policy) weight(tier string) float64 {
	if w, ok := p.Weights[tier]; ok {
		return w
	}
	return 1
}

// parseClock reads HH:MM.
func parseClock(s string) (time.Duration, error) {
	var h, m int
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("use HH:MM")
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute, nil
}

// severeSeverity reports whether an overdue finding of this severity takes all of
// an asset's credit (KEV, critical, high) rather than half.
func severeSeverity(sev string) bool { return sev == "kev" || sev == "critical" || sev == "high" }
