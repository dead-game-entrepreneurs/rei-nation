package nbastreetv3

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/statstest"
)

func TestStatsReportGamesWithoutNames(t *testing.T) {
	addr, l := startLobbyRuntime(t)
	snapshot := func() (stats.Game, []byte) {
		doc, body := statstest.Document(t, stats.Title{Slug: gameKey, Name: "NBA Street V3", Platform: "PS2", Reporter: l})
		return doc.Games[0], body
	}
	host, guest := signIn(t, addr, "stats-host", "Hoster"), signIn(t, addr, "stats-guest", "Visitor")
	for _, c := range []testClient{host, guest} {
		c.send("move", map[string]string{"IDENT": "2"})
		until(c, "move")
	}
	g, _ := snapshot()
	require.Equal(t, 2, g.PlayersOnline)
	require.Zero(t, g.PlayersInLobbies, "players in a court are only online")
	require.Empty(t, g.Lobbies)

	host.send("gcre", map[string]string{"NAME": "Run It", "MINSIZE": "2", "MAXSIZE": "2",
		"PARAMS": "Hoster,,,,,,-1,-1,-1,-1,-1,-1,,2,1,1,1,1,1,,,,1d,14,14,,3"})
	until(host, "gcre")
	g, _ = snapshot()
	require.Len(t, g.Lobbies, 1)
	require.Equal(t, "waiting", g.Lobbies[0].State)
	require.Equal(t, 1, g.Lobbies[0].Players)
	require.Equal(t, "World Challenge", *g.Lobbies[0].GameType)
	require.Equal(t, map[string]any{"dunk_contest": true}, g.Lobbies[0].Attributes)

	guest.send("gjoi", map[string]string{"NAME": "Run It"})
	until(guest, "gjoi")
	host.send("gsta", nil)
	until(host, "+ses")
	until(guest, "+ses")
	host.c.Close()
	guest.c.Close()
	require.Eventually(t, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return len(l.online) == 0
	}, 3*time.Second, 10*time.Millisecond)
	g, body := snapshot()
	require.Len(t, g.Lobbies, 1)
	require.Equal(t, "playing", g.Lobbies[0].State)
	require.Equal(t, "game-1", g.Lobbies[0].ID)
	require.NotNil(t, g.Lobbies[0].StartedAt)
	require.Equal(t, 2, g.PlayersOnline, "players in a match count as online")
	require.Equal(t, 2, g.PlayersInLobbies)
	for _, name := range []string{"Hoster", "Visitor", "Run It", "stats-host", "127.0.0.1"} {
		require.NotContains(t, string(body), name)
	}

	signBackIn(t, addr, "stats-host", "Hoster")
	g, _ = snapshot()
	require.Empty(t, g.Lobbies, "one player back in the lobby ends the match")
	require.Equal(t, 1, g.PlayersOnline)
}
