package discovery

import (
	"encoding/json"
	"net"
	"testing"

	"github.com/Jeffiston/V-Chat/internal/identity"
)

func signed(id *identity.Identity) Announcement {
	a := Announcement{App: "vchat", V: ProtocolVersion, T: TypeHello, ID: id.ID, Name: "Alice", Key: id.PubString(), Port: 47801, Host: "PC1", OS: "windows", TS: 1}
	a.Sign(id)
	return a
}

func TestAnnouncementVerify(t *testing.T) {
	id := identity.New()
	a := signed(id)
	if err := a.Verify(); err != nil {
		t.Fatalf("valid announcement rejected: %v", err)
	}

	tampered := a
	tampered.Port = 9999 // redirect traffic
	if tampered.Verify() == nil {
		t.Error("tampered port accepted")
	}

	tampered = a
	tampered.Name = "Mallory"
	if tampered.Verify() == nil {
		t.Error("tampered name accepted")
	}

	// Someone else's key cannot claim Alice's ID.
	other := identity.New()
	forged := a
	forged.Key = other.PubString()
	forged.Sign(other)
	if forged.Verify() == nil {
		t.Error("forged identity accepted")
	}
}

func TestReplayFromOtherAddressIgnored(t *testing.T) {
	alice := identity.New()
	var got []Seen
	d := &Discovery{
		opts: Options{Identity: identity.New(), Allowed: LANPolicy(nil), OnHello: func(s Seen) { got = append(got, s) },
			Self: func() Announcement { return Announcement{Name: "Me", Port: 1} },
			Logf: func(string, ...any) {}, Interval: 5e9},
		known: map[string]knownPeer{}, denied: map[string]bool{},
	}
	d.send, _ = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer d.send.Close()

	a := signed(alice)
	pkt := mustJSON(a)
	d.handle(pkt, &net.UDPAddr{IP: net.ParseIP("192.168.1.10"), Port: 1})
	d.handle(pkt, &net.UDPAddr{IP: net.ParseIP("192.168.1.66"), Port: 1}) // replay from attacker
	if len(got) != 1 || got[0].Addr != "192.168.1.10" {
		t.Fatalf("got %+v", got)
	}
	// Public source addresses are ignored by default.
	a.TS = 2
	a.Sign(alice)
	d.handle(mustJSON(a), &net.UDPAddr{IP: net.ParseIP("8.8.8.8"), Port: 1})
	if len(got) != 1 {
		t.Fatalf("public address accepted: %+v", got)
	}
}

func TestLANPolicy(t *testing.T) {
	allow := LANPolicy([]string{"100.64.0.0/10"})
	for ip, want := range map[string]bool{
		"192.168.0.5": true, "10.1.2.3": true, "172.20.0.1": true, "127.0.0.1": true,
		"169.254.10.1": true, "100.70.1.1": true, "8.8.8.8": false, "1.1.1.1": false,
	} {
		if got := allow(net.ParseIP(ip)); got != want {
			t.Errorf("%s: got %v want %v", ip, got, want)
		}
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestStaticPeersStayOnTheLAN(t *testing.T) {
	var logged []string
	d := &Discovery{
		opts:   Options{Port: 47802, Allowed: LANPolicy(nil), Logf: func(f string, a ...any) { logged = append(logged, f) }},
		denied: map[string]bool{}, static: map[string]staticAddr{},
	}
	if a := d.resolveStatic("192.168.1.20"); a == nil || a.String() != "192.168.1.20:47802" {
		t.Fatalf("private address: got %v", a)
	}
	if a := d.resolveStatic("10.0.0.5:5000"); a == nil || a.String() != "10.0.0.5:5000" {
		t.Fatalf("private address with port: got %v", a)
	}
	if a := d.resolveStatic("8.8.8.8"); a != nil {
		t.Fatalf("public address used as a static peer: %v", a)
	}
	if len(logged) != 1 {
		t.Fatalf("refusing a public static peer should be logged once, got %d", len(logged))
	}
	if a := d.resolveStatic("10.0.0.5:99999"); a != nil {
		t.Fatalf("bad port accepted: %v", a)
	}
	if len(d.static) != 0 {
		t.Fatal("IP addresses should not be looked up or cached")
	}

	// Names are looked up once and then reused.
	if a := d.resolveStatic("localhost"); a == nil || !a.IP.IsLoopback() {
		t.Fatalf("localhost: got %v", a)
	}
	first := d.static["localhost"].at
	if a := d.resolveStatic("localhost"); a == nil || d.static["localhost"].at != first {
		t.Fatal("the name was looked up again instead of reusing the cached address")
	}

	// With --allow-net, a non-private range is accepted.
	d.opts.Allowed = LANPolicy([]string{"100.64.0.0/10"})
	if a := d.resolveStatic("100.64.1.2"); a == nil {
		t.Fatal("allowed extra range refused")
	}
}

func TestDirectedBroadcast(t *testing.T) {
	_, n, _ := net.ParseCIDR("192.168.10.0/24")
	n.IP = net.IPv4(192, 168, 10, 7).To4()
	if got := directedBroadcast(n).String(); got != "192.168.10.255" {
		t.Fatalf("got %s", got)
	}
	if got := broadcastAddrs(func(net.IP) bool { return false }); len(got) != 0 {
		t.Fatalf("broadcasts sent with every address outside the LAN: %v", got)
	}
}
