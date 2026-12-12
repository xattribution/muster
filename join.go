package main

// One-command host enrollment. Settings (or `muster join`) gives a command like
//
//	curl -fsSk --pinnedpubkey sha256//… https://muster:39417/join/<token> | sudo sh
//
// GET /join/<token> serves a script that makes the restricted muster account,
// installs the report script, and then posts the host's name, SSH port and host
// key back to the same address. Muster adds the host as an SSH connection with
// that key already pinned, runs the first check, and the script prints the
// result. curl's --pinnedpubkey makes the self-signed certificate safe to trust
// (it is checked even with -k). The token is good for many hosts until it
// expires, so one command can be pasted on a whole fleet.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const joinLife = 24 * time.Hour

type joinToken struct {
	Token   string `json:"token"`
	Expires int64  `json:"expires"`
	Tier    string `json:"tier"`
}

// spkiPin is curl's --pinnedpubkey form of the serving certificate's key.
func (c *certSource) spkiPin() string {
	if c == nil {
		return ""
	}
	cert, err := c.get(nil)
	if err != nil || cert == nil || len(cert.Certificate) == 0 {
		return ""
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return "sha256//" + base64.StdEncoding.EncodeToString(sum[:])
}

// currentJoin returns the live join token, making one when none is live or
// fresh is set.
func (s *Store) currentJoin(fresh bool, tier string) (joinToken, error) {
	var j joinToken
	if raw := s.get("join"); raw != "" && !fresh {
		if b, err := hex.DecodeString(raw); err == nil && s.openJSON(b, &j) == nil && j.Expires > now() {
			return j, nil
		}
	}
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return j, err
	}
	if !validTier(tier) {
		tier = "internal"
	}
	j = joinToken{Token: base64.RawURLEncoding.EncodeToString(b), Expires: now() + int64(joinLife/time.Second), Tier: tier}
	sealed, err := s.sealJSON(j)
	if err != nil {
		return j, err
	}
	s.set("join", hex.EncodeToString(sealed))
	return j, nil
}

// joinInfo is what agents and the CLI get: the command, its tier and expiry.
func (a *App) joinInfo(j joinToken) map[string]any {
	cmd := a.joinCommand(nil, j)
	out := map[string]any{"command": cmd, "windows": a.joinCommandWindows(nil, j), "tier": j.Tier, "expires": ts(j.Expires), "remove": strings.Replace(cmd, "| sudo sh", "| sudo sh -s -- --remove", 1)}
	if cmd == "" {
		out["note"] = "Muster doesn't know its own address; set MUSTER_LAN_URL or the address under Settings, Phones"
	}
	return out
}

func validTier(t string) bool { return t == "internet" || t == "core" || t == "internal" }

func (s *Store) liveJoin() (joinToken, bool) {
	var j joinToken
	b, err := hex.DecodeString(s.get("join"))
	if err != nil || len(b) == 0 || s.openJSON(b, &j) != nil {
		return j, false
	}
	return j, j.Expires > now()
}

func (s *Store) checkJoin(token string) (joinToken, bool) {
	var j joinToken
	raw := s.get("join")
	b, err := hex.DecodeString(raw)
	if raw == "" || err != nil || s.openJSON(b, &j) != nil {
		return j, false
	}
	ok := subtle.ConstantTimeCompare([]byte(j.Token), []byte(token)) == 1 && j.Expires > now()
	return j, ok
}

// joinCommand is the line to paste on a new host, or "" when Muster doesn't
// know an address the host can reach it at.
func (a *App) joinCommand(r *http.Request, j joinToken) string {
	base, pin := a.lanURL(r), a.certs.spkiPin()
	if base == "" || pin == "" {
		return ""
	}
	return fmt.Sprintf("curl -fsSk --pinnedpubkey '%s' %s/join/%s | sudo sh", pin, base, j.Token)
}

var joinName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

