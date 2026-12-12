package main

// Adding a host with an administrator's credentials, as an alternative to pasting
// the join command: Muster signs in once with them, runs the same setup the join
// command runs (making the restricted muster account, and on Windows turning on
// OpenSSH Server first), signs out, and from then on uses only its own key. The
// password is used for that one sign-in and sudo, kept in memory for the length of
// the call, and never written anywhere.
//
// Linux and other Unix-like hosts are reached over SSH. Windows is reached over SSH
// when OpenSSH Server is already on, otherwise over WinRM (port 5985, NTLM with
// message encryption, which Windows Server has on by default).

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/masterzen/winrm"
	"golang.org/x/crypto/ssh"
)

//go:embed scripts/muster-report.ps1
var windowsReport string

//go:embed scripts/windows-setup.ps1
var windowsSetupTemplate string

// windowsSetup fills in the Windows setup script.
func windowsSetup(pub, caPub, consoleUser string) string {
	r := strings.NewReplacer(
		"{{PUB}}", psQuote(strings.TrimSpace(pub)),
		"{{CA}}", psQuote(strings.TrimSpace(caPub)),
		"{{CONSOLE_USER}}", psQuote(consoleUser),
		"{{REPORT_B64}}", base64.StdEncoding.EncodeToString([]byte(windowsReport)),
	)
	return r.Replace(windowsSetupTemplate)
}

// psQuote makes s safe inside a single-quoted PowerShell string.
func psQuote(s string) string { return strings.ReplaceAll(s, "'", "''") }

