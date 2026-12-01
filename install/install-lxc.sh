#!/usr/bin/env bash
# Netmap: one-command install into its own small container on a Proxmox host.
#
# Run as root on the Proxmox host, in a folder that also holds the netmap-linux-amd64 binary:
#   ./install-lxc.sh
# Settings can be changed with environment variables, for example:
#   CTID=102 IP=192.168.1.23/24 GW=192.168.1.1 ./install-lxc.sh
# Running it again on an existing container just updates the program and restarts it.
set -euo pipefail

CTID="${CTID:-102}"
HOSTNAME="${CT_HOSTNAME:-netmap}"
IP="${IP:-192.168.1.23/24}"
GW="${GW:-192.168.1.1}"
BRIDGE="${BRIDGE:-vmbr0}"
VLAN="${VLAN:-}"            # e.g. 20 after the move to VLANs
PORT="${PORT:-8090}"
HERE="$(cd "$(dirname "$0")" && pwd)"
BIN="${BIN:-$HERE/netmap-linux-amd64}"

die() { echo "Error: $*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "run this as root on the Proxmox host"
command -v pct >/dev/null || die "pct not found: run this on the Proxmox host itself"
[ -f "$BIN" ] || die "can't find the program at $BIN (put netmap-linux-amd64 next to this script)"

unit() {
cat <<UNIT
[Unit]
Description=Netmap home network map
After=network-online.target
Wants=network-online.target

[Service]
User=netmap
ExecStart=/opt/netmap/netmap -listen :$PORT -data /var/lib/netmap -open=false
StateDirectory=netmap
StateDirectoryMode=0700
Restart=always
RestartSec=2
# Netmap updates itself: it replaces /opt/netmap/netmap, exits, and systemd starts the new one.
ReadWritePaths=/opt/netmap
NoNewPrivileges=true
AmbientCapabilities=CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_RAW
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
UNIT
}

if pct status "$CTID" >/dev/null 2>&1; then
  echo "Container $CTID exists: updating Netmap in it."
  pct exec "$CTID" -- systemctl stop netmap || true
else
  ADDR="${IP%/*}"
  if ping -c 1 -W 1 "$ADDR" >/dev/null 2>&1; then
    die "$ADDR already answers on the network. Pick a free address with IP=192.168.1.x/24"
  fi
  STORAGE="${STORAGE:-$(pvesm status -content rootdir | awk 'NR>1 && $3=="active" {print $1; exit}')}"
  [ -n "$STORAGE" ] || die "no storage for containers found; set STORAGE=local-lvm"
  echo "Fetching the Debian 12 container template..."
  pveam update >/dev/null
  TEMPLATE="$(pveam available --section system | awk '/debian-12-standard/ {print $2}' | sort -V | tail -1)"
  [ -n "$TEMPLATE" ] || die "no Debian 12 template offered by pveam"
  pveam list local | grep -q "$TEMPLATE" || pveam download local "$TEMPLATE"
  NET="name=eth0,bridge=$BRIDGE,ip=$IP,gw=$GW"
  [ -n "$VLAN" ] && NET="$NET,tag=$VLAN"
  echo "Creating container $CTID ($HOSTNAME, $IP) on $STORAGE..."
  pct create "$CTID" "local:vztmpl/$TEMPLATE" \
    --hostname "$HOSTNAME" --cores 1 --memory 256 --swap 256 \
    --rootfs "$STORAGE:2" --net0 "$NET" --nameserver "$GW" \
    --unprivileged 1 --features nesting=1 --onboot 1 \
    --description "Netmap: home network map and inventory. http://${IP%/*}:$PORT"
  pct start "$CTID"
  echo "Waiting for the container's network..."
  for _ in $(seq 1 30); do pct exec "$CTID" -- getent hosts deb.debian.org >/dev/null 2>&1 && break; sleep 1; done
  pct exec "$CTID" -- bash -c "apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq iputils-ping >/dev/null && apt-get -y -qq upgrade >/dev/null"
  pct exec "$CTID" -- useradd --system --home /var/lib/netmap --shell /usr/sbin/nologin netmap
fi

pct exec "$CTID" -- install -d -o netmap -g netmap -m 0755 /opt/netmap
pct push "$CTID" "$BIN" /opt/netmap/netmap --perms 0755
pct exec "$CTID" -- bash -c "chown netmap:netmap /opt/netmap/netmap; rm -f /usr/local/bin/netmap"
unit > /tmp/netmap.service
pct push "$CTID" /tmp/netmap.service /etc/systemd/system/netmap.service
rm -f /tmp/netmap.service
pct exec "$CTID" -- systemctl daemon-reload
pct exec "$CTID" -- systemctl enable --now netmap
sleep 1
pct exec "$CTID" -- systemctl is-active --quiet netmap || { pct exec "$CTID" -- journalctl -u netmap -n 20 --no-pager; die "Netmap didn't start"; }
echo
echo "Netmap is running: open http://${IP%/*}:$PORT and choose a password."
