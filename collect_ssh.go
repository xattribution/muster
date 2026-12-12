package main

// Linux hosts over SSH. Muster logs in as `muster` with its own key; on the host,
// a forced command in authorized_keys runs `sudo -n /usr/local/sbin/muster-report`
// whatever Muster asks for, so the key can do nothing else. The host key is pinned
// on first contact.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Report is what scripts/muster-report prints.
type Report struct {
	V               int    `json:"v"`
	Actions         int    `json:"actions"` // 1: the script takes Muster's update actions
	Hostname        string `json:"hostname"`
	OS              string `json:"os"`
	KernelRunning   string `json:"kernel_running"`
	KernelInstalled string `json:"kernel_installed"`
	RebootRequired  bool   `json:"reboot_required"`
	ListsMtime      int64  `json:"lists_mtime"`
	Unattended      bool   `json:"unattended"`
	UptimeS         int64  `json:"uptime_s"`
	Packages        []struct {
		Name     string `json:"name"`
		From     string `json:"from"`
		To       string `json:"to"`
		Origin   string `json:"origin"`
		Security bool   `json:"security"`
	} `json:"packages"`
	Listening []struct {
		Proto string `json:"proto"`
		Addr  string `json:"addr"`
		Proc  string `json:"proc"`
	} `json:"listening"`
	Users []struct {
		Name string `json:"name"`
		UID  int    `json:"uid"`
		Keys string `json:"keys"`
	} `json:"users"`
	Admins          string      `json:"admins"`
	Load            []float64   `json:"load"`
	CPUs            int         `json:"cpus"`
	MemKB           []int64     `json:"mem_kb"`  // total, available
	SwapKB          []int64     `json:"swap_kb"` // total, free
	Disks           []Disk      `json:"disks"`
	ServicesRunning int         `json:"services_running"`
	ServicesFailed  string      `json:"services_failed"`
	Containers      []Container `json:"containers"`
	Sessions        []Session   `json:"sessions"`
	Logins          []Login     `json:"logins"`
	GPU             string      `json:"gpu"` // name, util %, mem used MiB, mem total MiB
}

type Disk struct {
	Mount  string `json:"mount"`
	FS     string `json:"fs"`
	Source string `json:"source,omitempty"` // the NFS or SMB server path for network mounts
	SizeKB int64  `json:"size_kb"`
	UsedKB int64  `json:"used_kb"`
}

func (d Disk) Pct() float64 {
	if d.SizeKB == 0 {
		return 0
	}
	return 100 * float64(d.UsedKB) / float64(d.SizeKB)
}

type Container struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
	Ports  string `json:"ports"`
	// Digests are the registry digests of the image the container runs
	// (repo@sha256:...), comma-separated; empty for an image built locally
	Digests string `json:"digests,omitempty"`
	ImageID string `json:"image_id,omitempty"` // the local image (sha256:...), what a rollback goes back to
	Version string `json:"version,omitempty"`  // the image's org.opencontainers.image.version label
	Compose string `json:"compose,omitempty"`  // the Compose project, when Compose started it
}

type Session struct {
	User  string `json:"user"`
	TTY   string `json:"tty"`
	Since string `json:"since"`
	From  string `json:"from"`
}

type Login struct {
	User string `json:"user"`
	From string `json:"from"`
	When string `json:"when"`
}

// Listener is one socket a host serves on.
type Listener struct {
	Proto string `json:"proto"`
	Addr  string `json:"addr"`
	Port  string `json:"port"`
	Proc  string `json:"proc"`
}

