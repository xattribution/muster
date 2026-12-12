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
| Restore or move | `... \| sudo bash -s -- restore <file>.tar.gz` |
| Use your own relay | `... \| sudo bash -s -- relay <ticket>` (`relay off` goes back to the public relays) |
| Status | `... \| sudo bash -s -- status` |
| Uninstall | `... \| sudo bash -s -- uninstall` |

A backup is one file with the database and every key, so it also moves Muster: install on the new machine, then restore the file there. Paired phones keep working. Settings has a Download backup button too.

Every update backs up first, then prints the command to go back. Clean up removes Muster images that no container uses, leftover files from updates, and all but the newest 14 backups. Stop and uninstall never delete your settings or backups.

**Add a host.** Under Settings → Add a host (on the web or in the app), enter the host's name or IP and an administrator's user name and password. Muster signs in once, sets itself up (Linux over SSH; Windows over SSH or WinRM, turning on OpenSSH Server), signs out and uses its own key from then on. The password isn't stored. Or copy the command shown there (Linux, or PowerShell for Windows) and run it on the host; `docker exec muster muster join` prints it too. It sets up a `muster` account that can only run the read-only report, adds the host with its SSH key pinned, and prints the first check. One command works on any number of hosts for 24 hours. Add `-s -- --remove` after `sudo sh` to take a host off again.

**AI agents.** Muster has an MCP server and a REST API. Create a token under Settings → Agents and API, then point an MCP client at `https://<server-ip>:39417/mcp` with the header `Authorization: Bearer <token>`. On the Docker host itself, `docker exec -i muster muster mcp` works with no token. A read-only token can see everything; a full-access token can also add connections, set tiers and maintenance, and accept risk.

**Console.** Each asset page has Open terminal (Linux hosts and Proxmox nodes that ran the join command) or Open screen (Proxmox VMs and containers). The terminal logs in as the account that ran the join command, with a certificate Muster signs for five minutes, so there's no password or key to manage. It opens under the asset, and can be popped out or made full screen; other windows join the same shell and watch until they take control. Sessions close after 15 minutes without input. On the Docker host, `docker exec -it muster muster console <asset>` opens the same login in your terminal. Proxmox screens need the `VM.Console` privilege on Muster's token.

**Portainer.** Add it under Settings with an API key. Muster puts each stack under the host it runs on and lists what goes down with each system on its asset page.

**Updates.** The Updates page runs package, container, stack and TrueNAS app updates one at a time in a safe order, with a way back for each where there is one. Each part needs:

- Hosts: set up with this version (Add a host, or the join command) so they take Muster's update requests.
- Proxmox guests: `VM.Snapshot` on Muster's Proxmox token, for the snapshot taken first.
- Portainer stacks: an API key from a user who can manage stacks.
- TrueNAS apps: an API key from a user who can upgrade apps.

To keep your own changes, such as a backup folder on the NAS, put them in `~/muster/compose.override.yaml`. Updates never touch that file.

## 2. Tailscale

Planned: built into Muster and set up in the app.

## 3. Android app

1. On your phone, open Muster on the web, go to **Settings → Phones** and tap **Download** next to Android app. Open the file to install.
2. In Muster on the web, open **Settings → Phones → Show code**.
3. In the app, tap **Scan the code** and then **Pair**.

To reach Muster away from home without opening a port, turn on **Reach from anywhere** under Settings → Phones. The app's Settings shows how it reaches the bridge, and **Test** sends a request through the bridge alone.

The app updates itself from Muster: each launch checks for a newer build, and **Check** under App does it on demand. The download keeps going with the app in the background (a notification shows its progress) and picks up where it stopped if the connection drops. Android asks you to confirm the first update; after that, Android 12 and later install updates without asking. To publish a build, run `docker exec -i muster sh -c 'cat > /tmp/m.apk' < muster.apk` and then `docker exec muster muster app publish /tmp/m.apk <version> <code>`.

## 4. iPhone

Planned.
