// Command vchat is the V-Chat LAN messenger agent.
//
// It serves the chat UI on http://127.0.0.1:47800, talks to other V-Chat
// users on the LAN (discovery on UDP 47802, messages on TCP 47801) and shows
// a tray icon with desktop notifications for new messages.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Jeffiston/V-Chat/internal/api"
	"github.com/Jeffiston/V-Chat/internal/autostart"
	"github.com/Jeffiston/V-Chat/internal/config"
	"github.com/Jeffiston/V-Chat/internal/core"
	"github.com/Jeffiston/V-Chat/internal/discovery"
	"github.com/Jeffiston/V-Chat/internal/icon"
	"github.com/Jeffiston/V-Chat/internal/identity"
	"github.com/Jeffiston/V-Chat/internal/p2p"
	"github.com/Jeffiston/V-Chat/internal/sound"
	"github.com/Jeffiston/V-Chat/internal/store"
	"github.com/Jeffiston/V-Chat/internal/tray"
	"github.com/Jeffiston/V-Chat/internal/update"
	"github.com/Jeffiston/V-Chat/internal/winfocus"
	"github.com/Jeffiston/V-Chat/web"
)

func init() {
	// GUI toolkits (the macOS tray in particular) need the main thread.
	runtime.LockOSThread()
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// options are the command-line settings.
type options struct {
	dataDir                   string
	name                      string
	uiPort, p2pPort, discPort int
	noTray, background        bool
	autostart                 string // "on", "off" or ""
	peers, nets               []string
	updateCheck               time.Duration // installer: look for a newer version on the LAN, then exit

	defaultData string // the data directory this copy uses when started without --data
	portable    bool   // the data lives next to the program
	dataNote    string // why a portable copy uses the user profile after all
}

// startExe is the program's path, taken at startup: once an update renames
// the running file to <exe>.old, asking the OS again would return that name.
var startExe string

func main() {
	startExe = executablePath()
	var o options
	var version bool
	portableDir, portable := config.PortableDataDir(startExe)
	o.defaultData = config.DefaultDataDir()
	if portable {
		o.defaultData = portableDir
	}
	flag.StringVar(&o.dataDir, "data", o.defaultData, "data directory (default: the \"data\" folder next to a portable copy, else the user profile)")
	flag.StringVar(&o.name, "name", "", "set your display name (saved)")
	flag.IntVar(&o.uiPort, "ui-port", 0, "port of the local web UI (default 47800)")
	flag.IntVar(&o.p2pPort, "p2p-port", 0, "TCP port for peer-to-peer messages (default 47801)")
	flag.IntVar(&o.discPort, "discovery-port", 0, "UDP port for LAN discovery (default 47802)")
	flag.BoolVar(&o.noTray, "no-tray", false, "run without a tray icon (headless)")
	flag.BoolVar(&o.background, "background", false, "start in the tray without opening the chat window")
	flag.StringVar(&o.autostart, "autostart", "", "`on` or off: start V-Chat when you sign in (saved)")
	flag.BoolVar(&version, "version", false, "print version and exit")
	flag.DurationVar(&o.updateCheck, "update-check", 0, "look for a newer signed V-Chat on the network for this `long`, install it and exit (used by the installer)")
	flag.Var((*listFlag)(&o.peers), "peer", "extra peer `host[:port]` to announce to, for networks that block broadcast (repeatable)")
	flag.Var((*listFlag)(&o.nets), "allow-net", "also accept peers from this `CIDR` (besides private, loopback and link-local ranges; repeatable)")
	flag.Parse()
	if version {
		fmt.Println("V-Chat", core.Version)
		return
	}
	if portable && sameDir(o.dataDir, portableDir) {
		if err := config.Writable(portableDir); err != nil {
			// e.g. a read-only share: still run, with the data in the profile.
			o.dataDir = config.DefaultDataDir()
			o.dataNote = fmt.Sprintf("portable copy, but its data folder %s cannot be written (%v); using %s instead", portableDir, err, o.dataDir)
		} else {
			o.portable = true
		}
	}
	if o.autostart != "" && o.autostart != "on" && o.autostart != "off" {
		fmt.Fprintln(os.Stderr, "--autostart must be on or off")
		os.Exit(2)
	}
	if o.updateCheck > 0 {
		if err := updateCheck(o); err != nil {
			log.Printf("update check: %v", err)
		}
		return
	}
	if err := run(o); err != nil {
		log.Printf("fatal: %v", err)
		os.Exit(1)
	}
	if target := pendingRestart(); target != "" {
		restartInto(o.dataDir, startExe, restartArgs(os.Args[1:]), target)
	}
}

func run(o options) error {
	dataDir, name := o.dataDir, o.name
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	closeLog := setupLog(dataDir)
	defer closeLog()
	if o.dataNote != "" {
		log.Printf("%s", o.dataNote)
	}

	cfg, err := config.Load(dataDir)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if name = strings.TrimSpace(name); name != "" {
		if err := cfg.Update(func(s *config.Settings) { s.Name = name }); err != nil {
			return err
		}
	}
	if !sound.Valid(cfg.Get().Sound) { // e.g. a built-in sound of V-Chat 0.3
		if err := cfg.Update(func(s *config.Settings) { s.Sound = sound.Default }); err != nil {
			return err
		}
	}
	cfg.Override(func(s *config.Settings) {
		if o.uiPort > 0 {
			s.UIPort = o.uiPort
		}
		if o.p2pPort > 0 {
			s.P2PPort = o.p2pPort
		}
		if o.discPort > 0 {
			s.DiscoveryPort = o.discPort
		}
		s.StaticPeers = append(s.StaticPeers, o.peers...)
		s.AllowedNets = append(s.AllowedNets, o.nets...)
	})
	settings := cfg.Get()

	id, err := identity.LoadOrCreate(filepath.Join(dataDir, "identity.key"))
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}

	// Starting at sign-in runs this same binary in the background with the
	// same data directory. A portable copy finds its data by itself, so its
	// folder can be moved (or its drive letter change) without breaking that.
	autoArgs := []string{"--background"}
	if !sameDir(dataDir, o.defaultData) {
		if abs, err := filepath.Abs(dataDir); err == nil {
			autoArgs = append(autoArgs, "--data", abs)
		}
	}
	var auto core.Autostarter
	if m := autostart.New(autoArgs...); m != nil {
		auto = m
	}
	if o.autostart != "" {
		if auto == nil {
			log.Printf("starting at sign-in is not available for this build")
		} else if err := auto.SetEnabled(o.autostart == "on"); err != nil {
			log.Printf("autostart: %v", err)
		}
	}

	// Single instance: if this user's V-Chat is already running, just open
	// it (or do nothing when started in the background, e.g. at sign-in).
	if port := runningInstance(dataDir, settings.UIPort, id.ID); port > 0 {
		if o.background {
			log.Printf("V-Chat is already running")
			return nil
		}
		// Bring the open window to the front (we may do that: the user just
		// started us), or let the running instance decide (it knows whether
		// a window is connected); open a window only as a last resort.
		if winfocus.Show() {
			log.Printf("V-Chat is already running; showed its window")
			return nil
		}
		if err := requestShow(port, settings.UIToken); err == nil {
			log.Printf("V-Chat is already running; asked it to show its window")
			return nil
		}
		log.Printf("V-Chat is already running; opening its window")
		return openBrowser(authURL(port, settings.UIToken), settings.AppWindow)
	}

	uiLn, err := api.Listen(settings.UIPort)
	if err != nil {
		log.Printf("UI port %d busy (%v); using a random port", settings.UIPort, err)
		if uiLn, err = api.Listen(0); err != nil {
			return err
		}
	}
	actualUIPort := uiLn.Addr().(*net.TCPAddr).Port
	writeInstance(dataDir, actualUIPort)
	defer os.Remove(filepath.Join(dataDir, "instance.json"))

	p2pLn, err := net.Listen("tcp", ":"+strconv.Itoa(settings.P2PPort))
	if err != nil {
		log.Printf("P2P port %d busy (%v); using a random port", settings.P2PPort, err)
		if p2pLn, err = net.Listen("tcp", ":0"); err != nil {
			return err
		}
	}
	actualP2PPort := p2pLn.Addr().(*net.TCPAddr).Port

	st, err := store.Open(filepath.Join(dataDir, "vchat.db"))
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer st.Close()
	blobs, err := core.NewBlobStore(filepath.Join(dataDir, "blobs"))
	if err != nil {
		return err
	}

	// LAN only: the client connects to nothing else, and the P2P listener
	// drops connections from anywhere else without answering.
	allowed := discovery.LANPolicy(settings.AllowedNets)
	client := p2p.NewClient(id).Restrict(allowed)
	p2pLn = p2p.LANListener(p2pLn, allowed, log.Printf)
	var soundErr sync.Once
	var upd *update.Updater
	svc := core.New(core.Options{
		Config: cfg, Identity: id, Store: st, Blobs: blobs, Client: client,
		P2PPort: actualP2PPort, Autostart: auto, Portable: o.portable, Logf: log.Printf,
		UpdateStatus: func() any { return upd.Status() },
		PlaySound: func(name string) {
			if err := sound.Play(name); err != nil {
				soundErr.Do(func() { log.Printf("cannot play sounds: %v", err) })
			}
		},
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var wg sync.WaitGroup

	// Network updates: signed releases spread from peer to peer.
	exe := startExe
	upd = update.New(update.Options{
		Exe: exe, StageDir: filepath.Join(dataDir, "updates"), PublicKey: update.PublisherKey(),
		Platform: update.Platform(), Fetcher: p2pFetcher{client},
		Auto:     func() bool { return cfg.Get().AutoUpdate },
		Idle:     func() bool { return !svc.UIFocused() },
		Install:  func(version string) { setPendingRestart(version); stop() },
		OnStatus: func(update.Status) { svc.PublishMe() },
		Jitter:   updateJitter(), Logf: log.Printf,
	})
	if upd.Enabled() {
		ver, _ := upd.Advertise()
		log.Printf("network updates: on (signed release %s)", ver)
	} else {
		log.Printf("network updates: off (%s)", upd.Status().Reason)
	}
	if update.PendingCleanup(exe) { // we are the result of an update: tidy up once we run fine
		go func() {
			select {
			case <-time.After(30 * time.Second):
				update.Cleanup(exe)
			case <-ctx.Done():
			}
		}()
	}
	go upd.Run(ctx)

	disco, err := discovery.New(discovery.Options{
		Identity: id, Port: settings.DiscoveryPort, Group: settings.MulticastAddr, Interval: 5 * time.Second,
		StaticPeers: settings.StaticPeers, Allowed: allowed, OnBye: svc.OnBye, Logf: log.Printf,
		Self: func() discovery.Announcement {
			a := svc.Announcement()
			a.Ver, a.Pkg = upd.Advertise()
			if a.Ver == "" {
				a.Ver = core.Version
			}
			return a
		},
		OnHello: func(seen discovery.Seen) {
			svc.OnHello(seen)
			upd.Observe(update.Peer{ID: seen.ID, Addr: seen.Addr, Port: seen.Port}, seen.Ver, seen.Pkg)
		},
	})
	if err != nil {
		log.Printf("WARNING: LAN discovery unavailable: %v", err)
	} else {
		svc.SetAnnouncer(disco.AnnounceNow)
		wg.Add(1)
		go func() { defer wg.Done(); disco.Run(ctx) }()
	}
	go svc.Run(ctx)

	maxBlob := int64(settings.MaxFileMB) << 20
	p2pHandler := p2p.NewServer(id, svc, allowed, maxBlob, log.Printf)
	p2pHandler.Updates = upd
	p2pSrv := &http.Server{
		Handler:           p2pHandler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go serve(p2pSrv, p2pLn, "p2p")

	url := authURL(actualUIPort, settings.UIToken)
	show := windowShower(svc, url, func() bool { return cfg.Get().AppWindow })

	useTray := !o.noTray && tray.Supported()
	uiSrv := api.New(api.Options{Service: svc, Token: settings.UIToken, Port: actualUIPort, Static: web.Static(),
		Tray: useTray, Show: show, Logf: log.Printf})
	httpUI := &http.Server{Handler: uiSrv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go serve(httpUI, uiLn, "ui")

	open := func() { show("") }
	log.Printf("V-Chat %s started as %q (id %s)", core.Version, settings.Name, id.ID)
	if o.portable {
		log.Printf("portable: data in %s", dataDir)
	}
	log.Printf("chat window: %s", url)
	log.Printf("LAN: p2p tcp/%d, discovery udp/%d, addresses %v", actualP2PPort, settings.DiscoveryPort, discovery.LocalIPv4s())

	if useTray {
		iconPath := filepath.Join(dataDir, "icon.png")
		_ = os.WriteFile(iconPath, icon.PNG(128, false), 0o600)
		topts := tray.Options{
			OnOpen:     open,
			OnOpenConv: show,
			OnQuit:     stop,
			SetMuted: func(muted bool) {
				on := !muted
				if _, err := svc.UpdateSettings(core.SettingsUpdate{Notifications: &on}); err != nil {
					log.Printf("settings: %v", err)
				}
			},
			IconPath: iconPath,
			Logf:     log.Printf,
		}
		if auto != nil {
			topts.SetAutostart = func(on bool) {
				if _, err := svc.UpdateSettings(core.SettingsUpdate{Autostart: &on}); err != nil {
					log.Printf("settings: %v", err)
				}
			}
		}
		t := tray.New(topts)
		t.SyncMuted(!cfg.Get().Notifications)
		if auto != nil {
			t.SyncAutostart(auto.Enabled())
		}
		svc.SetNotifier(trayNotifier{t})
		go syncTray(ctx, svc, t)
		go func() { <-ctx.Done(); t.Quit() }()
		if !o.background {
			go open()
		}
		t.Run() // blocks until Quit
	} else {
		fmt.Printf("V-Chat is running. Open this link in your browser:\n  %s\nPress Ctrl+C to quit.\n", url)
		if !o.background {
			go open()
		}
		<-ctx.Done()
	}

	stop()
	log.Printf("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = httpUI.Shutdown(shutdownCtx)
	_ = p2pSrv.Shutdown(shutdownCtx)
	waitTimeout(&wg, time.Second) // lets discovery send "bye"
	return nil
}

// ---- network updates ----

type p2pFetcher struct{ c *p2p.Client }

func (f p2pFetcher) Manifest(ctx context.Context, p update.Peer) ([]byte, error) {
	return f.c.UpdateManifest(ctx, p.Addr, p.Port, p.ID)
}

func (f p2pFetcher) Binary(ctx context.Context, p update.Peer, w io.Writer, max int64) error {
	return f.c.UpdateBinary(ctx, p.Addr, p.Port, p.ID, w, max)
}

var (
	restartMu sync.Mutex
	restartTo string
)

func setPendingRestart(v string) {
	restartMu.Lock()
	restartTo = v
	restartMu.Unlock()
}

func pendingRestart() string {
	restartMu.Lock()
	defer restartMu.Unlock()
	return restartTo
}

// sameDir reports whether two paths name the same directory.
func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	if x, err := filepath.Abs(a); err == nil {
		a = x
	}
	if x, err := filepath.Abs(b); err == nil {
		b = x
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func executablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe
}

// updateJitter is the longest random wait before downloading a new version
// (spreads the load; VCHAT_UPDATE_JITTER overrides it for tests).
func updateJitter() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("VCHAT_UPDATE_JITTER")); err == nil {
		return d
	}
	return 20 * time.Second
}

// restartArgs are the arguments for the updated program: the same, but in
// the background (the open chat window reconnects by itself) and without
// one-shot options.
func restartArgs(args []string) []string {
	var out []string
	background := false
	for i := 0; i < len(args); i++ {
		a := strings.TrimLeft(args[i], "-")
		name, _, hasValue := strings.Cut(a, "=")
		switch name {
		case "autostart", "update-check", "name":
			if !hasValue && i+1 < len(args) {
				i++ // skip the value
			}
			continue
		case "background":
			background = true
		}
		out = append(out, args[i])
	}
	if !background {
		out = append(out, "--background")
	}
	return out
}

// restartInto starts the updated program and checks that it comes up; if
// it does not, the previous version is restored and started instead.
func restartInto(dataDir, exe string, args []string, target string) {
	closeLog := setupLog(dataDir)
	defer closeLog()
	log.Printf("update: restarting into V-Chat %s", target)
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		log.Printf("update: cannot start the new version: %v", err)
	} else {
		exited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(exited) }()
		if waitHealthy(dataDir, cmd.Process.Pid, 30*time.Second, exited) {
			log.Printf("update: V-Chat %s is running (pid %d)", target, cmd.Process.Pid)
			return
		}
		_ = cmd.Process.Kill()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
		}
	}
	log.Printf("update: the new version did not start; restoring the previous one")
	if err := update.Rollback(exe); err != nil {
		log.Printf("update: rollback failed: %v", err)
		return
	}
	if err := exec.Command(exe, args...).Start(); err != nil {
		log.Printf("update: cannot restart the previous version: %v", err)
	}
}

