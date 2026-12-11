package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestSeedDemo fills a state folder with sample data for looking at the UI:
//
//	SEED_DIR=/tmp/mstate go test -run TestSeedDemo .
//	MUSTER_STATE=/tmp/mstate MUSTER_ADDR=127.0.0.1:39417 go run .
//
// then sign in as jared with "correct horse battery". It is skipped without SEED_DIR.
func TestSeedDemo(t *testing.T) {
	dir := os.Getenv("SEED_DIR")
	if dir == "" {
		t.Skip()
	}
	_ = os.MkdirAll(dir, 0o700)
	st, err := openStore(dir + "/muster.db")
	if err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: Config{StateDir: dir}, st: st}
	_ = st.createOwner("jared", "correct horse battery")
	base := time.Now()
	day := 24 * time.Hour
	host := func(name, tier string, back time.Duration, rep string) {
		setClock(base.Add(-back))
		var r Report
		if err := jsonUnmarshal(rep, &r); err != nil {
			t.Fatal(err)
		}
		c := Conn{Kind: "ssh", Name: name, Tier: tier}
		if err := a.applyReport(&c, r); err != nil {
			t.Fatal(err)
		}
	}
	clean := `{"v":1,"os":"Debian GNU/Linux 13 (trixie)","kernel_running":"6.14.11-1-pve","kernel_installed":"6.14.11-1-pve","reboot_required":false,"lists_mtime":0,"unattended":true,"uptime_s":900000,"packages":[],"listening":[{"proto":"tcp","addr":"0.0.0.0:22","proc":"sshd"}],"users":[{"name":"root","uid":0,"keys":""}],"admins":"jared"}`
	reboot := strings.Replace(strings.Replace(clean, `"kernel_running":"6.14.11-1-pve"`, `"kernel_running":"6.14.8-2-pve"`, 1), `"reboot_required":false`, `"reboot_required":true`, 1)
	vps := `{"v":1,"os":"Ubuntu 24.04.3 LTS","kernel_running":"6.8.0-88-generic","kernel_installed":"6.8.0-88-generic","reboot_required":false,"lists_mtime":0,"unattended":true,"uptime_s":400000,"packages":[{"name":"openssh-server","from":"1:9.6p1-3ubuntu13.13","to":"1:9.6p1-3ubuntu13.14","origin":"Ubuntu:24.04/noble-security","security":true},{"name":"tzdata","from":"2025b","to":"2025c","origin":"Ubuntu:24.04/noble-updates","security":false}],"listening":[{"proto":"tcp","addr":"0.0.0.0:22","proc":"sshd"},{"proto":"tcp","addr":"0.0.0.0:443","proc":"docker-proxy"}],"users":[{"name":"root","uid":0,"keys":""}],"admins":"claude"}`
	host("pve1", TierCore, 0, clean)
	host("pve2", TierCore, 18*day, reboot)
	host("public-servr", TierInternet, 2*day, vps)
	host("ubuntu-us-central", TierInternet, 0, clean)
	host("tinbadger-vps", TierInternet, 6*day, vps)
	// everyone reports now, except aivm, which went quiet
	setClock(base)
	for _, n := range []string{"pve1", "pve2", "public-servr", "ubuntu-us-central", "tinbadger-vps"} {
		as, _ := st.assetByName(n)
		st.markSeen(as.ID)
	}
	// a new listener on public-servr since its baseline
	setClock(base.Add(-3 * time.Hour))
	var r Report
	_ = jsonUnmarshal(strings.Replace(vps, `"listening":[`, `"listening":[{"proto":"tcp","addr":"0.0.0.0:47219","proc":"dispatcharr"},`, 1), &r)
	c := Conn{Kind: "ssh", Name: "public-servr", Tier: TierInternet}
	_ = a.applyReport(&c, r)
	setClock(base)
	guest := func(name, node string, vmid int, last time.Duration, seen time.Duration) {
		setClock(base.Add(-seen))
		as, _ := st.ensureAsset(name, "vm", fmt.Sprintf("VM %d on %s", vmid, node), "", node)
		st.markSeen(as.ID)
		var specs []Spec
		lb := base.Add(-last).Unix()
		if last > 7*day {
			specs = []Spec{{Key: "backup", Category: "backup", Severity: "hygiene", Title: "Backup past target", Detail: "last good backup " + time.Unix(lb, 0).Format("Mon 02 Jan"), Released: lb + 7*86400}}
		}
		_ = st.Reconcile(as, "proxmox", specs)
		st.saveFacts(as.ID, "proxmox", GuestFacts{VMID: vmid, Node: node, Type: "qemu", LastBackup: lb, Backups: 7})
	}
	guest("aivm", "pve2", 214, 9*day, 61*time.Hour)
	guest("docker", "pve1", 150, 6*time.Hour, 0)
	guest("home-assistant", "pve1", 120, 5*time.Hour, 0)
	setClock(base)
	nas, _ := st.ensureAsset("truenas", "truenas", "TrueNAS 25.10.0", TierCore, "")
	st.markSeen(nas.ID)
	_ = st.Reconcile(nas, "truenas", []Spec{{Key: "release", Category: "packages", Severity: "medium", Title: "TrueNAS release update", Detail: "25.10.0 → 25.10.1", Released: base.Add(-11 * day).Unix()}})
	st.saveFacts(nas.ID, "truenas", NASFacts{Version: "25.10.0", NewVer: "25.10.1", Apps: 5, ReplTasks: 1, LastRepl: base.Add(-2 * day).Unix()})
	app := func(name string, upd bool, back time.Duration, tier string) {
		as, _ := st.ensureAsset(name, "app", "TrueNAS app", tier, "truenas")
		st.markSeen(as.ID)
		var specs []Spec
		if upd {
			specs = []Spec{{Key: "app:update", Category: "app", Severity: "medium", Title: "App update available", Detail: "running v2.3.1", Released: base.Add(-back).Unix()}}
		}
		_ = st.Reconcile(as, "truenas", specs)
		st.saveFacts(as.ID, "truenas", AppFacts{Version: "v2.3.1", State: "RUNNING", Upgrade: upd, Host: "truenas"})
	}
	app("immich", true, 26*day, TierInternet)
	app("nextcloud", false, 0, TierInternet)
	app("jellyfin", true, 69*day, TierInternal)
	app("arr-stack", false, 0, TierInternal)
	// two weeks of musters
	vals := []float64{98, 98, 98, 98, 95, 95, 98, 98, 98, 96, 96, 91, 91, 88}
	for i, v := range vals {
		at := base.Add(-time.Duration(len(vals)-1-i) * day)
		_, _ = st.exec(`INSERT OR REPLACE INTO musters(day, ts, value, inputs) VALUES(?,?,?,'{}')`, at.Format("2006-01-02"), at.Unix(), v)
	}
	clock = time.Now
	st.db.Close()
}
