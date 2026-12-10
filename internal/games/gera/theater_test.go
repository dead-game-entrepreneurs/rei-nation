package gera

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/fesl"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
)

// theaterClient is a theater TCP connection used in tests.
type theaterClient struct {
	t    *testing.T
	conn net.Conn
}

func (tc *theaterClient) send(kind string, fields ...fesl.Field) {
	tc.t.Helper()
	require.NoError(tc.t, fesl.Packet(kind, 0, fields...).Write(tc.conn))
}

func (tc *theaterClient) read() fesl.Message {
	tc.t.Helper()
	for {
		f, err := aries.Read(tc.conn)
		require.NoError(tc.t, err)
		if f.Tag == "PING" { // ignore server keepalives
			continue
		}
		return fesl.Decode(f)
	}
}

// expectReply checks a reply's kind and status code.
func expectReply(t *testing.T, m fesl.Message, kind string, code uint32) {
	t.Helper()
	require.Equal(t, kind, m.Service, "reply kind")
	require.Equal(t, code, m.Code, "%s reply code", kind)
}

func dialTheater(t *testing.T, s *server, addr, key string) *theaterClient {
	t.Helper()
	conn, err := net.Dial("tcp4", addr)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	tc := &theaterClient{t: t, conn: conn}
	tc.send("CONN", field("tid", "1"))
	require.Equal(t, "CONN", tc.read().Service, "CONN reply")
	tc.send("USER", field("tid", "2"), field("lkey", key))
	expectReply(t, tc.read(), "USER", msgOK)
	return tc
}

// echoProbe sends a theater UDP ECHO from a fresh socket and returns that
// socket's source port, which the server should record.
func echoProbe(t *testing.T, serverAddr netip.AddrPort, fields ...fesl.Field) int {
	t.Helper()
	conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(serverAddr))
	require.NoError(t, err)
	defer conn.Close()
	var buf bytes.Buffer
	require.NoError(t, fesl.Packet("ECHO", 0, fields...).Write(&buf))
	_, err = conn.Write(buf.Bytes())
	require.NoError(t, err)
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	reply := make([]byte, 1024)
	n, err := conn.Read(reply)
	require.NoError(t, err)
	f, err := aries.Read(bytes.NewReader(reply[:n]))
	require.NoError(t, err, "ECHO reply")
	require.Equal(t, "ECHO", f.Tag, "ECHO reply")
	return conn.LocalAddr().(*net.UDPAddr).Port
}

func TestTheaterBrowserEntry(t *testing.T) {
	s := newTestServer(t)
	key := s.issueKey(identity{accountID: 1, personaID: 7, personaName: "Agent47"})

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- aries.ServeWithOptions(ctx, ln, s.theater, aries.ServeOptions{IdleTimeout: time.Minute})
	}()
	defer func() {
		cancel()
		<-done
		ln.Close()
	}()

	conn, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	send := func(kind string, fields ...fesl.Field) {
		t.Helper()
		require.NoError(t, fesl.Packet(kind, 0, fields...).Write(conn))
	}
	read := func() fesl.Message {
		t.Helper()
		f, err := aries.Read(conn)
		require.NoError(t, err)
		return fesl.Decode(f)
	}

	send("CONN", fesl.Field{Key: "tid", Value: "1"})
	expectReply(t, read(), "CONN", msgOK)

	// USER without a valid key is rejected.
	send("USER", fesl.Field{Key: "tid", Value: "2"}, fesl.Field{Key: "lkey", Value: "nope"})
	expectReply(t, read(), "USER", msgAuth)

	send("USER", fesl.Field{Key: "tid", Value: "3"}, fesl.Field{Key: "lkey", Value: key})
	authed := read()
	expectReply(t, authed, "USER", msgOK)
	expectField(t, authed, "NAME", "Agent47")

	// Lobby list: an LLST header followed by one LDAT per lobby.
	send("LLST", fesl.Field{Key: "tid", Value: "4"})
	require.Equal(t, "LLST", read().Service)
	ldat := read()
	require.Equal(t, "LDAT", ldat.Service)
	favorites, _ := ldat.Get("FAVORITE-PLAYERS")
	require.NotContains(t, []string{"", "0"}, favorites,
		"LDAT FAVORITE-PLAYERS: the client hosts only in a lobby where it is non-zero")
	expectField(t, ldat, "NAME", lobbyName)
	// Remaining lobbies follow, one LDAT each.
	for i := 1; i < len(lobbies); i++ {
		require.Equal(t, "LDAT", read().Service, "LDAT %d", i+1)
	}

	// Game list is empty for now.
	send("GLST", fesl.Field{Key: "tid", Value: "5"}, fesl.Field{Key: "lid", Value: "1"})
	glst := read()
	require.Equal(t, "GLST", glst.Service)
	expectField(t, glst, "NUM-GAMES", "0")
}

