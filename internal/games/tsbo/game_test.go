package tsbo

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

type testStore struct {
	mu       sync.Mutex
	accounts map[string]storage.Account
	personas map[string]testPersona
}

type testPersona struct {
	owner int64
	storage.Persona
}

func newTestStore() *testStore {
	return &testStore{accounts: map[string]storage.Account{}, personas: map[string]testPersona{}}
}

func (s *testStore) CreateAccount(_ context.Context, a storage.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.ToLower(a.Name)
	if _, exists := s.accounts[key]; exists {
		return storage.ErrConflict
	}
	a.ID = int64(len(s.accounts)) + 1
	s.accounts[key] = a
	return nil
}

func (s *testStore) Account(_ context.Context, name string) (storage.Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(name)]
	return a, ok, nil
}

func (s *testStore) CreatePersona(_ context.Context, account int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.personas[strings.ToLower(name)]; exists {
		return storage.ErrConflict
	}
	s.personas[strings.ToLower(name)] = testPersona{owner: account,
		Persona: storage.Persona{ID: int64(len(s.personas)) + 1, Name: name}}
	return nil
}

func (s *testStore) Personas(_ context.Context, account int64) ([]storage.Persona, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []storage.Persona
	for _, persona := range s.personas {
		if persona.owner == account {
			out = append(out, persona.Persona)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Synthetic SSC2 encoding of "pass" from the upstream codec test.
const testPassword = "~Kbx&4f|xq>a[zLz0Z%7F%25Rs9[He@ydyVb"

type testClient struct {
	t *testing.T
	c net.Conn
}

func dialFrom(t *testing.T, addr, source string) testClient {
	d := net.Dialer{Timeout: 3 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}}
	c, err := d.Dial("tcp4", addr)
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	return testClient{t, c}
}

func (c testClient) send(tag string, f map[string]string) {
	c.t.Helper()
	c.sendFrame(aries.Reply(tag, f))
}

func (c testClient) sendFrame(f aries.Frame) {
	c.t.Helper()
	c.c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	require.NoError(c.t, f.Write(c.c))
}

// expect skips other frames until tag arrives with every listed field.
func (c testClient) expect(tag string, fields map[string]string) map[string]string {
	c.t.Helper()
	c.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		f, err := aries.Read(c.c)
		require.NoError(c.t, err, "waiting for %s %v", tag, fields)
		name := f.Tag
		if f.Code != [4]byte{} {
			name += strings.TrimRight(string(f.Code[:]), "\x00")
		}
		if name != tag {
			continue
		}
		got := f.Fields()
		matches := true
		for k, v := range fields {
			if got[k] != v {
				matches = false
			}
		}
		if matches {
			return got
		}
	}
}

// roomRows collects +usr rows by persona until the room's +pop.
func (c testClient) roomRows() map[string]map[string]string {
	c.t.Helper()
	rows := make(map[string]map[string]string)
	c.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		f, err := aries.Read(c.c)
		require.NoError(c.t, err, "waiting for +pop")
		switch f.Tag {
		case "+usr":
			rows[f.Fields()["N"]] = f.Fields()
		case "+pop":
			return rows
		}
	}
}

