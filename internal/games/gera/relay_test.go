package gera

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/gera/relay"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/fesl"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// TestTheaterRelayedJoin forces a loopback relay join and checks that each side
// gets the other's relay address and that datagrams flow through it.
func TestTheaterRelayedJoin(t *testing.T) {
	joinerIP := net.IPv4(127, 0, 0, 2)
	if c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: joinerIP}); err != nil {
		t.Skip("127.0.0.2 is not usable here")
	} else {
		c.Close()
	}
	dir := t.TempDir()
	token, err := relay.Setup(dir, "test", netip.MustParseAddr("127.0.0.1"))
	require.NoError(t, err)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	// A loopback public IP keeps observed loopback endpoints as they are.
	s := Definition(true).New(title.Env{PublicIP: netip.MustParseAddr("127.0.0.1"), Log: quiet,
		Store: newMemStore(), RelayDir: dir, RelayForce: []string{"*"}}).(*server)
	require.NotNil(t, s.relays, "relay hub not loaded")
	cert, err := os.ReadFile(filepath.Join(dir, relay.CertFile))
	require.NoError(t, err)
	control, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		control.Close()
	}
	require.NoError(t, err)
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		control.Close()
		ln.Close()
	}
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		wg.Wait()
		udp.Close()
	})
	node := &relay.Node{Bind: netip.MustParseAddr("127.0.0.1"), PortLow: 45000, PortHigh: 45999, AllowPrivate: true, Log: quiet}
	wg.Go(func() { s.relays.Serve(ctx, control) })
	wg.Go(func() {
		node.Run(ctx, relay.ControlConfig{Server: control.Addr().String(), CertPEM: cert, Token: token, Name: "test"})
	})
	wg.Go(func() { aries.ServeWithOptions(ctx, ln, s.theater, aries.ServeOptions{IdleTimeout: time.Minute}) })
	wg.Go(func() {
		service.ServeUDP(ctx, udp, func(from netip.AddrPort, data []byte) { s.theater.handleEcho(udp, from, data) })
	})
	theaterUDP := udp.LocalAddr().(*net.UDPAddr).AddrPort()

	require.Eventually(t, s.relays.Available, 5*time.Second, 20*time.Millisecond, "relay node did not connect")

	// The consoles' game sockets.
	hostUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { hostUDP.Close() })
	joinUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: joinerIP})
	require.NoError(t, err)
	t.Cleanup(func() { joinUDP.Close() })
	echo := func(c *net.UDPConn, fields ...fesl.Field) {
		t.Helper()
		var b bytes.Buffer
		fesl.Packet("ECHO", 0, fields...).Write(&b)
		c.WriteToUDPAddrPort(b.Bytes(), theaterUDP)
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 512)
		_, _, err := c.ReadFromUDPAddrPort(buf)
		require.NoError(t, err)
	}

	host := dialTheater(t, s, ln.Addr().String(), s.issueKey(identity{accountID: 1, personaID: 10, personaName: "Host"}))
	defer host.conn.Close()
	host.send("CGAM", field("tid", "3"), field("lid", "1"), field("name", "Relay"), field("max-players", "4"), field("port", "18040"))
	cgam := host.read()
	gid, _ := cgam.Get("GID")
	secret, _ := cgam.Get("SECRET")
	echo(hostUDP, field("tid", "1"), field("type", "1"), field("ugid", gid), field("secret", secret))

	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: joinerIP}}
	jc, err := d.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	jc.SetDeadline(time.Now().Add(10 * time.Second))
	joiner := &theaterClient{t: t, conn: jc}
	defer jc.Close()
	joiner.send("CONN", field("tid", "1"))
	joiner.read()
	joiner.send("USER", field("tid", "2"), field("lkey", s.issueKey(identity{accountID: 2, personaID: 20, personaName: "Guest"})))
	joiner.read()
	echo(joinUDP, field("tid", "1"), field("type", "1"))

	host.conn.SetDeadline(time.Now().Add(10 * time.Second))
	joiner.send("EGAM", field("tid", "5"), field("gid", gid), field("lid", "1"), field("port", "18040"))
	egam := joiner.read()
	require.Equal(t, "EGAM", egam.Service)
	require.Equal(t, msgOK, egam.Code, "EGAM code")
	egrq := host.read()
	require.Equal(t, "EGRQ", egrq.Service, "host reply")
	joinerAt := relayAddr(t, egrq, "IP", "PORT")
	pid, _ := egrq.Get("PID")
	host.send("EGRS", field("tid", "6"), field("pid", pid), field("allowed", "1"))
	host.read()
	egeg := joiner.read()
	require.Equal(t, "EGEG", egeg.Service, "joiner reply")
	hostAt := relayAddr(t, egeg, "I", "P")
	expectField(t, egeg, "INT-IP", "0.0.0.0")

	// The joiner sends to the host's relay port; the host hears it from the
	// joiner's relay port, the address it was given in EGRQ.
	joinUDP.WriteToUDPAddrPort([]byte("hello host"), hostAt)
	require.Equal(t, joinerAt, receive(t, hostUDP, "hello host"), "host heard the joiner from the wrong address")
	hostUDP.WriteToUDPAddrPort([]byte("hello guest"), joinerAt)
	require.Equal(t, hostAt, receive(t, joinUDP, "hello guest"), "joiner heard the host from the wrong address")
}

func relayAddr(t *testing.T, m fesl.Message, ipKey, portKey string) netip.AddrPort {
	t.Helper()
	ip, _ := m.Get(ipKey)
	port, _ := m.Get(portKey)
	p, err := strconv.Atoi(port)
	require.True(t, ip == "127.0.0.1" && err == nil && p >= 45000 && p <= 45999,
		"%s %s=%s %s=%s, want a relay address", m.Service, ipKey, ip, portKey, port)
	return netip.AddrPortFrom(netip.MustParseAddr(ip), uint16(p))
}

// receive reads until payload arrives, skipping relay probes.
func receive(t *testing.T, c *net.UDPConn, payload string) netip.AddrPort {
	t.Helper()
	buf := make([]byte, 512)
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		n, from, err := c.ReadFromUDPAddrPort(buf)
		require.NoError(t, err, "waiting for %q", payload)
		if string(buf[:n]) == payload {
			return from
		}
	}
}
