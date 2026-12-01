#!/usr/bin/env bash
# Netmap on any Debian or Ubuntu machine (a VM, an LXC, a Raspberry Pi with the arm64 build).
# Run as root in a folder that holds the netmap binary:  ./install.sh
set -euo pipefail
PORT="${PORT:-8090}"
HERE="$(cd "$(dirname "$0")" && pwd)"
case "$(uname -m)" in x86_64) ARCH=amd64 ;; aarch64|arm64) ARCH=arm64 ;; *) ARCH="$(uname -m)" ;; esac
BIN="${BIN:-$HERE/netmap-linux-$ARCH}"
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
[ -f "$BIN" ] || { echo "can't find $BIN" >&2; exit 1; }
command -v ping >/dev/null || { apt-get update -qq && apt-get install -y -qq iputils-ping; }
id netmap >/dev/null 2>&1 || useradd --system --home /var/lib/netmap --shell /usr/sbin/nologin netmap
systemctl stop netmap 2>/dev/null || true
install -d -o netmap -g netmap -m 0755 /opt/netmap
install -o netmap -g netmap -m 0755 "$BIN" /opt/netmap/netmap
rm -f /usr/local/bin/netmap
cat > /etc/systemd/system/netmap.service <<UNIT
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
systemctl daemon-reload
systemctl enable --now netmap
echo "Netmap is running on port $PORT. Open http://$(hostname -I | awk '{print $1}'):$PORT"
