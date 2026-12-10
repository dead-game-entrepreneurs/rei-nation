package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// startRelay sets up a relay directory, a hub on loopback and one connected
// node allowed to relay loopback players.
func startRelay(t *testing.T) (*Hub, context.Context) {
	t.Helper()
	dir := t.TempDir()
	token, err := Setup(dir, "test", netip.MustParseAddr("127.0.0.1"))
	require.NoError(t, err)
	hub, err := LoadHub(dir, quiet())
	require.NoError(t, err)
	cert, err := os.ReadFile(filepath.Join(dir, CertFile))
	require.NoError(t, err)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx := runHubAndNode(t, hub, ln, &Node{Bind: netip.MustParseAddr("127.0.0.1"), PortLow: 45000, PortHigh: 45999,
		AllowPrivate: true, Log: quiet()}, ControlConfig{Server: ln.Addr().String(), CertPEM: cert, Token: token, Name: "test"})
	require.Eventually(t, hub.Available, 5*time.Second, 20*time.Millisecond, "relay node did not connect")
	return hub, ctx
}

// runHubAndNode serves hub and runs node until the test ends, then waits for both to stop.
func runHubAndNode(t *testing.T, hub *Hub, ln net.Listener, node *Node, cfg ControlConfig) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	hubDone, nodeDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(hubDone); hub.Serve(ctx, ln) }()
	go func() { defer close(nodeDone); node.Run(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		<-hubDone
		<-nodeDone
	})
	return ctx
}

func udp(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	return c
}

func endpoint(c *net.UDPConn) netip.AddrPort { return c.LocalAddr().(*net.UDPAddr).AddrPort() }

func TestRelayForwardsBetweenPlayers(t *testing.T) {
	hub, ctx := startRelay(t)
	host, guest := udp(t), udp(t)
	room := hub.OpenRoom(ctx, map[string]netip.AddrPort{"1": endpoint(host), "2": endpoint(guest)}, nil, "test")
	require.NotNil(t, room, "no room")
	hostPort, ok1 := hub.Port(room, "1")
	guestPort, ok2 := hub.Port(room, "2")
	require.True(t, ok1, "host port")
	require.True(t, ok2, "guest port")
	require.NotEqual(t, hostPort, guestPort)
	// The guest sends to the port standing for the host; the host hears it
	// from the port standing for the guest, and answers there.
	_, err := guest.WriteToUDPAddrPort([]byte("hello host"), hostPort)
	require.NoError(t, err)
	buf := make([]byte, 64)
	host.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, from, err := host.ReadFromUDPAddrPort(buf)
	require.NoError(t, err)
	require.Equal(t, "hello host", string(buf[:n]))
	require.Equal(t, guestPort, from, "host heard the guest from the wrong port")
	host.WriteToUDPAddrPort([]byte("hello guest"), from)
	guest.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, from, err = guest.ReadFromUDPAddrPort(buf)
	require.NoError(t, err)
	require.Equal(t, "hello guest", string(buf[:n]))
	require.Equal(t, hostPort, from, "guest heard the host from the wrong port")

	// A stranger's datagram is not forwarded.
	stranger, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2)})
	if err == nil {
		defer stranger.Close()
		stranger.WriteToUDPAddrPort([]byte("spoof"), hostPort)
		host.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, _, err := host.ReadFromUDPAddrPort(buf)
		require.Error(t, err, "stranger's datagram forwarded: %q", buf[:n])
	}

	hub.CloseRoom(room)
	time.Sleep(100 * time.Millisecond)
	require.True(t, hub.Closed(room), "room not closed")
}

func TestRelayProbe(t *testing.T) {
	hub, ctx := startRelay(t)
	// A console answers a PROB request with code 0 and the same TID.
	console := udp(t)
	go func() {
		buf := make([]byte, 256)
		for {
			n, from, err := console.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			data := buf[2:n]
			if !bytes.HasPrefix(data, []byte("PROB")) || binary.BigEndian.Uint32(data[4:8]) != probeRequest {
				continue
			}
			body := data[12:]
			var reply bytes.Buffer
			reply.Write([]byte{0xff, 0xff})
			reply.WriteString("PROB")
			binary.Write(&reply, binary.BigEndian, uint32(0))
			binary.Write(&reply, binary.BigEndian, uint32(12+len(body)))
			reply.Write(body)
			console.WriteToUDPAddrPort(reply.Bytes(), from)
		}
	}()
	got := hub.ProbeAll(ctx, endpoint(console))
	require.True(t, got["test"], "probe result %v, want reachable", got)
	silent := udp(t)
	got = hub.ProbeAll(ctx, endpoint(silent))
	reachable, answered := got["test"]
	require.True(t, answered, "silent console: probe result %v, want an answer of unreachable", got)
	require.False(t, reachable, "silent console: probe result %v, want an answer of unreachable", got)
}

func TestRelayRefusesBadToken(t *testing.T) {
	dir := t.TempDir()
	_, err := Setup(dir, "test", netip.MustParseAddr("127.0.0.1"))
	require.NoError(t, err)
	hub, err := LoadHub(dir, quiet())
	require.NoError(t, err)
	cert, err := os.ReadFile(filepath.Join(dir, CertFile))
	require.NoError(t, err)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	runHubAndNode(t, hub, ln, &Node{Bind: netip.MustParseAddr("127.0.0.1"), PortLow: 46000, PortHigh: 46099, Log: quiet()},
		ControlConfig{Server: ln.Addr().String(), CertPEM: cert, Token: "wrong", Name: "test"})
	// Wait until the hub has recorded the refused hello, then check it stayed out.
	require.Eventually(t, hub.sawFailedAuth, 5*time.Second, 20*time.Millisecond, "hub never saw the node's hello")
	require.False(t, hub.Available(), "node with a bad token was accepted")
}

func TestValidNodeName(t *testing.T) {
	for name, want := range map[string]bool{"relay1": true, "eu-west.2_a": true, "": false, "..": false,
		"../x": false, "a b": false, "a\nb": false, "a b": false, "a#b": false} {
		assert.Equal(t, want, ValidNodeName(name), "ValidNodeName(%q)", name)
	}
}

// sawFailedAuth reports whether the hub has refused any control hello.
func (h *Hub) sawFailedAuth() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, attempts := range h.failures {
		if len(attempts) > 0 {
			return true
		}
	}
	return false
}

func TestRoomIDsDifferAcrossHubs(t *testing.T) {
	a, b := newHub(nil, nil, quiet()), newHub(nil, nil, quiet())
	require.NotEmpty(t, a.generation)
	require.NotEqual(t, a.generation, b.generation, "hub generations")
}
