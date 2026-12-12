# Muster design

This is the single source of truth for what Muster is, why it works the way it does, and how it is built. The visual system has its own file, [UI.md](UI.md). If code and this file disagree, fix one of them in the same change.

## 1. Intent

Muster is a single-pane management system for one person's homelab. It answers three questions on its first screen:

1. How much of the lab is inside policy right now?
2. What is overdue, and what is due next?
3. What changed, and is everything backed up?

From the same screens the owner can act: update, reboot, roll back, snapshot and back up. The phone app does the same from anywhere.

The concept comes from [brundles55/patch-watch](https://github.com/brundles55/patch-watch). Muster keeps its good ideas and replaces its scoring, collection stack and UI (section 14).

**Owner and environment.** Jared, a cyber operations NCO, runs a two-node Proxmox 9 cluster (pve1, pve2), TrueNAS SCALE with Docker apps (Immich, Nextcloud, Jellyfin, an arr stack, Dispatcharr, Portainer), Home Assistant, a UniFi gateway (site `craftynetworks`), and VPSs on Linode (`public-servr`, `ubuntu-us-central`) and RackNerd (`tinbadger-vps`, the Nginx Proxy Manager edge). Domains are in Cloudflare and the tailnet is Tailscale. He uses a Galaxy Z Fold, so the app and the web UI must work on the cover screen and unfolded. Leave out a powered-off Linode and the work-only GX10 boxes: neither is part of the lab.

**Non-goals.** Muster is not a SIEM, a log store, a general monitoring stack or a remote shell. It never runs free-form commands.

## 2. Status and milestones

The design canvas has every screen: <https://claude.ai/artifact/J1ZjzqiQrF5w4Bcd3dq5W1>.

| Milestone | Scope | State |
|---|---|---|
| 1 | Server, SQLite store, sign-in with the setup key, policy, findings and posture engine, daily muster, review queue, collectors for Linux over SSH, Proxmox VE (guests and backups) and TrueNAS (release, apps, replication), web UI (Overview, Assets, Asset, Policy, Settings), image and CI | Built |
| 1b | Glance page and asset sections (utilization, sessions, containers, failed services, listeners), Proxmox node and guest utilization, TrueNAS pools, the Obsidian wiki connection (section 5a), `host-setup` and `add-host` commands | Built |
| 1c | Agent access: one tool catalog (`ops.go`) served as a REST API, an MCP server over HTTP and stdio, and `muster call`; API tokens (read or full) in Settings and `muster token` (section 5b) | Built |
| 2 | Action catalog with safety nets and health checks, Changes page with rollback, Backups page with snapshot and backup actions | Updates built (section 8a): packages, Compose containers, Portainer stacks and TrueNAS apps, in order, with rollback. Next: reboots, the Backups page |
| 3 | Tailscale built in (tsnet), UniFi, Home Assistant, NPM, Cloudflare and Tailscale collectors, exposure-based tiers, OSV and Debian/Ubuntu tracker matching, KEV, Trivy image scans | Planned |
| 4 | Burrow's device channel and the tethersys bridge (section 11), the Android app (section 13) | Built |
| 4b | One-command host join (section 5c), backups that hold every key and move Muster to another machine, the Portainer connection, dependency links and the impact view (section 5d), the phone app served by Muster and updated from it | Built |
| 5 | Console: terminals over SSH certificates and Proxmox screens, embedded, popped out or full screen, shared windows, timeouts, CLI and agent tools (section 11b) | Built (web). Next: desktops on Linux hosts, the Console in the app, recording |

**Severity in milestone 1.** Until flaw matching lands (milestone 3), severities come from the update itself: a package from a `-security` origin is high, other package updates are low, a reboot for a newer kernel is high, any other pending reboot is hygiene, a TrueNAS release or app update is medium, and a backup or replication past its target is hygiene. A backup finding opens when the backup passes its target and goes overdue after the hygiene window.

**Code map.** `main.go` (config, commands, `host-setup`, `add-host`), `store.go` (schema, sealing), `policy.go`, `engine.go` (findings, posture, muster, review), `collect.go` (connections, scheduler, pinned HTTPS), `collect_ssh.go` and `scripts/muster-report`, `collect_api.go` (Proxmox, TrueNAS), `collect_obsidian.go` (the wiki), `ops.go` (the tool catalog), `api.go` (tokens, REST, MCP), `auth.go`, `web.go` with `web/*.html`, `web/static/app.css` and `web/static/app.js`, `tls.go` (copied from Burrow). Tests: `engine_test.go` (including the simulated week), `collect_test.go` (fake SSH, Proxmox and TrueNAS servers, pinning), `obsidian_test.go` (fake Local REST API), `api_test.go` (tokens, REST, MCP over HTTP and stdio), `web_test.go` (setup, sign-in, cross-site posts, policy). `demo_test.go` seeds sample data for looking at the UI.

## 3. Project conventions

- One branch, `main`. Commit and push straight to it; there are no feature branches or pull requests to merge.
- American spelling everywhere: code, comments, UI copy and docs.
- Plain sentences in docs and UI copy. No marketing words and no "this, not that" phrasing.
- Self-hosting: one-line install, update, down, up, cleanup, backup, restore and uninstall; installs into `~/muster`; the port is 39417; required setup happens in first-launch onboarding, not in config files.
- Build only what the owner asks for. If something is unclear, ask.

## 4. Architecture

| Part | Choice | Why |
|---|---|---|
| Server | One Go binary with SQLite (WAL), static build, Alpine image | Small, one file to back up, the same stack as Burrow so code can be shared |
| Web UI | Server-rendered HTML with small vanilla JS modules, no build step | Fast on a phone over the bridge, nothing to keep patched |
| Phone app | Native Android (Kotlin, Jetpack Compose), adaptive layouts | Burrow's `android/shared` channel client is reused as is |
| Off-network | Burrow's device channel plus a tethersys bridge (section 11) | No open ports, end-to-end encrypted, already proven in Burrow |
| Tailscale | Built in with `tailscale.com/tsnet`, set up in the web UI (section 11a) | One container: no sidecar, no TUN device, no extra capabilities |
| Collection | Pull from APIs and over SSH; no agents (section 5) | The lab is hypervisors, a NAS appliance, containers and network gear |

**Scheduler.** The official **muster** runs daily at 06:00 local time and records the posture number. Collectors also run on their own intervals (section 5). New flaw data is matched every night, and every finding is re-matched against all inventory every week, so a machine that changed is checked against older flaws too.

**Data model (SQLite).**

| Table | Holds |
|---|---|
| `assets` | One row per asset: name, kind, tier, weight, parent (a TrueNAS app's host), how it is reached, maintenance window |
| `observations` | Raw facts from collectors, with source and time. Never edited, pruned after 90 days |
| `findings` | Open and closed findings: asset, kind, severity, KEV flag, fix released at, due at, state, closed at, closed by evidence |
| `exceptions` | Accepted risks: finding, reason, expires (90 days at most) |
| `baseline` | Accepted drift items per asset (ports, users, keys, autostart) |
| `review` | Drift that differs from the baseline, waiting for a decision. Never scored |
| `musters` | One row per day: posture value and the inputs that produced it |
| `actions` | Every action run: who, from where (web, phone at home, phone via bridge), safety net, result, rollback link |
| `changes` | Every version change Muster saw, whoever made it, with old and new values and a rollback method |
| `backups` | Backup and snapshot jobs per asset, last good run, target, retention |
| `devices` | Paired phones (Burrow's schema) |
| `settings` | Policy windows, weights, muster time, silence limit, connector configs (secrets sealed), Tailscale options |

## 5. Collection

Every collector writes observations. Findings are derived from observations and close themselves when the next observation passes. Nobody closes a finding by hand.

| Source | How | Gives |
|---|---|---|
| Proxmox | API token, read plus a small action role | Node package updates, running vs installed kernel, guests, backup task results, snapshots |
| TrueNAS | API key | Release updates, app update availability and images, ZFS snapshots, replication results, boot environments |
| UniFi | Network integration API key | Firmware updates, clients and new devices, port forwards, config backups |
| Home Assistant | Long-lived token | `update.*` entities |
| Nginx Proxy Manager | API | Proxy hosts (exposure) and certificate expiry |
| Cloudflare | Read-only DNS token | Public records (exposure) |
| Tailscale | API key | Device key expiry, client versions |
| Docker hosts | Read-only socket proxy per host | Running images and digests |
| Linux hosts (Proxmox nodes, VPSs, VMs) | SSH as `muster` with Muster's own key, locked to one report script by a forced command in `authorized_keys` | Pending packages, security packages, reboot required, unattended-upgrades state, listening ports, users, admins, SSH keys. For the Glance page: load, memory, swap, disks, running and failed systemd services, Docker containers, who is signed in, the last logins, the GPU |
| Obsidian wiki | Local REST API plugin, API key | Host notes matched to assets (section 5a) |
| Flaw data | OSV, the Debian and Ubuntu security trackers, CISA KEV | Matches for packages and images. Distro trackers avoid false alarms where Debian backports a fix |
| Images | Nightly Trivy scan of every running image digest | Flaws in container images |
| Image updates | Registry digest checks (HEAD on the manifest, anonymous bearer token where the registry asks), cached for six hours, after every SSH or Portainer run and on demand (`check_updates`: all, one asset, one container) | "Update available: <container>", a low finding, when the registry's digest isn't among the image's own |

**Exposure** decides an asset's tier. An asset is internet-facing when an NPM proxy host, a Cloudflare record or a UniFi port forward points at it. The owner can override any tier.

**Glance data never scores.** Utilization, sessions, containers and failed services are shown, not scored. The one exception is a disk or pool at 90% or more, which opens a hygiene finding, and an unhealthy pool, which opens a high one.

**Host setup.** The setup Settings shows (and `muster host-setup` prints) carries the report script inline, so it works without reaching GitHub. `muster add-host <name> <address> <tier> [port]` registers a host and runs its first check; it needs no secret, so hosts can be added in bulk from a shell.

**Unknown is never green.** An asset that has not reported since the last muster has no answer; after 48 hours of silence it counts as out of policy, unless it has a maintenance entry with an end date.

## 5a. The Obsidian wiki

Muster and the homelab wiki keep each other up to date through the Local REST API plugin. The connection names the wiki's hosts folder and a separate folder that belongs to Muster.

- **Read.** Each host note is matched to an asset by its `muster:` frontmatter field, then `hostname:`, then the file name. Its role, summary, address, status and last update show on the asset page with an Open in Obsidian link. Settings lists active host notes with no asset and assets with no host note.
- **Disagreements go to Review.** A different IP than the one Muster connects to, or a note marked retired, inactive or archived for an asset that is answering, opens a Review item. Accepting it records it in the baseline; fixing the note closes it on the next sync. Nothing here scores.
- **Write.** After each sync Muster writes `Muster.md` (posture and a table of assets) and one status note per counted asset (state, open findings, host facts, containers, listeners, Proxmox backups) into its own folder. It only rewrites a note when the content changed. It never edits the wiki's own notes; to show a status note inside a host note, embed it with `![[<asset> status]]`. Status notes are named `<asset> status` so they never share a name with a host note, which would make the wiki's own `[[host]]` links ambiguous.
- The two folders may not overlap, and neither may leave the vault.

## 5b. Agents: the API and MCP

Muster is meant to be run by an agent as much as by hand. Every operation is a tool in one catalog, `ops.go`, and the catalog is served three ways, so a new tool shows up everywhere at once:

| Door | How | Auth |
|---|---|---|
| MCP over HTTP | `POST /mcp`, Streamable HTTP with JSON responses | `Authorization: Bearer mst_...` |
| MCP over stdio | `docker exec -i muster muster mcp` | Full access: whoever can exec into the container controls Muster anyway |
| REST | `GET /api/v1` lists tools with JSON schemas; `GET /api/v1/<tool>?k=v` runs a read tool; `POST /api/v1/<tool>` runs any tool with a JSON body | Bearer token |
| CLI | `muster call <tool> [json]`, arguments from stdin when the JSON is left out | Full access, inside the container |

- **Read tools:** posture, list_assets, get_asset (every fact Muster holds), list_findings, glance, list_review, get_policy, list_connections, host_setup, wiki_status.
- **Write tools:** add_connection (runs the first check), run_connection, delete_connection, set_tier, set_maintenance, set_counted, accept_risk, accept_review, take_muster. Write tools need a full-access token. The future action catalog (section 8) joins as write tools with the same safety nets.
- **Secrets go in and never come out.** No tool returns a secret. `muster call add_connection` reads its arguments from stdin, so a provisioning script can pipe a freshly made token from the source system into Muster without it appearing in a command line, a log or an agent's context. That is how connections are set up by an agent.
- **Tokens** are created in Settings (shown once) or with `muster token create <name> [read|full]`, stored as SHA-256 hashes, and revoked in Settings or with `muster token revoke <name>`. Failed bearer attempts are rate limited per address.
- Until Tailscale is built in (11a), the HTTPS certificate is self-signed, so a remote MCP client must trust it or use the stdio door over SSH.

## 6. Scoring

The headline is **posture**: the weighted share of assets inside their fix windows.

```
posture = Σ(weight × credit) ÷ Σ weight
```

**Weights by tier.** Internet-facing 3, core infrastructure 2, internal 1. Editable in Policy.

**Credit per asset.**

| Credit | When |
|---|---|
| 1 | Nothing overdue, and reported since the last muster |
| 0.5 | Only medium, low or hygiene items overdue |
| 0 | A KEV, critical or high item overdue, or silent past the limit |

**Fix windows, in days, starting when a fix is released** (not when the flaw is published):

| Severity | Internet-facing | Core | Internal |
|---|---|---|---|
| Known exploited (KEV) | 2 | 3 | 7 |
| Critical | 3 | 7 | 14 |
| High | 7 | 14 | 30 |
| Medium | 30 | 30 | 60 |
| Low | 90 | 90 | off |
| Hygiene (reboot pending, certificate expiry, key expiry, backup past target) | 7 | 7 | 14 |

**Rules that keep it stable.**

- A finding inside its window costs nothing. The number moves only when a window ends or a fix lands.
- A flaw with no fix released is listed as "watching" and never scored.
- Drift (new port, user, key, device) goes to Review and never changes posture.
- Switching a machine off cannot raise posture. Only a maintenance entry with an end date takes it out.
- An accepted risk needs a reason and expires after 90 days at most. It counts as in policy and stays visible.
- The official number is the one taken at the 06:00 muster. Trends use only those daily values; the live value is shown as "now".

**Why not patch-watch's score.** It started at 100 and subtracted points per open item, capped per category. Alerts took points off until dismissed, so it jumped on every sweep; once four machines needed work a fifth cost nothing; and switched-off machines were left out, so turning one off raised the score. In a simulated week it changed 9 times between 69 and 85, while this model changed 4 times between 88 and 98, each change tied to a deadline or a fix.

## 7. Findings, review, maintenance

- **Finding lifecycle:** opened by evidence, due at release + window, overdue after that, closed by evidence. The asset page shows the suspense as a timeline: fix released, seen at muster, now, window ends.
- **Review queue:** drift against the baseline. Each item is accepted into the baseline, named (a new device), or opened as a finding. Never scored.
- **Maintenance:** an entry with a start and an end. While active, the asset is out of the count. When it ends without the asset reporting, it counts as silent. When it returns, return checks run (fresh report, scan, versions against the snapshot taken when the entry began).

## 8. Actions

Actions come from a fixed catalog. Each one names its platforms, its safety net and its health check.

| Action | Safety net first | Health check |
|---|---|---|
| Update packages (apt) | Proxmox snapshot for a guest, provider backup for a VPS | Host answers SSH, services that were running are running |
| Update an app or image | Record the current digest | Container healthy, HTTP check if set |
| Reboot | Shows what goes down first | Host back and reporting |
| Take snapshot / back up now / replicate now | None needed | Job result |
| Roll back | Snapshot of the current state when possible | Same check as the update it undoes |

**Safety rules.**

- Every action that can't be undone, and every reboot, needs the asset's name typed. On the phone it also needs the phone's biometric prompt.
- Restarting the host Muster runs on needs the phrase `restart muster`.
- After an action, the health check has 10 minutes to pass. If it fails, Muster offers the rollback and asks before running it.
- Every action is written to `actions` with where it came from.

## 8a. Updates (built)

The Updates page (web and app) and the `updates`, `update` and `rollback` tools.

- **What's waiting.** Packages on every host Muster reaches over SSH (each with its from and to version), containers with a newer image (the image's version label now and in the registry, read from the new image's config, plus short digests), Portainer stacks with newer images, and TrueNAS apps with an upgrade.
- **Order.** Apps, containers and stacks first; then Proxmox guests; then other hosts; then Proxmox nodes, the NAS and anything others depend on; the host Muster runs on last. Within a level, fewer dependents first, then internal before core before internet-facing. A run goes one at a time and stops at the first failure.
- **How each runs.** Host packages and Compose containers go through the host's `muster-report`, whose forced command now passes Muster's request as one argument; the script accepts only `update packages`, `update container NAME` and `rollback container NAME IMAGE_ID` (names and ids are checked) and refuses anything else, so Muster's key still can't run arbitrary commands. Package upgrades use the distribution's manager (apt `upgrade --with-new-pkgs`, or `dist-upgrade` on Proxmox; dnf, yum, zypper, apk, pacman) and stop before anything that would remove a package. Containers are pulled and recreated with their own Compose project files. A Portainer stack is redeployed through Portainer with its images pulled. A TrueNAS app is upgraded through the TrueNAS API. A host set up before updates existed says so and is listed as not runnable until it's set up again.
- **Safety net first.** A Proxmox guest gets a snapshot (`muster-<time>`, the older Muster snapshots of that guest are removed once the update passes); a container's or stack's earlier images stay on the host; a TrueNAS app keeps its earlier version. If the snapshot can't be taken, nothing is changed.
- **Health check after.** Packages: the host reports again and no service that was running has failed. Containers: running for 10 seconds and healthy where they have a health check (up to 3 minutes). Stacks: every container back running. Apps: running. A failure keeps the way back, and Roll back runs it: the snapshot (and starts the guest), the earlier images, or the earlier app version.
- **Not here yet.** Reboots (a kernel update says a reboot is waiting), Windows updates, containers Compose didn't start, and Muster's own container (that's `install.sh update`).
- **History.** Every update and rollback is a row in `actions` with who started it (the web, the phone app, the API, MCP or `muster call`), the versions, the result and the tail of its output.

## 9. Changes and rollback

Muster records every version change it sees, including ones made outside it (TrueNAS UI, unattended upgrades, UniFi auto-update), with old and new values. Each change carries the rollback method its platform allows:

| Asset type | Rollback |
|---|---|
| Container or app image | Pin the previous digest and recreate |
| Proxmox guest | Restore the snapshot taken before the change |
| Proxmox node kernel | Pin the previous kernel and reboot |
| TrueNAS release | Boot the previous boot environment |
| VPS packages | Provider backup or snapshot, when one exists |
| UniFi firmware | Not reversible; the config backup is listed instead |
| Muster itself | `install.sh update <previous tag>`, plus `restore` of the pre-update backup |

The Changes page shows updates per week (healthy vs rolled back), how updates run (snapshot, apply, health check, roll back on failure), and the history with filters: all, by Muster, outside Muster, can roll back.

## 10. Backups and snapshots

- **Protection table:** every asset's backup method, last good run, target and retention. Past target is a hygiene finding, so it feeds posture.
- **Sources:** Proxmox backup jobs and snapshots, TrueNAS ZFS snapshots and replication, NPM config export, UniFi auto backup, and Muster's own database.
- **Actions:** back up now, snapshot now, replicate now, roll back to a snapshot, delete a snapshot.
- **Storage:** backup space used on the NAS, by source.
- **Muster's own data:** a daily database copy to `/backups` (mapped to the NAS through `compose.override.yaml`), keeping 14 days.

## 11. Remote access: the Burrow model

Muster uses the same system as Burrow (`xattribution/burrow`), so the phone keeps full control off-network without opening a port. Reuse Burrow's code rather than rewriting it: `devchan.go`, `devices.go`, `tether.go`, the `tether/` crate pinned to a tethersys revision, and `android/shared`. Burrow's `docs/DESIGN.md` sections 16 and 16c hold the byte layouts and tests.

1. **Pairing.** The web UI shows a one-time code (10 minutes) as a QR code. The app and server run ML-KEM-768 plus X25519, and both derive a device key. Nothing reusable is ever sent.
2. **Channel.** Every request goes over `POST /api/d` with a per-session key, sealed in AES-256-GCM segments, with replay protection. Inside, it runs as the device's user through an allowlist of handlers.
3. **Addresses.** On Wi-Fi the app tries the home address first; elsewhere it tries the bridge. It trusts Muster's self-signed certificate only by its pin.
4. **Bridge.** `muster-tether serve` is a tethersys node (relays, DNS, DHT, mDNS) that forwards to one loopback listener in Muster, which serves the channel and nothing else. It is off by default and turned on under Settings → Phones → Reach from anywhere. Phones get a one-use invite through the channel. Removing a phone cuts it off at once, even on an open connection.
5. **Private relay (optional).** Public relays are rate-limited, so a phone whose path stays relayed (both sides behind CGNAT, a plane's Starlink) is slow. A `tethersysd` server with a domain runs its own relay on port 443; its installer prints a server ticket. `install.sh relay <ticket>` puts it in `.env` as `MUSTER_TETHER_SERVER`; the bridge reads it from the environment (never the command line, since it carries the relay's access token) and starts in tethersys's Hybrid profile, and paired phones get the ticket in the server info inside the channel and use the same relay from their next start. The public relays stay as a fallback. Not deployed: Jared uses his VPN away from home for now.

**Inside the channel** (`deviceRoutes`): the tool catalog with full access (`/api/v1`), and the phone's own `/api/device/me`, `update`, `unpair` and `tether`. Policy, connections, tokens and phones are managed only in the web UI.

**Built:** `devchan.go` (copied, labels `muster-v1 ...`), `devices.go` (cut down to one owner; the device key is sealed in the database), `tether.go`, `tether/` (`muster-tether`), pairing and the phone list under Settings → Phones. `MUSTER_LAN_URL` sets the home address phones use when the browser's address isn't usable (localhost, a proxy). Tests: `devices_test.go` (Go reference client, replay, removal, keys sealed at rest), `tether_test.go` (the real bridge with `MUSTER_TEST_TETHER_BIN`), and `android/shared`'s interop tests against the real server.

## 11a. Tailscale, built in

Muster is one self-contained app. Tailscale runs inside the Muster process through Tailscale's Go library, `tailscale.com/tsnet`, so the container needs no sidecar, no `/dev/net/tun` and no added capabilities.

- **Setup in the UI.** Settings → Remote access → Tailscale. Until it is connected, the page shows the sign-in link (and a QR code of it) that tsnet reports, or takes an auth key. It finishes joining by itself once approved. Sign out logs the node out and deletes its key.
- **State.** The node's identity lives in `state/tailscale` (mode 0700). Backups include it only as an option, because restoring it on a second server would duplicate the machine.
- **Listening.** Muster serves the same handler on the tailnet listener as on the LAN listener. With "Use a Tailscale HTTPS certificate" on, it uses `ListenTLS`, so browsers trust `https://muster.<tailnet>.ts.net` with no warning; otherwise it serves its own certificate, pinned by the app.
- **Options.** Machine name (default `muster`), keep answering on the LAN port (default on), and run collectors through Tailscale, which dials hosts at their tailnet addresses through the tsnet dialer instead of public ones.
- **Not used:** Tailscale Serve, Funnel and exit nodes. Muster never changes tailnet settings or ACLs.
- **Remote phone access** still goes through the device channel and the bridge (section 11). Tailscale is an extra way in for the web UI and for collectors; the app works with or without it.
- Check the tsnet API against the version pinned in `go.mod` when building this; the names above match tsnet as of late 2026.

## 5b2. Review decisions

On the web an item opens to its details, a note and one Take action menu; in the app a swipe right accepts, a swipe left ignores, and a tap opens the details with Take action listing every choice with what it does. Each review item can be accepted (it joins the host's baseline), ignored (not approved, not worth acting on; it leaves the list and the asset page keeps it under Ignored with the note) or flagged (it stays at the top, marked, with a note). Every decision is kept with its note and time in `review_log`. Each item carries a plain-text account (what changed, when, the asset, its address, the socket and process for a port) to copy, and the same text wrapped in a question for an AI. Muster's own sockets (`muster`, `muster-tether`) are never drift: the bridge picks some ports at random.

## 5c. Joining a host

Settings → Add a Linux host shows one line to run on the host: `curl -fsSk --pinnedpubkey sha256//<Muster's key> https://<muster>/join/<token> | sudo sh`. The pin makes the self-signed certificate safe to use (curl checks it even with `-k`). The script it serves (`join.go`) makes the restricted `muster` account, installs the report script, trusts the Console's certificate authority for the account that ran `sudo` (section 11b), and posts the host's name, SSH port, host key and that account back. Muster adds the host with its key already pinned and prints the first check. A token works on any number of hosts for 24 hours; `MUSTER_NAME`, `MUSTER_ADDR`, `MUSTER_TIER` and `MUSTER_CONSOLE_USER` override what the script finds, and `sudo sh -s -- --remove` undoes it. `muster join [tier]`, the `host_setup` and `new_join_command` tools give the same line.

**Signing in instead** (`bootstrap.go`, the `add_host` tool, Settings → Add a host on the web and in the app): the owner gives a host name or IP, an administrator account and its password. Muster signs in once over SSH (on Windows without SSH, over WinRM on port 5985 with NTLM message encryption), runs the same setup the join command runs, signs out, and checks the host with its own key. On Linux the script goes to a private temporary file and runs under `sudo -S`, so the password only ever reaches sudo's prompt; on Windows it is copied in pieces (cmd.exe takes 8191 characters) and run in PowerShell. The password lives in memory for that call and is never stored or logged. `bootstrap_live_test.go` runs it against a real sshd.

**Other Linux families.** The setup adds sudo and bash where the distribution leaves them out (Alpine), makes the account with `useradd` or BusyBox `adduser`, and gives it no password (`*`, not a locked `!`, which sshd without PAM refuses). The report reads pending updates from apt, dnf or yum (security from the advisories), zypper, apk or pacman, and falls back to `netstat` where `ss` is missing.

**Windows** (`scripts/windows-setup.ps1`, `scripts/muster-report.ps1`): the setup turns on OpenSSH Server (part of Windows 10 1809, Server 2019 and later), adds a local `muster` account with a random password nobody knows, hidden from the sign-in screen, and gives it a `Match User muster` block whose `ForceCommand` runs the report and nothing else. The Console's CA is trusted for the administrator who set it up. The report covers the same fields as Linux: pending updates from the Windows Update Agent (definition updates left out), reboot markers, listeners with their processes, local accounts and administrators, load, memory, disks (mapped drives count as NAS links), failed automatic services, containers and sessions. The join command has a PowerShell form for an administrator prompt.

## 5d. Dependencies and impact

Muster links assets two ways. An asset's parent says where it runs: a VM on its Proxmox node, a TrueNAS app on TrueNAS, a Portainer stack on its Docker host. The `deps` table holds the rest, each written by the collector that saw it: a host with an NFS or SMB mount stores data on the system serving it (from the report's `df` sources), a Proxmox node with NFS or SMB storage stores VM disks on, or backs up to, that system, a stack is managed by Portainer, and the owner can add a link by hand (`set_dependency`). The impact view (`impact` tool, and "If this goes down" on each asset page) walks those links down from an asset as a tree; "managed by" and "backs up to" show what is affected without passing it on, since Portainer going down leaves its stacks running.

**Portainer** (`collect_portainer.go`) reads with an API key. Each environment is matched to an asset by Docker's host name, then by its address, and the local socket goes to the host Portainer runs on. Compose projects become stack assets under that host with their containers; an unhealthy or restarting container is a hygiene finding. TrueNAS's own app containers (`ix-*`) are left to the TrueNAS connection.

**Host networking.** The container runs with `network_mode: host` and the bridge on a fixed UDP port (`MUSTER_TETHER_PORT`, 39418). Behind Docker's bridge network the bridge only knew its 172.17 address, so no phone could reach it directly and every request took the relay (measured from a PC on the LAN: 140 ms a request through the US-West relay against 1 ms to the home address). With host networking the same test is 1 to 2 ms on the LAN, and about 73 ms from a VPS on the mainland, the same as an SSH tunnel to the home address over that path. `live_test.go` holds the measurement; run it with a throwaway device from `muster device add`.

## 11b. Console (milestone 5)

**In the app** the terminal runs over the device channel: `console_open` with `attach` adds a polling window that takes control, `console_read` long-polls for output by offset, and `console_write` sends keys and sizes. Agents can drive a terminal the same way. The app draws it with xterm.js in a WebView, with a key bar for Esc, Tab, Ctrl and arrows.

**Built:** terminals for every host that ran the join command (`console.go`, `console_ca.go`), Proxmox VM and container screens through `vncproxy` (`console_pve.go`, the token needs `VM.Console`), the pane on each asset page with Control and View only, pop-out and full screen, one shell shared by every window with control passed between them, the idle warning and limits below, Settings → Console with open sessions and history, `muster console <asset>`, and the `console_open`, `console_sessions`, `console_snapshot` and `console_end` tools. The browser side is xterm.js and noVNC, vendored in `web/static/vendor`. **Next:** desktops on Linux hosts, the Console in the app over the device channel, clipboard and file drop, recording.

The plan as written:

Remote access to every asset, built into Muster like Guacamole or RustDesk but without their parts showing: one click from an asset opens a live terminal or desktop, interactive or view-only, in a resizable pane beside the asset or popped out into its own window. Everything runs inside the one container and needs nothing installed on the hosts. The owner never types a password or copies a key to get a session.

**Agentless, by the shortest path each asset already offers:**

| Asset | Terminal | Desktop |
|---|---|---|
| Proxmox VMs and containers | Proxmox `termproxy` through the API token | Proxmox `vncproxy` (the VM's virtual screen, so it works before boot, in the BIOS and with no network in the guest) |
| Linux hosts | SSH from Muster's own Go client | A VNC or RDP server on the host, bound to localhost and reached through the SSH connection; Muster turns one on when it isn't there (below) |
| Proxmox nodes, TrueNAS | SSH; the TrueNAS shell through its API | Not needed |
| Windows (later) | OpenSSH | RDP, enabled through WinRM or OpenSSH on first use |

**Credentials Muster handles itself:**
- **SSH certificates, not passwords or standing keys.** Muster runs a small SSH certificate authority. The one-time host setup (section 5) gains an optional line that trusts Muster's CA (`TrustedUserCAKeys`) for named accounts. Each session gets a certificate valid for five minutes, for that one account, signed when the session opens. Nothing reusable sits on the host or in the browser, and removing the CA line revokes everything.
- **Proxmox:** the connection's token gains the `VM.Console` privilege (and `Sys.Console` for node shells) when the owner turns the Console on; Muster asks for it during setup and says what it adds.
- **Turning a desktop on:** when a host has no VNC or RDP server, Muster offers one click that installs and starts the right one for the host (wayvnc or gnome-remote-desktop for Wayland, x11vnc or xrdp for X11, decided from what the report says is running), bound to 127.0.0.1 only, through a fixed, reviewed script run with the session certificate and sudo. It is recorded in Changes, so it can be rolled back (stopped and removed) like any other change.

**In the container, one process:** SSH and the terminal protocol in Go (`golang.org/x/crypto/ssh`), VNC (RFB) proxied in Go and drawn in the browser on a canvas, RDP decoded in the browser by IronRDP's WebAssembly client with Muster acting as its gateway (RDCleanPath), so no guacd, no Java and no second container. The terminal in the browser is a small canvas terminal served from `web/static`.

**Sessions:**
- Started from an asset (a Console button and a live thumbnail), from Glance, or from the app. Each opens in an embedded pane that resizes with the window and can be popped out (a separate window on the same signed-in session) or made full screen; the remote screen follows the pane size where the protocol allows (RDP and newer VNC servers), and scales otherwise.
- **Snapshot mode:** a refreshing still of the screen (or the last lines of the terminal) for looking without touching; one click switches to interactive.
- **One controller, many viewers:** a second window on the same asset joins view-only until it asks for control.
- **Timeouts:** idle sessions warn at 13 minutes and close at 15; every session has a hard limit (8 hours); closing the last window ends it after a short grace period so a reload reconnects instead of starting over. Sessions survive a dropped network for 60 seconds.
- **Settings → Console** lists open sessions with who, where, since when and from which device, and ends any of them.
- **Audit:** every session's start, end, account, asset and client goes to the change history. Recording (terminal transcript or screen video) is off by default and can be turned on per asset.
- **Clipboard and files:** clipboard sync both ways, and files dropped on a terminal or desktop go over SFTP to the account's home folder.
- **Security:** sessions ride Muster's own TLS listener (and the device channel on the phone); hosts never open a new port to the network; tokens for a session are bound to the signed-in browser session and die with it; the CA key is sealed like other secrets.

**In the app:** the same sessions over the encrypted device channel, which gains a streaming mode (a long-lived, full-duplex sealed stream) for this. Terminal with a key bar for Esc, Ctrl, Tab and arrows; desktop with pinch to zoom and a trackpad mode; on the unfolded Fold the session takes the detail pane, or the whole screen.

**Tools:** `console_open` (returns a URL for a pop-out session), `console_sessions`, `console_end`, and `console_snapshot` (a PNG of the screen), so an agent can look at a machine's screen and the owner can hand it a session.

## 12. Deployment

- **Image:** `ghcr.io/xattribution/muster`, multi-arch (amd64, arm64), tagged `latest`, semver and `sha-<commit>`. The healthcheck is `muster healthcheck`.
- **One container.** The image holds the `muster` binary (with Tailscale built in) and the `muster-tether` bridge binary that it starts and supervises, as Burrow does.
- **install.sh:** `install`, `update [version]`, `up`, `down`, `cleanup`, `backup`, `restore <file>`, `status`, `logs`, `uninstall`. It keeps edits to `compose.yaml` by writing `compose.yaml.new` instead, and points users to `compose.override.yaml`.
- **Secrets:** connector secrets are sealed with a key in `state/` (mode 0600). `.env` is mode 0600. Agent and collector keys never leave `state/`.

## 13. Phone app (`android/`)

Built from Burrow's Android app: `android/shared` holds the channel client (`Channel.kt`, `Protocol.kt`, `Crypto`, the OkHttp transport, copied with `muster-v1` labels) and `MusterApi.kt`, the tool catalog's shapes. `android/app` holds pairing (QR scan or pasted link), the Keystore-sealed device key, the tethersys client (`Tether.kt`, the native library from `android/tether/build.sh`) and the screens in Jetpack Compose with Material 3 and Muster's own tokens (`ui/theme/Theme.kt`).

- **Destinations:** Updates (the waiting list in run order with Update all, swipe right to update one, tap for versions, packages and the way back; the running steps; the history with Roll back), Home (the `dashboard` tool: posture card, tiles for open findings, updates waiting, containers running and review, failing sources, Needs you, the busiest hosts, Coming up), Glance (Hosts: one row per host with CPU, memory and disk meters, sessions, failed services; Connections: every socket from the `network` tool by device, by port or by protocol, containers included), Assets (List grouped by state, or Map: the web's `map.js` in a WebView fed by the `map` and `network` tools; detail with a Terminal row, findings, containers with image update status and checks, host, listening ports, sessions, Proxmox guest, wiki, and the asset's tier, maintenance and counting), Review, Settings (connections with Run, how the phone reaches Muster, Reach from anywhere, remove this phone). Backups and Changes join with milestone 2.
- **Window sizes:** a bottom bar on the cover screen, a rail when unfolded, and Assets as list and detail side by side when there is room (`NavigableListDetailPaneScaffold`).
- **Changes from the phone:** accept risk (reason and days) and maintenance open bottom sheets; tier is a segmented control; every change is a tool call, so the phone can do exactly what the catalog allows.
- **Tests:** `android/shared` interop tests run the Kotlin client against the real Go server; `UiTest` runs the app under Robolectric against a server seeded with the demo data at the cover and unfolded sizes and saves screenshots (`:app:recordRoborazziDebug`).
- **App updates:** the phone downloads a newer build through the channel into a file that survives a dropped connection; each try asks for the rest with a Range (the inner request passes `Range`, and the APK is served with `http.ServeContent` and the build hash as its ETag), so a sleep or network change costs nothing already received. A `dataSync` foreground service with a progress notification keeps the app running while it downloads. The file is checked against the published SHA-256 before Android installs it.
- **Screens keep their place:** each destination keeps its saved state while another is shown, and the last answer each screen loaded is kept for the process, and each page's scroll position is kept by the app rather than the screen, so a tab switch, a fold or a page built again after a change comes back with the same data and scroll position, and an answer under 15 seconds old isn't asked for again.
- **Releases:** the release APK is R8-shrunk, carries the arm64 tethersys library, and is signed with Muster's release key (`ANDROID_KEYSTORE_FILE`, `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS`). The key is kept on the docker VM in `~/muster-signing`; every release must use it, or phones can't update over the old version.

- **Cover screen:** large title, posture card, "Needs you", "Coming up", and a bottom navigation bar: Home, Glance, Assets, Review, Settings.
- **Unfolded:** navigation rail, findings grouped by urgency (overdue, due in 72 h, open), and the selected item's detail beside it. The main action sits at the bottom.
- **Confirmations:** bottom sheets that list what goes down, ask for the typed name, and put the red button next to Cancel.
- **Connection state:** a small line under the title says how the phone is connected (home, or away through the bridge).
- **Notifications:** one when a finding enters its last 72 hours, one when it goes overdue, one when a backup misses its target, one when an action finishes.

## 14. From patch-watch

**Kept:** unknown is never green; findings close themselves on passing evidence; KEV goes to the top; maintenance windows with return checks; a fixed action catalog with typed confirmation; a read-only status export for assistants (`/export`, read-only, for Claude sessions and MCP).

**Replaced:** the subtract-from-100 score (section 6); Fleet, MySQL, Redis and an agent on every host (section 5); the hand-maintained BIOS baseline; the glow, gradient and card-grid UI (UI.md).

## 15. Open questions

- Which Linux hosts get the `muster` SSH user first.
- Whether VPS rollback should rely on provider backups or on snapshots Muster triggers through the provider API.
- iPhone app timing (Burrow's roadmap puts the shared iOS core first).
