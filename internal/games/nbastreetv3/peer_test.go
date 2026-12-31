package nbastreetv3

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

func udpSocket(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	return c
}

func startRelay(t *testing.T) (*peerRelay, *net.UDPConn, string) {
	t.Helper()
	socket := udpSocket(t)
	r := newPeerRelay(netip.MustParseAddr("127.0.0.1"), socket, "auto", slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- service.ServeUDP(ctx, socket, r.receive) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	web := httptest.NewServer(r)
	t.Cleanup(web.Close)
	return r, socket, web.URL
}

// askPeer sends the same request from either player: both emulators report 192.0.2.100:3658.
func askPeer(t *testing.T, base, session, port string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+"/getPeerAddress?myIP=192.0.2.100&myPort="+port+"&version=1.0", nil)
	req.Header.Set("Cookie", "sessionID="+session)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

func readPacket(t *testing.T, c *net.UDPConn) string {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2048)
	n, _, err := c.ReadFromUDPAddrPort(buf)
	require.NoError(t, err)
	return string(buf[:n])
}

func TestPeersBehindOneAddress(t *testing.T) {
	r, socket, base := startRelay(t)
	server := socket.LocalAddr().(*net.UDPAddr).AddrPort()
	local := netip.MustParseAddr("127.0.0.1")
	require.Contains(t, askPeer(t, base, "#Hoster&Visitor", "3658"), "status=failure", "an unknown pair")
	require.True(t, r.admit(peer{"Hoster", local}, peer{"Visitor", local}))

	for _, link := range []struct{ session, port string }{{"#Hoster&Visitor", "3658"}, {"%Hoster&Visitor", "6000"}} {
		host, guest := udpSocket(t), udpSocket(t)
		for _, player := range []*net.UDPConn{host, guest} {
			reply := askPeer(t, base, link.session, link.port)
			_, rest, ok := strings.Cut(reply, "tag-0=")
			require.True(t, ok, reply)
			require.Contains(t, reply, "status=probe")
			require.Contains(t, reply, "sourcePort-0="+link.port)
			tag, _, _ := strings.Cut(rest, "\n")
			// The game repeats each probe.
			for range 4 {
				player.WriteToUDPAddrPort([]byte("sourceIP=192.0.2.100\nsourcePort="+link.port+"\ntag="+tag+"\n"), server)
			}
		}
		deadline := time.Now().Add(3 * time.Second)
		for !strings.Contains(askPeer(t, base, link.session, link.port), "status=success\npeerIP=127.0.0.1\npeerPort=21002") {
			require.False(t, time.Now().After(deadline), "the players were never introduced")
			time.Sleep(10 * time.Millisecond)
		}
		host.WriteToUDPAddrPort([]byte("from host"), server)
		require.Equal(t, "from host", readPacket(t, guest), "guest")
		guest.WriteToUDPAddrPort([]byte("from guest"), server)
		require.Equal(t, "from guest", readPacket(t, host), "host")
	}
}

func TestPeerRelayIgnoresStrangers(t *testing.T) {
	r, _, base := startRelay(t)
	far := netip.MustParseAddr("203.0.113.9")
	require.True(t, r.admit(peer{"Hoster", far}, peer{"Visitor", far}))
	require.Contains(t, askPeer(t, base, "#Hoster&Visitor", "3658"), "status=failure", "a stranger")
	r.mu.Lock()
	tag := r.links["#hoster&visitor"].tag
	r.mu.Unlock()
	r.receive(netip.MustParseAddrPort("198.51.100.4:5000"), []byte("tag="+tag))
	r.receive(netip.MustParseAddrPort("198.51.100.4:5000"), []byte("game data"))
	require.Empty(t, r.ends, "a stranger was registered")
	// A rematch starts from fresh links.
	r.receive(netip.AddrPortFrom(far, 5000), []byte("tag="+tag))
	require.True(t, r.admit(peer{"hoster", far}, peer{"visitor", far}))
	require.Empty(t, r.ends, "the old link survived a rematch")
	require.Len(t, r.links, 2)
	require.NotEqual(t, tag, r.links["#hoster&visitor"].tag)
}

// The probe tag is shared, so anyone at a player's address could otherwise take the match over.
func TestActiveRelayEndpointIsKept(t *testing.T) {
	r, _, _ := startRelay(t)
	home, far := netip.MustParseAddr("203.0.113.9"), netip.MustParseAddr("198.51.100.4")
	require.True(t, r.admit(peer{"Hoster", home}, peer{"Visitor", far}))
	link := r.links["#hoster&visitor"]
	probe := []byte("tag=" + link.tag)
	player, other := netip.AddrPortFrom(home, 5000), netip.AddrPortFrom(home, 6000)
	r.receive(player, probe)
	r.receive(other, probe)
	require.Equal(t, player, link.end[0])
	require.NotContains(t, r.ends, other)

	link.seen[0] = time.Now().Add(-peerQuiet)
	r.receive(other, probe)
	require.Equal(t, other, link.end[0], "a silent endpoint can be replaced")
	require.NotContains(t, r.ends, player)
}