func startLobby(t *testing.T, relayMode string) (string, *demangler.Service) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	open := func() *net.UDPConn {
		s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
		require.NoError(t, err)
		t.Cleanup(func() { s.Close() })
		return s
	}
	public := netip.MustParseAddr("127.0.0.1")
	d := demangler.New(demangler.Options{PublicIP: public})
	gameSocket, voiceSocket := open(), open()
	rt := Definition().New(title.Env{
		Info: game.Info{Key: gameKey, TCPPort: lobbyPort}, PublicIP: public, Store: newTestStore(),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Demangler: d, Relay: relayMode,
		UDP: map[uint16]*net.UDPConn{relayPort: gameSocket, voicePort: voiceSocket},
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- aries.Serve(ctx, ln, rt) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
	return ln.Addr().String(), d
}

func signIn(t *testing.T, c testClient, account, persona string) {
	t.Helper()
	c.send("acct", map[string]string{"NAME": account, "PASS": testPassword})
	c.expect("acct", map[string]string{"NAME": account})
	c.send("auth", map[string]string{"NAME": account, "PASS": testPassword})
	c.expect("auth", map[string]string{"NAME": account, "PERSONAS": ""})
	c.expect("+rom", map[string]string{"N": "Riverblossom Hills", "L": "24"})
	c.send("cper", map[string]string{"PERS": persona})
	c.expect("cper", map[string]string{"PERS": persona})
	c.send("pers", map[string]string{"PERS": persona})
	c.expect("pers", map[string]string{"PERS": persona})
}

func lookup(d *demangler.Service, source, session string) string {
	r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.168.1.20&myPort=3658&version=1.0", nil)
	r.RemoteAddr = source + ":4242"
	r.AddCookie(&http.Cookie{Name: "sessionID", Value: session})
	w := httptest.NewRecorder()
	d.ServeHTTP(w, r)
	return w.Body.String()
}

func probe(t *testing.T, d *demangler.Service, source, session string) {
	t.Helper()
	probeFrom(t, d, source, 3658, session)
}

// probeFrom probes from a NAT-mapped port, as a console behind a router would.
func probeFrom(t *testing.T, d *demangler.Service, source string, port uint16, session string) {
	t.Helper()
	_, tag, ok := strings.Cut(lookup(d, source, session), "tag-0=")
	require.True(t, ok, "%s was not admitted under %q", source, session)
	tag, _, _ = strings.Cut(tag, "\n")
	d.Probe(netip.AddrPortFrom(netip.MustParseAddr(source), port), []byte("sourceIP=192.168.1.20\r\nsourcePort=3658\r\ntag="+tag+"\r\n"))
}

func TestLobbyFlowHandsOffSession(t *testing.T) {
	addr, d := startLobby(t, "auto")
	host, guest := dialFrom(t, addr, "127.0.0.2"), dialFrom(t, addr, "127.0.0.3")
	host.send("@dir", map[string]string{"PROD": "TSBO", "SLUS": "SLUS-20842"})
	host.expect("@dir", map[string]string{"ADDR": "127.0.0.1", "PORT": "11100"})
	host.send("skey", nil)
	host.expect("skey", map[string]string{"SKEY": "$" + aries.SSC2Key})
	host.send("auth", map[string]string{"NAME": "sim-host", "PASS": testPassword})
	host.expect("authimst", nil)
	signIn(t, host, "sim-host", "Bella Goth")
	signIn(t, guest, "sim-guest", "Mortimer")

	host.send("move", map[string]string{"NAME": "Pleasantview"})
	host.expect("move", map[string]string{"NAME": "Pleasantview", "COUNT": "1", "FLAGS": "C"})
	host.expect("+who", map[string]string{"N": "Bella Goth", "R": "Pleasantview", "RI": "3", "RT": "1"})
	// The local Sim's own row carries U, which the client will not offer as an invite target.
	host.expect("+usr", map[string]string{"N": "Bella Goth", "F": "HU", "T": "1"})
	guest.send("move", map[string]string{"NAME": "Pleasantview"})
	guest.expect("move", map[string]string{"NAME": "Pleasantview", "COUNT": "2"})
	guest.expect("+who", map[string]string{"N": "Mortimer", "RT": "2"})
	rows := guest.roomRows()
	require.Equal(t, "HU", rows["Mortimer"]["F"], "own row")
	require.Equal(t, "H", rows["Bella Goth"]["F"], "other row")
	require.Equal(t, "2", rows["Bella Goth"]["T"])
	host.expect("+usr", map[string]string{"N": "Mortimer", "A": "127.0.0.3", "F": "H", "T": "2"})
	host.expect("+pop", map[string]string{"Z": "3/2"})

	guest.send("mesg", map[string]string{"TEXT": "hi"})
	host.expect("+msg", map[string]string{"N": "Mortimer", "T": "hi"})
	host.send("mesg", map[string]string{"PRIV": "Mortimer", "TEXT": "come over", "ATTR": "N3"})
	guest.expect("+msg", map[string]string{"N": "Bella Goth", "F": "EP3", "T": "come over"})

	host.send("chal", map[string]string{"HOST": "1", "KIND": "0", "PERS": "Mortimer"})
	guest.send("chal", map[string]string{"PERS": "Bella Goth"})
	// Loopback peers are not Internet addresses, so auto mode falls back to plain ProtoMangle.
	got := host.expect("+ses", map[string]string{"SELF": "Bella Goth", "HOST": "Bella Goth", "OPPO": "Mortimer"})
	require.Equal(t, "127.0.0.3", got["ADDR"])
	require.Equal(t, "127.0.0.3", got["FROM"])
	require.Equal(t, "Pleasantview", got["ROOM"])
	other := guest.expect("+ses", map[string]string{"SELF": "Mortimer", "HOST": "Bella Goth", "OPPO": "Bella Goth"})
	require.Equal(t, "127.0.0.2", other["FROM"])
	require.Equal(t, got["SEED"], other["SEED"])

	probe(t, d, "127.0.0.2", "Bella Goth")
	probe(t, d, "127.0.0.3", "Bella Goth")
	require.Equal(t, "status=success\npeerIP=127.0.0.3\npeerPort=3658\n", lookup(d, "127.0.0.2", "Bella Goth"))

	guest.send("move", map[string]string{"NAME": "Strangetown"})
	host.expect("+usr", map[string]string{"T": "1"})
	host.expect("+msg", map[string]string{"N": "Mortimer", "F": "C"})
	// Backing out is an empty move; +who RI=0 lets +pop update the room just left.
	host.sendFrame(aries.Frame{Tag: "move"})
	host.expect("move", map[string]string{"NAME": ""})
	host.expect("+who", map[string]string{"N": "Bella Goth", "RI": "0", "RT": "0"})
	host.expect("+pop", map[string]string{"Z": "3/0"})
}

func TestForcedRelayRoutesTheFallback(t *testing.T) {
	addr, d := startLobby(t, "always")
	host, guest := dialFrom(t, addr, "127.0.0.2"), dialFrom(t, addr, "127.0.0.3")
	signIn(t, host, "relay-host", "Nina")
	signIn(t, guest, "relay-guest", "Dina")
	for _, c := range []testClient{host, guest} {
		c.send("move", map[string]string{"NAME": "Strangetown"})
		c.expect("move", map[string]string{"NAME": "Strangetown"})
	}
	guest.send("chal", map[string]string{"PERS": "Nina"})
	host.send("chal", map[string]string{"HOST": "1", "KIND": "0", "PERS": "Dina"})
	// The direct attempt goes to TEST-NET-1, never to this server's UDP 3658,
	// where NASCAR's race relay could pin it into a pair from the same address.
	host.expect("+ses", map[string]string{"SELF": "Nina", "ADDR": "192.0.2.1"})
	guest.expect("+ses", map[string]string{"SELF": "Dina", "FROM": "192.0.2.1"})
	probe(t, d, "127.0.0.2", "nina")
	probe(t, d, "127.0.0.3", "nina")
	require.Equal(t, "status=success\npeerIP=127.0.0.1\npeerPort=10901\n", lookup(d, "127.0.0.3", "nina"),
		"the demangler did not send the guest to the relay")
}

func TestRehandoffAfterReconnectDropsStaleEndpoints(t *testing.T) {
	addr, d := startLobby(t, "off")
	sessionWith := func(hostPort, guestPort uint16, suffix string) {
		host, guest := dialFrom(t, addr, "127.0.0.2"), dialFrom(t, addr, "127.0.0.3")
		for i, c := range []testClient{host, guest} {
			name := []string{"Lilith", "Circe"}[i]
			if suffix == "" {
				signIn(t, c, strings.ToLower(name)+"-acct", name)
			} else {
				c.send("auth", map[string]string{"NAME": strings.ToLower(name) + "-acct", "PASS": testPassword})
				c.expect("auth", nil)
				c.send("pers", map[string]string{"PERS": name})
				c.expect("pers", map[string]string{"PERS": name})
			}
			c.send("move", map[string]string{"NAME": "Veronaville"})
			c.expect("move", map[string]string{"NAME": "Veronaville"})
		}
		// A bad KIND is ignored; the retail KIND=0 pairs.
		host.send("chal", map[string]string{"HOST": "1", "KIND": strings.Repeat("9", 4096), "PERS": "Circe"})
		guest.send("chal", map[string]string{"PERS": "Lilith"})
		host.send("chal", map[string]string{"HOST": "1", "KIND": "0", "PERS": "Circe"})
		require.Equal(t, "0", host.expect("+ses", map[string]string{"SELF": "Lilith"})["KIND"])
		probeFrom(t, d, "127.0.0.2", hostPort, "Lilith")
		probeFrom(t, d, "127.0.0.3", guestPort, "Lilith")
		require.Equal(t, fmt.Sprintf("status=success\npeerIP=127.0.0.3\npeerPort=%d\n", guestPort),
			lookup(d, "127.0.0.2", "Lilith"), "lookup %s", suffix)
		host.c.Close()
		guest.c.Close()
	}
	sessionWith(41000, 42000, "")
	// Both lobby sockets closed; a new handoff must not keep the old NAT ports.
	sessionWith(41001, 42001, "again")
}

func TestRelayForwardsGameAndVoiceByAddress(t *testing.T) {
	open := func(ip string) *net.UDPConn {
		s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(ip+":0")))
		require.NoError(t, err)
		t.Cleanup(func() { s.Close() })
		return s
	}
	addr := func(s *net.UDPConn) netip.AddrPort { return s.LocalAddr().(*net.UDPAddr).AddrPort() }
	gameSocket, voiceSocket := open("127.0.0.1"), open("127.0.0.1")
	r := newRelay("always", addr(gameSocket), gameSocket, voiceSocket)
	host, guest := open("127.0.0.2"), open("127.0.0.3")
	release, refused := r.admit(addr(host).Addr(), addr(guest).Addr(), false)
	require.NotNil(t, release)
	require.False(t, refused)
	// A fresh reservation holds its addresses through the direct attempt.
	_, refused = r.admit(addr(host).Addr(), netip.MustParseAddr("127.0.0.4"), false)
	require.True(t, refused, "a new reservation lost its address")
	// After an idle minute it yields, even to a pair with the same addresses.
	r.pairs[addr(host).Addr()].active = time.Now().Add(-2 * time.Minute)
	other, _ := r.admit(addr(host).Addr(), netip.MustParseAddr("127.0.0.4"), false)
	require.NotNil(t, other, "an idle reservation kept its address")
	other()
	release, _ = r.admit(addr(host).Addr(), addr(guest).Addr(), false)
	require.NotNil(t, release)
	receive := func(to, from *net.UDPConn, want string) {
		t.Helper()
		to.SetReadDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 32)
		n, sender, err := to.ReadFromUDPAddrPort(buf)
		require.NoError(t, err, "expected %q", want)
		require.Equal(t, addr(from), sender)
		require.Equal(t, want, string(buf[:n]))
	}
	r.forward(false, addr(host), []byte("host hello"))
	r.forward(false, addr(guest), []byte("guest hello"))
	receive(host, gameSocket, "guest hello")
	r.forward(false, netip.AddrPortFrom(addr(host).Addr(), addr(host).Port()+1), []byte("wrong port"))
	r.forward(false, addr(host), []byte("sim data"))
	receive(guest, gameSocket, "sim data")
	r.forward(true, addr(guest), []byte("voice open"))
	r.forward(true, addr(host), []byte("voice"))
	receive(guest, voiceSocket, "voice")
	_, refused = r.admit(addr(host).Addr(), netip.MustParseAddr("127.0.0.4"), false)
	require.True(t, refused, "an active pair gave up its address")
	release()
	require.Empty(t, r.pairs, "pair remained after release")
	_, refused = newRelay("off", addr(gameSocket), gameSocket, voiceSocket).admit(addr(host).Addr(), addr(guest).Addr(), false)
	require.False(t, refused)
	auto, _ := newRelay("auto", addr(gameSocket), gameSocket, voiceSocket).admit(addr(host).Addr(), addr(guest).Addr(), false)
	require.Nil(t, auto, "auto relayed loopback peers")
}

