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
