# V-Chat — Project Plan

A small, serverless chat application for an internal LAN, in the spirit of Viber or
WhatsApp: direct messages, group chats, file and photo sharing, and a tray icon that
pops up a notification when a new message arrives.

## 1. Requirements

| # | Requirement | How V-Chat meets it |
|---|-------------|---------------------|
| R1 | Runs only on the internal LAN | No cloud, no central server, no internet access needed (all web assets are embedded). The peer-to-peer listener rejects requests from non-private IP addresses by default. The web UI binds to `127.0.0.1` only. |
| R2 | Users discover each other automatically | Every running client announces itself every 5 s on UDP (multicast `239.255.77.77` and subnet broadcast, port `47802`). Announcements are signed, so nobody can impersonate another user. |
| R3 | Tray icon with pop-up notifications for new messages | Native tray icon (Windows, Linux, macOS) with an unread badge, an "Open V-Chat" item, "Mute notifications" and "Quit". New messages raise a native desktop notification unless the chat is already open and focused. |
| R4 | Groups, files and photos | Any user can create a group. Admins can rename it and add or remove members, and anyone can leave. Files and photos (drag-drop, paste or attach) are sent peer to peer. Photos show inline. |
| R5 | Web-page UI; native part only for notifications | The chat UI is a web page served by the local agent and opened in the default browser (or an Edge or Chrome "app window"). The native part is only the tray icon and notifications. |

## 2. Architecture

```
          PC of Alice                                           PC of Bob
┌───────────────────────────────────┐                ┌───────────────────────────┐
│ Browser  http://127.0.0.1:47800   │                │ Browser                   │
│     ▲ REST + Server-Sent Events   │                │     ▲                     │
│ ┌───┴───────────────────────────┐ │   UDP 47802    │ ┌───┴───────────────────┐ │
│ │  vchat (single Go binary)     │◄┼── discovery ──►┼─│  vchat                │ │
│ │  • UI server  (localhost)     │ │                │ │                       │ │
│ │  • P2P server (LAN :47801)    │◄┼── HTTP P2P ───►┼─│                       │ │
│ │  • Discovery  (UDP :47802)    │ │ (signed msgs,  │ │                       │ │
│ │  • SQLite store + blob store  │ │  file blobs)   │ │                       │ │
│ │  • Outbox (store-and-forward) │ │                │ │                       │ │
│ │  • Tray icon + notifications  │ │                │ │                       │ │
│ └───────────────────────────────┘ │                │ └───────────────────────┘ │
└───────────────────────────────────┘                └───────────────────────────┘
```

Each user runs one `vchat` process, which is the whole app. There is nothing to
install or administer on a server.

### 2.1 Technology choices

| Concern | Choice | Why |
|---------|--------|-----|
| Agent language | **Go** | One static binary per OS, easy cross-compilation, good networking in the standard library. |
| Tray | `fyne.io/systray` | Pure Go on Windows and Linux (DBus StatusNotifierItem); cgo on macOS. |
| Notifications | `github.com/gen2brain/beeep` | Native toasts on Windows 10/11, DBus on Linux, Notification Center on macOS. |
| Storage | SQLite via `modernc.org/sqlite` | Pure Go, so no C toolchain is needed to cross-compile for Windows. Uses WAL mode. |
| UI | Vanilla HTML, CSS and JS (ES modules), embedded with `go:embed` | No build step, no CDN, works fully offline. |
| UI ↔ agent | REST and Server-Sent Events | SSE needs no extra library and fits one-way live updates. |
| Agent ↔ agent | HTTP/1.1 with Ed25519-signed requests | Easy to debug, streams large files well, works through any switch. |

### 2.2 Identity and trust

* On first start each agent generates an **Ed25519 key pair**, stored as `identity.key`.
* **User ID** = the first 16 bytes of `SHA-256(public key)`, written as 32 hex characters.
* Discovery announcements are signed. A receiver checks that `id == H(key)` and that the
  signature is valid.
* Every P2P request carries `X-VChat-Id`, `X-VChat-Key`, `X-VChat-To` and `X-VChat-Sig` headers.
  The signature covers `method, path, recipient id, SHA-256(body)`. A message is accepted
  only if the signer is the claimed sender and the receiver is the intended recipient.
  `X-VChat-To` also catches stale IP addresses (HTTP 421 → retry later).
