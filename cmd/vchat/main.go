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
}

func main() {
	var o options
	var version bool
	flag.StringVar(&o.dataDir, "data", config.DefaultDataDir(), "data directory")
	flag.StringVar(&o.name, "name", "", "set your display name (saved)")
	flag.IntVar(&o.uiPort, "ui-port", 0, "port of the local web UI (default 47800)")
	flag.IntVar(&o.p2pPort, "p2p-port", 0, "TCP port for peer-to-peer messages (default 47801)")
	flag.IntVar(&o.discPort, "discovery-port", 0, "UDP port for LAN discovery (default 47802)")
	flag.BoolVar(&o.noTray, "no-tray", false, "run without a tray icon (headless)")
	flag.BoolVar(&o.background, "background", false, "start in the tray without opening the chat window")
	flag.StringVar(&o.autostart, "autostart", "", "`on` or off: start V-Chat when you sign in (saved)")
	flag.BoolVar(&version, "version", false, "print version and exit")
	flag.Var((*listFlag)(&o.peers), "peer", "extra peer `host[:port]` to announce to, for networks that block broadcast (repeatable)")
	flag.Var((*listFlag)(&o.nets), "allow-net", "also accept peers from this `CIDR` (besides private, loopback and link-local ranges; repeatable)")
	flag.Parse()
	if version {
		fmt.Println("V-Chat", core.Version)
		return
	}
	if o.autostart != "" && o.autostart != "on" && o.autostart != "off" {
		fmt.Fprintln(os.Stderr, "--autostart must be on or off")
		os.Exit(2)
	}
	if err := run(o); err != nil {
		log.Printf("fatal: %v", err)
		os.Exit(1)
	}
}

func run(o options) error {
	dataDir, name := o.dataDir, o.name
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	closeLog := setupLog(dataDir)
	defer closeLog()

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
	// same data directory.
	autoArgs := []string{"--background"}
	if filepath.Clean(dataDir) != filepath.Clean(config.DefaultDataDir()) {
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

	allowed := discovery.LANPolicy(settings.AllowedNets)
	var soundErr sync.Once
	svc := core.New(core.Options{
		Config: cfg, Identity: id, Store: st, Blobs: blobs, Client: p2p.NewClient(id),
		P2PPort: actualP2PPort, Autostart: auto, Logf: log.Printf,
		PlaySound: func(name string) {
			if err := sound.Play(name); err != nil {
				soundErr.Do(func() { log.Printf("cannot play sounds: %v", err) })
			}
		},
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var wg sync.WaitGroup

	disco, err := discovery.New(discovery.Options{
		Identity: id, Port: settings.DiscoveryPort, Group: settings.MulticastAddr, Interval: 5 * time.Second,
		StaticPeers: settings.StaticPeers, Self: svc.Announcement, Allowed: allowed,
		OnHello: svc.OnHello, OnBye: svc.OnBye, Logf: log.Printf,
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
	p2pSrv := &http.Server{
		Handler:           p2p.NewServer(id, svc, allowed, maxBlob, log.Printf),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go serve(p2pSrv, p2pLn, "p2p")

	useTray := !o.noTray && tray.Supported()
	uiSrv := api.New(api.Options{Service: svc, Token: settings.UIToken, Port: actualUIPort, Static: web.Static(), Tray: useTray, Logf: log.Printf})
	httpUI := &http.Server{Handler: uiSrv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go serve(httpUI, uiLn, "ui")

	url := uiSrv.AuthURL()
	open := func() {
		if err := openBrowser(url, cfg.Get().AppWindow); err != nil {
			log.Printf("could not open browser: %v (open %s manually)", err, url)
		}
	}
	log.Printf("V-Chat %s started as %q (id %s)", core.Version, settings.Name, id.ID)
	log.Printf("chat window: %s", url)
	log.Printf("LAN: p2p tcp/%d, discovery udp/%d, addresses %v", actualP2PPort, settings.DiscoveryPort, discovery.LocalIPv4s())

	if useTray {
		iconPath := filepath.Join(dataDir, "icon.png")
		_ = os.WriteFile(iconPath, icon.PNG(128, false), 0o600)
		topts := tray.Options{
			OnOpen: open,
			OnOpenConv: func(conv string) {
				if err := openBrowser(url+"&c="+neturl.QueryEscape(conv), cfg.Get().AppWindow); err != nil {
					log.Printf("could not open browser: %v", err)
				}
			},
			OnQuit: stop,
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