func TestTheaterHostAndJoin(t *testing.T) {
	s := newTestServer(t)
	hostKey := s.issueKey(identity{accountID: 1, personaID: 10, personaName: "Host"})
	joinKey := s.issueKey(identity{accountID: 2, personaID: 20, personaName: "Joiner"})

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	tcpDone := make(chan error, 1)
	udpDone := make(chan error, 1)
	go func() {
		tcpDone <- aries.ServeWithOptions(ctx, ln, s.theater, aries.ServeOptions{IdleTimeout: time.Minute})
	}()
	go func() {
		udpDone <- service.ServeUDP(ctx, udp, func(from netip.AddrPort, data []byte) {
			s.theater.handleEcho(udp, from, data)
		})
	}()
	defer func() {
		cancel()
		ln.Close()
		udp.Close()
		<-tcpDone
		<-udpDone
	}()
	udpAddr := netip.MustParseAddrPort(udp.LocalAddr().String())

	host := dialTheater(t, s, ln.Addr().String(), hostKey)
	defer host.conn.Close()

	// Host creates a game.
	host.send("CGAM", field("tid", "3"), field("lid", "1"), field("name", "My Game"),
		field("max-players", "8"), field("port", "3000"), field("int-ip", pcsx2SocketIP), field("int-port", "3000"))
	cgam := host.read()
	expectReply(t, cgam, "CGAM", msgOK)
	gid, _ := cgam.Get("GID")
	secret, _ := cgam.Get("SECRET")
	require.NotEmpty(t, gid, "CGAM missing GID")
	require.NotEmpty(t, secret, "CGAM missing SECRET")

	// Host advertises its public UDP endpoint via ECHO (host-secret binding);
	// the observed port differs from the advertised 3000.
	observedPort := strconv.Itoa(echoProbe(t, udpAddr, field("tid", "1"), field("type", "1"), field("ugid", gid), field("secret", secret)))

	// Joiner lists games and sees the hosted one with the observed endpoint.
	joiner := dialTheater(t, s, ln.Addr().String(), joinKey)
	defer joiner.conn.Close()
	joiner.send("GLST", field("tid", "4"), field("lid", "1"))
	expectField(t, joiner.read(), "NUM-GAMES", "1")
	gdat := joiner.read()
	require.Equal(t, "GDAT", gdat.Service)
	expectField(t, gdat, "N", "My Game")
	expectField(t, gdat, "I", "127.0.0.1") // the observed address
	expectField(t, gdat, "P", observedPort)

	// Joiner requests to join; the host receives an EGRQ.
	joiner.send("EGAM", field("tid", "5"), field("gid", gid), field("lid", "1"), field("port", "3000"))
	expectReply(t, joiner.read(), "EGAM", msgOK)
	egrq := host.read()
	require.Equal(t, "EGRQ", egrq.Service, "host reply")
	pid, _ := egrq.Get("PID")
	expectField(t, egrq, "NAME", "Joiner")

	// Host approves; the joiner receives an EGEG with the host endpoint.
	host.send("EGRS", field("tid", "6"), field("pid", pid), field("allowed", "1"))
	require.Equal(t, "EGRS", host.read().Service, "host EGRS reply")
	egeg := joiner.read()
	require.Equal(t, "EGEG", egeg.Service, "joiner reply")
	expectField(t, egeg, "I", "127.0.0.1")
	expectField(t, egeg, "P", observedPort)
	expectField(t, egeg, "INT-IP", "0.0.0.0") // suppressed
}

// A host and joiner on one network can pick different lobbies, so every game
// must be listed and joinable from every lobby.
func TestTheaterGamesVisibleAcrossLobbies(t *testing.T) {
	s := newTestServer(t)
	hostKey := s.issueKey(identity{accountID: 1, personaID: 10, personaName: "Host"})
	joinKey := s.issueKey(identity{accountID: 2, personaID: 20, personaName: "Joiner"})
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- aries.ServeWithOptions(ctx, ln, s.theater, aries.ServeOptions{IdleTimeout: time.Minute})
	}()
	defer func() {
		cancel()
		ln.Close()
		<-done
	}()

	host := dialTheater(t, s, ln.Addr().String(), hostKey)
	defer host.conn.Close()
	host.send("CGAM", field("tid", "3"), field("lid", "2"), field("name", "Asia Game"), field("port", "18040"))
	cgam := host.read()
	gid, _ := cgam.Get("GID")

	joiner := dialTheater(t, s, ln.Addr().String(), joinKey)
	defer joiner.conn.Close()
	joiner.send("GLST", field("tid", "4"), field("lid", "1"))
	expectField(t, joiner.read(), "NUM-GAMES", "1") // the lobby 2 game is listed
	expectField(t, joiner.read(), "LID", "1")       // the viewer's lobby
	joiner.send("EGAM", field("tid", "5"), field("gid", gid), field("lid", "1"), field("port", "18040"))
	expectReply(t, joiner.read(), "EGAM", msgOK) // cross-lobby join accepted
	egrq := host.read()
	require.Equal(t, "EGRQ", egrq.Service, "host reply")
	pid, _ := egrq.Get("PID")
	host.send("EGRS", field("tid", "6"), field("pid", pid), field("allowed", "1"))
	require.Equal(t, "EGRS", host.read().Service, "host EGRS reply")
	require.Equal(t, "EGEG", joiner.read().Service, "joiner reply")

	// When the host removes the game at the end of a match, the joiner must
	// be told, in the lobby it joined from, or it reports an error.
	host.send("RGAM", field("tid", "7"))
	require.Equal(t, "RGAM", host.read().Service, "host RGAM reply")
	grem := joiner.read()
	require.Equal(t, "GREM", grem.Service, "joiner reply")
	expectField(t, grem, "GID", gid)
	expectField(t, grem, "LID", "1") // the joiner's lobby
}

