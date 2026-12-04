// Package discovery announces the local user on the LAN and listens for
// announcements of other V-Chat users.
//
// Announcements are small signed JSON datagrams sent every few seconds to a
// multicast group, to every subnet's broadcast address and to any statically
// configured peers. Receivers verify that the public key matches the claimed
// ID and that the signature is valid, so users cannot be impersonated.
package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/ipv4"

	"github.com/Jeffiston/V-Chat/internal/identity"
)

// ProtocolVersion is the discovery/P2P protocol version.
const ProtocolVersion = 1

// Announcement types.
const (
	TypeHello = "hello"
	TypeBye   = "bye"
)

// Announcement is the datagram exchanged on the LAN.
type Announcement struct {
	App  string `json:"app"`
	V    int    `json:"v"`
	T    string `json:"t"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`
	Port int    `json:"port"`
	Host string `json:"host"`
	OS   string `json:"os"`
	TS   int64  `json:"ts"`
	Sig  string `json:"sig"`

	// Update hints (not covered by Sig, so older versions still verify new
	// announcements; harmless, as update packages are signed separately).
	Ver string `json:"ver,omitempty"` // program version
	Pkg string `json:"pkg,omitempty"` // platform of the signed package this peer serves
}

func (a *Announcement) signingBytes() []byte {
	return []byte(fmt.Sprintf("vchat-announce\n%d\n%s\n%s\n%s\n%s\n%d\n%s\n%s\n%d",
		a.V, a.T, a.ID, a.Name, a.Key, a.Port, a.Host, a.OS, a.TS))
}

// Sign fills in the signature using id.
func (a *Announcement) Sign(id *identity.Identity) {
	a.Sig = id.Sign(a.signingBytes())
}

// Verify checks the key/ID binding and the signature.
func (a *Announcement) Verify() error {
	pub, err := identity.ParseKey(a.ID, a.Key)
	if err != nil {
		return err
	}
	if !identity.Verify(pub, a.signingBytes(), a.Sig) {
		return fmt.Errorf("bad signature")
	}
	return nil
}

// Seen is a verified announcement together with the sender's address.
type Seen struct {
	Announcement
	Addr string
}

// Options configures Discovery.
type Options struct {
	Identity    *identity.Identity
	Port        int           // UDP discovery port
	Group       string        // multicast group, e.g. 239.255.77.77
	Interval    time.Duration // announce interval
	StaticPeers []string      // host or host:port to unicast announcements to
	// Self returns the current (unsigned) announcement fields: Name, Port, Host, OS.
	Self func() Announcement
	// Allowed reports whether a source IP may participate (LAN-only policy).
	Allowed    func(net.IP) bool
	OnHello    func(Seen)
	OnBye      func(id string)
	Logf       func(format string, args ...any)
	LoopbackOK bool // also announce to 127.0.0.1 (multi-instance testing)
	// ListenOnly only listens (no announcements): used by the installer's
	// network update check, which must not appear as a chat user.
	ListenOnly bool
}

// Discovery runs the announcer and listener.
type Discovery struct {
	opts  Options
	group *net.UDPAddr

	recv   *net.UDPConn
	recvPC *ipv4.PacketConn
	send   *net.UDPConn
	sendPC *ipv4.PacketConn

	mu     sync.Mutex
	known  map[string]knownPeer // id -> last accepted announcement
	joined map[string]bool      // interface names joined to the group
	denied map[string]bool      // source IPs rejected by the LAN policy (logged once)
	static map[string]staticAddr
	kick   chan struct{}
	lastTS int64
}

// staticAddr caches the address of a static peer given by host name, so
// that names are looked up now and then, not with every announcement.
type staticAddr struct {
	addr *net.UDPAddr // nil: the lookup failed
	at   time.Time
}

// How long a static peer's looked-up address is reused.
const (
	staticTTL       = 10 * time.Minute
	staticFailedTTL = time.Minute
)

type knownPeer struct {
	ts   int64
	addr string
	at   time.Time
}

