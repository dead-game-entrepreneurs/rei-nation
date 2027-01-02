package relaypath_test

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/tsfp/relaypath"
)

var (
	hostHint  = netip.MustParseAddrPort("203.0.113.10:3000")
	guestHint = netip.MustParseAddrPort("198.51.100.20:3000")
)

func TestDestinationDependentMappingIsLearnedPerPort(t *testing.T) {
	var room relaypath.Room[string]
	room.Set("host", hostHint)
	room.Set("guest", guestHint)
	room.Set("third", netip.MustParseAddrPort("192.0.2.30:3000"))

	// The guest's router uses a new port toward each relay port.
	towardHost := netip.MustParseAddrPort("198.51.100.20:41000")
	towardThird := netip.MustParseAddrPort("198.51.100.20:41007")
	sender, ok := room.Sender("host", towardHost)
	require.True(t, ok, "guest's remapped source toward the host's port was rejected")
	require.Equal(t, "guest", sender)
	require.True(t, room.Heard("guest", "host", towardHost), "first source for the pair")
	sender, ok = room.Sender("third", towardThird)
	require.True(t, ok)
	require.Equal(t, "guest", sender)
	room.Heard("guest", "third", towardThird)

	require.Equal(t, towardHost, room.Address("guest", "host"), "reply from the host's port")
	require.Equal(t, towardThird, room.Address("guest", "third"), "reply from the third player's port")
	require.False(t, room.Heard("guest", "host", towardHost), "a repeated source is not new")
}

func TestAddressFallsBackToLatestThenHint(t *testing.T) {
	var room relaypath.Room[int]
	room.Set(1, hostHint)
	room.Set(2, guestHint)
	room.Set(3, netip.MustParseAddrPort("192.0.2.30:3000"))
	require.Equal(t, guestHint, room.Address(2, 1), "unheard member gets Theater's observation")

	moved := netip.MustParseAddrPort("198.51.100.20:5000")
	room.Heard(2, 1, moved)
	require.Equal(t, moved, room.Address(2, 3), "a port it has not used gets its latest source")
}

func TestSenderRejectsOtherAddresses(t *testing.T) {
	var room relaypath.Room[string]
	room.Set("host", hostHint)
	room.Set("guest", guestHint)
	_, ok := room.Sender("guest", netip.MustParseAddrPort("192.0.2.99:3000"))
	require.False(t, ok, "accepted a datagram from outside the room")
	_, ok = room.Sender("guest", guestHint)
	require.False(t, ok, "accepted a member's datagram to its own port")
}

func TestSharedPublicIPIsToldApartUntilBothAreHeard(t *testing.T) {
	var room relaypath.Room[string]
	room.Set("host", hostHint)
	room.Set("a", netip.MustParseAddrPort("198.51.100.20:3000"))
	room.Set("b", netip.MustParseAddrPort("198.51.100.20:3001"))

	// Theater's observations still match exactly.
	sender, ok := room.Sender("host", netip.MustParseAddrPort("198.51.100.20:3001"))
	require.True(t, ok)
	require.Equal(t, "b", sender)

	// A new port at the shared IP: a packet to a's port cannot be from a.
	sender, ok = room.Sender("a", netip.MustParseAddrPort("198.51.100.20:42000"))
	require.True(t, ok)
	require.Equal(t, "b", sender)

	// Toward the host's port, the one not yet heard there is the sender.
	room.Heard("b", "host", netip.MustParseAddrPort("198.51.100.20:42001"))
	sender, ok = room.Sender("host", netip.MustParseAddrPort("198.51.100.20:42002"))
	require.True(t, ok)
	require.Equal(t, "a", sender)
	room.Heard("a", "host", netip.MustParseAddrPort("198.51.100.20:42002"))

	_, ok = room.Sender("host", netip.MustParseAddrPort("198.51.100.20:42003"))
	require.False(t, ok, "guessed between two heard members at one IP")
}

func TestSetAndRemove(t *testing.T) {
	var room relaypath.Room[string]
	room.Set("host", hostHint)
	room.Set("guest", guestHint)
	learned := netip.MustParseAddrPort("198.51.100.20:41000")
	room.Heard("guest", "host", learned)

	room.Set("guest", netip.MustParseAddrPort("198.51.100.20:3002"))
	require.Equal(t, learned, room.Address("guest", "host"), "same IP kept the learned source")

	room.Set("guest", netip.MustParseAddrPort("192.0.2.40:3000"))
	require.Equal(t, netip.MustParseAddrPort("192.0.2.40:3000"), room.Address("guest", "host"),
		"a new public IP kept a stale source")

	room.Heard("host", "guest", netip.MustParseAddrPort("203.0.113.10:50000"))
	room.Remove("guest")
	require.False(t, room.Hint("guest").IsValid(), "removed member is still known")
	require.Equal(t, hostHint.Addr(), room.Address("host", "guest").Addr())
	_, ok := room.Sender("host", learned)
	require.False(t, ok, "removed member's source still accepted")
}
