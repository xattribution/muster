package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestLiveBootstrap signs in to a real host and sets it up:
// MUSTER_LIVE_SSH=host:port MUSTER_LIVE_USER=.. MUSTER_LIVE_PASS=..
func TestLiveBootstrap(t *testing.T) {
	addr, user, pass := os.Getenv("MUSTER_LIVE_SSH"), os.Getenv("MUSTER_LIVE_USER"), os.Getenv("MUSTER_LIVE_PASS")
	if addr == "" {
		t.Skip("MUSTER_LIVE_SSH not set")
	}
	a := testApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := a.bootstrapHost(ctx, HostLogin{Address: addr, User: user, Password: pass + "x"}); err == nil || !strings.Contains(err.Error(), "didn't work") {
		t.Fatalf("a wrong password: %v", err)
	}
	res, err := a.bootstrapHost(ctx, HostLogin{Address: addr, User: user, Password: pass, Name: "livebox"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", res)
	if !res.Checked || res.System != "linux" || res.Console != user {
		t.Fatalf("result: %+v", res)
	}
	if pid := os.Getenv("MUSTER_LIVE_SSHD_PID"); pid != "" { // sshd here has no service manager to reload it
		_ = exec.Command("kill", "-HUP", pid).Run()
		time.Sleep(time.Second)
	}
	s, err := a.openTerminal(ctx, "livebox", "test", 80, 24)
	if err != nil {
		t.Fatalf("console: %v", err)
	}
	_, _ = s.stdin.Write([]byte("echo console-$((40+2))\n"))
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(s.snapshotText(50), "console-42") && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(s.snapshotText(50), "console-42") {
		t.Fatalf("console output: %q", s.snapshotText(50))
	}
	s.end("test over")
	as, ok := a.st.assetByName("livebox")
	if !ok || as.LastSeen == 0 {
		t.Fatalf("asset: %+v", as)
	}
}