func TestRelayTellsSameRouterPeersApartByPort(t *testing.T) {
	open := func(ip string) *net.UDPConn {
		s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(ip+":0")))
		require.NoError(t, err)
		t.Cleanup(func() { s.Close() })
		return s
	}
	addr := func(s *net.UDPConn) netip.AddrPort { return s.LocalAddr().(*net.UDPAddr).AddrPort() }
	gameSocket, voiceSocket := open("127.0.0.1"), open("127.0.0.1")
	r := newRelay("always", addr(gameSocket), gameSocket, voiceSocket)
	a, b, stranger := open("127.0.0.2"), open("127.0.0.2"), open("127.0.0.2")
	router := addr(a).Addr()
	release, _ := r.admit(router, router, false)
	require.Nil(t, release, "relayed a same-router pair the lobby can hand LAN addresses")
	release, _ = r.admit(router, router, true)
	require.NotNil(t, release)
	receive := func(to *net.UDPConn, want string) {
		t.Helper()
		to.SetReadDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 32)
		n, _, err := to.ReadFromUDPAddrPort(buf)
		require.NoError(t, err, "expected %q", want)
		require.Equal(t, want, string(buf[:n]))
	}
	r.forward(false, addr(a), []byte("a hello"))
	r.forward(false, addr(b), []byte("b hello"))
	receive(a, "b hello")
	r.forward(false, addr(a), []byte("a data"))
	receive(b, "a data")
	// A third endpoint from the same router cannot join or redirect the pair.
	r.forward(false, addr(stranger), []byte("intruder"))
	r.forward(false, addr(b), []byte("b data"))
	receive(a, "b data")
	release()
}