// joinApproved runs a guest through EGAM, the host's approval and EGEG, and
// returns the guest's PID.
func joinApproved(t *testing.T, host, guest *theaterClient, gid string) string {
	t.Helper()
	guest.send("EGAM", field("tid", "20"), field("gid", gid), field("lid", "1"), field("port", "18040"))
	expectReply(t, guest.read(), "EGAM", msgOK)
	egrq := host.read()
	require.Equal(t, "EGRQ", egrq.Service, "host reply")
	pid, _ := egrq.Get("PID")
	host.send("EGRS", field("tid", "21"), field("pid", pid), field("allowed", "1"))
	require.Equal(t, "EGRS", host.read().Service, "host EGRS reply")
	require.Equal(t, "EGEG", guest.read().Service, "guest reply")
	return pid
}

// An approved guest that cancels or drops must be reported to the host with
// KICK, or the host keeps its seat reserved and the game fills up for good.
func TestTheaterKicksHostWhenApprovedGuestLeaves(t *testing.T) {
	s := newTestServer(t)
	hostKey := s.issueKey(identity{accountID: 1, personaID: 10, personaName: "Host"})
	aKey := s.issueKey(identity{accountID: 2, personaID: 20, personaName: "Canceller"})
	bKey := s.issueKey(identity{accountID: 3, personaID: 30, personaName: "Dropper"})
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- aries.ServeWithOptions(ctx, ln, s.theater, aries.ServeOptions{IdleTimeout: time.Minute})
	}()
	defer func() {
		cancel()
		ln.Close()
		<-done
	}()

	host := dialTheater(t, s, ln.Addr().String(), hostKey)
	defer host.conn.Close()
	host.send("CGAM", field("tid", "3"), field("lid", "1"), field("name", "Kick Test"), field("port", "18040"))
	gid, _ := host.read().Get("GID")

	// Cancel path.
	a := dialTheater(t, s, ln.Addr().String(), aKey)
	defer a.conn.Close()
	pidA := joinApproved(t, host, a, gid)
	a.send("ECNL", field("tid", "22"), field("gid", gid), field("lid", "1"))
	require.Equal(t, "ECNL", a.read().Service, "ECNL reply")
	k := host.read()
	require.Equal(t, "KICK", k.Service, "host reply after cancel")
	expectField(t, k, "PID", pidA)

	// Disconnect path.
	b := dialTheater(t, s, ln.Addr().String(), bKey)
	pidB := joinApproved(t, host, b, gid)
	b.conn.Close()
	k = host.read()
	require.Equal(t, "KICK", k.Service, "host reply after disconnect")
	expectField(t, k, "PID", pidB)
}

// On a shared public IP an anonymous ECHO goes only to the connection already
// seen on that port; a new port may be a seen console whose NAT moved.
func TestTheaterEchoAttributionSharedIP(t *testing.T) {
	s := newTestServer(t)
	h := s.theater
	c1, c2 := &aries.Client{}, &aries.Client{}
	anon := fesl.Message{}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.connIP[c1] = "203.0.113.5"
	h.connIP[c2] = "203.0.113.5"

	require.Nil(t, h.attributeEcho(anon, "203.0.113.5", 40001), "two unseen sessions: attribution should be refused")
	h.observed[c1] = addr{"203.0.113.5", 40001}
	require.Same(t, c1, h.attributeEcho(anon, "203.0.113.5", 40001), "known port should refresh its own session")
	require.Nil(t, h.attributeEcho(anon, "203.0.113.5", 40002), "new port on a shared IP should not be guessed")
	h.observed[c2] = addr{"203.0.113.5", 40002}
	require.Nil(t, h.attributeEcho(anon, "203.0.113.5", 40003), "unknown port with every session seen should be refused")
	require.Nil(t, h.attributeEcho(anon, "198.51.100.9", 40001), "an IP with no session should not be attributed")
}

