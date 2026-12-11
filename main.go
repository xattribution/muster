// Muster: one posture number for a homelab, with the findings, updates, backups
// and actions behind it. See docs/DESIGN.md.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/crypto/ssh"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // zone database baked in; the image needs no tzdata package
)

//go:embed web
var webFS embed.FS

//go:embed scripts/muster-report
var reportScript string

var version = "dev"

// Config comes from environment variables. Everything a user is expected to
// change lives in the settings table and is edited in the app itself.
type Config struct {
	Addr       string // listen address for the LAN
	StateDir   string // database, keys, certificate
	BackupDir  string // database copies
	TLSCert    string
	TLSKey     string
	PQOnly     bool
	LANURL     string // the address phones use at home, when the browser's isn't usable
	DevNoTimer bool   // tests: no background loops
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func loadConfig() Config {
	return Config{
		Addr:      env("MUSTER_ADDR", ":39417"),
		StateDir:  env("MUSTER_STATE", "/state"),
		BackupDir: env("MUSTER_BACKUPS", "/backups"),
		TLSCert:   env("MUSTER_TLS_CERT", ""),
		TLSKey:    env("MUSTER_TLS_KEY", ""),
		PQOnly:    env("MUSTER_TLS_PQ_ONLY", "false") == "true",
		LANURL:    env("MUSTER_LAN_URL", ""),
	}
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	cfg := loadConfig()
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "", "serve":
		if err := serve(cfg); err != nil {
			log.Fatal(err)
		}
	case "version":
		fmt.Println(version)
	case "healthcheck":
		os.Exit(healthcheck(cfg))
	case "backup":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: muster backup /backups/<file>.tar.gz")
			os.Exit(2)
		}
		if err := backupTo(cfg, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("saved", os.Args[2])
	case "restore":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: muster restore <backup file> (with the server stopped)")
			os.Exit(2)
		}
		if err := restoreFrom(cfg, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("restored from", os.Args[2])
	case "reset-password":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: muster reset-password <new password>")
			os.Exit(2)
		}
		if err := resetPassword(cfg, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("password changed; every session was signed out")
	case "host-setup":
		// prints the one-time setup for a Linux host, the same text Settings shows
		pub, err := sshAuthorizedKeyFor(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(hostInstall(pub))
	case "mcp":
		a, done, err := cliApp(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		err = a.mcpStdio(context.Background(), os.Stdin, os.Stdout)
		done()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "call":
		if err := callCmd(cfg, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "token":
		if err := tokenCmd(cfg, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "device":
		if len(os.Args) < 4 || (os.Args[2] != "add" && os.Args[2] != "remove") {
			fmt.Fprintln(os.Stderr, "usage: muster device add <name> | device remove <id>")
			os.Exit(2)
		}
		if os.Args[2] == "remove" {
			st, err := openStore(dbPath(cfg))
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			res, err := st.exec(`DELETE FROM devices WHERE id=?`, os.Args[3])
			st.db.Close()
			if n, _ := res.RowsAffected(); err != nil || n == 0 {
				fmt.Fprintln(os.Stderr, "no such device")
				os.Exit(1)
			}
			fmt.Println("removed; restart Muster to drop its bridge trust")
			return
		}
		out, err := addDeviceCmd(cfg, os.Args[3])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
	case "console":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: muster console <asset>")
			os.Exit(2)
		}
		if err := consoleCmd(cfg, os.Args[2]); err != nil {
			if _, ok := err.(*ssh.ExitError); !ok {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	case "app":
		if len(os.Args) < 6 || os.Args[2] != "publish" {
			fmt.Fprintln(os.Stderr, "usage: muster app publish <signed apk> <version name> <version code>")
			os.Exit(2)
		}
		r, err := publishApp(cfg, os.Args[3], os.Args[4], os.Args[5])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("published %s (%d), %d bytes; phones update on their next launch\n", r.Version, r.Code, r.Size)
	case "join":
		st, err := openStore(dbPath(cfg))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		tier := ""
		if len(os.Args) > 2 {
			tier = os.Args[2]
		}
		j, err := st.currentJoin(tier != "", tier)
		if err == nil {
			certs, cerr := newCertSource(cfg)
			if cerr != nil {
				err = cerr
			} else {
				a := newApp(cfg, st, certs)
				info := a.joinInfo(j)
				fmt.Printf("Run this on each new host (until %s, tier %s):\n\n  %s\n", info["expires"], j.Tier, info["command"])
			}
		}
		st.db.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "add-host":
		if err := addHostCmd(cfg, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "commands: serve | version | healthcheck | backup <file> | restore <file> | join [tier] | console <asset> | app publish <apk> <name> <code> | device add <name> | reset-password <password> | host-setup | add-host <name> <address> <internet|core|internal> [port] | call <tool> [json] | mcp | token create|list|revoke")
		os.Exit(2)
	}
}

func dbPath(cfg Config) string { return filepath.Join(cfg.StateDir, "muster.db") }

func serve(cfg Config) error {
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	st, err := openStore(dbPath(cfg))
	if err != nil {
		return err
	}
	certs, err := newCertSource(cfg)
	if err != nil {
		return err
	}
	app := newApp(cfg, st, certs)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !app.setupDone() {
		log.Printf("first launch: open https://<this server>%s and enter the setup key %s", cfg.Addr, app.setupKey())
	}
	go app.scheduler(ctx)
	if app.st.get("tether_on") == "1" {
		app.tether.set(true)
	}
	defer app.tether.stop()
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: quietLog}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Printf("muster %s listening on %s (certificate %s)", version, cfg.Addr, certFingerprint(certs.cert)[:16])
	if err := serveTLSOnly(srv, ln, tlsConfig(certs, cfg.PQOnly)); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

// healthcheck answers 0 when the server responds on its port.
func healthcheck(cfg Config) int {
	addr := cfg.Addr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return 1
	}
	c.Close()
	return 0
}

// backupTo writes a consistent copy of the database with VACUUM INTO.

func resetPassword(cfg Config, pw string) error {
	st, err := openStore(dbPath(cfg))
	if err != nil {
		return err
	}
	defer st.db.Close()
	return st.setPassword(pw)
}

func sshAuthorizedKeyFor(cfg Config) (string, error) {
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return "", err
	}
	signer, err := sshSigner(cfg.StateDir)
	if err != nil {
		return "", err
	}
	return string(sshAuthorizedKey(signer)), nil
}

// addHostCmd registers a Linux host over SSH and runs its first check. It needs no
// secret, so it can be scripted when setting hosts up in bulk.
func addHostCmd(cfg Config, args []string) error {
	if len(args) < 3 {
		return errors.New("usage: muster add-host <name> <address> <internet|core|internal> [port]")
	}
	c := Conn{Kind: "ssh", Name: args[0], Host: args[1], Tier: args[2]}
	if len(args) > 3 {
		p, err := strconv.Atoi(args[3])
		if err != nil {
			return fmt.Errorf("port %q", args[3])
		}
		c.Port = p
	}
	if err := c.validate(); err != nil {
		return err
	}
	st, err := openStore(dbPath(cfg))
	if err != nil {
		return err
	}
	defer st.db.Close()
	for _, old := range st.conns() {
		if strings.EqualFold(old.Name, c.Name) {
			c.ID = old.ID
		}
	}
	if c.ID, err = st.saveConn(c); err != nil {
		return err
	}
	a := newApp(cfg, st, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := a.runConn(ctx, c); err != nil {
		return fmt.Errorf("%s added, first check failed: %w", c.Name, err)
	}
	fmt.Println(c.Name, "added and checked")
	return nil
}
