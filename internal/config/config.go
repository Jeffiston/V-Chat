// Package config loads and saves the per-user V-Chat settings (config.json).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
)

// Default network settings.
const (
	DefaultUIPort        = 47800
	DefaultP2PPort       = 47801
	DefaultDiscoveryPort = 47802
	DefaultMulticastAddr = "239.255.77.77"
	DefaultMaxFileMB     = 500
)

// Settings is the persisted configuration.
type Settings struct {
	Name          string   `json:"name"`
	UIPort        int      `json:"uiPort"`
	P2PPort       int      `json:"p2pPort"`
	DiscoveryPort int      `json:"discoveryPort"`
	MulticastAddr string   `json:"multicastAddr"`
	StaticPeers   []string `json:"staticPeers"`
	AllowedNets   []string `json:"allowedNets"`
	MaxFileMB     int      `json:"maxFileMB"`
	Notifications bool     `json:"notifications"`
	NotifyPreview bool     `json:"notifyPreview"`
	ReadReceipts  bool     `json:"readReceipts"`
	// PersistentNotify keeps notifications on screen until the chat is opened.
	PersistentNotify bool `json:"persistentNotify"`
	// Sound played for new messages: long1, short1..short4 or off.
	Sound string `json:"sound"`
	// EmojiSuggest offers emoji for the word being typed ("kiss" -> 😘).
	EmojiSuggest bool `json:"emojiSuggest"`
	// AutoUpdate installs newer signed versions found on the network.
	AutoUpdate bool `json:"autoUpdate"`
	// DonateURL is shown as "Buy me a coffee" in the About section (hidden if empty).
	DonateURL string `json:"donateURL"`
	AppWindow bool   `json:"appWindow"`
	UIToken   string `json:"uiToken"`
}

// Config wraps Settings with thread-safe access and persistence.
type Config struct {
	DataDir string

	mu   sync.Mutex
	s    Settings
	ov   []func(*Settings) // runtime-only overrides (command-line flags)
	path string
}

// DefaultDataDir returns the OS-specific data directory for V-Chat.
func DefaultDataDir() string {
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "V-Chat")
	}
	return "V-Chat-data"
}

// PortableMarker is the file that makes a copy of V-Chat portable. With this
// file next to the program, V-Chat keeps everything (chats, identity,
// settings, log) in a "data" folder beside the program instead of the user
// profile, so the whole folder can live on a USB stick or a share and be moved.
const PortableMarker = "vchat-portable.txt"

// PortableDataFolder is the folder, next to the program, that holds a
// portable copy's data.
const PortableDataFolder = "data"

// PortableMarkerText is the content written to PortableMarker in the
// portable package.
const PortableMarkerText = `V-Chat portable

Because this file is here, V-Chat keeps all of its data (chats, files,
your identity and settings) in the "data" folder next to vchat.exe,
not in your user profile. Keep the whole folder together: you can move
it, or run it from a USB stick.

Network updates replace vchat.exe in this folder, so the folder must
be writable, and vchat.exe.sig must stay next to vchat.exe.

Delete this file to make V-Chat use your user profile instead
(%APPDATA%\V-Chat on Windows).
`

// PortableDataDir returns the data folder of a portable copy, and whether
// the program at exe is one (a PortableMarker file sits next to it).
func PortableDataDir(exe string) (string, bool) {
	if exe == "" {
		return "", false
	}
	dir := filepath.Dir(exe)
	if info, err := os.Stat(filepath.Join(dir, PortableMarker)); err != nil || info.IsDir() {
		return "", false
	}
	return filepath.Join(dir, PortableDataFolder), true
}

// Writable reports whether files can be created in dir, creating it if needed.
func Writable(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// DefaultName guesses a display name from the OS user account.
func DefaultName() string {
	if u, err := user.Current(); err == nil {
		name := strings.TrimSpace(u.Name)
		if name == "" {
			name = u.Username
		}
		if i := strings.LastIndex(name, `\`); i >= 0 { // DOMAIN\user on Windows
			name = name[i+1:]
		}
		if name != "" {
			return name
		}
	}
	if h, err := os.Hostname(); err == nil {
		return h
	}
	return "User"
}

// Load reads config.json from dataDir, filling in defaults for missing values.
func Load(dataDir string) (*Config, error) {
	c := &Config{DataDir: dataDir, path: filepath.Join(dataDir, "config.json")}
	c.s = Settings{
		UIPort:        DefaultUIPort,
		P2PPort:       DefaultP2PPort,
		DiscoveryPort: DefaultDiscoveryPort,
		MulticastAddr: DefaultMulticastAddr,
		MaxFileMB:     DefaultMaxFileMB,
		Notifications: true,
		NotifyPreview: true,
		ReadReceipts:  true,
		AppWindow:     true,

		PersistentNotify: true,
		AutoUpdate:       true,
		EmojiSuggest:     true,
		Sound:            "long1",
	}
	data, err := os.ReadFile(c.path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &c.s); err != nil {
			return nil, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if strings.TrimSpace(c.s.Name) == "" {
		c.s.Name = DefaultName()
	}
	if c.s.UIToken == "" {
		b := make([]byte, 24)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		c.s.UIToken = hex.EncodeToString(b)
	}
	if c.s.MaxFileMB <= 0 {
		c.s.MaxFileMB = DefaultMaxFileMB
	}
	return c, c.saveLocked()
}

// Get returns a copy of the current settings.
func (c *Config) Get() Settings {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.s
	s.StaticPeers = append([]string(nil), c.s.StaticPeers...)
	s.AllowedNets = append([]string(nil), c.s.AllowedNets...)
	for _, fn := range c.ov {
		fn(&s)
	}
	return s
}

// Update applies fn to the settings and persists the result.
func (c *Config) Update(fn func(*Settings)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(&c.s)
	return c.saveLocked()
}

// Override registers fn to be applied on every Get without being persisted
// (used for command-line flags such as ports).
func (c *Config) Override(fn func(*Settings)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ov = append(c.ov, fn)
}

func (c *Config) saveLocked() error {
	data, err := json.MarshalIndent(c.s, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}