func TestSameRouterPairsMeetOverLANOrRelay(t *testing.T) {
	handoff := func(t *testing.T, reported [2]string) (map[string]string, *demangler.Service) {
		addr, d := startLobby(t, "always")
		host, guest := dialFrom(t, addr, "127.0.0.2"), dialFrom(t, addr, "127.0.0.2")
		for i, c := range []testClient{host, guest} {
			name := []string{"Brandi", "Dustin"}[i]
			c.send("addr", map[string]string{"ADDR": reported[i], "PORT": "3658"})
			signIn(t, c, strings.ToLower(name)+"-acct", name)
			c.send("move", map[string]string{"NAME": "Belladonna Cove"})
			c.expect("move", map[string]string{"NAME": "Belladonna Cove"})
		}
		guest.send("chal", map[string]string{"PERS": "Brandi"})
		host.send("chal", map[string]string{"HOST": "1", "KIND": "0", "PERS": "Dustin"})
		return host.expect("+ses", map[string]string{"SELF": "Brandi"}), d
	}
	t.Run("consoles on the LAN", func(t *testing.T) {
		got, d := handoff(t, [2]string{"192.168.1.20", "192.168.1.21"})
		require.Equal(t, "192.168.1.21", got["ADDR"], "host was not given the guest's LAN address")
		probe(t, d, "127.0.0.2", "Brandi")
		require.NotContains(t, lookup(d, "127.0.0.2", "Brandi"), "peerPort=10901", "LAN pair sent to the relay")
	})
	t.Run("PCSX2 Sockets mode", func(t *testing.T) {
		got, d := handoff(t, [2]string{"192.0.2.100", "192.0.2.100"})
		require.Equal(t, "192.0.2.1", got["ADDR"], "direct attempt was not sent nowhere")
		probe(t, d, "127.0.0.2", "Brandi")
		require.Equal(t, "status=success\npeerIP=127.0.0.1\npeerPort=10901\n", lookup(d, "127.0.0.2", "Brandi"))
	})
}