// A console keeps its endpoint from one match to the next, so the older match must give it up.
func TestNewerMatchTakesTheEndpoint(t *testing.T) {
	r, _, _ := startRelay(t)
	a, b, c := netip.MustParseAddr("203.0.113.9"), netip.MustParseAddr("198.51.100.4"), netip.MustParseAddr("192.0.2.7")
	endA, endB, endC := netip.AddrPortFrom(a, 5000), netip.AddrPortFrom(b, 5000), netip.AddrPortFrom(c, 5000)
	sent := make(map[netip.AddrPort]string)
	r.send = func(data []byte, to netip.AddrPort) { sent[to] = string(data) }
	probe := func(pair string) []byte { return []byte("tag=" + r.links[pair].tag) }

	require.True(t, r.admit(peer{"Hoster", a}, peer{"Visitor", b}))
	r.receive(endA, probe("#hoster&visitor"))
	r.receive(endB, probe("#hoster&visitor"))
	r.receive(endB, []byte("old game"))
	require.Equal(t, "old game", sent[endA])

	require.True(t, r.admit(peer{"Hoster", a}, peer{"Third", c}))
	r.receive(endA, probe("#hoster&third"))
	r.receive(endC, probe("#hoster&third"))
	clear(sent)
	r.receive(endA, probe("#hoster&visitor")) // A late probe of the first match.
	r.receive(endB, []byte("old game"))
	require.Empty(t, sent, "the first match still reached the player")
	r.receive(endA, []byte("new game"))
	require.Equal(t, map[netip.AddrPort]string{endC: "new game"}, sent)
}

func TestFullRelayTakesNoPartOfAGame(t *testing.T) {
	r, _, _ := startRelay(t)
	ip := netip.MustParseAddr("203.0.113.9")
	for i := range maxPeerLinks/2 - 2 {
		require.True(t, r.admit(peer{"Hoster" + strconv.Itoa(i), ip}, peer{"Visitor", ip}))
	}
	three := []peer{{"One", ip}, {"Two", ip}, {"Three", ip}}
	require.True(t, r.admit(three[:2]...))
	require.True(t, r.admit(three[1:]...))
	require.True(t, r.admit(three[:2]...), "a rematch needs no more room")
	require.False(t, r.admit(three[0], three[2]))
	require.Len(t, r.links, maxPeerLinks)
}

// Every console sends from one port, so the relay can't tell a third player's packets apart.
func TestRelayCarriesTwoPlayers(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.9")
	three := []peer{{"One", ip}, {"Two", ip}, {"Three", ip}}
	r, socket, _ := startRelay(t)
	require.False(t, r.admit(three...))
	require.Empty(t, r.links)
	direct := newPeerRelay(netip.MustParseAddr("127.0.0.1"), socket, "off", r.log)
	require.True(t, direct.admit(three...))
}

// Other titles allow & in a name, which also separates the two names of a link.
func TestLinkOfAnotherPairIsKept(t *testing.T) {
	r, _, _ := startRelay(t)
	ip, moved := netip.MustParseAddr("203.0.113.9"), netip.MustParseAddr("198.51.100.4")
	require.True(t, r.admit(peer{"A&B", ip}, peer{"C", ip}))
	running := r.links["#a&b&c"]
	require.NotNil(t, running)
	require.False(t, r.admit(peer{"A", ip}, peer{"B&C", ip}))
	require.Same(t, running, r.links["#a&b&c"])

	require.True(t, r.admit(peer{"a&b", moved}, peer{"C", ip}), "a rematch from another address")
	r.links["#a&b&c"].expires = time.Now().Add(-time.Second)
	r.links["%a&b&c"].expires = time.Now().Add(-time.Second)
	require.True(t, r.admit(peer{"A", ip}, peer{"B&C", ip}), "the first match is over")
}

func TestSettingsNameThePeerService(t *testing.T) {
	l := &lobby{env: title.Env{PublicIP: netip.MustParseAddr("192.0.2.1")}}
	require.NotContains(t, l.configSettings(), "MANG", "the peer service was announced without its port")
	l.peers = &peerRelay{}
	s := l.configSettings()
	require.Equal(t, "192.0.2.1", s["MANG"])
	require.Equal(t, "21002", s["MANGP"])
}
