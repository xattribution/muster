package main

// Review decisions. A review item is a change since a host's baseline (a new
// listening port, account, admin or SSH key) or a disagreement with the wiki. The
// owner can:
//   - accept it: it is expected, and joins the baseline;
//   - ignore it: not approved, but not worth acting on; it leaves the list and the
//     asset page keeps it, with the note, under Ignored;
//   - flag it: it stays at the top of the list, marked, with a note, until decided.
// Every decision is kept with its note and time in review_log. Review never scores.

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var migrations = []string{
	`ALTER TABLE review ADD COLUMN flagged INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE review ADD COLUMN note TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE baseline ADD COLUMN status TEXT NOT NULL DEFAULT 'accepted'`,
	`ALTER TABLE baseline ADD COLUMN note TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE baseline ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE baseline ADD COLUMN at INTEGER NOT NULL DEFAULT 0`,
	`CREATE TABLE IF NOT EXISTS review_log (id INTEGER PRIMARY KEY, asset TEXT NOT NULL, kind TEXT NOT NULL, key TEXT NOT NULL, title TEXT NOT NULL, decision TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL)`,
}

var reviewDecisions = map[string]bool{"accept": true, "ignore": true, "flag": true, "unflag": true}

// decideReview records a decision on review item id.
func (s *Store) decideReview(id int64, decision, note string) error {
	if !reviewDecisions[decision] {
		return errors.New("decision must be accept, ignore, flag or unflag")
	}
	note = trunc(strings.TrimSpace(note), 500)
	var assetID int64
	var asset, kind, key, title string
	err := s.db.QueryRow(`SELECT r.asset_id, a.name, r.kind, r.key, r.title FROM review r JOIN assets a ON a.id=r.asset_id WHERE r.id=?`, id).Scan(&assetID, &asset, &kind, &key, &title)
	if err == sql.ErrNoRows {
		return fmt.Errorf("no review item %d", id)
	} else if err != nil {
		return err
	}
	switch decision {
	case "accept", "ignore":
		status := map[string]string{"accept": "accepted", "ignore": "ignored"}[decision]
		if _, err := s.exec(`INSERT OR REPLACE INTO baseline(asset_id, kind, key, status, note, title, at) VALUES(?,?,?,?,?,?,?)`, assetID, kind, key, status, note, title, now()); err != nil {
			return err
		}
		if _, err := s.exec(`DELETE FROM review WHERE id=?`, id); err != nil {
			return err
		}
	case "flag":
		if _, err := s.exec(`UPDATE review SET flagged=1, note=? WHERE id=?`, note, id); err != nil {
			return err
		}
	case "unflag":
		if _, err := s.exec(`UPDATE review SET flagged=0 WHERE id=?`, id); err != nil {
			return err
		}
	}
	_, err = s.exec(`INSERT INTO review_log(asset, kind, key, title, decision, note, at) VALUES(?,?,?,?,?,?,?)`, asset, kind, key, title, decision, note, now())
	return err
}

// acceptReview is the one-tap accept.
func (s *Store) acceptReview(id int64) error { return s.decideReview(id, "accept", "") }

// Ignored is a baseline entry the owner ignored rather than accepted.
type Ignored struct {
	Kind, Key, Title, Note string
	At                     int64
}

func (s *Store) ignoredFor(assetID int64) []Ignored {
	rows, err := s.db.Query(`SELECT kind, key, title, note, at FROM baseline WHERE asset_id=? AND status='ignored' ORDER BY at DESC`, assetID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Ignored
	for rows.Next() {
		var i Ignored
		if rows.Scan(&i.Kind, &i.Key, &i.Title, &i.Note, &i.At) == nil {
			out = append(out, i)
		}
	}
	return out
}

var reviewKindText = map[string]string{
	"port":   "a new listening port",
	"user":   "a new account that can log in",
	"admin":  "a new account with admin rights",
	"sshkey": "a new SSH key",
	"wiki":   "a disagreement with the wiki",
	"client": "a new client",
}

// reviewDetail is a plain-text account of an item, to copy into a ticket or a
// note, or to paste into an AI chat.
func (s *Store) reviewDetail(r ReviewItem) string {
	var b strings.Builder
	what := reviewKindText[r.Kind]
	if what == "" {
		what = "a change"
	}
	fmt.Fprintf(&b, "%s: %s\n", r.Asset, r.Title)
	fmt.Fprintf(&b, "What: %s since the host's baseline (%s %s)\n", what, r.Kind, r.Key)
	fmt.Fprintf(&b, "First seen: %s\n", time.Unix(r.Seen, 0).UTC().Format("2006-01-02 15:04 UTC"))
	if as, ok := s.assetByName(r.Asset); ok {
		fmt.Fprintf(&b, "Asset: %s, %s tier", firstNonEmpty(as.Label, as.Kind), as.Tier)
		if as.Parent != "" {
			fmt.Fprintf(&b, ", runs on %s", as.Parent)
		}
		b.WriteString("\n")
		var hf HostFacts
		if _, ok := s.facts(as.ID, "ssh", &hf); ok && r.Kind == "port" {
			for _, l := range hf.Listeners {
				if r.Key == l.Proto+"/"+l.Port {
					fmt.Fprintf(&b, "Socket: %s %s on %s, process %s\n", strings.ToUpper(l.Proto), l.Port, l.Addr, firstNonEmpty(l.Proc, "unknown"))
				}
			}
		}
	}
	for _, c := range s.conns() {
		if strings.EqualFold(c.Name, r.Asset) && c.Host != "" {
			fmt.Fprintf(&b, "Address: %s\n", c.Host)
		}
	}
	if r.Note != "" {
		fmt.Fprintf(&b, "Note: %s\n", r.Note)
	}
	return strings.TrimRight(b.String(), "\n")
}

// reviewPrompt wraps the detail in a question for an AI.
func reviewPrompt(detail string) string {
	return "Muster, my homelab monitor, flagged this change on one of my hosts. Is it expected or a risk, how can I check what it is, and should I accept it into the host's baseline, ignore it, or act on it?\n\n" + detail
}