func TestRelayAdmissionKeepsIdlePairsWhenRefused(t *testing.T) {
	addr := netip.MustParseAddr
	r := newRelay("auto", netip.MustParseAddrPort("192.0.2.10:10901"), nil, nil)
	// auto relays distinct public addresses.
	ab, refused := r.admit(addr("198.51.100.1"), addr("198.51.100.2"), false)
	require.NotNil(t, ab, "auto did not relay public addresses")
	require.False(t, refused)
	cd, _ := r.admit(addr("203.0.113.3"), addr("203.0.113.4"), false)
	require.NotNil(t, cd)
	r.pairs[addr("198.51.100.1")].active = time.Now().Add(-2 * time.Minute)
	// A2-C2 meets an idle A pair and a busy C pair: refused, and A1-B survives.
	_, refused = r.admit(addr("198.51.100.1"), addr("203.0.113.3"), false)
	require.True(t, refused, "busy C pair was replaced")
	require.NotNil(t, r.pairs[addr("198.51.100.1")], "refusal dropped the idle A pair")
	require.NotNil(t, r.pairs[addr("198.51.100.2")], "refusal dropped the idle A pair")
	// With no busy address, the idle pair yields.
	ae, _ := r.admit(addr("198.51.100.1"), addr("192.0.2.200"), false)
	require.NotNil(t, ae, "idle pair did not yield")
	require.Nil(t, r.pairs[addr("198.51.100.2")], "replaced pair kept its other address")
	cd()
}
