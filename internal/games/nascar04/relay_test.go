package nascar04

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRaceRelayPortsAndOwnership(t *testing.T) {
	open := func(ip string) *net.UDPConn {
		s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(ip+":0")))
		require.NoError(t, err)
		t.Cleanup(func() { s.Close() })
		return s
	}
	addr := func(s *net.UDPConn) netip.AddrPort {
		return s.LocalAddr().(*net.UDPAddr).AddrPort()
	}
	sockets := map[uint16]*net.UDPConn{
		guestPort: open("127.0.0.1"), hostPort: open("127.0.0.1"), peerPort: open("127.0.0.1"),
	}
	host, guest := open("127.0.0.2"), open("127.0.0.3")
	r := &raceRelay{mode: "always", sockets: sockets, pairs: make(map[netip.Addr]*relayPair)}
	drop := r.admit(addr(host).Addr(), addr(guest).Addr())
	require.NotNil(t, drop, "incorrect admission for overlapping relay pairs")
	require.Nil(t, r.admit(addr(host).Addr(), netip.MustParseAddr("127.0.0.4")),
		"incorrect admission for overlapping relay pairs")
	forward := func(port uint16, from *net.UDPConn, data string) {
		r.forward(port, addr(from), []byte(data))
	}
	receive := func(to *net.UDPConn, port uint16, want string) {
		to.SetReadDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 16)
		n, from, err := to.ReadFromUDPAddrPort(buf)
		require.NoError(t, err, "expected %q from port %d", want, port)
		require.Equal(t, addr(sockets[port]), from, "expected %q from port %d", want, port)
		require.Equal(t, want, string(buf[:n]), "expected %q from port %d", want, port)
	}
	forward(hostPort, host, "host open")
	forward(guestPort, guest, "guest open")
	receive(host, hostPort, "guest open")
	forward(guestPort, host, "wrong role")
	forward(hostPort, open("127.0.0.2"), "wrong endpoint")
	forward(hostPort, host, "race")
	receive(guest, guestPort, "race")
	forward(peerPort, guest, "guest open")
	forward(peerPort, host, "voice setup")
	receive(guest, peerPort, "voice setup")
	forward(peerPort, guest, "reply")
	receive(host, peerPort, "reply")
	drop()
	require.Nil(t, r.pairs[addr(host).Addr()], "pair remained after release")
	require.Nil(t, r.pairs[addr(guest).Addr()], "pair remained after release")
}
