package main

// Connections and the scheduler. A connection is one place Muster pulls from (an
// SSH host, a Proxmox cluster, a TrueNAS). Each run reports assets, findings,
// drift and facts; the engine does the rest.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

// Conn is a connection's config. Secrets live inside it, sealed in the database.
type Conn struct {
	ID          int64  `json:"-"`
	Kind        string `json:"-"` // ssh, proxmox, truenas
	Name        string `json:"-"`
	Tier        string `json:"tier,omitempty"`         // tier for the asset it creates (ssh) or for the appliance itself
	Host        string `json:"host,omitempty"`         // ssh host or name
	Port        int    `json:"port,omitempty"`         // ssh port
	User        string `json:"user,omitempty"`         // ssh user, default muster
	URL         string `json:"url,omitempty"`          // API base, e.g. https://pve1:8006
	TokenID     string `json:"token_id,omitempty"`     // Proxmox token id, user@realm!name
	Secret      string `json:"secret,omitempty"`       // Proxmox token secret, TrueNAS API key
	Pin         string `json:"pin,omitempty"`          // SHA-256 of the server's certificate or SSH host key, pinned on first contact
	Folder      string `json:"folder,omitempty"`       // Obsidian: the wiki's hosts folder
	Out         string `json:"out,omitempty"`          // Obsidian: Muster's own folder for status notes
	Vault       string `json:"vault,omitempty"`        // Obsidian: vault name, for obsidian:// links
	ConsoleUser string `json:"console_user,omitempty"` // ssh: the account the Console logs in as, with a certificate

	LastRun int64  `json:"-"`
	LastOK  int64  `json:"-"`
	LastErr string `json:"-"`
}

var connInterval = map[string]time.Duration{"ssh": 15 * time.Minute, "proxmox": 15 * time.Minute, "truenas": 30 * time.Minute, "obsidian": time.Hour, "portainer": 15 * time.Minute}

var connLabel = map[string]string{"ssh": "Linux host over SSH", "proxmox": "Proxmox VE", "truenas": "TrueNAS", "obsidian": "Obsidian wiki", "portainer": "Portainer"}

func (s *Store) conns() []Conn {
	rows, err := s.db.Query(`SELECT id, kind, name, sealed, last_run, last_ok, last_err FROM connections ORDER BY kind, name COLLATE NOCASE`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Conn
	for rows.Next() {
		var c Conn
		var sealed []byte
		if rows.Scan(&c.ID, &c.Kind, &c.Name, &sealed, &c.LastRun, &c.LastOK, &c.LastErr) != nil {
			continue
		}
		var cfg Conn
		if s.openJSON(sealed, &cfg) == nil {
			cfg.ID, cfg.Kind, cfg.Name, cfg.LastRun, cfg.LastOK, cfg.LastErr = c.ID, c.Kind, c.Name, c.LastRun, c.LastOK, c.LastErr
			out = append(out, cfg)
		}
	}
	return out
}

func (s *Store) conn(id int64) (Conn, bool) {
	for _, c := range s.conns() {
		if c.ID == id {
			return c, true
		}
	}
	return Conn{}, false
}

func (s *Store) saveConn(c Conn) (int64, error) {
	sealed, err := s.sealJSON(c)
	if err != nil {
		return 0, err
	}
	if c.ID == 0 {
		res, err := s.exec(`INSERT INTO connections(kind, name, sealed, created) VALUES(?,?,?,?)`, c.Kind, c.Name, sealed, now())
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err = s.exec(`UPDATE connections SET name=?, sealed=? WHERE id=?`, c.Name, sealed, c.ID)
	return c.ID, err
}

func (s *Store) deleteConn(id int64) {
	_, _ = s.exec(`DELETE FROM connections WHERE id=?`, id)
}

func (c Conn) validate() error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("enter a name")
	}
	switch c.Kind {
	case "ssh":
		if c.Host == "" {
			return errors.New("enter the host's address")
		}
	case "proxmox":
		if c.URL == "" || c.TokenID == "" || c.Secret == "" {
			return errors.New("enter the address, the token id and its secret")
		}
	case "truenas", "portainer":
		if c.URL == "" || c.Secret == "" {
			return errors.New("enter the address and an API key")
		}
	case "obsidian":
		if c.URL == "" || c.Secret == "" {
			return errors.New("enter the Local REST API address and its API key")
		}
		if _, err := cleanFolder(c.Folder); err != nil {
			return errors.New("enter the wiki's hosts folder")
		}
		if _, err := cleanFolder(c.Out); err != nil {
			return errors.New("enter a folder for Muster's notes")
		}
	default:
		return errors.New("unknown connection kind")
	}
	return nil
}