// psEncoded is powershell.exe's -EncodedCommand form: UTF-16LE, base64.
func psEncoded(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func psCommand(script string) string {
	return "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + psEncoded(script)
}

// HostLogin is what the owner gives to add a host by signing in.
type HostLogin struct {
	Address  string
	Port     int
	User     string
	Password string
	Name     string
	Tier     string
}

// BootstrapResult says what happened, for the page, the app and agents.
type BootstrapResult struct {
	Name    string   `json:"name"`
	System  string   `json:"system"` // linux or windows
	Via     string   `json:"via"`    // ssh or winrm
	Console string   `json:"console_account,omitempty"`
	Checked bool     `json:"checked"`
	Check   string   `json:"check"`
	Steps   []string `json:"steps"`
}

var errBadLogin = errors.New("the user name or password didn't work")

func (a *App) bootstrapHost(ctx context.Context, in HostLogin) (BootstrapResult, error) {
	res := BootstrapResult{Steps: []string{}}
	in.Address = strings.TrimSpace(in.Address)
	if h, p, err := net.SplitHostPort(in.Address); err == nil {
		in.Address = h
		if n, _ := strconv.Atoi(p); n > 0 && in.Port == 0 {
			in.Port = n
		}
	}
	if in.Address == "" || (net.ParseIP(in.Address) == nil && !joinName.MatchString(in.Address)) {
		return res, errors.New("enter the host's name or IP address")
	}
	if strings.TrimSpace(in.User) == "" || in.Password == "" {
		return res, errors.New("enter an administrator's user name and password")
	}
	if in.Port == 0 {
		in.Port = 22
	}
	signer, err := sshSigner(a.cfg.StateDir)
	if err != nil {
		return res, err
	}
	ca, err := consoleCA(a.cfg.StateDir)
	if err != nil {
		return res, err
	}
	pub := string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	caPub := string(ssh.MarshalAuthorizedKey(ca.PublicKey()))
	account := in.User
	if i := strings.LastIndexAny(account, `\@`); i >= 0 && strings.Contains(account, `\`) {
		account = account[i+1:] // DOMAIN\user signs in; the Console logs in as user
	}

	c := Conn{Kind: "ssh", Host: in.Address, Port: in.Port, Tier: in.Tier}
	var out string
	client, sshErr := sshDial(ctx, &c, in.User, ssh.Password(in.Password), true)
	if sshErr == nil {
		res.Via = "ssh"
		res.Steps = append(res.Steps, fmt.Sprintf("Signed in to %s as %s over SSH", in.Address, in.User))
		out, res.System, err = bootstrapOverSSH(ctx, client, in, account, pub, caPub)
		client.Close()
		res.Steps = append(res.Steps, "Signed out of "+in.User+"'s session")
		if err != nil {
			return res, err
		}
	} else if isAuthErr(sshErr) {
		return res, errBadLogin
	} else if winrmOpen(in.Address) {
		res.Via, res.System = "winrm", "windows"
		res.Steps = append(res.Steps, "No SSH on "+in.Address+"; signing in over WinRM")
		out, err = bootstrapOverWinRM(ctx, in, windowsSetup(pub, caPub, account))
		if err != nil {
			return res, err
		}
		c.Port, c.Pin = 22, "" // the host key comes from the script's output below
	} else {
		return res, fmt.Errorf("couldn't reach %s over SSH (port %d) or WinRM (port 5985): %v", in.Address, in.Port, sshErr)
	}
	marks := markers(out)
	if res.System == "windows" {
		c.Port = 22
		res.Steps = append(res.Steps, "Turned on OpenSSH Server and added the muster account")
		if k := marks["HOSTKEY"]; k != "" {
			if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k)); err == nil {
				if res.Via == "winrm" || c.Pin == "" {
					c.Pin = ssh.FingerprintSHA256(key)
				}
			}
		}
	} else {
		res.Steps = append(res.Steps, "Added the muster account and its report")
	}
	if u := marks["CONSOLE_ON"]; consoleAccount.MatchString(u) {
		c.ConsoleUser = u
		res.Console = u
		res.Steps = append(res.Steps, "Turned on the Console for "+u)
	}
	c.Name = strings.TrimSpace(in.Name)
	if c.Name == "" {
		c.Name = strings.ToLower(marks["HOSTNAME"])
	}
	if !joinName.MatchString(c.Name) {
		c.Name = strings.ReplaceAll(in.Address, ":", "-")
	}
	// a host Muster already has keeps its name and tier
	for _, old := range a.st.conns() {
		if old.Kind == "ssh" && (strings.EqualFold(old.Name, c.Name) || old.Host == c.Host) {
			c.ID, c.Name = old.ID, old.Name
			if in.Tier == "" {
				c.Tier = old.Tier
			}
		}
	}
	if !validTier(c.Tier) {
		c.Tier = "internal"
	}
	if c.ID, err = a.st.saveConn(c); err != nil {
		return res, err
	}
	res.Name = c.Name
	if res.System == "windows" {
		// sshd restarts a few seconds after the setup, from the host's side
		select {
		case <-time.After(6 * time.Second):
		case <-ctx.Done():
		}
	}
	if err := a.runConn(ctx, c); err != nil {
		res.Check = "Added, but the first check failed: " + err.Error()
	} else {
		res.Checked, res.Check = true, "Checked with Muster's own key"
	}
	return res, nil
}

func isAuthErr(err error) bool {
	s := err.Error()
	return strings.Contains(s, "unable to authenticate") || strings.Contains(s, "no supported methods remain")
}

func winrmOpen(host string) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, "5985"), 4*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// markers reads the MUSTER_KEY=value lines the setup scripts print.
func markers(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if k, v, ok := strings.Cut(l, "="); ok && strings.HasPrefix(k, "MUSTER_") {
			m[strings.TrimPrefix(k, "MUSTER_")] = strings.TrimSpace(v)
		}
	}
	return m
}

func sshRun(ctx context.Context, client *ssh.Client, cmd string, stdin io.Reader) (string, error) {
	sess, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	// stdout and stderr are copied by two goroutines: one buffer behind a lock,
	// or the writes race and output goes missing
	out := &lockedBuffer{}
	sess.Stdout, sess.Stderr, sess.Stdin = out, out, stdin
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case <-ctx.Done():
		return out.String(), ctx.Err()
	case err := <-done:
		return out.String(), err
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func bootstrapOverSSH(ctx context.Context, client *ssh.Client, in HostLogin, account, pub, caPub string) (string, string, error) {
	if out, err := sshRun(ctx, client, "uname -s", nil); err == nil && strings.TrimSpace(out) != "" {
		return bootstrapUnix(ctx, client, in, account, pub, caPub)
	}
	// only a host that says it's Windows gets the PowerShell setup
	if out, _ := sshRun(ctx, client, "cmd /c ver", nil); !strings.Contains(strings.ToLower(out), "windows") {
		return out, "", errors.New("signed in, but couldn't tell which system the host runs (uname and ver both failed)")
	}
	// Windows: OpenSSH's default shell is cmd or PowerShell, and both take this form
	out, err := uploadAndRun(ctx, func(cmd string) (string, error) { return sshRun(ctx, client, cmd, nil) }, windowsSetup(pub, caPub, account))
	return out, "windows", err
}

func bootstrapUnix(ctx context.Context, client *ssh.Client, in HostLogin, account, pub, caPub string) (string, string, error) {
	// the Console logs in as the account that signed in, root included
	console := account
	script := "set -e\nMUSTER_CONSOLE_USER='" + strings.ReplaceAll(console, "'", "") + "'\n" + hostInstallBody(pub) + "\n" + consoleSetup(caPub) +
		"\necho \"MUSTER_HOSTNAME=$(hostname -s 2>/dev/null || hostname)\"\necho \"MUSTER_CONSOLE_ON=$CONSOLE_ON\"\n"
	// the script goes to a private file first, so sudo can read the password from stdin
	file, err := sshRun(ctx, client, `umask 077; f=$(mktemp /tmp/muster-setup.XXXXXX) && cat > "$f" && echo "$f"`, strings.NewReader(script))
	file = strings.TrimSpace(file)
	if err != nil || !strings.HasPrefix(file, "/tmp/muster-setup.") || strings.ContainsAny(file, " '\"$;&|") {
		return file, "linux", fmt.Errorf("couldn't copy the setup to the host: %v", err)
	}
	run := `sh '` + file + `'; rc=$?; rm -f '` + file + `'; exit $rc`
	var stdin io.Reader
	if in.User != "root" {
		run = `sudo -S -p '' sh '` + file + `'; rc=$?; rm -f '` + file + `'; exit $rc`
		stdin = strings.NewReader(in.Password + "\n")
	}
	out, err := sshRun(ctx, client, run, stdin)
	if err != nil {
		if strings.Contains(out, "incorrect password") || strings.Contains(out, "Sorry, try again") {
			return out, "linux", errors.New(in.User + " couldn't use sudo with that password")
		}
		if strings.Contains(out, "not in the sudoers") || strings.Contains(out, "may not run sudo") {
			return out, "linux", errors.New(in.User + " isn't allowed to use sudo on this host")
		}
		return out, "linux", fmt.Errorf("the setup failed: %v %s", err, trunc(strings.TrimSpace(out), 300))
	}
	return out, "linux", nil
}

// uploadAndRun writes a PowerShell script to the host in pieces (cmd.exe takes at
// most 8191 characters in a command line) and runs it as the signed-in user.
func uploadAndRun(ctx context.Context, run func(cmd string) (string, error), script string) (string, error) {
	b64 := base64.StdEncoding.EncodeToString([]byte(script))
	name := "muster-setup-" + newSessionID()[:8]
	if _, err := run(psCommand(fmt.Sprintf(`Remove-Item (Join-Path $env:TEMP '%s.b64') -ErrorAction SilentlyContinue`, name))); err != nil {
		return "", fmt.Errorf("couldn't run PowerShell on the host: %v", err)
	}
	for i := 0; i < len(b64); i += 2400 {
		chunk := b64[i:min(len(b64), i+2400)]
		if out, err := run(psCommand(fmt.Sprintf(`Add-Content -Path (Join-Path $env:TEMP '%s.b64') -Value '%s' -NoNewline`, name, chunk))); err != nil {
			return out, fmt.Errorf("couldn't copy the setup to the host: %v", err)
		}
	}
	finish := fmt.Sprintf(`$b = Join-Path $env:TEMP '%[1]s.b64'; $p = Join-Path $env:TEMP '%[1]s.ps1'
[IO.File]::WriteAllText($p, [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String((Get-Content $b -Raw))))
try { & $p } finally { Remove-Item $b, $p -Force -ErrorAction SilentlyContinue }`, name)
	out, err := run(psCommand(finish))
	if err != nil {
		if strings.Contains(out, "administrator") {
			return out, errors.New("that account isn't an administrator on the host")
		}
		return out, fmt.Errorf("the setup failed: %v %s", err, trunc(strings.TrimSpace(out), 300))
	}
	return out, nil
}

func bootstrapOverWinRM(ctx context.Context, in HostLogin, script string) (string, error) {
	params := *winrm.DefaultParameters // a copy: the decorator below is this call's own
	enc, err := winrm.NewEncryption("ntlm")
	if err != nil {
		return "", err
	}
	params.TransportDecorator = func() winrm.Transporter { return enc }
	client, err := winrm.NewClientWithParameters(winrm.NewEndpoint(in.Address, 5985, false, false, nil, nil, nil, 2*time.Minute), in.User, in.Password, &params)
	if err != nil {
		return "", err
	}
	run := func(cmd string) (string, error) {
		stdout, stderr, code, err := client.RunWithContextWithString(ctx, cmd, "")
		if err != nil {
			if strings.Contains(err.Error(), "401") {
				return stdout, errBadLogin
			}
			return stdout + stderr, err
		}
		if code != 0 {
			return stdout + stderr, fmt.Errorf("exit %d", code)
		}
		return stdout + stderr, nil
	}
	return uploadAndRun(ctx, run, script)
}
