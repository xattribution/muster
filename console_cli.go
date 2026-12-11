package main

// `muster console <asset>`: the same certificate login as the web Console, in
// the terminal you run it from (on the Docker host: docker exec -it muster
// muster console pve1).

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func consoleCmd(cfg Config, asset string) error {
	st, err := openStore(dbPath(cfg))
	if err != nil {
		return err
	}
	a := newApp(cfg, st, nil)
	c, err := a.consoleConn(asset)
	if err != nil {
		st.db.Close()
		return err
	}
	auth, err := consoleAuth(cfg.StateDir, c.ConsoleUser, c.Name)
	if err != nil {
		st.db.Close()
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	client, err := sshDial(ctx, &c, c.ConsoleUser, auth, false)
	cancel()
	if err != nil {
		st.db.Close()
		return err
	}
	defer client.Close()
	id := newSessionID()
	_, _ = st.exec(`INSERT INTO console_log(id, asset, kind, account, client, started) VALUES(?,?,?,?,?,?)`, id, c.Name, "terminal", c.ConsoleUser, "command line", now())
	defer func() {
		_, _ = st.exec(`UPDATE console_log SET ended=?, why=? WHERE id=?`, now(), "The shell ended.", id)
		st.db.Close()
	}()
	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	fd := int(os.Stdin.Fd())
	cols, rows := 120, 32
	if term.IsTerminal(fd) {
		if w, h, err := term.GetSize(fd); err == nil {
			cols, rows = w, h
		}
		old, err := term.MakeRaw(fd)
		if err != nil {
			return err
		}
		defer term.Restore(fd, old)
		winch := make(chan os.Signal, 1)
		signal.Notify(winch, syscall.SIGWINCH)
		defer signal.Stop(winch)
		go func() {
			for range winch {
				if w, h, err := term.GetSize(fd); err == nil {
					_ = sess.WindowChange(h, w)
				}
			}
		}()
	} else {
		fmt.Fprintln(os.Stderr, "not a terminal: run it with docker exec -it")
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		return err
	}
	sess.Stdin, sess.Stdout, sess.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := sess.Shell(); err != nil {
		return err
	}
	return sess.Wait()
}
