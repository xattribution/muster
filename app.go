package main

// The phone app, served by Muster so phones update from the server they are
// paired with, at home or through the bridge. A published copy in
// state/app (from `muster app publish`) wins over one built into the image
// (/usr/share/muster/app, put there by CI when it can sign). Each holds
// muster.apk and muster.json describing it.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const builtinAppDir = "/usr/share/muster/app"

type AppRelease struct {
	Version string `json:"version"`
	Code    int64  `json:"code"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

func appDirs(cfg Config) []string {
	return []string{filepath.Join(cfg.StateDir, "app"), builtinAppDir}
}

// latestApp is the newest release among the places Muster keeps one.
func latestApp(cfg Config) (AppRelease, string, bool) {
	var best AppRelease
	var bestDir string
	for _, d := range appDirs(cfg) {
		var r AppRelease
		b, err := os.ReadFile(filepath.Join(d, "muster.json"))
		if err != nil || json.Unmarshal(b, &r) != nil || r.Code <= 0 {
			continue
		}
		if fi, err := os.Stat(filepath.Join(d, "muster.apk")); err != nil || fi.Size() != r.Size {
			continue
		}
		if r.Code > best.Code {
			best, bestDir = r, d
		}
	}
	return best, bestDir, bestDir != ""
}

// publishApp copies a signed APK into state/app with its version.
func publishApp(cfg Config, apk, versionName, versionCode string) (AppRelease, error) {
	code, err := strconv.ParseInt(versionCode, 10, 64)
	if err != nil || code <= 0 {
		return AppRelease{}, errors.New("version code must be a positive number")
	}
	src, err := os.Open(apk)
	if err != nil {
		return AppRelease{}, err
	}
	defer src.Close()
	dir := filepath.Join(cfg.StateDir, "app")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return AppRelease{}, err
	}
	tmp, err := os.CreateTemp(dir, ".apk-")
	if err != nil {
		return AppRelease{}, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), src)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return AppRelease{}, err
	}
	r := AppRelease{Version: versionName, Code: code, SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, "muster.apk")); err != nil {
		return AppRelease{}, err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	return r, os.WriteFile(filepath.Join(dir, "muster.json"), b, 0o600)
}

func (a *App) apiAppLatest(w http.ResponseWriter, r *http.Request) {
	rel, _, ok := latestApp(a.cfg)
	if !ok {
		jsonErr(w, 404, "no app published on this Muster")
		return
	}
	jsonOut(w, 200, rel)
}

func (a *App) serveAPK(w http.ResponseWriter, r *http.Request) {
	rel, dir, ok := latestApp(a.cfg)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(dir, "muster.apk"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="muster-%s.apk"`, rel.Version))
	w.Header().Set("X-Muster-SHA256", rel.SHA256)
	// ranges, so a download that dropped (the phone slept, the network changed) resumes;
	// the ETag is the build's hash, so a resume never mixes two builds
	w.Header().Set("ETag", `"`+rel.SHA256+`"`)
	http.ServeContent(w, r, "muster.apk", time.Time{}, f)
}
