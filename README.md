# Muster

Muster keeps every machine, app and network device in a homelab inside its own fix windows. It shows one number, the share of your lab that is inside policy, plus what is overdue, what is due next, what changed since yesterday, and whether every backup is current. You can update, roll back, snapshot and back up from the same place, on the web or from the phone app, at home or away.

## Start here

1. On your Docker host, run:
   ```bash
   curl -fsSL https://raw.githubusercontent.com/xattribution/muster/main/install.sh | sudo bash -s -- install
   ```
2. Open `https://<server-ip>:39417`, accept the self-signed certificate once, and enter the setup key from `docker logs muster`.
3. Follow the first-launch steps: create your login, connect your systems (Proxmox, TrueNAS, UniFi, Home Assistant, Linux hosts), and pick a tier for anything Muster couldn't place by itself.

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

To keep your own changes, such as a backup folder on the NAS, put them in `~/muster/compose.override.yaml`. Updates never touch that file.

## 2. Tailscale (optional)

Tailscale is built into Muster, so there is nothing else to install. Open **Settings → Remote access → Tailscale** and either open the sign-in link it shows on any device signed in to your tailnet, or paste an auth key. Muster joins as `muster` and answers at `https://muster.<your-tailnet>.ts.net`, with a certificate browsers trust if HTTPS is on for your tailnet. It keeps answering on the LAN port unless you turn that off. **Sign out** takes it off the tailnet.

## 3. Android app

Open **Settings → Devices → Pair a phone** in the web UI and scan the code with the Muster app. The phone talks to Muster over its own encrypted channel, on your home network or away. Away from home, it connects through the Muster bridge without opening a port. Turn the bridge on under **Settings → Remote access**.

## 4. iPhone

Planned.
