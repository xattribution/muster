#!/usr/bin/env bash
# Muster installer for any Docker host.
#   curl -fsSL https://raw.githubusercontent.com/xattribution/muster/main/install.sh | sudo bash -s -- install
# Commands: install | update [version] | up | down | cleanup | backup | restore <file> |
#           tailscale <auth-key> | tailscale off | status | logs | uninstall
set -euo pipefail

REPO_RAW="${MUSTER_REPO_RAW:-https://raw.githubusercontent.com/xattribution/muster/main}"
OWNER="${SUDO_USER:-$(id -un)}"
HOME_DIR="$(getent passwd "$OWNER" | cut -d: -f6)"
DIR="${MUSTER_DIR:-$HOME_DIR/muster}"
KEEP_BACKUPS="${MUSTER_KEEP_BACKUPS:-14}"
cmd="${1:-help}"

need_root() { [ "$(id -u)" -eq 0 ] || { echo "Run with sudo."; exit 1; }; }
need_install() { [ -f "$DIR/.env" ] || { echo "No Muster install in $DIR. Set MUSTER_DIR if it lives elsewhere."; exit 1; }; }
compose() { (cd "$DIR" && docker compose "$@"); }
running() { [ -n "$(docker ps -q -f name='^muster$')" ]; }
healthy() { docker exec muster muster healthcheck >/dev/null 2>&1; }
wait_healthy() { for _ in $(seq 1 30); do healthy && return 0; sleep 2; done; return 1; }
backup_to() { docker exec muster muster backup "/backups/$1"; }
# set_env KEY VALUE writes KEY=VALUE into .env, or removes KEY when VALUE is empty
set_env() {
  grep -v "^$1=" "$DIR/.env" > "$DIR/.env.tmp" || true
  [ -n "$2" ] && echo "$1=$2" >> "$DIR/.env.tmp"
  mv "$DIR/.env.tmp" "$DIR/.env"
  chmod 600 "$DIR/.env"
}
get_env() { grep "^$1=" "$DIR/.env" 2>/dev/null | cut -d= -f2- || true; }
# image_tag turns a running version (main-<commit> or v1.2.3-<commit>) into the image tag that holds it
image_tag() { c=$(printf '%s' "$1" | grep -oE '[0-9a-f]{40}$' || true); [ -n "$c" ] && echo "sha-${c:0:7}" || echo ""; }
fetch() { curl -fsSL "$REPO_RAW/$1" -o "$2"; }
# take_file NAME takes the new copy of NAME unless you edited yours (then the new one is NAME.new)
take_file() {
  local name="$1" new; new=$(mktemp)
  fetch "$name" "$new"
  if [ ! -f "$DIR/$name" ] || cmp -s "$DIR/$name" "$new" || { [ -f "$DIR/.upstream.$name" ] && cmp -s "$DIR/$name" "$DIR/.upstream.$name"; }; then
    cp "$new" "$DIR/$name"; rm -f "$DIR/$name.new"
  else
    cp "$new" "$DIR/$name.new"
    echo "You edited $name, so it was kept; the current one is $name.new. Put your changes in compose.override.yaml instead."
  fi
  cp "$new" "$DIR/.upstream.$name"; rm -f "$new"
  chown "$OWNER": "$DIR/$name" "$DIR/.upstream.$name"
}

case "$cmd" in
  install)
    need_root
    command -v docker >/dev/null || { echo "Docker is not installed."; exit 1; }
    mkdir -p "$DIR/state" "$DIR/backups"
    take_file compose.yaml
    take_file compose.tailscale.yaml
    if [ ! -f "$DIR/.env" ]; then
      cat > "$DIR/.env" <<EOF