// Remote viewers get the public address for a console on the server's LAN;
// viewers on that LAN keep its private address.
func TestTheaterReachableEndpoint(t *testing.T) {
	s := newTestServer(t) // REI_NATION_PUBLIC_IP 192.0.2.10
	h := s.theater
	lanHost := addr{"192.168.88.175", 18040}
	cases := []struct {
		name   string
		in     addr
		viewer string
		want   addr
	}{
		{"remote viewer of LAN host", lanHost, "198.51.100.7", addr{"192.0.2.10", 18040}},
		{"LAN viewer of LAN host", lanHost, "192.168.88.125", lanHost},
		{"remote host", addr{"203.0.113.9", 40001}, "198.51.100.7", addr{"203.0.113.9", 40001}},
		{"LAN viewer of remote host", addr{"203.0.113.9", 40001}, "192.168.88.125", addr{"203.0.113.9", 40001}},
		{"suppressed alternate", addr{"0.0.0.0", 0}, "198.51.100.7", addr{"0.0.0.0", 0}},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, h.reachable(tc.in, tc.viewer), "%s: reachable(%v, %s)", tc.name, tc.in, tc.viewer)
	}

	// With a private REI_NATION_PUBLIC_IP (a LAN-only server) nothing changes.
	s.opts.PublicIP = netip.MustParseAddr("192.168.88.175")
	assert.Equal(t, lanHost, h.reachable(lanHost, "198.51.100.7"), "LAN-only server rewrote the LAN host")

	// A remote joiner of a LAN host gets the public address, and the host's
	// internal address is never offered as an unreachable alternate.
	s.opts.PublicIP = netip.MustParseAddr("192.0.2.10")
	host := &aries.Client{}
	h.mu.Lock()
	h.observed[host] = lanHost
	g := &hostedGame{owner: host, hostIP: "192.168.88.175", port: 18040,
		internalIP: "192.168.88.175", internalPort: 18040}
	primary, alternate := h.hostAddresses(g, "198.51.100.7", false)
	h.mu.Unlock()
	assert.Equal(t, addr{"192.0.2.10", 18040}, primary, "remote joiner primary")
	assert.Equal(t, addr{"0.0.0.0", 0}, alternate, "remote joiner alternate")
}

// A host approval that arrives after the guest cancelled gets a KICK, so the
// host releases the seat it reserved.
func TestTheaterKicksLateApprovalAfterCancel(t *testing.T) {
	s := newTestServer(t)
	hostKey := s.issueKey(identity{accountID: 1, personaID: 10, personaName: "Host"})
	guestKey := s.issueKey(identity{accountID: 2, personaID: 20, personaName: "Guest"})
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- aries.ServeWithOptions(ctx, ln, s.theater, aries.ServeOptions{IdleTimeout: time.Minute})
	}()
	t.Cleanup(func() { cancel(); <-done })

	host := dialTheater(t, s, ln.Addr().String(), hostKey)
	t.Cleanup(func() { host.conn.Close() })
	host.send("CGAM", field("tid", "3"), field("lid", "1"), field("name", "Late"), field("port", "18040"))
	gid, _ := host.read().Get("GID")
	guest := dialTheater(t, s, ln.Addr().String(), guestKey)
	t.Cleanup(func() { guest.conn.Close() })
	guest.send("EGAM", field("tid", "20"), field("lid", "1"), field("gid", gid), field("port", "3000"))
	require.Equal(t, "EGAM", guest.read().Service, "guest EGAM reply")
	pid, _ := host.read().Get("PID")
	guest.send("ECNL", field("tid", "22"), field("gid", gid), field("lid", "1"))
	guest.read()

	host.send("EGRS", field("tid", "21"), field("pid", pid), field("allowed", "1"))
	require.Equal(t, "EGRS", host.read().Service, "host EGRS reply")
	k := host.read()
	require.Equal(t, "KICK", k.Service, "host reply for the cancelled join")
	expectField(t, k, "PID", pid)
}

// Operator force rules never fall back to a direct join, even on a shared IP.
func TestForcedRelayWithoutRelayRefuses(t *testing.T) {
	s := newTestServer(t)
	s.relayPolicy = newRelayPolicy([]string{"*"})
	g := &hostedGame{owner: &aries.Client{}, hostIP: "198.51.100.1", port: 3000}
	s.theater.mu.Lock()
	defer s.theater.mu.Unlock()
	for _, ip := range []string{"203.0.113.9", "198.51.100.1"} {
		mode, reason := s.theater.relayDecision(g, identity{personaID: 2}, ip)
		require.Equal(t, "refuse", mode, "joiner %s (%s)", ip, reason)
	}
}
