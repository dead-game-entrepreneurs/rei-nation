package gera

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/statstest"
)

func TestStatsReportTheaterGamesWithoutNames(t *testing.T) {
	s := newTestServer(t)
	// FESL-live keys count as online even before Theater.
	s.issueSessionKey(nil, identity{accountID: 3, personaID: 30, personaName: "Bystander"})
	hostKey := s.issueKey(identity{accountID: 1, personaID: 10, personaName: "HostPersona"})
	joinKey := s.issueKey(identity{accountID: 2, personaID: 20, personaName: "JoinPersona"})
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
	}()
	host := dialTheater(t, s, ln.Addr().String(), hostKey)
	host.send("CGAM", field("tid", "3"), field("lid", "1"), field("name", "Golden Lounge"),
		field("max-players", "6"), field("port", "3000"), field("b-hostname", "HostPersona"))
	cgam := host.read()
	expectReply(t, cgam, "CGAM", msgOK)
	gid, _ := cgam.Get("GID")
	joiner := dialTheater(t, s, ln.Addr().String(), joinKey)
	joiner.send("EGAM", field("tid", "5"), field("gid", gid), field("lid", "1"), field("port", "3000"))
	expectReply(t, joiner.read(), "EGAM", msgOK)
	pid, _ := host.read().Get("PID")
	host.send("EGRS", field("tid", "6"), field("pid", pid), field("allowed", "1"))
	require.Equal(t, "EGRS", host.read().Service)

	snapshot := func() (stats.Game, []byte) {
		doc, body := statstest.Document(t, stats.Title{Slug: "gera", Name: "GoldenEye: Rogue Agent", Platform: "PS2", Reporter: s})
		return doc.Games[0], body
	}
	g, before := snapshot()
	require.Equal(t, 3, g.PlayersOnline)
	require.Equal(t, 1, g.PlayersInLobbies, "an approved joiner is not in the game until PENT")
	require.Len(t, g.Lobbies, 1)
	require.Equal(t, "game-"+gid, g.Lobbies[0].ID)
	require.Equal(t, 1, g.Lobbies[0].Players)
	require.Equal(t, 6, *g.Lobbies[0].MaxPlayers)
	require.Equal(t, map[string]any{"joinable": true}, g.Lobbies[0].Attributes)
	require.Nil(t, g.Lobbies[0].GameType)
	require.Nil(t, g.Lobbies[0].Map)

	host.send("PENT", field("tid", "7"), field("pid", pid))
	require.Equal(t, "PENT", host.read().Service)
	host.send("UGAM", field("tid", "8"), field("join", "C"))
	require.Equal(t, "UGAM", host.read().Service)
	g, after := snapshot()
	require.Equal(t, 2, g.PlayersInLobbies)
	require.Equal(t, 2, g.Lobbies[0].Players)
	require.Equal(t, false, g.Lobbies[0].Attributes["joinable"])
	for _, body := range [][]byte{before, after} {
		statstest.RequireAbsent(t, body, "Golden Lounge", "HostPersona", "JoinPersona", "Bystander", "127.0.0.1")
	}

	// The host's connection re-authenticates as another persona: the game's
	// copied host is no longer online, so only the entered guest is in a game.
	host.send("USER", field("tid", "9"), field("lkey", s.issueKey(identity{accountID: 4, personaID: 40, personaName: "Other"})))
	expectReply(t, host.read(), "USER", msgOK)
	g, _ = snapshot()
	require.Equal(t, 3, g.PlayersOnline)
	require.Equal(t, 1, g.PlayersInLobbies)
}

func TestStatsCountTheLatestLoginOnAConnection(t *testing.T) {
	s := newTestServer(t)
	c := &aries.Client{}
	s.issueSessionKey(c, identity{accountID: 1, personaName: "first"})
	s.issueSessionKey(c, identity{accountID: 2, personaName: "second"})
	require.Equal(t, 1, s.Stats(time.Now()).PlayersOnline)
	s.issueSessionKey(c, identity{accountID: 2, personaID: 20, personaName: "persona"})
	s.issueSessionKey(&aries.Client{}, identity{accountID: 2, personaID: 21, personaName: "other console"})
	require.Equal(t, 2, s.Stats(time.Now()).PlayersOnline, "one session per connected console")
	s.revokeKeys(c, keyGrace)
	require.Equal(t, 1, s.Stats(time.Now()).PlayersOnline, "a key in its reconnect grace is not a session")
}
