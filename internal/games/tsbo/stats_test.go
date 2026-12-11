package tsbo

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/statstest"
)

func TestStatsReportRoomsAndVisitsWithoutNames(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	l := Definition().New(title.Env{Info: game.Info{Key: gameKey, TCPPort: lobbyPort},
		PublicIP: netip.MustParseAddr("127.0.0.1"), Store: newTestStore(),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*lobby)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- aries.Serve(ctx, ln, l) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
	snapshot := func() (stats.Game, []byte) {
		doc, body := statstest.Document(t, stats.Title{Slug: "tsbo", Name: "The Sims Bustin' Out", Platform: "PS2", Reporter: l})
		return doc.Games[0], body
	}
	addr := ln.Addr().String()
	host, guest := dialFrom(t, addr, ""), dialFrom(t, addr, "")
	signIn(t, host, "visit-host-acct", "Hostsim")
	signIn(t, guest, "visit-guest-acct", "Guestsim")
	for _, c := range []testClient{host, guest} {
		c.send("move", map[string]string{"NAME": "Strangetown"})
		c.expect("move", map[string]string{"NAME": "Strangetown"})
	}
	g, inRoom := snapshot()
	require.Equal(t, 2, g.PlayersOnline)
	require.Equal(t, 2, g.PlayersInLobbies)
	require.Len(t, g.Lobbies, 1, "empty neighborhoods are not listed")
	require.Equal(t, "room-2", g.Lobbies[0].ID)
	require.Equal(t, 2, g.Lobbies[0].Players)
	require.Equal(t, 24, *g.Lobbies[0].MaxPlayers)
	require.Equal(t, "Strangetown", g.Lobbies[0].Attributes["neighborhood"])

	host.send("chal", map[string]string{"HOST": "1", "KIND": "0", "PERS": "Guestsim"})
	guest.send("chal", map[string]string{"PERS": "Hostsim"})
	host.expect("+ses", nil)
	guest.expect("+ses", nil)
	// Both Sims close their lobby sockets for the visit (seen on PCSX2).
	host.c.Close()
	guest.c.Close()
	var visiting []byte
	require.Eventually(t, func() bool {
		g, visiting = snapshot()
		return len(g.Lobbies) == 1 && g.Lobbies[0].ID == "visit-1"
	}, 3*time.Second, 20*time.Millisecond)
	visit := g.Lobbies[0]
	require.Equal(t, "visit-1", visit.ID)
	require.Equal(t, "playing", visit.State)
	require.Equal(t, 2, visit.Players)
	require.Equal(t, "Visit", *visit.GameType)
	require.Equal(t, map[string]any{"kind": "0"}, visit.Attributes)
	require.NotNil(t, visit.StartedAt)
	require.Equal(t, 2, g.PlayersOnline, "Sims on a visit are online")
	require.Equal(t, 2, g.PlayersInLobbies)

	// One Sim back in the lobby ends the visit.
	back := dialFrom(t, addr, "")
	back.send("auth", map[string]string{"NAME": "visit-host-acct", "PASS": testPassword})
	back.expect("auth", nil)
	back.send("pers", map[string]string{"PERS": "Hostsim"})
	back.expect("pers", nil)
	g, after := snapshot()
	require.Empty(t, g.Lobbies)
	require.Equal(t, 1, g.PlayersOnline)
	require.Zero(t, g.PlayersInLobbies)
	// The visit stays over once the returning socket closes too.
	back.c.Close()
	require.Eventually(t, func() bool {
		g, _ = snapshot()
		return g.PlayersOnline == 0
	}, 3*time.Second, 20*time.Millisecond)
	require.Empty(t, g.Lobbies)
	require.Zero(t, g.PlayersInLobbies)

	for _, body := range [][]byte{inRoom, visiting, after} {
		statstest.RequireAbsent(t, body, "visit-host-acct", "visit-guest-acct", "Hostsim", "Guestsim", "127.0.0.1")
	}
}

func TestVisitsExpire(t *testing.T) {
	s := &peerSession{personas: [2]string{"a", "b"}, started: time.Now().Add(-sessionLifetime - time.Second)}
	require.False(t, visiting(s, time.Now()))
	s.started = time.Now()
	require.True(t, visiting(s, time.Now()))
	s.ended = true
	require.False(t, visiting(s, time.Now()))
}