* Replays are harmless: message IDs are de-duplicated, and group updates are versioned.

### 2.3 Discovery protocol (UDP, port 47802)

```json
{"app":"vchat","v":1,"t":"hello","id":"…","name":"Alice","key":"<b64 pubkey>",
 "port":47801,"host":"ALICE-PC","os":"windows","ts":1732650000000,"sig":"<b64>"}
```

* A `hello` is sent every **5 s**, and immediately at start-up and on a name change. It goes to:
  multicast `239.255.77.77:47802` on every interface, every subnet's directed broadcast,
  and any statically configured peers (for routed or VLAN setups).
* When a node sees a new peer, it sends that peer a unicast `hello` straight away, so
  discovery takes well under a second.
* `bye` is sent on clean shutdown, so the peer shows as offline at once.
* A peer is shown **offline** after 17 s without a `hello`.
* The peer's address is the UDP source IP. Its P2P port comes from the announcement.

### 2.4 Messaging protocol (HTTP, port 47801)

| Endpoint | Purpose |
|----------|---------|
| `GET  /p2p/v1/hello` | Liveness and identity probe (unauthenticated). |
| `POST /p2p/v1/inbox` | Deliver an *envelope* (`msg` or `group`). |
| `HEAD /p2p/v1/blobs/{sha256}` | Ask whether the recipient already has a file. |
| `PUT  /p2p/v1/blobs/{sha256}` | Upload a file. The receiver re-hashes it while streaming. |

Envelope:

```json
{"type":"msg","name":"Alice",
 "msg":{"id":"…","group":"<optional group id>","sentAt":1732650000000,
        "kind":"text|file","text":"hi","file":{"hash":"…","name":"a.jpg","size":1234,"mime":"image/jpeg"}}}
```

**Store-and-forward outbox.** Each message is written once to `messages` and once per
recipient to `outbox`. A worker for each peer drains that peer's queue in order (FIFO)
while the peer is online, with exponential back-off (2 s → 60 s). A message to an
offline peer is delivered automatically when they come back. If the message carries a
file, the blob is pushed first, then the envelope. Ticks in the UI:
✓ = stored and queued, grey ✓✓ = delivered to every recipient, blue ✓✓ = read by every
recipient.

**Operations on messages** (added in M2) are further envelope types with an `op` body:

| `type` | `op` fields | Delivery | Accepted when |
|--------|-------------|----------|---------------|
| `read` | `ids[]` | outbox | the message is ours and the reader is a recipient of its chat |
| `react` | `id, group, emoji, at` (`emoji: ""` removes) | outbox | sender and receiver are both in the chat; stored even if the message has not arrived yet |
| `edit` | `id, text, at` | outbox | the sender wrote the message; a newer `at` wins |
| `delete` | `id` | outbox | the sender wrote the message; text, file and reactions are blanked |
| `typing` | `group` | direct, best effort, at most every 3 s | sender and receiver are both in the chat |