PORT=39417
PUID=$(id -u "$OWNER")
PGID=$(id -g "$OWNER")
TZ=$(cat /etc/timezone 2>/dev/null || echo UTC)
EOF
      chmod 600 "$DIR/.env"
    fi
    chown -R "$OWNER": "$DIR"
    compose pull && compose up -d
    ip=$(hostname -I 2>/dev/null | awk '{print $1}')
    echo "Muster is running. Open https://${ip:-localhost}:$(get_env PORT) to finish setup (accept the self-signed certificate)."
    echo "The setup key is in the log: docker logs muster"
    ;;

  update)
    # In place: the container is replaced; state/ and backups/ stay. The database upgrades itself on start.
    need_root; need_install
    want="${2:-}"; before=""
    if running; then
      before=$(docker exec muster muster version 2>&1 || true)
      f="muster-$(date +%Y%m%d-%H%M%S)-before-update.db"
      backup_to "$f" && echo "Backed up first: $DIR/backups/$f"
    fi
    take_file compose.yaml
    take_file compose.tailscale.yaml
    # A version pins that image (going back is an update to the older version); "latest" unpins.
    case "$want" in
      "") ;;
      latest) set_env MUSTER_TAG "" ;;
      *) set_env MUSTER_TAG "$want" ;;
    esac
    compose pull && compose up -d
    prev=$(image_tag "$before")
    if ! wait_healthy; then
      echo "Muster isn't answering after the update. See: docker logs muster"
      [ -n "$prev" ] && echo "To go back to the version you had: sudo bash install.sh update $prev"
      exit 1
    fi
    now=$(docker exec muster muster version 2>&1 || true)
    if [ -n "$before" ] && [ "$before" != "$now" ]; then
      echo "Updated: $before -> $now"
      [ -n "$prev" ] && echo "To go back: sudo bash install.sh update $prev"
    else
      echo "Running $now."
    fi
    ;;

  up)
    need_root; need_install
    compose up -d && wait_healthy && echo "Muster is running." || { echo "Muster started but isn't answering. See: docker logs muster"; exit 1; }
    ;;

  down)
    need_root; need_install
    compose down
    echo "Muster is stopped. Nothing was deleted. Start it again with: sudo bash install.sh up"
    ;;

  cleanup)
    # Removes Muster images no container uses, leftover files from updates, and all but the
    # newest $KEEP_BACKUPS backups. state/ is never touched.
    need_root; need_install
    in_use=$(docker inspect --format '{{.Image}}' muster muster-tailscale 2>/dev/null || true)
    removed=0
    for img in $(docker images --format '{{.ID}}' ghcr.io/xattribution/muster | sort -u); do
      case "$in_use" in *"$img"*) continue ;; esac
      docker rmi "$img" >/dev/null 2>&1 && removed=$((removed + 1)) || true
    done
    rm -f "$DIR/compose.yaml.new" "$DIR/compose.tailscale.yaml.new" "$DIR/.env.tmp"
    old=$(ls -1t "$DIR"/backups/muster-*.db 2>/dev/null | tail -n +"$((KEEP_BACKUPS + 1))" || true)
    n=0; for f in $old; do rm -f "$f"; n=$((n + 1)); done
    echo "Removed $removed unused image(s) and $n old backup(s). Kept the newest $KEEP_BACKUPS backups."
    ;;

  backup)
    need_install
    f="muster-$(date +%Y%m%d-%H%M%S).db"
    backup_to "$f"
    echo "Backup saved: $DIR/backups/$f"
    ;;

  restore)
    need_root; need_install
    f="${2:-}"; [ -f "$f" ] || { echo "Usage: restore /path/to/muster-backup.db"; exit 1; }
    compose stop muster
    cp "$DIR/state/muster.db" "$DIR/state/muster.db.before-restore" 2>/dev/null || true
    rm -f "$DIR/state/muster.db-wal" "$DIR/state/muster.db-shm"
    cp "$f" "$DIR/state/muster.db" && chown "$OWNER": "$DIR/state/muster.db"
    compose start muster
    echo "Restored from $f. The previous database is at $DIR/state/muster.db.before-restore."
    ;;

  tailscale)
    need_root; need_install
    arg="${2:-}"
    if [ "$arg" = "off" ]; then
      compose down
      set_env COMPOSE_FILE ""
      compose up -d
      echo "Muster is off the tailnet. Its tailnet identity stays in $DIR/tailscale; delete that folder to forget it."
    elif [ -n "$arg" ]; then
      set_env TS_AUTHKEY "$arg"
      [ -n "$(get_env TS_HOSTNAME)" ] || set_env TS_HOSTNAME muster
      set_env COMPOSE_FILE "compose.yaml:compose.tailscale.yaml"
      mkdir -p "$DIR/tailscale" && chown "$OWNER": "$DIR/tailscale"
      compose down && compose up -d
      echo "Muster joined your tailnet as $(get_env TS_HOSTNAME). Open https://$(get_env TS_HOSTNAME):$(get_env PORT) from any tailnet device."
    else
      echo "Usage: tailscale <auth-key>   or   tailscale off"; exit 1
    fi
    ;;

  status)
    need_install
    compose ps
    running && docker exec muster muster version 2>/dev/null || true
    ;;

  logs)
    need_install
    compose logs --tail 200 -f
    ;;

  uninstall)
    need_root; need_install
    compose down || true
    docker images -q ghcr.io/xattribution/muster | sort -u | xargs -r docker rmi >/dev/null 2>&1 || true
    echo "Container and images removed. Settings, keys and backups are still in $DIR; delete that folder to remove them."
    ;;

  *)
    sed -n '2,5p' "$0" 2>/dev/null || echo "Commands: install | update [version] | up | down | cleanup | backup | restore <file> | tailscale <auth-key>|off | status | logs | uninstall"
    ;;
esac