// New opens the discovery sockets.
func New(opts Options) (*Discovery, error) {
	if opts.Interval <= 0 {
		opts.Interval = 5 * time.Second
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.Allowed == nil {
		opts.Allowed = func(net.IP) bool { return true }
	}
	gip := net.ParseIP(opts.Group).To4()
	if gip == nil || !gip.IsMulticast() {
		return nil, fmt.Errorf("invalid multicast group %q", opts.Group)
	}
	group := &net.UDPAddr{IP: gip, Port: opts.Port}

	// Bind 0.0.0.0:port with SO_REUSEADDR, so several instances on one
	// machine can share the port; this socket also receives broadcast and
	// unicast datagrams sent to the port. This is what net.ListenMulticastUDP
	// does, except that it would also join the group on an interface the OS
	// picks (sending an IGMP report there, LAN or not): joinAll joins the
	// group on LAN interfaces only.
	recv, err := listenShared(opts.Port)
	if err != nil {
		return nil, fmt.Errorf("discovery listen on udp/%d: %w", opts.Port, err)
	}
	send, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		recv.Close()
		return nil, err
	}
	d := &Discovery{
		opts:   opts,
		group:  group,
		recv:   recv,
		recvPC: ipv4.NewPacketConn(recv),
		send:   send,
		sendPC: ipv4.NewPacketConn(send),
		known:  map[string]knownPeer{},
		joined: map[string]bool{},
		denied: map[string]bool{},
		static: map[string]staticAddr{},
		kick:   make(chan struct{}, 1),
	}
	_ = d.sendPC.SetMulticastTTL(1)         // never leave the local network segment
	_ = d.sendPC.SetMulticastLoopback(true) // let other instances on this host hear us
	d.joinAll()
	return d, nil
}

// listenShared opens a UDP socket on 0.0.0.0:port that other processes can
// open as well.
func listenShared(port int) (*net.UDPConn, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = reuseAddr(fd) }); err != nil {
			return err
		}
		return serr
	}}
	pc, err := lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}

// Run announces periodically and processes incoming datagrams until ctx ends.
// On exit it sends a "bye" announcement.
func (d *Discovery) Run(ctx context.Context) {
	go d.readLoop()
	if d.opts.ListenOnly {
		<-ctx.Done()
		d.recv.Close()
		d.send.Close()
		return
	}
	t := time.NewTicker(d.opts.Interval)
	defer t.Stop()
	rejoin := time.NewTicker(time.Minute)
	defer rejoin.Stop()
	d.announce(TypeHello)
	for {
		select {
		case <-ctx.Done():
			d.announce(TypeBye)
			d.recv.Close()
			d.send.Close()
			return
		case <-t.C:
			d.announce(TypeHello)
		case <-d.kick:
			d.announce(TypeHello)
		case <-rejoin.C:
			d.joinAll()
		}
	}
}

// AnnounceNow triggers an immediate announcement (e.g. after a name change).
func (d *Discovery) AnnounceNow() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

func (d *Discovery) joinAll() {
	ifs, err := net.Interfaces()
	if err != nil {
		return
	}
	for i := range ifs {
		ifi := &ifs[i]
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || !d.onLAN(ifi) {
			continue // joining sends an IGMP report: only on the LAN
		}
		d.mu.Lock()
		done := d.joined[ifi.Name]
		d.mu.Unlock()
		if done {
			continue
		}
		if err := d.recvPC.JoinGroup(ifi, d.group); err == nil || strings.Contains(err.Error(), "address already in use") {
			d.mu.Lock()
			d.joined[ifi.Name] = true
			d.mu.Unlock()
		}
	}
}

func (d *Discovery) build(t string) []byte {
	a := d.opts.Self()
	a.App = "vchat"
	a.V = ProtocolVersion
	a.T = t
	a.ID = d.opts.Identity.ID
	a.Key = d.opts.Identity.PubString()
	ts := time.Now().UnixMilli()
	d.mu.Lock()
	if ts <= d.lastTS {
		ts = d.lastTS + 1
	}
	d.lastTS = ts
	d.mu.Unlock()
	a.TS = ts
	a.Sign(d.opts.Identity)
	b, _ := json.Marshal(a)
	return b
}