// waitHealthy waits until the process pid has written instance.json and
// answers on its UI port.
func waitHealthy(dataDir string, pid int, timeout time.Duration, exited <-chan struct{}) bool {
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return false
		case <-time.After(300 * time.Millisecond):
		}
		b, err := os.ReadFile(filepath.Join(dataDir, "instance.json"))
		if err != nil {
			continue
		}
		var info instanceInfo
		if json.Unmarshal(b, &info) != nil || info.PID != pid {
			continue
		}
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", info.UIPort))
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return true
		}
	}
	return false
}

// updateCheck is run by the installer: listen to the LAN for a moment and,
// if a peer runs a newer signed version, install that instead of the one
// in the installer.
func updateCheck(o options) error {
	if err := os.MkdirAll(o.dataDir, 0o700); err != nil {
		return err
	}
	closeLog := setupLog(o.dataDir)
	defer closeLog()
	cfg, err := config.Load(o.dataDir)
	if err != nil {
		return err
	}
	id, err := identity.LoadOrCreate(filepath.Join(o.dataDir, "identity.key"))
	if err != nil {
		return err
	}
	settings := cfg.Get()
	if o.discPort > 0 {
		settings.DiscoveryPort = o.discPort
	}
	allowed := discovery.LANPolicy(append(settings.AllowedNets, o.nets...))
	upd := update.New(update.Options{
		Exe: startExe, StageDir: filepath.Join(o.dataDir, "updates"), PublicKey: update.PublisherKey(),
		Platform: update.Platform(), Fetcher: p2pFetcher{p2p.NewClient(id).Restrict(allowed)}, Logf: log.Printf,
	})
	if !upd.Enabled() {
		log.Printf("update check skipped: %s", upd.Status().Reason)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.updateCheck+5*time.Minute)
	defer cancel()
	disco, err := discovery.New(discovery.Options{
		Identity: id, Port: settings.DiscoveryPort, Group: settings.MulticastAddr, ListenOnly: true,
		Allowed: allowed, Logf: log.Printf,
		Self: func() discovery.Announcement { return discovery.Announcement{} },
		OnHello: func(seen discovery.Seen) {
			upd.Observe(update.Peer{ID: seen.ID, Addr: seen.Addr, Port: seen.Port}, seen.Ver, seen.Pkg)
		},
	})
	if err != nil {
		return err
	}
	go disco.Run(ctx)
	ver, err := upd.CheckNow(ctx, o.updateCheck)
	switch {
	case err != nil:
		return err
	case ver != "":
		log.Printf("update check: installed V-Chat %s from the network", ver)
		fmt.Println("installed", ver)
	default:
		log.Printf("update check: no newer version on the network")
	}
	return nil
}

