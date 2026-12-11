# Muster

Muster keeps every machine and app in a homelab inside its own fix windows. It shows one number, the share of your lab that is inside policy, plus what is overdue, what is due next, which backups are past their target, and what changed on each host since its baseline. A Glance page shows each host's CPU, memory and disks, its containers, who is signed in, failed services and what it serves on the network. It reads Linux hosts over SSH, Proxmox VE and TrueNAS, and never changes anything on them. It can also sync with an Obsidian wiki: it reads your host notes and writes a status note per machine into its own folder.

## Start here

1. On your Docker host, run:
   ```bash
   curl -fsSL https://raw.githubusercontent.com/xattribution/muster/main/install.sh | sudo bash -s -- install
   ```
2. Open `https://<server-ip>:39417`, accept the self-signed certificate once, and enter the setup key from `docker logs muster`.
3. Create your login, then connect your systems under **Settings**: Linux hosts (Muster shows a one-time setup to paste on each host), Proxmox VE (an API token with the PVEAuditor role), TrueNAS (an API key) and, if you use one, an Obsidian vault (the Local REST API plugin's key). Set each asset's tier under **Assets**.

## 1. Docker host

Muster installs into `~/muster`. Every command is one line:

| Task | Command |
|---|---|
| Update | `curl -fsSL https://raw.githubusercontent.com/xattribution/muster/main/install.sh \| sudo bash -s -- update` |
| Go back to a version | `... \| sudo bash -s -- update sha-1a2b3c4` (`update latest` follows new versions again) |
| Stop | `... \| sudo bash -s -- down` |
| Start | `... \| sudo bash -s -- up` |
| Clean up | `... \| sudo bash -s -- cleanup` |
| Back up | `... \| sudo bash -s -- backup` |
| Restore | `... \| sudo bash -s -- restore ~/muster/backups/<file>.db` |
| Status | `... \| sudo bash -s -- status` |
| Uninstall | `... \| sudo bash -s -- uninstall` |

Every update backs up the database first, then prints the command to go back. Clean up removes Muster images that no container uses, leftover files from updates, and all but the newest 14 backups. Stop and uninstall never delete your settings or backups.

To add many Linux hosts from a shell: run `docker exec muster muster host-setup` and paste its output on each host, then `docker exec muster muster add-host <name> <address> <internet|core|internal>`.

**AI agents.** Muster has an MCP server and a REST API. Create a token under Settings → Agents and API, then point an MCP client at `https://<server-ip>:39417/mcp` with the header `Authorization: Bearer <token>`. On the Docker host itself, `docker exec -i muster muster mcp` works with no token. A read-only token can see everything; a full-access token can also add connections, set tiers and maintenance, and accept risk.

To keep your own changes, such as a backup folder on the NAS, put them in `~/muster/compose.override.yaml`. Updates never touch that file.

## 2. Tailscale

Planned: built into Muster and set up in the app.

## 3. Android app

1. Download the latest `muster-*.apk` on your phone and open it to install.
2. In Muster on the web, open **Settings → Phones → Show code**.
3. In the app, tap **Scan the code** and then **Pair**.

To reach Muster away from home without opening a port, turn on **Reach from anywhere** under Settings → Phones.

## 4. iPhone

Planned.
