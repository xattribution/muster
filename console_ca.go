package main

// The Console's SSH certificate authority. Hosts that ran the join command
// trust its public key for one account (the person who ran it with sudo), and
// only for a certificate naming that account. Each Console session signs a
// fresh key for five minutes: nothing reusable is left on the host, in the
// browser or on the phone, and removing /etc/ssh/muster_ca.pub on a host ends
// Console access there.

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const consoleCertLife = 5 * time.Minute

var consoleAccount = regexp.MustCompile(`(?i)^[a-z_][a-z0-9_.-]{0,31}$`) // Windows account names keep their case

func consoleCA(stateDir string) (ssh.Signer, error) {
	path := filepath.Join(stateDir, "ssh_ca_ed25519")
	if b, err := os.ReadFile(path); err == nil {
		return ssh.ParsePrivateKey(b)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	blk, err := ssh.MarshalPrivateKey(priv, "muster console ca")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(blk), 0o600); err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(priv)
}

// consoleAuth makes a one-session key and a certificate for account, good for
// five minutes (the session itself can last longer: SSH only checks at login).
func consoleAuth(stateDir, account, asset string) (ssh.AuthMethod, error) {
	if !consoleAccount.MatchString(account) {
		return nil, fmt.Errorf("no Console account for %s; run the join command on it again", asset)
	}
	ca, err := consoleCA(stateDir)
	if err != nil {
		return nil, err
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	key, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, err
	}
	t := time.Now()
	cert := &ssh.Certificate{
		Key:             key.PublicKey(),
		CertType:        ssh.UserCert,
		KeyId:           "muster console " + asset + " " + t.UTC().Format(time.RFC3339),
		ValidPrincipals: []string{account},
		ValidAfter:      uint64(t.Add(-time.Minute).Unix()),
		ValidBefore:     uint64(t.Add(consoleCertLife).Unix()),
		Permissions:     ssh.Permissions{Extensions: map[string]string{"permit-pty": "", "permit-user-rc": ""}},
	}
	if err := cert.SignCert(rand.Reader, ca); err != nil {
		return nil, err
	}
	cs, err := ssh.NewCertSigner(cert, key)
	if err != nil {
		return nil, err
	}
	return ssh.PublicKeys(cs), nil
}

// consoleSetup is the part of the join script that trusts the CA for the
// account that ran it. It changes sshd only through a drop-in (or, where sshd
// has no drop-in folder, two lines at the top of sshd_config), checks the
// result with sshd -t, and puts things back if the check fails.
func consoleSetup(caPub string) string {
	return `CONSOLE_USER="${MUSTER_CONSOLE_USER-${SUDO_USER:-}}"
CONSOLE_ON=""
# root only when asked for by name (signing in as root), and only where sshd lets root in with a key
if [ "$CONSOLE_USER" = root ] && { [ "${MUSTER_CONSOLE_USER-}" != root ] || sshd -T 2>/dev/null | grep -qi '^permitrootlogin no'; }; then
  [ "${MUSTER_CONSOLE_USER-}" = root ] && echo "sshd doesn't let root sign in, so the Console stays off. Sign in as another administrator to turn it on." >&2
  CONSOLE_USER=""
fi
if [ -n "$CONSOLE_USER" ] && id "$CONSOLE_USER" >/dev/null 2>&1 && [ -f /etc/ssh/sshd_config ] && command -v sshd >/dev/null; then
  echo '` + strings.TrimSpace(caPub) + `' > /etc/ssh/muster_ca.pub
  install -d -m 755 /etc/ssh/muster_principals
  echo "$CONSOLE_USER" > "/etc/ssh/muster_principals/$CONSOLE_USER"
  LINES='TrustedUserCAKeys /etc/ssh/muster_ca.pub
AuthorizedPrincipalsFile /etc/ssh/muster_principals/%u'
  if grep -qiE '^[[:space:]]*Include[[:space:]]+/etc/ssh/sshd_config.d/' /etc/ssh/sshd_config; then
    printf '%s\n' "# Muster Console: certificate logins for the accounts in muster_principals" "$LINES" > /etc/ssh/sshd_config.d/10-muster.conf
  elif ! grep -q '^# muster-console$' /etc/ssh/sshd_config; then
    cp /etc/ssh/sshd_config /etc/ssh/sshd_config.before-muster-console
    { echo '# muster-console'; printf '%s\n' "$LINES"; echo '# end muster-console'; cat /etc/ssh/sshd_config.before-muster-console; } > /etc/ssh/sshd_config
  fi
  if sshd -t 2>/dev/null; then
    systemctl reload ssh 2>/dev/null || systemctl reload sshd 2>/dev/null || service ssh reload 2>/dev/null || true
    CONSOLE_ON="$CONSOLE_USER"
    echo "Console turned on for $CONSOLE_USER."
  else
    rm -f /etc/ssh/sshd_config.d/10-muster.conf
    [ -f /etc/ssh/sshd_config.before-muster-console ] && mv /etc/ssh/sshd_config.before-muster-console /etc/ssh/sshd_config
    echo "sshd didn't accept the Console settings, so they were taken back out. Monitoring still works." >&2
  fi
fi`
}

// consoleRemove undoes consoleSetup.
const consoleRemove = `rm -f /etc/ssh/sshd_config.d/10-muster.conf /etc/ssh/muster_ca.pub
rm -rf /etc/ssh/muster_principals
if grep -q '^# muster-console$' /etc/ssh/sshd_config 2>/dev/null; then
  sed -i '/^# muster-console$/,/^# end muster-console$/d' /etc/ssh/sshd_config
fi
systemctl reload ssh 2>/dev/null || systemctl reload sshd 2>/dev/null || true`
