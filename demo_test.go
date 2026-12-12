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
	vps := `{"v":1,"actions":1,"os":"Ubuntu 24.04.3 LTS","kernel_running":"6.8.0-88-generic","kernel_installed":"6.8.0-88-generic","reboot_required":false,"lists_mtime":0,"unattended":true,"uptime_s":400000,"packages":[{"name":"openssh-server","from":"1:9.6p1-3ubuntu13.13","to":"1:9.6p1-3ubuntu13.14","origin":"Ubuntu:24.04/noble-security","security":true},{"name":"tzdata","from":"2025b","to":"2025c","origin":"Ubuntu:24.04/noble-updates","security":false}],"listening":[{"proto":"tcp","addr":"0.0.0.0:22","proc":"sshd"},{"proto":"tcp","addr":"0.0.0.0:443","proc":"docker-proxy"}],"users":[{"name":"root","uid":0,"keys":""}],"admins":"claude"}`
	glance := func(rep, extra string) string { return strings.Replace(rep, `"v":1,`, `"v":1,`+extra+`,`, 1) }
	pveG := `"load":[0.8,1.4,1.2],"cpus":16,"mem_kb":[65800000,30100000],"swap_kb":[8000000,8000000],"disks":[{"mount":"/","fs":"ext4","size_kb":98000000,"used_kb":41000000},{"mount":"/var/lib/vz","fs":"ext4","size_kb":900000000,"used_kb":610000000}],"services_running":61,"services_failed":"","sessions":[{"user":"jared","tty":"pts/0","since":"2026-12-11 07:42","from":"192.168.1.20"}],"logins":[{"user":"jared","from":"192.168.1.20","when":"Thu Dec 11 07:42"},{"user":"claude","from":"192.168.1.20","when":"Wed Dec 10 21:10"}]`
	pve2G := `"load":[3.1,5.6,4.9],"cpus":12,"mem_kb":[131800000,9900000],"swap_kb":[8000000,6100000],"disks":[{"mount":"/","fs":"ext4","size_kb":98000000,"used_kb":62000000}],"services_running":58,"services_failed":"pve-ha-crm.service","sessions":[],"logins":[{"user":"claude","from":"192.168.1.20","when":"Wed Dec 10 21:12"}]`
	pubG := `"load":[0.2,0.3,0.3],"cpus":2,"mem_kb":[4000000,1300000],"swap_kb":[0,0],"disks":[{"mount":"/","fs":"ext4","size_kb":80000000,"used_kb":74500000}],"services_running":34,"services_failed":"","containers":[{"name":"caddy","image":"caddy:2.10","state":"running","status":"Up 4 days","ports":"0.0.0.0:443->443/tcp","compose":"web","version":"2.10.0","image_id":"sha256:4be6c2d1f0a9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d9c8b7a6f5e4d3"},{"name":"dispatcharr","image":"dispatcharr/dispatcharr:latest","state":"running","status":"Up 3 hours","ports":"0.0.0.0:47219->9191/tcp"},{"name":"watchtower","image":"containrrr/watchtower","state":"exited","status":"Exited (0) 2 days ago","ports":""}],"sessions":[],"logins":[]`
	usG := `"load":[0.1,0.1,0.1],"cpus":4,"mem_kb":[8000000,5100000],"swap_kb":[0,0],"disks":[{"mount":"/","fs":"ext4","size_kb":160000000,"used_kb":31000000}],"services_running":29,"services_failed":"","containers":[{"name":"den","image":"ghcr.io/xattribution/den:latest","state":"running","status":"Up 12 days","ports":"127.0.0.1:41870->41870/tcp"}],"sessions":[],"logins":[]`
	tinG := `"load":[0.4,0.5,0.6],"cpus":2,"mem_kb":[2000000,400000],"swap_kb":[1000000,500000],"disks":[{"mount":"/","fs":"ext4","size_kb":40000000,"used_kb":19000000}],"services_running":27,"services_failed":"","sessions":[{"user":"claude","tty":"pts/1","since":"2026-12-11 09:03","from":"100.88.1.4"}],"logins":[]`
	host("pve1", TierCore, 0, glance(clean, pveG))
	host("pve2", TierCore, 18*day, glance(strings.Replace(reboot, `"listening":[`, `"listening":[{"proto":"tcp","addr":"0.0.0.0:8006","proc":"pveproxy"},`, 1), pve2G))
	host("public-servr", TierInternet, 2*day, glance(vps, pubG))
	host("ubuntu-us-central", TierInternet, 0, glance(clean, usG))
	host("tinbadger-vps", TierInternet, 6*day, glance(vps, tinG))
	// everyone reports now, except aivm, which went quiet
	setClock(base)
	for _, n := range []string{"pve1", "pve2", "public-servr", "ubuntu-us-central", "tinbadger-vps"} {
		as, _ := st.assetByName(n)
		st.markSeen(as.ID)
	}
	// a new listener on public-servr since its baseline
	setClock(base.Add(-3 * time.Hour))
	var r Report
	_ = jsonUnmarshal(strings.Replace(glance(vps, pubG), `"listening":[`, `"listening":[{"proto":"tcp","addr":"0.0.0.0:47219","proc":"dispatcharr"},`, 1), &r)
	c := Conn{Kind: "ssh", Name: "public-servr", Tier: TierInternet}
	_ = a.applyReport(&c, r)
	if as, ok := st.assetByName("public-servr"); ok { // caddy has a newer image
		st.saveFacts(as.ID, "images", imageFacts{"caddy": {Asset: "public-servr", Container: "caddy", Image: "caddy:2.10", Status: "available", Current: "2.10.0", Latest: "2.10.2", Digest: "sha256:9f8e7d6c5b4a39281706f5e4d3c2b1a0"}})
	}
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
		st.saveFacts(as.ID, "proxmox", GuestFacts{VMID: vmid, Node: node, Type: "qemu", LastBackup: lb, Backups: 7, CPUPct: float64(vmid%37) + 3, Cores: 8, MemPct: float64(vmid%53) + 30, MaxMem: 32 << 30, Uptime: 400000})
	}
	guest("aivm", "pve2", 214, 9*day, 61*time.Hour)
	guest("docker", "pve1", 150, 6*time.Hour, 0)
	guest("home-assistant", "pve1", 120, 5*time.Hour, 0)
	setClock(base)
	nas, _ := st.ensureAsset("truenas", "truenas", "TrueNAS 25.10.0", TierCore, "")
	st.markSeen(nas.ID)
	_ = st.Reconcile(nas, "truenas", []Spec{{Key: "release", Category: "packages", Severity: "medium", Title: "TrueNAS release update", Detail: "25.10.0 → 25.10.1", Released: base.Add(-11 * day).Unix()}})
	st.saveFacts(nas.ID, "truenas", NASFacts{Version: "25.10.0", NewVer: "25.10.1", Apps: 5, ReplTasks: 1, LastRepl: base.Add(-2 * day).Unix(),
		Pools: []Pool{{Name: "tank", Healthy: true, Status: "ONLINE", Size: 48 << 40, Used: 31 << 40}, {Name: "fast", Healthy: true, Status: "ONLINE", Size: 2 << 40, Used: 1 << 40}}})
	pve1, _ := st.assetByName("pve1")
	st.saveFacts(pve1.ID, "pvenode", NodeFacts{CPUPct: 9, MemPct: 54, MaxMem: 64 << 30, Uptime: 900000, Guests: 6})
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
