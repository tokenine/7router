---
title: Installation
order: 2
section: Getting Started
since: 1.9.14
---

# Installation

## One line

```bash
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/luqman-v1/9router-go/main/install.sh | bash
```

```powershell
# Windows (PowerShell) — writes to %LOCALAPPDATA% + user PATH, no admin needed
irm https://raw.githubusercontent.com/luqman-v1/9router-go/main/install.ps1 | iex
```

## Defaults

No flags required:

| | Default |
|---|---|
| Port | `20130` |
| Data | `~/.7router` (`%APPDATA%/7router` on Windows) |
| Dashboard | `http://localhost:20130` |
| Initial password | `123456` (localhost only) |

## Running

```bash
7router-go              # run in the foreground
curl http://localhost:20130/health
./7router-go version
```

## Release assets

Every release publishes one binary per target, plus the checksums:

| Asset | Platform |
|---|---|
| `7router-go-linux-amd64` | Linux x86-64 |
| `7router-go-linux-amd64-noavx` | Linux x86-64, baseline CPU (no AVX) |
| `7router-go-linux-arm64` | Linux ARM64 |
| `7router-go-darwin-amd64` | macOS Intel |
| `7router-go-darwin-arm64` | macOS Apple silicon |
| `7router-go-windows-amd64.exe` | Windows x86-64 |
| `7router-go-tray-windows-amd64.exe` | Windows tray companion |
| `7router-go-android-arm64` | Android ARM64 — the gateway the Android app replaces in place, verified against `SHA256SUMS.txt` |
| `SHA256SUMS.txt` | Checksums for every asset above |

The Android asset is not an APK: the Android app downloads it, verifies it,
writes it to `<DATA_DIR>/bin/lib7router.so`, and the next gateway start runs
it — the app updates its gateway without installing a new APK.

Override only when you need something different (`PORT`, `DATA_DIR`/`DB_PATH` — there are no `--port` flags):

```bash
PORT=20129 ./7router-go
DATA_DIR=/srv/7router ./7router-go
DB_PATH=/srv/7router/data.sqlite ./7router-go
HOST=127.0.0.1 ./7router-go
```

## Background mode

```bash
7router-go start          # same as: 7router-go --background   (or -d)
7router-go status         # pid, dashboard, log
7router-go restart
7router-go logs -n 100
7router-go stop
```

The detached process records itself in `DATA_DIR/run/gateway.pid` and writes its
output to `DATA_DIR/run/gateway.log`. A second `start` while one is running
refuses instead of fighting over the port.

> Windows stops the process with `TerminateProcess` instead of `SIGTERM`, so
> `stop` skips the graceful drain; use the dashboard's Shutdown button or
> `7router-go restart` when you want in-flight streams to finish first.

## Start on boot

```bash
7router-go service install     # systemd user unit, launchd agent, OpenRC/runit service, cron @reboot, or Windows logon task
7router-go service status
7router-go service start
7router-go service restart
7router-go service stop
7router-go service uninstall
```

`install` picks the native backend for the host. systemd, launchd, and cron all
install into the **user** scope and need no root; runit's `~/service` path too.
Two exceptions: OpenRC is a system service and needs root (run with `sudo`, or
pick `--backend cron`), and on Windows install registers a scheduled task via
`schtasks`, which requires an Administrator console. Force a backend with
`--backend systemd|launchd|openrc|runit|cron`.

## Docker

```bash
docker run -d --name 7router-go --restart unless-stopped \
  -p 20130:20130 -v "$HOME/.7router:/data" \
  -e PORT=20130 -e DATA_DIR=/data \
  -e INITIAL_PASSWORD=your-secure-password \
  luqmenul/7router-go:latest
```

Experimental builds are marked **Pre-release** and never offered to a normal
install; Docker Hub tags them `exp` (`luqmenul/7router-go:exp`), never `latest`.

## Building from source

Prerequisites: Go 1.27 and Bun 1.x (the dashboard is embedded into the binary, so build web first).

```bash
git clone https://github.com/luqman-v1/9router-go.git
cd 7router-go
make web-build   # bun install --frozen-lockfile && bun run build
make build       # embeds VERSION into the Go binary
```

## First login

- **Localhost (`localhost` / `127.0.0.1`)**: the initial compatibility password is
  `123456`. Once logged in, change it in **Settings → Profile**.
- **Remote / VPS / Docker / LAN**: for security (preventing public takeover of
  fresh installs with known defaults), remote access blocks the default `123456`
  password. Either:
  1. Set `INITIAL_PASSWORD` on launch (recommended):
     ```bash
     INITIAL_PASSWORD="your-secure-password" ./7router-go
     ```
  2. Or access via SSH port-forwarding first:
     ```bash
     ssh -L 20130:127.0.0.1:20130 user@remote-host
     # open http://localhost:20130, log in with 123456, then change the password
     ```