// HostFacts is what the asset page shows for a host.
type HostFacts struct {
	OS              string    `json:"os"`
	KernelRunning   string    `json:"kernel_running"`
	KernelInstalled string    `json:"kernel_installed"`
	Uptime          int64     `json:"uptime"`
	Unattended      bool      `json:"unattended"`
	Pending         int       `json:"pending"`
	Security        []string  `json:"security"` // name from -> to
	Packages        []PkgFact `json:"packages,omitempty"`
	Actions         bool      `json:"actions,omitempty"` // the host's script takes update actions

	Load            []float64   `json:"load"`
	CPUs            int         `json:"cpus"`
	MemTotal        int64       `json:"mem_total"` // KiB
	MemUsed         int64       `json:"mem_used"`
	SwapTotal       int64       `json:"swap_total"`
	SwapUsed        int64       `json:"swap_used"`
	Disks           []Disk      `json:"disks"`
	ServicesRunning int         `json:"services_running"`
	ServicesFailed  []string    `json:"services_failed"`
	Containers      []Container `json:"containers"`
	Sessions        []Session   `json:"sessions"`
	Logins          []Login     `json:"logins"`
	Listeners       []Listener  `json:"listeners"`
	GPU             string      `json:"gpu"`
}

// PkgFact is one pending package and the versions it goes between.
type PkgFact struct {
	Name     string `json:"name"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	Security bool   `json:"security,omitempty"`
}

// CPUPct is the 5-minute load as a share of the CPUs, capped at 100.
func (h HostFacts) CPUPct() float64 {
	if h.CPUs == 0 || len(h.Load) < 2 {
		return 0
	}
	return min(100, 100*h.Load[1]/float64(h.CPUs))
}

func (h HostFacts) MemPct() float64 {
	if h.MemTotal == 0 {
		return 0
	}
	return 100 * float64(h.MemUsed) / float64(h.MemTotal)
}

// FullestDisk is the disk with the highest use, which is the one that matters.
func (h HostFacts) FullestDisk() (Disk, bool) {
	var best Disk
	ok := false
	for _, d := range h.Disks {
		if d.SizeKB > 0 && (!ok || d.Pct() > best.Pct()) {
			best, ok = d, true
		}
	}
	return best, ok
}

// GPUText turns nvidia-smi's "name, util, used MiB, total MiB" into a short line.
func (h HostFacts) GPUText() string {
	f := strings.Split(h.GPU, ",")
	if len(f) != 4 {
		return h.GPU
	}
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	name := strings.TrimPrefix(strings.TrimPrefix(f[0], "NVIDIA "), "GeForce ")
	used, _ := strconv.ParseFloat(f[2], 64)
	total, _ := strconv.ParseFloat(f[3], 64)
	return fmt.Sprintf("%s, %s%% busy, %.1f of %.0f GiB", name, f[1], used/1024, total/1024)
}

// Public reports whether any of the listener's addresses is reachable off the host.
func (l Listener) Public() bool {
	for _, a := range strings.Split(l.Addr, ", ") {
		if !strings.HasPrefix(a, "127.") && !strings.HasPrefix(a, "[::1]") && !strings.HasPrefix(a, "::1") {
			return true
		}
	}
	return false
}

func (h HostFacts) Running() int {
	n := 0
	for _, c := range h.Containers {
		if c.State == "running" {
			n++
		}
	}
	return n
}

// sshDial opens an SSH connection to c's host as user, checking its host key
// against the pin. With firstUse, a host with no pin yet is pinned now; the
// Console never sets pinFirst, so it only talks to hosts Muster already knows.
func sshDial(ctx context.Context, c *Conn, user string, auth ssh.AuthMethod, firstUse bool) (*ssh.Client, error) {
	port := c.Port
	if port == 0 {
		port = 22
	}
	cfg := &ssh.ClientConfig{
		User:    user,
		Auth:    []ssh.AuthMethod{auth},
		Timeout: 20 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			if c.Pin == "" && firstUse {
				c.Pin = fp
				return nil
			}
			if c.Pin != fp {
				return fmt.Errorf("the host key changed (pinned %s, now %s); remove and add the host again if this is expected", c.Pin, fp)
			}
			return nil
		},
	}
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, c.Host, cfg)
	if err != nil {
		raw.Close()
		return nil, err
	}
	return ssh.NewClient(conn, chans, reqs), nil
}

// sshSigner loads or creates Muster's own ed25519 key in the state folder.
func sshSigner(stateDir string) (ssh.Signer, error) {
	path := filepath.Join(stateDir, "ssh_ed25519")
	if b, err := os.ReadFile(path); err == nil {
		return ssh.ParsePrivateKey(b)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	blk, err := ssh.MarshalPrivateKey(priv, "muster")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(blk), 0o600); err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(priv)
}

// hostInstall is the one-time setup shown for each SSH host, pasted into a shell
// on the host: it adds the muster user, the report script, a sudo rule for that
// script only, and Muster's key locked to it.
func hostInstall(pub string) string {
	return "sudo bash -s <<'MUSTER'\nset -e\n" + hostInstallBody(pub) + "\nMUSTER"
}

// hostInstallBody makes the restricted muster account: its key may only run
// the report script, through one sudoers line.
func hostInstallBody(pub string) string {
	// the forced command hands what Muster asked for to the script as one argument,
	// and the script runs only the report or one of its fixed update actions
	opts := `command="sudo -n /usr/local/sbin/muster-report \"$SSH_ORIGINAL_COMMAND\"",no-pty,no-port-forwarding,no-agent-forwarding,no-X11-forwarding`
	return `# what the report needs, on distributions that leave it out (Alpine has neither sudo nor bash)
if ! command -v sudo >/dev/null || ! command -v bash >/dev/null; then
  if command -v apk >/dev/null; then apk add -q sudo bash
  elif command -v dnf >/dev/null; then dnf -q -y install sudo bash
  elif command -v yum >/dev/null; then yum -q -y install sudo bash
  elif command -v zypper >/dev/null; then zypper -q -n install sudo bash
  elif command -v pacman >/dev/null; then pacman -S --noconfirm --needed sudo bash
  elif command -v apt-get >/dev/null; then apt-get -qq install -y sudo bash
  fi
fi
if ! id muster >/dev/null 2>&1; then
  if command -v useradd >/dev/null; then useradd --system --create-home --shell /bin/sh muster
  else adduser -S -D -h /home/muster -s /bin/sh muster; fi
fi
# no password at all ("*"), rather than a locked one ("!"), which sshd without PAM refuses
usermod -p '*' muster 2>/dev/null || sed -i 's/^muster:!*:/muster:*:/' /etc/shadow
MH=$(getent passwd muster | cut -d: -f6); [ -n "$MH" ] || MH=/home/muster
install -d -m 700 -o muster "$MH/.ssh"
echo '` + opts + ` ` + strings.TrimSpace(pub) + `' > "$MH/.ssh/authorized_keys"
chown muster "$MH/.ssh/authorized_keys" && chmod 600 "$MH/.ssh/authorized_keys"
install -d /usr/local/sbin
cat > /usr/local/sbin/muster-report <<'MUSTER_REPORT'
` + strings.TrimRight(reportScript, "\n") + `
MUSTER_REPORT
chmod 755 /usr/local/sbin/muster-report
install -d -m 750 /etc/sudoers.d
echo 'muster ALL=(root) NOPASSWD: /usr/local/sbin/muster-report' > /etc/sudoers.d/muster && chmod 440 /etc/sudoers.d/muster
grep -qE '^[@#]includedir /etc/sudoers.d' /etc/sudoers 2>/dev/null || echo '@includedir /etc/sudoers.d' >> /etc/sudoers`
}

func collectSSH(ctx context.Context, a *App, c *Conn) error {
	signer, err := sshSigner(a.cfg.StateDir)
	if err != nil {
		return err
	}
	user := c.User
	if user == "" {
		user = "muster"
	}
	client, err := sshDial(ctx, c, user, ssh.PublicKeys(signer), true)
	if err != nil {
		return err
	}
	defer client.Close()
	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	var out, errb bytes.Buffer
	sess.Stdout, sess.Stderr = &out, &errb
	done := make(chan error, 1)
	go func() { done <- sess.Run("muster-report") }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if err != nil {
			return fmt.Errorf("muster-report failed: %v %s", err, trunc(strings.TrimSpace(errb.String()), 200))
		}
	}
	var r Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return fmt.Errorf("the report is not valid JSON: %v", err)
	}
	return a.applyReport(c, r)
}

var portRe = regexp.MustCompile(`:(\d+)$`)

// ownProcess names Muster's own processes, whose sockets are never drift.
var ownProcess = map[string]bool{"muster": true, "muster-tether": true}

// applyReport turns a host report into an asset, findings, drift and facts.
func (a *App) applyReport(c *Conn, r Report) error {
	if r.V != 1 {
		return errors.New("unknown report version; update muster-report on the host")
	}
	kind := "linux"
	if strings.Contains(r.KernelRunning, "-pve") {
		kind = "proxmox"
	} else if strings.Contains(r.OS, "Windows") {
		kind = "windows"
	}
	asset, err := a.st.ensureAsset(c.Name, kind, r.OS, c.Tier, "")
	if err != nil {
		return err
	}
	a.st.markSeen(asset.ID)

	var specs []Spec
	facts := HostFacts{OS: r.OS, KernelRunning: r.KernelRunning, KernelInstalled: r.KernelInstalled, Uptime: r.UptimeS, Unattended: r.Unattended, Pending: len(r.Packages), Actions: r.Actions >= 1}
	other := 0
	for _, p := range r.Packages {
		facts.Packages = append(facts.Packages, PkgFact{Name: p.Name, From: p.From, To: p.To, Security: p.Security})
		if p.Security {
			specs = append(specs, Spec{Key: "pkg:" + p.Name, Category: "packages", Severity: "high", Title: "Security update: " + p.Name, Detail: strings.TrimSpace(p.From + " → " + p.To)})
			facts.Security = append(facts.Security, strings.TrimSpace(p.Name+" "+p.From+" → "+p.To))
		} else {
			other++
		}
	}
	if other > 0 {
		title := fmt.Sprintf("%d package updates", other)
		if other == 1 {
			title = "1 package update"
		}
		specs = append(specs, Spec{Key: "pkg:other", Category: "packages", Severity: "low", Title: title})
	}
	if r.RebootRequired {
		sev, title := "hygiene", "Reboot pending"
		if r.KernelInstalled != "" && r.KernelInstalled != r.KernelRunning {
			sev, title = "high", "Reboot for kernel fix"
		}
		specs = append(specs, Spec{Key: "reboot", Category: "reboot", Severity: sev, Title: title, Detail: strings.TrimSpace(r.KernelRunning + " → " + r.KernelInstalled)})
	}
	if r.ListsMtime > 0 && now()-r.ListsMtime > 3*86400 {
		specs = append(specs, Spec{Key: "pkg:lists", Category: "packages", Severity: "hygiene", Title: "Package lists not refreshed", Detail: "last refreshed " + time.Unix(r.ListsMtime, 0).Format("Mon 02 Jan"), Released: r.ListsMtime + 3*86400})
	}
	facts.Load, facts.CPUs, facts.Disks, facts.ServicesRunning, facts.Containers, facts.Sessions, facts.Logins, facts.GPU =
		r.Load, r.CPUs, r.Disks, r.ServicesRunning, r.Containers, r.Sessions, r.Logins, r.GPU
	if len(r.MemKB) == 2 {
		facts.MemTotal, facts.MemUsed = r.MemKB[0], r.MemKB[0]-r.MemKB[1]
	}
	if len(r.SwapKB) == 2 {
		facts.SwapTotal, facts.SwapUsed = r.SwapKB[0], r.SwapKB[0]-r.SwapKB[1]
	}
	for _, u := range strings.Split(r.ServicesFailed, ",") {
		if u = strings.TrimSpace(u); u != "" {
			facts.ServicesFailed = append(facts.ServicesFailed, u)
		}
	}
	for _, d := range r.Disks {
		if d.FS == "cifs" || d.FS == "nfs" || d.FS == "nfs4" || strings.HasPrefix(d.FS, "fuse") {
			continue // network shares belong to the NAS, which reports its own pools
		}
		if d.Pct() >= 90 {
			specs = append(specs, Spec{Key: "disk:" + d.Mount, Category: "packages", Severity: "hygiene", Title: fmt.Sprintf("Disk %s at %.0f%%", d.Mount, d.Pct())})
		}
	}
	if err := a.st.Reconcile(asset, "ssh", specs); err != nil {
		return err
	}

	var drift []Drift
	for _, l := range r.Listening {
		m := portRe.FindStringSubmatch(l.Addr)
		if m == nil {
			continue
		}
		if strings.HasPrefix(l.Addr, "127.") || strings.HasPrefix(l.Addr, "[::1]") {
			continue // loopback-only listeners can't be reached from outside
		}
		if ownProcess[l.Proc] {
			continue // Muster's own sockets (the bridge picks some ports at random)
		}
		key := l.Proto + "/" + m[1]
		title := "Listening on " + strings.ToUpper(l.Proto) + " " + m[1]
		if l.Proc != "" {
			title += " (" + l.Proc + ")"
		}
		drift = append(drift, Drift{"port", key, title})
	}
	for _, u := range r.Users {
		drift = append(drift, Drift{"user", u.Name, "Account that can log in: " + u.Name})
		for _, k := range strings.Split(u.Keys, ";") {
			if k = strings.TrimSpace(k); k != "" {
				fp, comment, _ := strings.Cut(k, "|")
				drift = append(drift, Drift{"sshkey", u.Name + ":" + fp, fmt.Sprintf("SSH key for %s, %q", u.Name, comment)})
			}
		}
	}
	for _, ad := range strings.Split(r.Admins, ",") {
		if ad = strings.TrimSpace(ad); ad != "" {
			drift = append(drift, Drift{"admin", ad, ad + " has admin rights"})
		}
	}
	// one row per socket owner: the IPv4 and IPv6 listeners of a port merge into one
	seenL := map[string]int{}
	for _, l := range r.Listening {
		if m := portRe.FindStringSubmatch(l.Addr); m != nil {
			k := l.Proto + "/" + m[1] + "/" + l.Proc
			if i, ok := seenL[k]; ok {
				facts.Listeners[i].Addr += ", " + l.Addr
				continue
			}
			seenL[k] = len(facts.Listeners)
			facts.Listeners = append(facts.Listeners, Listener{Proto: l.Proto, Addr: l.Addr, Port: m[1], Proc: l.Proc})
		}
	}
	sort.Slice(facts.Listeners, func(i, j int) bool {
		pi, _ := strconv.Atoi(facts.Listeners[i].Port)
		pj, _ := strconv.Atoi(facts.Listeners[j].Port)
		return pi < pj
	})
	a.st.saveFacts(asset.ID, "ssh", facts)
	a.st.setEdges(asset.Name, "ssh", mountEdges(a.st, facts.Disks))
	sort.Slice(drift, func(i, j int) bool { return drift[i].Key < drift[j].Key })
	a.st.ObserveDrift(asset, []string{"port", "user", "sshkey", "admin"}, drift)
	return nil
}

// mountEdges links a host to the systems it mounts NFS or SMB shares from.
func mountEdges(st *Store, disks []Disk) []Edge {
	var out []Edge
	seen := map[string]bool{}
	for _, d := range disks {
		srv := mountServer(d.FS, d.Source)
		on, ok := st.assetAt(srv)
		if srv == "" || !ok || seen[strings.ToLower(on)] {
			continue
		}
		seen[strings.ToLower(on)] = true
		out = append(out, Edge{On: on, Why: "stores data on", Detail: d.Mount})
	}
	return out
}
