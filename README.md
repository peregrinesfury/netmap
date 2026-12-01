# Netmap

A small, self-hosted map and inventory of a home network, with one-click connections.
Much lighter than NetBox or SolarWinds: one program, one data file, nothing else to install.

- **Map**: drag-and-drop boxes for every device, with lines for cables, Wi-Fi and VMs/containers. Planned kit shows dashed, so the map works as the rollout plan too.
- **Inventory**: IP, MAC, hostname, zone/VLAN, what it runs on, model, location, ports (with internet-facing ones flagged) and notes. Sort, search, export to CSV.
- **One-click connect**: web admin pages open in a new tab; **SSH opens a terminal right in the browser**; RDP downloads a ready `.rdp` file; RustDesk and VNC open their apps.
- **Live status**: every minute each live device is checked (its TCP ports and connect buttons, or a ping). Green/red dots on the map and table, with response times.
- **Discover**: scans a range such as `192.168.1.0/24`, lists what answers with its MAC address and open ports, fills in MACs for devices you already have, spots a device that changed IP, and adds new ones in a click.

It comes filled in with the Eyrie home network: the current Optimum/game-NUC setup plus everything planned in the rollout checklist (M200, E3800, NUC C with Home Assistant, Headscale and Netmap itself, the other NUCs, APs and the OPNsense box).

## Running it

### Windows (to try it out)

Download `netmap-windows-amd64.exe` and double-click it. It opens http://localhost:8090 in your browser.
Pick a password on the first visit. Data is kept in `%LOCALAPPDATA%\Netmap`.

If Windows Firewall asks, allow it only on **private** networks if you want to open the page from other devices; otherwise skip it and use it on that PC.

### On the Proxmox host (its own container)

Copy `netmap-linux-amd64` and `install/install-lxc.sh` to the Proxmox host, then as root:

```bash
./install-lxc.sh
```

That creates an unprivileged Debian 12 container (CT 102, 192.168.1.23, 1 core, 256 MB, 2 GB disk) that starts on boot, runs Netmap as its own user, and serves it at **http://192.168.1.23:8090**.
Change anything with variables, for example `CTID=105 IP=192.168.1.30/24 ./install-lxc.sh`. Run the same command again later to update to a new build; the data stays.

### Any other Linux box

Copy the binary and `install/install.sh`, then run `./install.sh` as root. It installs a systemd service on port 8090.

### Options

```
netmap -listen :8090 -data /var/lib/netmap      # where to listen and keep data
netmap -reset-password                          # forgot the password: choose a new one on the next visit
netmap -version
```

## Signing in and security

- One password for the whole app, chosen on the first visit. Only a bcrypt hash is stored (`auth.json`). Sessions last 30 days; changing the password signs everyone else out.
- **No device passwords are ever stored.** SSH asks for the password each time, or uses Netmap's own SSH key: copy its public key from **Settings** into `~/.ssh/authorized_keys` on a box and SSH opens with one click.
- SSH host keys are remembered on first connection. If one changes, Netmap stops and asks before trusting the new one.
- The page sends changes only as JSON from its own origin, so other websites can't drive it.
- Netmap serves plain HTTP. Keep it on the LAN or tailnet (don't forward its port), or put it behind Caddy for HTTPS.

## Data

Everything is in `data.json` in the data folder; the previous version is kept as `data.json.bak`.
**Settings > Backup and restore** downloads it or restores from a file. `seed.json` in this repository is what a fresh install starts with.

## Building

Needs Go 1.22 or newer.

```bash
go test ./...
go build -o netmap .                                   # this machine
GOOS=windows GOARCH=amd64 go build -o netmap.exe .     # Windows
GOOS=linux   GOARCH=amd64 go build -o netmap-linux-amd64 .
```

Every push builds Windows and Linux binaries (see the workflow's artifacts). Pushing a tag such as `v0.1.0` publishes them as a release.

## How it's built

- `main.go`: web server, sign-in, API.
- `store.go`: the data model and `data.json`.
- `check.go`: status checks (TCP connect, then ping).
- `discover.go`: subnet scan and ARP-table MAC lookup.
- `connect.go`: `.rdp` files, Netmap's SSH key and the browser SSH terminal (WebSocket to SSH).
- `web/`: the page, plain HTML/CSS/JavaScript with no build step. The terminal is [xterm.js](https://xtermjs.org) (MIT), vendored in `web/vendor`.