func (d *Discovery) announce(t string) {
	pkt := d.build(t)
	sent := map[string]bool{}
	to := func(addr *net.UDPAddr) {
		k := addr.String()
		if sent[k] {
			return
		}
		sent[k] = true
		_, _ = d.send.WriteToUDP(pkt, addr)
	}

	// Everything below stays on the LAN: datagrams only leave through
	// interfaces with an address the LAN policy accepts, and only to such
	// addresses (multicast with TTL 1 and broadcasts are never routed).
	ifs, _ := net.Interfaces()
	offLAN := false // some interface has only addresses outside the LAN
	for i := range ifs {
		ifi := &ifs[i]
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 || len(ipv4Nets(ifi)) == 0 {
			continue
		}
		if !d.onLAN(ifi) {
			offLAN = true
		}
	}
	// Multicast on every multicast-capable LAN interface.
	for i := range ifs {
		ifi := &ifs[i]
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || !d.onLAN(ifi) {
			continue
		}
		if err := d.sendPC.SetMulticastInterface(ifi); err != nil {
			continue
		}
		_, _ = d.sendPC.WriteTo(pkt, nil, d.group)
	}
	// Directed broadcast for every LAN subnet.
	for _, b := range broadcastAddrs(d.opts.Allowed) {
		to(&net.UDPAddr{IP: b, Port: d.opts.Port})
	}
	// 255.255.255.255 leaves through an interface the OS picks: send it only
	// when every interface is on the LAN.
	if !offLAN {
		to(&net.UDPAddr{IP: net.IPv4bcast, Port: d.opts.Port})
	}
	if d.opts.LoopbackOK {
		to(&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: d.opts.Port})
	}
	// Static peers (for routed networks where broadcast does not reach).
	for _, sp := range d.opts.StaticPeers {
		if addr := d.resolveStatic(sp); addr != nil {
			to(addr)
		}
	}
}

// resolveStatic returns the address of a static peer, or nil if it cannot
// be found or is outside the LAN policy. IP addresses are used as they are;
// host names are looked up at most every staticTTL.
func (d *Discovery) resolveStatic(hostport string) *net.UDPAddr {
	host, port := strings.TrimSpace(hostport), strconv.Itoa(d.opts.Port)
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum <= 0 || portNum > 65535 {
		return nil
	}
	var addr *net.UDPAddr
	if ip := net.ParseIP(host).To4(); ip != nil {
		addr = &net.UDPAddr{IP: ip, Port: portNum} // no lookup needed
	} else {
		d.mu.Lock()
		c, ok := d.static[hostport]
		d.mu.Unlock()
		fresh := ok && ((c.addr != nil && time.Since(c.at) < staticTTL) || (c.addr == nil && time.Since(c.at) < staticFailedTTL))
		if fresh {
			addr = c.addr
		} else {
			addr, err = net.ResolveUDPAddr("udp4", net.JoinHostPort(host, port))
			if err != nil {
				addr = nil
			}
			d.mu.Lock()
			d.static[hostport] = staticAddr{addr: addr, at: time.Now()}
			d.mu.Unlock()
		}
	}
	if addr == nil {
		return nil
	}
	if !d.opts.Allowed(addr.IP) {
		d.mu.Lock()
		first := !d.denied[addr.IP.String()]
		d.denied[addr.IP.String()] = true
		d.mu.Unlock()
		if first {
			d.opts.Logf("discovery: not announcing to static peer %s (%s): not a private LAN address (allow it with --allow-net or \"allowedNets\" in config.json)", hostport, addr.IP)
		}
		return nil
	}
	return addr
}

// onLAN reports whether ifi has an IPv4 address that the LAN policy accepts.
func (d *Discovery) onLAN(ifi *net.Interface) bool {
	for _, n := range ipv4Nets(ifi) {
		if d.opts.Allowed(n.IP) {
			return true
		}
	}
	return false
}

// ipv4Nets returns the IPv4 networks configured on ifi.
func ipv4Nets(ifi *net.Interface) []*net.IPNet {
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil
	}
	var out []*net.IPNet
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if ip4 := ipn.IP.To4(); ip4 != nil && len(ipn.Mask) == net.IPv4len {
			out = append(out, &net.IPNet{IP: ip4, Mask: ipn.Mask})
		}
	}
	return out
}

