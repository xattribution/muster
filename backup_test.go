package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBackupRestoreMovesEverything(t *testing.T) {
	src := Config{StateDir: t.TempDir()}
	st, err := openStore(dbPath(src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.saveConn(Conn{Kind: "truenas", Name: "nas", URL: "https://192.0.2.1", Secret: "s3cret"}); err != nil {
		t.Fatal(err)
	}
	st.db.Close()
	if _, err := sshSigner(src.StateDir); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(src.StateDir, "tether", "blobs"), 0o700)
	_ = os.WriteFile(filepath.Join(src.StateDir, "tether", "identity.key"), []byte("id"), 0o600)
	_ = os.WriteFile(filepath.Join(src.StateDir, "tether", "blobs", "big"), []byte("cache"), 0o600)
	file := filepath.Join(t.TempDir(), "b.tar.gz")
	if err := backupTo(src, file); err != nil {
		t.Fatal(err)
	}
	// a new machine
	dst := Config{StateDir: t.TempDir()}
	if err := restoreFrom(dst, file); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst.StateDir, "tether", "identity.key")); string(b) != "id" {
		t.Fatal("bridge identity not restored")
	}
	if _, err := os.Stat(filepath.Join(dst.StateDir, "tether", "blobs", "big")); err == nil {
		t.Fatal("the bridge's cache was backed up")
	}
	a1, _ := os.ReadFile(filepath.Join(src.StateDir, "ssh_ed25519"))
	a2, _ := os.ReadFile(filepath.Join(dst.StateDir, "ssh_ed25519"))
	if len(a1) == 0 || string(a1) != string(a2) {
		t.Fatal("collector key not restored")
	}
	st2, err := openStore(dbPath(dst))
	if err != nil {
		t.Fatal(err)
	}
	conns := st2.conns()
	st2.db.Close()
	if len(conns) != 1 || conns[0].Secret != "s3cret" {
		t.Fatalf("secrets didn't survive the move: %+v", conns)
	}
	// restoring again keeps what it replaced
	if err := restoreFrom(dst, file); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(dst.StateDir, "before-restore-*", backupDB)); len(m) == 0 {
		t.Fatal("the replaced database wasn't kept")
	}
}