A `msg` envelope may carry `replyTo` (the quoted message's id). Each receiver resolves
the quote from its own copy of the chat.

Read receipts can be turned off in settings. Each message counts its recipients
(`recipients`) and the distinct readers who sent a receipt (`read_count`, de-duplicated
through the `receipts` table).

### 2.5 Groups

* Group state is `{id, name, members[], admins[], version, createdBy, updatedBy, updatedAt}`.
* Every change (create, rename, add, remove, leave) bumps `version`. The **full state** is
  sent to every old and new member through the same FIFO outbox, so it always arrives
  before any message that depends on it.
* Accept rules: unknown group → the sender must be an admin and I must be a member.
  Known group → a higher version wins, and ties break on `(updatedAt, updatedBy)`. The
  sender must be an admin, unless the only change is that the sender left.
* If the last admin leaves, the first remaining member becomes admin. Every node
  applies the same deterministic rule.
* Group messages fan out from the sender to every member. Members who join later do not
  receive earlier history.

### 2.6 Local web UI security

* It binds only to `127.0.0.1`, so other LAN hosts cannot reach it.
* Access requires a per-install token. The tray opens `/auth?t=<token>`, which sets an
  `HttpOnly; SameSite=Strict` cookie.
* Mutating requests must carry an `X-VChat: 1` header, which blocks CSRF from other websites.
* A `Host` header check blocks DNS rebinding.
* Received files are served with `Content-Security-Policy: sandbox` and `nosniff`. Only
  safe image, audio and video types are shown inline; everything else is a download.
  This stops a malicious `.html` or `.svg` file from running script on the UI origin.
* All message text is rendered with `textContent`, so there is no HTML injection.

### 2.6a Notifications

* When a chat window is open **and** the browser allows notifications for it, the agent
  sends a `notify` event to the window. The window shows a browser notification, and
  clicking it focuses the window on that chat.
* Otherwise the tray shows a native notification. On Windows it is a toast with a COM
  activation callback: clicking it opens the chat (`/auth?t=…&c=<chat>`).
* Nothing is shown for the chat the user is currently looking at.

### 2.6b LAN only

V-Chat never sends a byte to the internet. The LAN policy (`discovery.LANPolicy`: private,
loopback and link-local addresses plus `allowedNets`) decides every address it talks to.

* **Discovery:** the socket binds `0.0.0.0` with `SO_REUSEADDR` but joins the multicast
  group only on interfaces that have a LAN address (joining sends an IGMP report).
  Multicast (TTL 1) and directed broadcasts go out only on those interfaces.
  `255.255.255.255` leaves through an interface the OS picks, so it is sent only when
  every interface is on the LAN. Static peers outside the policy are skipped and logged
  once. Host names are looked up at most every 10 minutes; IP addresses never are.
* **P2P client:** dials IP literals only (no DNS), never through a proxy, and refuses
  addresses outside the policy (`Client.Restrict`).
* **P2P server:** `LANListener` closes connections from outside the policy as soon as they
  are accepted, before reading or writing anything. The handler's own check, which is
  normally unreachable, also closes the connection without a reply.
* **Web UI:** `127.0.0.1` only, and a CSP of `'self'`, so the page cannot load or send
  anything elsewhere.
* Verified by packet capture on an interface whose address is outside the policy:
  0 packets out (no discovery traffic, IGMP, DNS or static-peer announcements) and
  0 bytes answered to an outside connection. Before these changes, the same run
  sent 36 packets and a 205-byte 403 reply.
* Outside V-Chat's control: the browser's own traffic, links the user clicks, and
  ranges the user adds with `--allow-net`.

### 2.7 Data on disk

The default data directory is `%APPDATA%\V-Chat`, `~/.config/V-Chat` or
`~/Library/Application Support/V-Chat`.

```
config.json     display name, ports, notification settings, UI token
identity.key    Ed25519 seed (0600)
vchat.db        SQLite: peers, groups, messages, outbox, reactions, receipts
                (schema versioned with PRAGMA user_version; upgraded in place)
blobs/ab/…      content-addressed files (sha256)
vchat.log       log file
icon.png        generated icon used for notifications
```

### 2.8 Ports

| Port | Proto | Bind | Purpose |
|------|-------|------|---------|
| 47800 | TCP | 127.0.0.1 | Web UI (falls back to a random port if taken) |
| 47801 | TCP | 0.0.0.0 | Peer-to-peer messages and files (firewall: allow on private networks) |
| 47802 | UDP | 0.0.0.0 | Discovery (multicast and broadcast) |

## 3. Source layout

```
cmd/vchat/            main: flags, wiring, single-instance check, tray or headless loop
internal/config/      config.json load/save, defaults
internal/identity/    Ed25519 identity, sign/verify, id derivation
internal/discovery/   UDP multicast/broadcast announcer and listener
internal/p2p/         signed HTTP client and server for envelopes and blobs
internal/store/       SQLite schema and queries
internal/core/        the service: send/receive, groups, outbox, presence, events
internal/api/         localhost UI server: REST, SSE, files, auth
internal/tray/        systray and notifications (stub when unavailable)
internal/autostart/   start at sign-in: Windows Run key, XDG autostart, LaunchAgent
internal/icon/        app icon drawn in code (PNG and ICO), including the unread badge
web/static/           index.html, app.js, style.css (embedded)
installer/            Inno Setup script for the Windows installer
scripts/e2e/          end-to-end test: real agents driven through the browser UI
docs/                 this plan
```

## 4. Milestones

### M1 — MVP (this first development pass)
- [x] Plan and architecture
- [x] Identity, config, SQLite store, blob store
- [x] LAN discovery (multicast, broadcast and static peers) with signed announcements
- [x] Signed P2P transport and store-and-forward outbox
- [x] One-to-one chat, ✓ / ✓✓ delivery ticks
- [x] Groups: create, rename, add/remove members, leave, system messages
- [x] File and photo sharing (attach, drag-drop, paste), inline images, lightbox
- [x] Web UI: chat list, search, online presence, unread badges, dark mode
- [x] Tray icon with unread badge and menu, native notifications, mute toggle
- [x] Single-instance handling (a second launch opens the UI of the running one)
- [x] Unit and integration tests, CI build for Linux, Windows and macOS

### M2 — Polish (done)
- [x] Read receipts (blue ticks, per-message "read by" info) and typing indicators
- [x] Clicking a notification opens the right chat (browser notifications while the
      window is open; Windows toast activation otherwise)
- [x] Start at sign-in (Windows Run key, XDG autostart, LaunchAgent) from the tray, the
      settings dialog or `--autostart on`
- [x] Windows installer (Inno Setup) with a firewall rule, a Start menu entry and
      autostart; `.exe` icon and version info; release workflow on `v*` tags
- [x] Message reply, edit and delete for everyone; emoji reactions
- [x] Upload progress bar
- [x] Database schema migrations

### M2.5 — Next
- [ ] Image thumbnails generated on the sender side
- [ ] Avatars (profile picture shared through discovery)
- [ ] Notification click-through on Linux (DBus action) and macOS

### M3 — Tweaks (done)
- [x] **Read = seen, shown as ○.**
  - ✓ sent, ✓✓ delivered, and ○ replaces the ✓✓ once the recipient (in a group,
    every recipient) has opened the chat and scrolled the message into view.
  - The UI reports `POST /api/conversations/{conv}/read {upTo}` for the newest message
    that was ≥ 50 % visible for 0.3 s while the window had focus.
  - A notification, persistent or not, never counts as read.
  - Chats open at the first unread message under an "N unread messages" divider. A ↓
    button shows how many unread messages are below.
- [x] **Message box:** 10 px radius, focus ring drawn outside the box, and no scrollbar
  (so no arrow buttons) until the box reaches its maximum height.
- [x] **⚙ Settings button.** The dialog has Profile, Notifications, Privacy, System and
  About sections.
- [x] **Persistent notifications** (on by default):
  - browser notifications use `requireInteraction` and close when the chat is opened or read;
  - Windows toasts use the `reminder` scenario with **Open chat** / **Dismiss** buttons,
    built as custom toast XML through `go-toast/wintoast`.
- [x] **Sounds** (`internal/sound`): Ping, Double chirp, Triple beep, Bright chime, or Off.
  - Synthesized 2–3 kHz tones.
  - Played by the agent: `winmm!PlaySound` on Windows, `paplay`/`aplay` on Linux,
    `afplay` on macOS.
  - At most one sound every 2 s. Toasts and browser notifications are silent.
- [x] **Pin to top**, local to the PC (`conv_prefs`, schema v3). Pinned chats come
  first, most recently pinned on top.
- [x] **About:** "Free 2 use. Brought to you by “Star Pom”." and a "Buy me a coffee ☕"
  link, which appears once `donateURL` is set in `config.json` (or `-X …core.DonateURL=`
  at build time).

Still open from M3:
- [ ] Remove a persistent Windows toast automatically when its chat is opened from
  elsewhere (WinRT `ToastNotificationHistory`).
- [ ] Persistent pop-ups and click-through on Linux and macOS.

### M3.1 — Right-click menus (done)
- [x] One keyboard-accessible context menu component: arrow keys, Esc, and the Menu key
  or Shift+F10. Shift + right-click keeps the browser menu.
- [x] **Message menu:** emoji row, Reply, Copy text / selection / link, Download, Edit,
  Info, Delete for everyone.
- [x] **Chat menu:** Open, Pin / Unpin, Mark as read, Add to group… (a dialog listing
  groups you administer, or a new group with the person preselected), Group info, Leave
  group, Delete chat.
- [x] **Delete chat**, local only (`DELETE /api/conversations/{conv}`):
  - **A person** must have been offline for `InactiveDays` (7). Their history and
    pending deliveries are removed, and group messages stop waiting for them.
    - The peer is *hidden* (`peers.hidden`, schema v4) rather than erased, so their name
      still shows in group member lists.
    - They reappear when they announce themselves or write again.
  - **A group** can be deleted once you are no longer a member.

### M3.2 — Edit rules (done)
- [x] An own text message can be edited only while **no recipient has seen it** (no
  read receipt yet) and within **1 hour** of sending (`DefaultEditWindow`).
- [x] **Sender side:** `EditMessage` refuses the edit with the reason. `MessageView.canEdit`
  hides Edit in the hover bar and in the right-click menu. The UI re-checks the time,
  and ↑ explains the rule.
- [x] **Receiver side:** an `edit` is ignored if the receiver has already seen the
  message, or if the edit came more than 1 hour (+2 min clock grace) after sending.
  This covers a receipt that is still on its way and readers who turned read
  receipts off.
- [x] The first read receipt pushes an `update`, so Edit disappears at once. An edit in
  progress is cancelled, and the typed text stays in the box so it can be sent as a
  new message.

### M3.3 — Custom sounds (done)
- [x] The synthesized tones are replaced by the owner's MP3s: Long 1 (the default) and
  Short 1–4. They are embedded with `go:embed`, decoded once to 16-bit PCM WAV with
  `hajimehoshi/go-mp3` (pure Go, because Windows `PlaySound` only plays WAV) and cached.
- [x] A sound never restarts before it has finished (gap = max(2 s, length)).
- [x] Saved settings naming an old built-in sound switch to the default (Long 1).

### M3.4 — Quieter alerts, blinking tray (done)
- [x] **Sound only when the user is away from the window.** No sound while the chat
  window is visible and focused; pop-ups for other chats still appear, silently.
- [x] **Per-chat cooldown** (`DefaultNotifyCooldown` = 10 s):
  - the first message of a chat notifies at once;
  - later ones within the cooldown are held back;
  - when the cooldown ends, one summary pop-up and sound ("N new messages · preview")
    follow, but only if those messages are still unread and the chat isn't open;
  - reading the chat resets the cooldown.
- [x] A sound never restarts before the previous one has finished (at least 2 s apart).
- [x] **Tray icon blinks** every 600 ms between the unread icon and a colour-inverted
  version while there are unread messages, and stops when everything has been read.

### M3.5 — One chat window (done)
- [x] The tray icon, notification clicks and a second `vchat` start bring the open window
  to the foreground instead of opening another one.
- [x] **Windows** (`internal/winfocus`): `EnumWindows` finds a visible Chromium or
  Firefox window whose title contains "V-Chat" plus an invisible U+2060 marker, which
  the web UI appends to its title. The marker keeps an Explorer folder or editor
  called "V-Chat" from matching. The window is restored if minimized, then raised with
  `SetForegroundWindow`, falling back to `SwitchToThisWindow`.
- [x] If a window is connected but cannot be raised (another OS, a background tab), it
  gets a `show` event and focuses itself or switches chat. No new window is opened.
- [x] A window opened less than 8 s ago that is still loading absorbs repeated clicks.
- [x] A second start first tries to raise the window itself (it has foreground rights),
  then asks the running instance (`POST /api/show`), and opens a window only as a last
  resort.

### M3.6 — Peer-to-peer updates (done)
- [x] **Signed releases** (`internal/update`): a release is an executable plus
  `<exe>.sig`. The manifest holds version, platform, SHA-256 and size, and is signed with
  the publisher's Ed25519 key. Every build embeds the public key
  (`internal/update/publisher.pub`). `cmd/vchat-release` does `keygen` / `sign` / `verify`.
- [x] **Spreading:**
  - Discovery announcements carry `ver` and `pkg` hints. They are outside the
    announcement signature, so older peers still verify them; that is safe because the
    packages themselves are signed.
  - A copy that sees a newer package for its platform fetches the manifest
    (`GET /p2p/v1/update/manifest`), verifies the signature, platform and version, then
    downloads the program (`GET /p2p/v1/update/binary`) and checks size and SHA-256.
  - It installs only when the chat window is not in use: the running file is renamed to
    `.old`, the new one written in its place, and the program restarts.
  - Downloads start after a random 0–20 s delay, from a random peer that has the
    version, to spread the load. Updated copies serve the update further.
- [x] **Restart with health check:** after a clean shutdown the old process starts the new
  one and waits up to 30 s for its `instance.json` PID and `/api/ping`. Otherwise it
  restores `.old` (`Rollback`) and starts that. The new copy deletes the leftovers after
  30 s of healthy running.
- [x] **Installer:**
  - "for me only" by default, so updates need no admin rights;
  - "all users" gives the program folder users-modify rights and adds the firewall rule;
  - bundles the `.sig`;
  - runs `vchat --update-check 8s` (listen-only discovery) to install a newer network
    version before starting.
- [x] **UI:** auto-update switch and status in Settings → System. The page reloads itself
  when the agent comes back with a new version.
- [x] Release workflow signs every program when the `VCHAT_RELEASE_KEY` secret is set.
- [x] `scripts/e2e/update.sh`: real 0.9.0 / 0.9.1 binaries. B updates from A and restarts as
  0.9.1, and C's installer check installs 0.9.1. Unit tests cover tampering, foreign keys,
  downgrades, unsigned peers, idle and auto-off, `CheckNow`, and rollback of a broken
  update.

### M3.7 — Emoji (done)
- [x] **Picker:** opened from a ☺ button inside the message box. It shows the full
  Unicode 16.0 set (1,906 emoji without skin-tone variants) in WhatsApp's categories and
  98 Unicode sub-groups, with category tabs, a Recent row (stored locally) and search.
- [x] **Search:** by name and CLDR keywords, with simple stemming ("smile" finds
  "smiling"), ranked from exact name matches down to prefix matches.
- [x] **Suggestions while typing:** the word before the cursor (3+ letters, common words
  ignored) is matched against names and keywords. A bar offers up to 7 emoji; a click or
  Tab replaces the word, Esc dismisses it. It can be switched off (`emojiSuggest`).
- [x] **Reactions:** the quick six plus **+** opens the full picker, in both the hover bar
  and the right-click menu.
- [x] **Large emoji:** messages of only 1–3 emoji are shown large.
- [x] **Drawing:** emoji use the OS font. A canvas probe per Emoji version hides emoji the
  font cannot draw (older Windows 10 stops at Emoji 12–13). Flags come from the bundled
  "Twemoji Country Flags" font (CC-BY 4.0), whose `unicode-range` limits it to flags.
- [x] Data is generated by `scripts/gen-emoji.py` from Unicode `emoji-test.txt` and CLDR
  annotations, and lazy-loaded (111 KB) the first time it is needed.

### M3.8 — Portable edition (done)
- [x] A `vchat-portable.txt` file next to the program makes the copy **portable**. The
  data directory then defaults to the `data` folder beside the program
  (`config.PortableDataDir`), so chats, identity, settings and the log travel with the
  folder. An explicit `--data` still wins.
- [x] If that folder cannot be written (e.g. a read-only share), V-Chat logs why and uses the
  user profile instead.
- [x] The sign-in entry of a portable copy has no `--data`, so it still works after the folder
  moves to another place or drive letter.
- [x] Network updates replace the program in the portable folder. The restarted copy finds
  the marker again and stays portable.
- [x] `vchat-release portable` packs `V-Chat/vchat.exe`, its `.sig` and the marker into a zip.
  It refuses a `.sig` that belongs to another build. CI and the release workflow ship it
  next to the installer, replacing the loose portable `.exe`.
- [x] Settings → About shows the data folder and whether the copy is portable.
- [x] `scripts/e2e/update.sh` node D: the 0.9.0 portable zip, unpacked with an empty home
  directory, updates itself to 0.9.1 in place, keeps its data in its folder, and writes
  nothing to the profile.

### M3.9 — Forward (done)
- [x] **Forward a message** (text, photo or file) to up to `MaxForwardTargets` (20) chats:
  people, or groups you are a member of, the message's own chat included.
  - Opened from the ↪ button in the hover bar or "Forward…" in the right-click menu.
    Forwarding also works from chats you can no longer write in.
  - The dialog has a preview, search, and multi-select with a counter.
- [x] `POST /api/messages/{id}/forward {"to": [conv…]}` → `Service.Forward`:
  - every target is checked first, so one bad target sends nothing;
  - deleted messages, system notices and attachments no longer on disk are refused;
  - duplicate targets count once.
- [x] Each copy is a new message from the forwarder, sent through the normal path (outbox,
  blob upload on demand), with the latest (edited) text and no reply link.
  `wireMsg.fwd` marks it as forwarded. Older versions ignore the field and show a plain
  message. The flag is stored in `messages.forwarded` (schema v5).
- [x] Copies are independent: deleting the original keeps them and their file, because
  blobs are content-addressed and served while any message refers to them.
- [x] Tests: core (file forwarded to a DM and a group, received by someone who never had
  it, survives deleting the original; edited text; refusals with nothing sent), API status
  codes, and `ui_e2e.js` (hover-bar forward with search; right-click forward to two
  chats).

### M3.10 — Bold, italic, highlight (done)
- [x] WhatsApp-style markers in the message text: `*bold*` (also `**bold**`), `_italic_`
  and `==highlight==`. Nothing changes on the wire, and older versions show the markers
  as typed.
- [x] `web/static/format.js` (an ES module) parses them into nodes, never HTML:
  - An opener follows the start or a non-letter/digit, and is followed by a non-space.
  - A closer follows a non-space, and is followed by the end or a non-letter/digit. The
    same marker character does not count on either side.
  - The text in between is not empty and stays on one line. Formats nest.
  - Links are single atoms, so markers never cut them, but a whole link can be formatted.
  - Possible closers are precomputed, so a 32 KB message full of stray markers parses in
    about 10 ms.
- [x] `core.PlainText` (Go) mirrors the rules for notification and reply previews. The
  client strips markers from chat-list, reply and forward previews.
  `internal/core/testdata/format_cases.json` holds 36 cases that both
  `go test` and `node scripts/format_test.mjs` (in CI) check.
- [x] Message box: a B / I / highlight bar appears over selected text, plus Ctrl+B, Ctrl+I
  and Ctrl+Shift+H.
  - Selected lines are formatted one by one; pressing again removes the format.
  - Selecting the word inside `*word*` acts on its markers.
  - Without a selection, a pair of markers is inserted.
- [x] `ui_e2e.js`: typed markers render as strong / em / mark at the recipient, with a
  clean chat-list preview. Ctrl+B toggles, and the bar's highlight wraps the selection.

### M4 — Hardening
- [x] **LAN only, enforced** (see 2.6b): no packet, DNS lookup or reply leaves for
  non-LAN addresses, from discovery, the P2P client or the P2P server.
- [ ] TLS between peers with keys pinned to the Ed25519 identity (encryption on the wire)
- [ ] Encrypt the local database at rest (optional)
- [ ] Outbox expiry, and a UI for messages that are still undelivered
- [ ] Rate limits and size quotas per peer
- [ ] Group history sync for new members (optional)

## 5. Testing strategy

* **Unit tests:** identity sign/verify, announcement verification, store queries, icon encoding.
* **Integration tests** (`internal/core`): three in-process agents on loopback exercising
  direct messages, offline queueing and later delivery, group lifecycle, file transfer,
  and rejection of forged senders.
* **UI server tests** (`internal/api`): token/cookie auth, CSRF header, Host check, CSP.
* **End-to-end check** (`scripts/e2e/run.sh`): three real `vchat` processes on one machine
  discover each other over UDP. Playwright then drives their web UIs through direct messages,
  groups, photo and file sharing, member removal, renaming, dark mode and the narrow
  layout, and fails on any JavaScript error.