// windowShower returns the function that shows the chat window, optionally
// on a chat. It never opens a second window: an open window is brought to
// the foreground (or asked to focus itself), and while a newly opened
// window is still loading, further clicks are ignored.
func windowShower(svc *core.Service, url string, appWindow func() bool) func(conv string) {
	var mu sync.Mutex
	var openedAt time.Time
	return func(conv string) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case winfocus.Show():
			svc.ShowInUI(conv) // switch to the chat, if one was given
		case svc.UIAttached():
			// Open, but not a window we can raise (e.g. a background tab):
			// ask the page to focus itself rather than open another one.
			svc.ShowInUI(conv)
		case time.Since(openedAt) < 8*time.Second:
			// A window we just opened is still starting.
		default:
			target := url
			if conv != "" {
				target += "&c=" + neturl.QueryEscape(conv)
			}
			if err := openBrowser(target, appWindow()); err != nil {
				log.Printf("could not open browser: %v (open %s manually)", err, url)
				return
			}
			openedAt = time.Now()
		}
	}
}

// requestShow asks the running instance (on port) to show its window.
func requestShow(port int, token string) error {
	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/show", port), nil)
	req.Header.Set("X-Vchat-Token", token)
	req.Header.Set("X-Vchat", "1")
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("show: %s", resp.Status)
	}
	return nil
}

