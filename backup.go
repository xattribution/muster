package main

// Backups that move: one .tar.gz holding a consistent copy of the database and
// every key Muster needs to read it and to keep its identity (the sealing key,
// the collector's SSH key, the HTTPS certificate the phones pin, the bridge's
// tethersys identity). Restoring one on another machine brings back everything,
// and paired phones keep working without pairing again.

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const backupDB = "muster.db"

// writeBackup streams a backup bundle of cfg's state folder to w.
func writeBackup(cfg Config, w io.Writer) error {
	tmp, err := os.MkdirTemp(cfg.StateDir, ".backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	snap := filepath.Join(tmp, backupDB)
	db, err := sql.Open("sqlite", "file:"+dbPath(cfg)+"?_pragma=busy_timeout(10000)")
	if err != nil {
		return err
	}
	_, err = db.Exec(`VACUUM INTO ?`, snap)
	db.Close()
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	add := func(name, path string) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: fi.Size(), ModTime: fi.ModTime(), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		return err
	}
	if err := add(backupDB, snap); err != nil {
		return err
	}
	err = filepath.WalkDir(cfg.StateDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(cfg.StateDir, path)
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".backup-") || rel == filepath.Join("tether", "blobs") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(rel, backupDB) || !d.Type().IsRegular() {
			return nil // the database went in as a snapshot; its -wal and -shm don't
		}
		return add(filepath.ToSlash(rel), path)
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func backupTo(cfg Config, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%s already exists", dst)
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := writeBackup(cfg, f); err != nil {
		f.Close()
		os.Remove(dst)
		return err
	}
	return f.Close()
}

// restoreFrom replaces the state folder's contents with a backup: a bundle from
// writeBackup, or a bare database copy from older versions. Run it with the
// server stopped. What it replaces is kept in state/before-restore-<time>.
func restoreFrom(cfg Config, src string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	keep := filepath.Join(cfg.StateDir, "before-restore-"+time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(keep, 0o700); err != nil {
		return err
	}
	moveAside := func(rel string) {
		p := filepath.Join(cfg.StateDir, rel)
		if _, err := os.Stat(p); err == nil {
			_ = os.MkdirAll(filepath.Dir(filepath.Join(keep, rel)), 0o700)
			_ = os.Rename(p, filepath.Join(keep, rel))
		}
	}
	for _, s := range []string{"", "-wal", "-shm"} {
		moveAside(backupDB + s)
	}
	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if n >= 15 && string(head[:15]) == "SQLite format 3" { // a database copy from before bundles
		out, err := os.OpenFile(dbPath(cfg), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, f)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return errors.New("that isn't a Muster backup")
	}
	tr := tar.NewReader(gz)
	sawDB := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(filepath.Clean(h.Name))
		if h.Typeflag != tar.TypeReg || filepath.IsAbs(name) || strings.HasPrefix(name, "..") {
			continue
		}
		moveAside(name)
		dst := filepath.Join(cfg.StateDir, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, io.LimitReader(tr, 4<<30)); err != nil {
			out.Close()
			return err
		}
		out.Close()
		sawDB = sawDB || name == backupDB
	}
	if !sawDB {
		return errors.New("the backup has no database in it")
	}
	return nil
}
