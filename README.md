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
- **One-to-one chats** with ✓ (sent), ✓✓ (delivered) and ○ (read) marks, plus a
  "typing…" indicator.
  - A message counts as read only once the person has opened the chat and scrolled to
    it. A pop-up notification alone does not count.
  - Chats open at the first unread message, under an "N unread messages" line. A ↓
    button shows how many unread messages are further down.
- **Pin to top.** Hover a chat in the list (or use the pin in the chat header) to keep
  it at the top.
- **Emoji.** The ☺ button inside the message box opens the complete emoji set:
  - WhatsApp's categories with sub-groups (Smiling, Love, Hands, Animals…) and a Recent row;
  - search by keyword, so "smile", "kiss" or "pizza" all work;
  - emoji your PC cannot draw are hidden.

  While you type, a word like "kiss" offers matching emoji: click one, or press **Tab**
  for the first, to replace the word (Settings → Typing). Reactions offer the quick six
  plus **+** for any emoji, and messages made of only 1–3 emoji show large.
- **Right-click menus** (Shift + right-click opens the browser's normal menu instead):
  - on a **message**: quick reactions, Reply, Forward…, Copy text (or the selected part),
    Copy link, Download, Edit, Info, Delete for everyone;
  - on a **person**: Open, Pin, Mark as read, Add to group…, Delete chat;
  - on a **group**: Open, Pin, Mark as read, Group info, Leave group, Delete chat.
  - "Delete chat" removes a person's history from this PC once they have been offline
    for 7 days. They reappear automatically if they come back. A group can be deleted
    after you leave it.
- **Reply, react, edit, delete.** Hover a message to quote it, react with an emoji, edit
  your text, delete it for everyone, or see who has read it. Press ↑ in an empty box to
  edit your last message.
  - A message can be edited **only until someone has seen it**, and for at most
    **1 hour** after sending.
  - Recipients ignore late edits too, so a message never changes after it was read.
- **Bold, italic and highlight** to make something stand out:
  - Type `*bold*`, `_italic_` or `==highlight==`. They combine, e.g. `==*today*==`.
  - Or select text in the message box and use the small **B** / *I* / highlight bar that
    appears, or the keys Ctrl+B, Ctrl+I and Ctrl+Shift+H. Pressing a key again removes
    the format.
  - Underscores and stars inside links and words such as `file_name` stay as they are.
    Previews and pop-ups show the text without the markers.
- **Forward.** Send any message, photo or file on to other people or groups, from the ↪
  button on a message or its right-click menu.
  - Search and tick up to 20 chats at once.
  - The copy shows "Forwarded". It is a new message from you, so deleting the original
    does not remove it.
  - Files are sent from your PC, also to colleagues who never had them, and wait in the
    outbox for anyone who is offline.
- **Groups.** Create, rename, add or remove members, and leave. Admin rights pass on
  automatically when the last admin leaves.
- **Files and photos.** Attach, drag and drop, or paste from the clipboard. Photos,
  videos and audio play inline. Other files download with one click.
- **Offline delivery.** Messages to someone who is offline are queued on your machine
  and delivered as soon as they come back.
- **Tray icon** with an unread badge, "Open V-Chat", "Mute notifications" and
  "Start with Windows". While there are unread messages, the icon blinks between
  its normal and colour-inverted look. Pop-up notifications appear on Windows 10/11, Linux and macOS.
  - Clicking a pop-up opens that chat.
  - By default a pop-up **stays on screen until you open the chat**. On Windows it has
    "Open chat" and "Dismiss" buttons. You can turn this off in Settings.
  - Notifications are skipped for the chat you are already looking at.
- **Notification sounds:** Long 1 (default), Short 1–4, or Off, chosen and previewed in
  Settings (⚙).
  - The sounds are MP3s embedded in the program (`internal/sound/assets`), decoded in
    pure Go.
  - V-Chat plays them itself, so they work with the window closed.
  - A sound plays when the V-Chat window is closed, minimized or in the background.
    While you are in the window reading, pop-ups for other chats stay silent.
  - A chat that sends a burst of quick messages alerts once, then stays quiet for
    10 s.
  - If new messages arrived during those 10 s and are still unread, one more pop-up
    and sound follow ("3 new messages · …"). Reading the chat resets the 10 s.
- **Web UI** with a chat list, search, unread counters, dark mode and a narrow-screen layout.
- **Private by design.**
  - Messages travel directly between the two computers.
  - Every message is signed with the sender's Ed25519 key, so nobody can impersonate a colleague.
  - The UI listens on `127.0.0.1` only.
- **LAN only: nothing goes to the internet.** V-Chat has no server, account, telemetry or
  update site to contact. Every byte it sends goes to a private LAN address (RFC 1918,
  link-local or loopback), plus any range you add with `--allow-net`.
  - Announcements leave only through network adapters that have a LAN address, and never
    go to a `--peer` address outside the LAN.
  - It connects only to LAN addresses, by IP address, so it makes no DNS lookups. The one
    exception is a `--peer` given as a host name, which is looked up at most every
    10 minutes. Use IP addresses to avoid even that.
  - Connections from outside the LAN are closed at once, without a single byte of reply.
  - The chat page may only talk to V-Chat itself (Content-Security-Policy), so it cannot
    load anything from the internet either.
  - The browser that shows the chat window is a separate program with its own internet
    traffic (updates, sync, safe-browsing checks). Links in messages open only when you
    click them.

| Replies, reactions, ○ read marks | Unread divider, pins | Settings |
|---|---|---|
| ![](docs/screenshots/dm-features.png) | ![](docs/screenshots/unread.png) | ![](docs/screenshots/settings.png) |

| Dark mode | Group info |
|---|---|
| ![](docs/screenshots/dark-mode.png) | ![](docs/screenshots/group-info.png) |

## Installing

Other PCs **do not need Go**. Pick one of these:

- **Installer (recommended on Windows):** run `V-Chat-Setup-<version>.exe`. It installs
  V-Chat, adds the Windows Firewall rule (so nobody has to click through the firewall
  prompt), creates a Start menu entry and, if ticked, starts V-Chat at sign-in.
  - Get it from the repository's **Releases** page, or from the `vchat-windows-installer`
    artifact of the latest **Actions → CI** run.
  - IT can deploy it silently: `V-Chat-Setup-<version>.exe /VERYSILENT /TASKS="autostart"`
- **Portable (no installation):** unzip `V-Chat-<version>-portable-windows-amd64.zip`
  anywhere you can write to (your desktop, a USB stick, a shared folder) and run
  `V-Chat\vchat.exe`.
  - Your chats, files, identity and settings stay in the `V-Chat\data` folder next to the
    program, not in your user profile. Move or copy the whole folder and they come along.
  - It **updates itself** over the network like an installed copy, replacing `vchat.exe` in
    that folder. Keep `vchat.exe.sig` beside `vchat.exe`, because without it network
    updates are off.
  - The file `vchat-portable.txt` is what makes the copy portable. Put an empty file with
    that name next to any `vchat.exe` to make it portable, or delete it to use
    `%APPDATA%\V-Chat` instead.
  - When the Windows Firewall asks, allow V-Chat on **Private networks**. "Start with
    Windows" in the tray menu works for portable copies too.
  - Get it from the **Releases** page, or from the `vchat-windows-portable` artifact of
    the latest **Actions → CI** run.
- **Linux / macOS:** run the `vchat` binary for your platform.

On start, the chat window opens in your browser (an Edge or Chrome "app window" if
available) and the V-Chat icon appears in the tray. Closing the window keeps V-Chat
running; click the tray icon to reopen it.

There is only ever **one chat window**. Clicking the tray icon, clicking a pop-up or
starting V-Chat again brings the open window to the front (restoring it if minimized)
instead of opening another one. Start V-Chat on a second computer on the
same network and the two users see each other within a few seconds.

Your display name defaults to your OS account name. Change it, and the other options, under ⚙ Settings.

## Network updates

Update **one** PC and the rest follow, without internet.

- **Spreading** (installed and portable copies alike):
  - Each V-Chat announces its version.
  - When it sees a colleague running a **newer signed release**, it downloads the program
    from that colleague, checks your signature, swaps itself in and restarts. The open
    chat window reloads.
  - It does this only while you are not using the chat window. You can switch automatic
    updates off in ⚙ Settings → System.
  - PCs that come online later catch up the same way.
- **Installer:** before starting V-Chat, the installer looks on the network for 8 seconds.
  If a colleague already runs a newer version, it installs that one instead.
- **Safety:**
  - Only programs signed with **your** private key are ever installed, so nobody on the
    network can push a fake or modified V-Chat.
  - If an updated V-Chat fails to start, the previous version is restored automatically.
  - Development builds (`go run`, unsigned `go build`) never update themselves.

**One-time setup** (on your PC):

1. Create the signing key, and keep the file secret and backed up:

```bash
go run ./cmd/vchat-release keygen D:\Keys\vchat-release.key
```

2. Put the public key it prints into `internal/update/publisher.pub`, then commit and push.

**Each release** (on Windows, `.\build.ps1 <version> -Key <key file>` does step 2 for you
and also makes the installer and the portable zip; see [Building](#building)):

1. Raise the version number.
2. Build and sign. This creates `vchat.exe` plus `vchat.exe.sig`. Always keep them together:

```bash
go generate ./cmd/vchat
```
```bash
go build -ldflags "-H=windowsgui -X github.com/Jeffiston/V-Chat/internal/core.Version=0.4.0" -o vchat.exe .\cmd\vchat
```
```bash
go run ./cmd/vchat-release sign -key D:\Keys\vchat-release.key -version 0.4.0 vchat.exe
```

Optionally, pack the signed program as the portable zip:

```bash
go run ./cmd/vchat-release portable -out V-Chat-0.4.0-portable-windows-amd64.zip vchat.exe
```

3. Install it on one PC, with the installer or by copying both files. The other PCs update
   within about a minute once they see it.

The first time, every PC needs this signed release installed by hand, because V-Chat
0.3.x has no updater yet.

To let GitHub sign releases instead:

1. Add the contents of the key file as the repository secret `VCHAT_RELEASE_KEY`.
2. Push a tag such as `v0.4.0`.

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
  --background           start in the tray without opening the chat window (used at sign-in)
  --autostart on|off     start V-Chat when you sign in (saved)
  --peer HOST[:PORT]     also announce to this host, for routed or VLAN networks (repeatable)
  --allow-net CIDR       accept peers from a non-private range, e.g. 100.64.0.0/10 (repeatable)
  --data DIR             data directory (default: the data folder next to a portable copy,
                         else %APPDATA%\V-Chat, ~/.config/V-Chat, …)
  --ui-port N            local web UI port (default 47800)
  --p2p-port N           peer-to-peer TCP port (default 47801)
  --discovery-port N     discovery UDP port (default 47802)
  --no-tray              run headless; the browser shows notifications instead
  --update-check 8s      look for a newer signed version on the network, install it, exit
  --version
```

Settings live in `config.json` in the data directory. `staticPeers` and `allowedNets`
there have the same effect as `--peer` and `--allow-net`. `donateURL` sets the "Buy me a
coffee" link in Settings → About. The link is hidden while it is empty.

## Credits

- **Emoji list, groups and search keywords:** Unicode emoji data and CLDR annotations
  (Unicode License v3), generated into `web/static/emoji-data.js` by `scripts/gen-emoji.py`.
- **Flag emoji** (Windows has no flag glyphs): the "Twemoji Country Flags" font from the
  `country-flag-emoji-polyfill` package (MIT). Its art is Twemoji by Twitter, CC-BY 4.0.
- **Other emoji** are drawn by the computer's own emoji font (Segoe UI Emoji on Windows).

## Troubleshooting

| Problem | Fix |
|---------|-----|
| Nobody shows up | Allow `vchat` through the firewall on private networks: TCP 47801 and UDP 47802 inbound. On Windows, as administrator: `netsh advfirewall firewall add rule name="V-Chat" dir=in action=allow program="C:\path\to\vchat.exe" profile=private` |
| Colleagues on another subnet or VLAN don't show up | Broadcast and multicast don't cross routers. Start with `--peer <their-ip>`, or add their IPs to `staticPeers`. It is enough for one side to know the other. Peers outside the private ranges also need `--allow-net`. |
| The log says "not a private LAN address" | Your network uses a non-RFC 1918 range. Add it with `--allow-net 100.64.0.0/10`, or set `allowedNets`. |
| No tray icon on GNOME | Install the "AppIndicator and KStatusNotifierItem Support" extension. V-Chat keeps working, and running `vchat` again reopens the window. |
| "This browser window is not signed in" | Open V-Chat from the tray, or run `vchat` again. The UI is protected by a per-install token. |

Logs are written to `vchat.log` in the data directory.

## Building

Requires Go 1.24+. No C compiler is needed for Windows or Linux.

```bash
make test       # run the tests (race detector on)
make build      # binary for this OS in dist/
make windows    # dist/vchat-windows-amd64.exe (GUI subsystem, icon and version info)
make portable   # dist/V-Chat-portable-windows-amd64.zip from that build (after make sign, if signing)
make linux      # dist/vchat-linux-amd64
make mac        # run on a Mac (the macOS tray needs cgo)
```

**A whole Windows release on your PC:** `build.ps1` does what the release workflow does,
in PowerShell. It puts `vchat.exe` and its signature, `V-Chat-Setup-<version>.exe` (if
[Inno Setup 6](https://jrsoftware.org/isdl.php) is installed) and the portable zip in
`dist\`:

```bash
.\build.ps1 0.4.0 -Key D:\Keys\vchat-release.key
```

- **Without `-Key`:** you get an unsigned test build that never updates itself.
- **More options:** `-Test` runs the tests first, `-SkipInstaller` and `-SkipPortable`
  leave those out, and `-Iscc` points to Inno Setup. `Get-Help .\build.ps1 -Detailed`
  lists them all.
- **Only one place per version:** build each version here or by pushing a tag to GitHub,
  not both.
- **If Windows refuses to run the script:** start it with:

```bash
powershell -ExecutionPolicy Bypass -File .\build.ps1 0.4.0 -Key D:\Keys\vchat-release.key
```

**Just the program, by hand:**

```bash
go generate ./cmd/vchat
```
```bash
go build -ldflags "-H=windowsgui" -o vchat.exe .\cmd\vchat
```

The first command is optional; it embeds the icon and version info.

- **CI** (`.github/workflows/ci.yml`) runs the tests and uploads Windows, Linux and macOS
  binaries, the Windows installer and the portable zip as build artifacts.
- **Releases** (`.github/workflows/release.yml`): push a version tag and GitHub builds
  the installer, the portable zip and the Linux/macOS binaries, and publishes them as a
  release:

```bash
git tag v0.2.0
```
```bash
git push origin v0.2.0
```

- **End-to-end tests**:
  - `scripts/e2e/run.sh` starts three real agents and drives their web UIs with
    Playwright (needs Node.js and Playwright).
  - `scripts/e2e/update.sh` checks network updates with real signed builds: a running copy,
    the installer's check, and an unzipped portable copy that must update itself in place
    and keep its data in its own folder.

### Project layout

```
cmd/vchat/           entry point: flags, wiring, single-instance check, browser launcher
cmd/vchat-release/   release tool: signing key, signing, verifying, portable zip
internal/core/       service: presence, messaging, groups, outbox (store-and-forward)
internal/discovery/  signed UDP multicast/broadcast announcements
internal/p2p/        signed HTTP transport between peers (envelopes and file blobs)
internal/store/      SQLite persistence
internal/api/        localhost web server: REST, SSE, file serving, auth
internal/tray/       tray icon and native notifications
internal/autostart/  start at sign-in (Windows Run key, XDG autostart, LaunchAgent)
internal/icon/       app icon drawn in code (PNG and ICO, with unread badge)
web/static/          the browser UI (vanilla HTML, CSS and JS, embedded into the binary)
installer/           Inno Setup script for the Windows installer
```

## Roadmap

Next: image thumbnails, profile pictures, notification click-through on Linux and
macOS, then TLS between peers and more hardening. See [docs/PLAN.md](docs/PLAN.md#4-milestones).
