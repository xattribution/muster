package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublishedAppWinsAndServes(t *testing.T) {
	cfg := Config{StateDir: t.TempDir()}
	if _, _, ok := latestApp(cfg); ok {
		t.Fatal("no app yet")
	}
	apk := filepath.Join(t.TempDir(), "a.apk")
	_ = os.WriteFile(apk, []byte("PK fake apk"), 0o600)
	r, err := publishApp(cfg, apk, "0.2.0", "2000")
	if err != nil {
		t.Fatal(err)
	}
	got, _, ok := latestApp(cfg)
	if !ok || got != r || got.Size != 11 || len(got.SHA256) != 64 {
		t.Fatalf("latest: %+v %v", got, ok)
	}
	if _, err := publishApp(cfg, apk, "x", "-1"); err == nil {
		t.Fatal("took a bad version code")
	}
}
