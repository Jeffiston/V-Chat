# V-Chat

A lightweight chat app for your **internal LAN**, in the spirit of Viber and WhatsApp, with
**no server, no cloud and no internet** required.

Each user runs a single small program. Colleagues on the same network find each other
automatically. Chats open in the browser, and a **tray icon** pops up a notification
when a new message arrives.

![Group chat](docs/screenshots/group-chat.png)

## Features

- **Zero setup discovery.** Everyone running V-Chat on the LAN shows up automatically
  (UDP multicast and broadcast), with online/offline presence.
- **One-to-one chats** with ✓ (sent) and ✓✓ (delivered) ticks.
- **Groups.** Create, rename, add or remove members, and leave. Admin rights pass on
  automatically when the last admin leaves.
- **Files and photos.** Attach, drag and drop, or paste from the clipboard. Photos,
  videos and audio play inline. Other files download with one click.
- **Offline delivery.** Messages to someone who is offline are queued on your machine
  and delivered as soon as they come back.
- **Tray icon** with an unread badge, an "Open V-Chat" item and a "Mute notifications"
  toggle. Native pop-up notifications appear on Windows 10/11, Linux and macOS.
  Notifications are skipped for the chat you are already looking at.
- **Web UI** with a chat list, search, unread counters, dark mode and a narrow-screen layout.
- **Private by design.**
  - Messages travel directly between the two computers.
  - Every message is signed with the sender's Ed25519 key, so nobody can impersonate a colleague.
  - The UI listens on `127.0.0.1` only.

| Dark mode | Group info | Narrow window |
|---|---|---|
| ![](docs/screenshots/dark-mode.png) | ![](docs/screenshots/group-info.png) | ![](docs/screenshots/narrow.png) |

## Quick start

1. Build (or download from CI) the binary for your OS. See [Building](#building).
2. Run it:
   - **Windows:** double-click `vchat-windows-amd64.exe`. When the Windows Firewall asks,
     allow it on **Private networks**.
   - **Linux / macOS:** run `./vchat`.
3. The chat window opens in your browser (an Edge or Chrome "app window" if available)
   and the V-Chat icon appears in the tray. Closing the window keeps V-Chat running.
   Click the tray icon to reopen it.
4. Start V-Chat on a second computer on the same network. Within a few seconds the two
   users see each other.

Your display name defaults to your OS account name. Click your name at the top left to change it.

## How it works

```
 Browser ⇄ (REST + SSE, 127.0.0.1:47800) ⇄ vchat ⇄ (LAN) ⇄ vchat on other PCs
                                             │  UDP 47802  discovery (signed announcements)
                                             └─ TCP 47801  signed messages and files (HTTP)
```

There is no central server: every `vchat` process stores its own history in SQLite and
talks directly to its peers. For the full design (protocols, group consistency rules,
security model and roadmap), see **[docs/PLAN.md](docs/PLAN.md)**.

### Network ports

| Port | Protocol | Listens on | Purpose |
|------|----------|------------|---------|
| 47800 | TCP | 127.0.0.1 only | Web UI. Not reachable from the network. |
| 47801 | TCP | all interfaces | Messages and files between peers |
| 47802 | UDP | all interfaces | Discovery (multicast `239.255.77.77` and broadcast) |

Only private (RFC 1918), link-local and loopback addresses are accepted by default.

## Command-line options

```
vchat [options]
  --name NAME            set your display name (saved)
  --background           start in the tray without opening the chat window (for autostart)
  --peer HOST[:PORT]     also announce to this host, for routed or VLAN networks (repeatable)
  --allow-net CIDR       accept peers from a non-private range, e.g. 100.64.0.0/10 (repeatable)
  --data DIR             data directory (default: %APPDATA%\V-Chat, ~/.config/V-Chat, …)
  --ui-port N            local web UI port (default 47800)
  --p2p-port N           peer-to-peer TCP port (default 47801)
  --discovery-port N     discovery UDP port (default 47802)
  --no-tray              run headless; the browser shows notifications instead
  --version
```

Settings live in `config.json` in the data directory. `staticPeers` and `allowedNets`
there have the same effect as `--peer` and `--allow-net`.

## Troubleshooting

| Problem | Fix |
|---------|-----|
| Nobody shows up | Allow `vchat` through the firewall on private networks: TCP 47801 and UDP 47802 inbound. On Windows, as administrator: `netsh advfirewall firewall add rule name="V-Chat" dir=in action=allow program="C:\path\to\vchat.exe" profile=private` |
| Colleagues on another subnet or VLAN don't show up | Broadcast and multicast don't cross routers. Start with `--peer <their-ip>`, or add their IPs to `staticPeers`. It is enough for one side to know the other. |
| The log says "not a private LAN address" | Your network uses a non-RFC 1918 range. Add it with `--allow-net 100.64.0.0/10`, or set `allowedNets`. |
| No tray icon on GNOME | Install the "AppIndicator and KStatusNotifierItem Support" extension. V-Chat keeps working, and running `vchat` again reopens the window. |
| "This browser window is not signed in" | Open V-Chat from the tray, or run `vchat` again. The UI is protected by a per-install token. |

Logs are written to `vchat.log` in the data directory.

## Building

Requires Go 1.24+. No C compiler is needed for Windows or Linux.

```bash
make test       # run the tests (race detector on)
make build      # binary for this OS in dist/
make windows    # dist/vchat-windows-amd64.exe (GUI subsystem, no console window)
make linux      # dist/vchat-linux-amd64
make mac        # run on a Mac (the macOS tray needs cgo)
```

CI (`.github/workflows/ci.yml`) runs the tests and uploads Windows, Linux and macOS
binaries as build artifacts.

### Project layout

```
cmd/vchat/           entry point: flags, wiring, single-instance check, browser launcher
internal/core/       service: presence, messaging, groups, outbox (store-and-forward)
internal/discovery/  signed UDP multicast/broadcast announcements
internal/p2p/        signed HTTP transport between peers (envelopes and file blobs)
internal/store/      SQLite persistence
internal/api/        localhost web server: REST, SSE, file serving, auth
internal/tray/       tray icon and native notifications
internal/icon/       app icon drawn in code (PNG and ICO, with unread badge)
web/static/          the browser UI (vanilla HTML, CSS and JS, embedded into the binary)
```

## Roadmap

Read receipts, typing indicators, autostart toggle, Windows installer, replies and
reactions, and TLS between peers. See [docs/PLAN.md](docs/PLAN.md#4-milestones).