// ---- running ----

type collector func(ctx context.Context, a *App, c *Conn) error

var collectors = map[string]collector{"ssh": collectSSH, "proxmox": collectProxmox, "truenas": collectTrueNAS, "obsidian": collectObsidian, "portainer": collectPortainer}

// runConn runs one connection now and records the outcome. A pin learned on first
// contact is saved back into the connection.
func (a *App) runConn(ctx context.Context, c Conn) error {
	fn := collectors[c.Kind]
	if fn == nil {
		return fmt.Errorf("unknown kind %q", c.Kind)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	pin := c.Pin
	err := fn(ctx, a, &c)
	if c.Pin != pin {
		_, _ = a.st.saveConn(c)
	}
	t := now()
	if err != nil {
		_, _ = a.st.exec(`UPDATE connections SET last_run=?, last_err=? WHERE id=?`, t, trunc(err.Error(), 300), c.ID)
		log.Printf("%s %s: %v", c.Kind, c.Name, err)
		return err
	}
	_, _ = a.st.exec(`UPDATE connections SET last_run=?, last_ok=?, last_err='' WHERE id=?`, t, t, c.ID)
	if c.Kind == "ssh" || c.Kind == "portainer" {
		select { // containers may have changed: recheck images (from the cache, mostly)
		case a.imageKick <- struct{}{}:
		default:
		}
	}
	return nil
}

// scheduler runs due connections every minute and takes the muster at its time.
func (a *App) scheduler(ctx context.Context) {
	if a.cfg.DevNoTimer {
		return
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-a.imageKick:
				a.checkImages(ctx, false, "", "")
			}
		}
	}()
	next := nextMuster(time.Now(), a.st.policy())
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	a.runDue(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-tick.C:
			a.runDue(ctx)
			if !t.Before(next) {
				p := a.st.takeMuster(t)
				log.Printf("muster: %.1f%% in policy (%d counted, %d out, %d silent)", p.Value, p.Counted, p.Out, p.Silent)
				next = nextMuster(t, a.st.policy())
			}
		}
	}
}

func (a *App) runDue(ctx context.Context) {
	for _, c := range a.st.conns() {
		iv := connInterval[c.Kind]
		if iv == 0 || time.Since(time.Unix(c.LastRun, 0)) < iv {
			continue
		}
		if !a.running.TryLock(c.ID) {
			continue
		}
		go func(c Conn) {
			defer a.running.Unlock(c.ID)
			_ = a.runConn(ctx, c)
		}(c)
	}
}

// ---- HTTPS with a pinned certificate ----

// pinnedClient trusts a server's certificate if the system trusts it or if it
// matches the pin. With no pin yet, the first certificate seen is pinned (trust
// on first use), the way the connection page explains.
func pinnedClient(c *Conn) *http.Client {
	verify := func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("no certificate")
		}
		leaf := cs.PeerCertificates[0]
		sum := sha256.Sum256(leaf.Raw)
		fp := base64.StdEncoding.EncodeToString(sum[:])
		if c.Pin == fp {
			return nil
		}
		pool, _ := x509.SystemCertPool()
		inter := x509.NewCertPool()
		for _, ic := range cs.PeerCertificates[1:] {
			inter.AddCert(ic)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, Intermediates: inter, DNSName: cs.ServerName}); err == nil {
			return nil
		}
		if c.Pin == "" {
			c.Pin = fp
			return nil
		}
		return fmt.Errorf("the server's certificate changed (pinned %s, now %s); remove and add the connection again if this is expected", c.Pin[:12], fp[:12])
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, VerifyConnection: verify}, ResponseHeaderTimeout: 60 * time.Second}
	return &http.Client{Transport: tr, Timeout: 90 * time.Second}
}

// keyLock lets one run per connection at a time.
type keyLock struct {
	m map[int64]bool
	c chan struct{}
}

func newKeyLock() *keyLock { return &keyLock{m: map[int64]bool{}, c: make(chan struct{}, 1)} }

func (k *keyLock) TryLock(id int64) bool {
	k.c <- struct{}{}
	defer func() { <-k.c }()
	if k.m[id] {
		return false
	}
	k.m[id] = true
	return true
}

func (k *keyLock) Unlock(id int64) {
	k.c <- struct{}{}
	defer func() { <-k.c }()
	delete(k.m, id)
}
