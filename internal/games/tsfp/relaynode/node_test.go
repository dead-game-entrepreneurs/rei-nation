package relaynode

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMembersAcceptCurrentAndLegacyRemoveShapes(t *testing.T) {
	for _, test := range []struct {
		wire string
		keys []string
	}{
		{`{"members":{"1":["203.0.113.1",3000]}}`, []string{"1"}},
		{`{"members":["1","2"]}`, []string{"1", "2"}},
	} {
		var request message
		require.NoError(t, json.Unmarshal([]byte(test.wire), &request))
		for _, key := range test.keys {
			require.Contains(t, request.Members, key, "%s did not contain member %q", test.wire, key)
		}
	}
}

func TestAllowedIPv4(t *testing.T) {
	for _, address := range []string{"10.0.0.1", "100.64.0.1", "127.0.0.1", "192.0.2.1", "198.51.100.1"} {
		require.False(t, allowedIPv4(netip.MustParseAddr(address), false), "accepted non-public address %s", address)
	}
	require.True(t, allowedIPv4(netip.MustParseAddr("8.8.8.8"), false), "rejected public IPv4 address") // publication-audit: public address
}

func TestFailedRoomAddReleasesPorts(t *testing.T) {
	node, err := New(Config{Bind: netip.MustParseAddr("127.0.0.31"), FirstPort: 23000, LastPort: 23000,
		AllowPrivate: true, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	require.NoError(t, err)
	_, err = node.add("room", members{
		"1": {"127.0.0.2", float64(3000)}, "2": {"127.0.0.3", float64(3000)},
	})
	require.Error(t, err, "two members unexpectedly fit on one relay port")
	require.Empty(t, node.rooms, "failed room was retained")
	ports, err := node.add("fresh", members{"1": {"127.0.0.2", float64(3000)}})
	require.NoError(t, err, "released port could not be reused")
	defer node.close("fresh")
	require.Equal(t, 23000, ports["1"], "reused port")
}

func TestRoomLimitAllowsExistingMemberUpdate(t *testing.T) {
	node := testNode(t, 23100, 23116)
	initial := make(members, maxMembers)
	for i := range maxMembers {
		initial[strconv.Itoa(i)] = []any{"127.0.0.2", float64(3000 + i)}
	}
	_, err := node.add("room", initial)
	require.NoError(t, err)
	defer node.close("room")
	_, err = node.add("room", members{"0": {"127.0.0.2", float64(4000)}})
	require.NoError(t, err, "existing member update at capacity failed")
	_, err = node.add("room", members{"extra": {"127.0.0.3", float64(4001)}})
	require.Error(t, err, "seventeenth member was accepted")
}

func TestFailedBatchPreservesExistingEndpoint(t *testing.T) {
	node := testNode(t, 23200, 23200)
	original := netip.MustParseAddrPort("127.0.0.2:3000")
	_, err := node.add("room", members{"1": {original.Addr().String(), float64(original.Port())}})
	require.NoError(t, err)
	defer node.close("room")
	_, err = node.add("room", members{
		"1": {"127.0.0.2", float64(4000)}, "2": {"127.0.0.3", float64(3000)},
	})
	require.Error(t, err, "batch unexpectedly fit on one relay port")
	require.Equal(t, original, node.rooms["room"].path.Hint("1"), "existing endpoint changed after rollback")
}

func TestForwardLearnsRemappedPortsAndRejectsStrangers(t *testing.T) {
	node := testNode(t, 23300, 23301)
	host := testSocket(t, "127.0.0.2")
	guest := testSocket(t, "127.0.0.3")
	stranger := testSocket(t, "127.0.0.4")
	defer host.Close()
	defer guest.Close()
	defer stranger.Close()
	// Theater saw the host at another port, as behind a router that remaps
	// toward each destination.
	ports, err := node.add("room", members{
		"host": {"127.0.0.2", float64(1)}, "guest": socketTarget(guest),
	})
	require.NoError(t, err)
	defer node.close("room")
	hostPort := netip.AddrPortFrom(node.bind, uint16(ports["host"]))
	guestPort := netip.AddrPortFrom(node.bind, uint16(ports["guest"]))

	_, err = stranger.WriteToUDPAddrPort([]byte("stranger"), guestPort)
	require.NoError(t, err)
	require.NoError(t, guest.SetReadDeadline(time.Now().Add(150*time.Millisecond)))
	var data [32]byte
	_, _, err = guest.ReadFromUDPAddrPort(data[:])
	require.Error(t, err, "forwarded a datagram from outside the room")

	_, err = host.WriteToUDPAddrPort([]byte("from host"), guestPort)
	require.NoError(t, err)
	require.NoError(t, guest.SetReadDeadline(time.Now().Add(time.Second)))
	size, from, err := guest.ReadFromUDPAddrPort(data[:])
	require.NoError(t, err)
	require.Equal(t, "from host", string(data[:size]))
	require.Equal(t, hostPort, from, "guest saw the host somewhere but its relay port")

	_, err = guest.WriteToUDPAddrPort([]byte("reply"), hostPort)
	require.NoError(t, err)
	require.NoError(t, host.SetReadDeadline(time.Now().Add(time.Second)))
	size, from, err = host.ReadFromUDPAddrPort(data[:])
	require.NoError(t, err, "reply did not reach the host's learned port")
	require.Equal(t, "reply", string(data[:size]))
	require.Equal(t, guestPort, from)
}

func testNode(t *testing.T, first, last uint16) *Node {
	t.Helper()
	node, err := New(Config{Bind: netip.MustParseAddr("127.0.0.31"), FirstPort: first, LastPort: last,
		AllowPrivate: true, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	require.NoError(t, err)
	return node
}

func testSocket(t *testing.T, ip string) *net.UDPConn {
	t.Helper()
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ip), Port: 0})
	require.NoError(t, err)
	return socket
}

func socketTarget(socket *net.UDPConn) []any {
	address := socket.LocalAddr().(*net.UDPAddr).AddrPort()
	return []any{address.Addr().String(), float64(address.Port())}
}
