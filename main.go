// Muster: one posture number for a homelab, with the findings, updates, backups
// and actions behind it. See docs/DESIGN.md.
package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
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
	DevNoTimer bool // tests: no background loops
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
			fmt.Fprintln(os.Stderr, "usage: muster backup /backups/<file>.db")
			os.Exit(2)
		}
		if err := backupTo(cfg, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("saved", os.Args[2])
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
	default:
		fmt.Fprintln(os.Stderr, "commands: serve | version | healthcheck | backup <file> | reset-password <password>")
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
func backupTo(cfg Config, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%s already exists", dst)
	}
	db, err := sql.Open("sqlite", "file:"+dbPath(cfg)+"?_pragma=busy_timeout(10000)")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`VACUUM INTO ?`, dst); err != nil {
		return err
	}
	return os.Chmod(dst, 0o600)
}

func resetPassword(cfg Config, pw string) error {
	st, err := openStore(dbPath(cfg))
	if err != nil {
		return err
	}
	defer st.db.Close()
	return st.setPassword(pw)
}