func (a *App) joinScript(w http.ResponseWriter, r *http.Request) {
	j, ok := a.st.checkJoin(r.PathValue("token"))
	if !ok || !a.logins.take("join:"+clientIP(r), 60, time.Minute) {
		http.Error(w, "This join command has expired. Get a new one from Muster's Settings.", http.StatusNotFound)
		return
	}
	signer, err := sshSigner(a.cfg.StateDir)
	if err != nil {
		http.Error(w, "Muster has no SSH key yet", http.StatusInternalServerError)
		return
	}
	ca, err := consoleCA(a.cfg.StateDir)
	if err != nil {
		http.Error(w, "Muster has no Console key yet", http.StatusInternalServerError)
		return
	}
	pub := string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, joinScriptText(a.lanURL(r), a.certs.spkiPin(), j.Token, j.Tier, pub, string(ssh.MarshalAuthorizedKey(ca.PublicKey()))))
}

// joinWindows serves the PowerShell version of the join script.
func (a *App) joinWindows(w http.ResponseWriter, r *http.Request) {
	j, ok := a.st.checkJoin(r.PathValue("token"))
	if !ok || !a.logins.take("join:"+clientIP(r), 60, time.Minute) {
		http.Error(w, "This join command has expired. Get a new one from Muster's Settings.", http.StatusNotFound)
		return
	}
	signer, err := sshSigner(a.cfg.StateDir)
	if err != nil {
		http.Error(w, "Muster has no SSH key yet", http.StatusInternalServerError)
		return
	}
	ca, err := consoleCA(a.cfg.StateDir)
	if err != nil {
		http.Error(w, "Muster has no Console key yet", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, windowsSetup(string(ssh.MarshalAuthorizedKey(signer.PublicKey())), string(ssh.MarshalAuthorizedKey(ca.PublicKey())), "")+`
# check in with Muster once sshd is back
Start-Sleep 6
$tier = if ($env:MUSTER_TIER) { $env:MUSTER_TIER } else { '`+j.Tier+`' }
$name = if ($env:MUSTER_NAME) { $env:MUSTER_NAME } else { $env:COMPUTERNAME.ToLower() }
curl.exe -fsS -k --pinnedpubkey '`+a.certs.spkiPin()+`' --max-time 90 --data-urlencode "name=$name" --data-urlencode "port=22" --data-urlencode "addr=$env:MUSTER_ADDR" --data-urlencode "tier=$tier" --data-urlencode "hostkey=$hostKey" --data-urlencode "console=$consoleUser" '`+a.lanURL(r)+`/join/`+j.Token+`'
`)
}

// joinCommandWindows is the line to paste in an administrator PowerShell.
func (a *App) joinCommandWindows(r *http.Request, j joinToken) string {
	base, pin := a.lanURL(r), a.certs.spkiPin()
	if base == "" || pin == "" {
		return ""
	}
	return fmt.Sprintf(`curl.exe -fsSk --pinnedpubkey '%s' %s/join/%s/windows -o $env:TEMP\muster-join.ps1; powershell -NoProfile -ExecutionPolicy Bypass -File $env:TEMP\muster-join.ps1`, pin, base, j.Token)
}

func joinScriptText(base, pin, token, tier, pub, caPub string) string {
	return `#!/bin/sh
# Adds this host to Muster at ` + base + `.
# To take it off again: curl … | sudo sh -s -- --remove
set -eu
[ "$(id -u)" = 0 ] || { echo "Run it with sudo." >&2; exit 1; }
if [ "${1:-}" = "--remove" ]; then
  rm -f /etc/sudoers.d/muster /usr/local/sbin/muster-report
  ` + strings.ReplaceAll(consoleRemove, "\n", "\n  ") + `
  id muster >/dev/null 2>&1 && userdel -r muster 2>/dev/null || true
  echo "Removed Muster's account from $(hostname). Delete the host in Muster to drop its history."
  exit 0
fi
NAME="${MUSTER_NAME:-$(hostname -s 2>/dev/null || hostname)}"
TIER="${MUSTER_TIER:-` + tier + `}"
ADDR="${MUSTER_ADDR:-}"
` + hostInstallBody(pub) + `
` + consoleSetup(caPub) + `
PORT=$( (sshd -T 2>/dev/null || true) | awk '$1=="port"{print $2; exit}')
[ -n "$PORT" ] || PORT=22
KEY=$(cat /etc/ssh/ssh_host_ed25519_key.pub 2>/dev/null || cat /etc/ssh/ssh_host_ecdsa_key.pub 2>/dev/null || cat /etc/ssh/ssh_host_rsa_key.pub 2>/dev/null || true)
echo "Muster's account is set up. Checking in…"
curl -fsS -k --pinnedpubkey '` + pin + `' --max-time 90 \
  --data-urlencode "name=$NAME" --data-urlencode "port=$PORT" --data-urlencode "addr=$ADDR" \
  --data-urlencode "tier=$TIER" --data-urlencode "hostkey=$KEY" --data-urlencode "console=$CONSOLE_ON" \
  '` + base + `/join/` + token + `'
`
}

func (a *App) joinEnroll(w http.ResponseWriter, r *http.Request) {
	j, ok := a.st.checkJoin(r.PathValue("token"))
	if !ok || !a.logins.take("join:"+clientIP(r), 60, time.Minute) {
		http.Error(w, "This join command has expired. Get a new one from Muster's Settings.", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	c, err := enrollConn(r.PostFormValue("name"), r.PostFormValue("addr"), clientIP(r), r.PostFormValue("port"), r.PostFormValue("tier"), j.Tier, r.PostFormValue("hostkey"))
	if u := strings.TrimSpace(r.PostFormValue("console")); consoleAccount.MatchString(u) {
		c.ConsoleUser = u
	}
	if err != nil {
		http.Error(w, err.Error()+"\n", http.StatusBadRequest)
		return
	}
	// a host Muster already has (by name, or by address when its host name
	// differs from the name in Muster) keeps its name and tier
	explicitTier := validTier(r.PostFormValue("tier")) && r.PostFormValue("tier") != j.Tier
	for _, old := range a.st.conns() {
		if old.Kind != "ssh" {
			continue
		}
		if strings.EqualFold(old.Name, c.Name) || (c.ID == 0 && old.Host == c.Host && old.Port == c.Port) || (c.ID == 0 && old.Host == c.Host && old.Port == 0 && c.Port == 22) {
			c.ID, c.Name = old.ID, old.Name
			if !explicitTier && old.Tier != "" {
				c.Tier = old.Tier
			}
		}
	}
	if c.ID, err = a.st.saveConn(c); err != nil {
		http.Error(w, err.Error()+"\n", http.StatusInternalServerError)
		return
	}
	log.Printf("join: %s added from %s", c.Name, clientIP(r))
	ctx, cancel := context.WithTimeout(r.Context(), 80*time.Second)
	defer cancel()
	if err := a.runConn(ctx, c); err != nil {
		fmt.Fprintf(w, "Added %s (%s, %s tier), but the first check failed: %v\nMuster retries every 15 minutes. If the address is wrong, run again with MUSTER_ADDR=<address>.\n", c.Name, c.Host, c.Tier, err)
		return
	}
	msg := fmt.Sprintf("Added %s (%s, %s tier) and checked it.", c.Name, c.Host, c.Tier)
	if as, ok := a.st.assetByName(c.Name); ok {
		msg += fmt.Sprintf(" %d open finding(s).", len(a.st.findings("f.asset_id = ? AND f.closed = 0", as.ID)))
	}
	fmt.Fprintln(w, msg)
}

// enrollConn checks what a joining host sent. The address it reported wins
// over the one it connected from, so a host behind NAT can name the address
// Muster should use.
func enrollConn(name, addr, from, port, tier, defTier, hostkey string) (Conn, error) {
	name = strings.TrimSpace(name)
	if !joinName.MatchString(name) {
		return Conn{}, errors.New("the host name has characters Muster doesn't take; run again with MUSTER_NAME=<name>")
	}
	host := strings.TrimSpace(addr)
	if host == "" {
		host = from
	}
	if net.ParseIP(host) == nil && !joinName.MatchString(host) {
		return Conn{}, errors.New("that address isn't an IP address or host name")
	}
	p, err := strconv.Atoi(strings.TrimSpace(port))
	if err != nil || p < 1 || p > 65535 {
		p = 22
	}
	if !validTier(tier) {
		tier = defTier
	}
	c := Conn{Kind: "ssh", Name: name, Host: host, Port: p, Tier: tier}
	if strings.TrimSpace(hostkey) != "" {
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(hostkey))
		if err != nil {
			return Conn{}, errors.New("couldn't read the host's SSH key")
		}
		c.Pin = ssh.FingerprintSHA256(key)
	}
	return c, c.validate()
}