// trayNotifier adapts the tray to core.Notifier.
type trayNotifier struct{ t *tray.Tray }

func (n trayNotifier) Notify(x core.Notification) { n.t.Notify(x.Title, x.Body, x.Conv, x.Persistent) }
func (n trayNotifier) SetUnread(count int)        { n.t.SetUnread(count) }

// syncTray keeps the tray's mute checkbox in sync with settings changed in the UI.
func syncTray(ctx context.Context, svc *core.Service, t *tray.Tray) {
	for ctx.Err() == nil {
		ch, cancel := svc.Bus.Subscribe()
		for e := range ch {
			if me, ok := e.Data.(core.Me); ok && e.Type == "me" {
				t.SyncMuted(!me.Notifications)
				t.SyncAutostart(me.Autostart)
			}
		}
		cancel()
	}
}

func serve(srv *http.Server, ln net.Listener, name string) {
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("%s server: %v", name, err)
	}
}

func waitTimeout(wg *sync.WaitGroup, d time.Duration) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

func authURL(port int, token string) string {
	return fmt.Sprintf("http://127.0.0.1:%d/auth?t=%s", port, token)
}

// ---- single instance ----

type instanceInfo struct {
	UIPort int `json:"uiPort"`
	PID    int `json:"pid"`
}

func writeInstance(dataDir string, port int) {
	b, _ := json.Marshal(instanceInfo{UIPort: port, PID: os.Getpid()})
	_ = os.WriteFile(filepath.Join(dataDir, "instance.json"), b, 0o600)
}

// runningInstance returns the UI port of an already running V-Chat that uses
// the same identity, or 0.
func runningInstance(dataDir string, defaultPort int, selfID string) int {
	ports := []int{}
	if b, err := os.ReadFile(filepath.Join(dataDir, "instance.json")); err == nil {
		var info instanceInfo
		if json.Unmarshal(b, &info) == nil && info.UIPort > 0 {
			ports = append(ports, info.UIPort)
		}
	}
	ports = append(ports, defaultPort)
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	for _, port := range ports {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", port))
		if err != nil {
			continue
		}
		var v struct {
			App string `json:"app"`
			ID  string `json:"id"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&v)
		resp.Body.Close()
		if err == nil && v.App == "vchat" && v.ID == selfID {
			return port
		}
	}
	return 0
}

// ---- logging ----

func setupLog(dataDir string) func() {
	path := filepath.Join(dataDir, "vchat.log")
	if info, err := os.Stat(path); err == nil && info.Size() > 5<<20 {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return func() {}
	}
	// The file comes first: with -H windowsgui stderr is invalid and
	// io.MultiWriter stops at the first failing writer.
	log.SetOutput(io.MultiWriter(f, os.Stderr))
	log.SetFlags(log.LstdFlags)
	return func() { f.Close() }
}