func (d *Discovery) readLoop() {
	buf := make([]byte, 4096)
	for {
		n, src, err := d.recv.ReadFromUDP(buf)
		if err != nil {
			return
		}
		d.handle(buf[:n], src)
	}
}

func (d *Discovery) handle(pkt []byte, src *net.UDPAddr) {
	var a Announcement
	if err := json.Unmarshal(pkt, &a); err != nil || a.App != "vchat" {
		return
	}
	if a.V != ProtocolVersion || a.ID == d.opts.Identity.ID {
		return
	}
	if !d.opts.Allowed(src.IP) {
		d.mu.Lock()
		first := !d.denied[src.IP.String()]
		d.denied[src.IP.String()] = true
		d.mu.Unlock()
		if first {
			d.opts.Logf("discovery: ignoring announcement from %s: not a private LAN address (allow it with --allow-net or \"allowedNets\" in config.json)", src.IP)
		}
		return
	}
	if err := a.Verify(); err != nil {
		d.opts.Logf("discovery: rejected announcement from %s: %v", src.IP, err)
		return
	}
	addr := src.IP.String()

	d.mu.Lock()
	prev, seen := d.known[a.ID]
	// Replay protection: only accept a newer timestamp, unless the address is
	// unchanged (then a replay cannot redirect traffic anyway).
	if seen && a.TS <= prev.ts && addr != prev.addr {
		d.mu.Unlock()
		return
	}
	// Reply directly to peers that are new or were silent for a while, so they
	// learn about us at once instead of waiting for the next interval.
	reply := a.T == TypeHello && (!seen || prev.addr != addr || time.Since(prev.at) > 3*d.opts.Interval)
	at := time.Now()
	if a.T == TypeBye {
		at = time.Time{}
	}
	d.known[a.ID] = knownPeer{ts: a.TS, addr: addr, at: at}
	d.mu.Unlock()

	switch a.T {
	case TypeHello:
		if d.opts.OnHello != nil {
			d.opts.OnHello(Seen{Announcement: a, Addr: addr})
		}
		if reply && !d.opts.ListenOnly {
			_, _ = d.send.WriteToUDP(d.build(TypeHello), &net.UDPAddr{IP: src.IP, Port: d.opts.Port})
		}
	case TypeBye:
		if d.opts.OnBye != nil {
			d.opts.OnBye(a.ID)
		}
	}
}

// broadcastAddrs returns the directed broadcast address of each IPv4 subnet
// on the up, non-loopback interfaces whose address allowed accepts.
func broadcastAddrs(allowed func(net.IP) bool) []net.IP {
	var out []net.IP
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for i := range ifs {
		ifi := &ifs[i]
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagBroadcast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		for _, n := range ipv4Nets(ifi) {
			if !allowed(n.IP) {
				continue
			}
			out = append(out, directedBroadcast(n))
		}
	}
	return out
}

func directedBroadcast(n *net.IPNet) net.IP {
	b := make(net.IP, net.IPv4len)
	for i := range b {
		b[i] = n.IP[i] | ^n.Mask[i]
	}
	return b
}

// LocalIPv4s returns the non-loopback IPv4 addresses of this machine.
func LocalIPv4s() []string {
	var out []string
	ifs, _ := net.Interfaces()
	for _, ifi := range ifs {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				out = append(out, ipn.IP.String())
			}
		}
	}
	return out
}

// LANPolicy returns an IP filter that allows private, loopback and link-local
// addresses, plus any extra CIDR ranges.
func LANPolicy(extra []string) func(net.IP) bool {
	var nets []*net.IPNet
	for _, c := range extra {
		if _, n, err := net.ParseCIDR(strings.TrimSpace(c)); err == nil {
			nets = append(nets, n)
		}
	}
	return func(ip net.IP) bool {
		if ip == nil {
			return false
		}
		if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			return true
		}
		for _, n := range nets {
			if n.Contains(ip) {
				return true
			}
		}
		return false
	}
}
