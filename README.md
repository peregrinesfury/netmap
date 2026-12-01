# Netmap

A small, self-hosted map and inventory of a home network, with one-click connections.
Much lighter than NetBox or SolarWinds: one program, one data file, nothing else to install.

- **Map**: drag-and-drop boxes for every device, with lines for cables, Wi-Fi and VMs/containers. Planned kit shows dashed, so the map works as the rollout plan too.
- **Inventory**: IP, MAC, hostname, zone/VLAN, what it runs on, model, location, ports (with internet-facing ones flagged) and notes. Sort, search, export to CSV.
- **One-click connect**: web admin pages open in a new tab; **SSH opens a terminal right in the browser**; RDP downloads a ready `.rdp` file; RustDesk and VNC open their apps.
- **Live status**: every minute each live device is checked (its TCP ports and connect buttons, or a ping). Green/red dots on the map and table, with response times.
- **Discover**: scans a range such as `192.168.1.0/24`, lists what answers with its MAC address and open ports, fills in MACs for devices you already have, spots a device that changed IP, and adds new ones in a click.

It comes filled in with Jason's home network: the current Optimum/game-NUC setup plus everything planned in the rollout checklist (M200, E3800, NUC C with Home Assistant, Headscale and Netmap itself, the other NUCs, APs and the OPNsense box).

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

## Updating itself

Netmap works like Eyrie here. A minute after it starts, and every 6 hours after that, it checks GitHub for a newer build.
When there is one, an **Update to …** button appears at the top. It goes to **Settings > Updates**, where **Install the update**:

1. downloads the new program for this computer and checks it against `SHA256SUMS.txt`,
2. keeps the current one as `netmap.previous` (`netmap.previous.exe` on Windows),
3. restarts into the new one. If the new one keeps failing to start, the old one is put back.

**Go back to the previous version** in the same box undoes an update. The map and inventory are untouched by updates.

**Where builds come from.** Every merge to `main` publishes a release here, tagged `v<VERSION>-build.<n>`, and copies the finished files (no code) to the public [netmap-releases](https://github.com/peregrinesfury/netmap-releases) repo as a pre-release. Everyone updates from there, with no key.
- **Testing** (tick *Get test builds*) takes every new build.
- **Stable** (the default) only takes builds you promote: open the build in netmap-releases, click the pencil, untick **Set as a pre-release**, tick **Set as the latest release**, and save.

Copying needs the `RELEASES_TOKEN` secret in this repo: a fine-grained token with **Contents: Read and write** on `netmap-releases` only.
Until netmap-releases has a build, a copy with `github-token.txt` (a read-only key for this repo) in its data folder or next to the program updates from here instead.

A copy built by hand (no build number) doesn't update itself. On Linux the installers put the program in `/opt/netmap`, owned by the service, so it can replace itself; systemd restarts it.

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

Every pull request builds Windows and Linux binaries (see the workflow run's artifacts). Every merge to `main` publishes them as a release (see *Updating itself*). The version is `VERSION` plus the build number.

## How it's built

- `main.go`: web server, sign-in, API.
- `store.go`: the data model and `data.json`.
- `check.go`: status checks (TCP connect, then ping).
- `discover.go`: subnet scan and ARP-table MAC lookup.
- `update.go`: self-update from GitHub releases.
- `vendor.go` and `oui.txt.gz`: MAC address maker lookup (rebuild with `tools/make-oui.py`).
- `connect.go`: `.rdp` files, Netmap's SSH key and the browser SSH terminal (WebSocket to SSH).
- `web/`: the page, plain HTML/CSS/JavaScript with no build step. The terminal is [xterm.js](https://xtermjs.org) (MIT), vendored in `web/vendor`.
