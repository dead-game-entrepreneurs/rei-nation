package tsfp

import (
	"io"
	"log/slog"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/statstest"
)

func TestStatsReportTheaterGamesWithoutNames(t *testing.T) {
	f := Definition("", "", "").New(title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*fesl)
	// Three signed-in FESL sessions: the host and guest personas, and a second
	// console on the host's account that stays out of Theater.
	for i, persona := range []storage.Persona{{ID: 1, Name: "HostPersona"}, {ID: 2, Name: "GuestPersona"}, {ID: 3, Name: "Idle"}} {
		s := &feslSession{}
		f.clients[&aries.Client{}] = s
		f.setAccount(s, []int64{11, 12, 11}[i])
		f.setPersona(s, persona)
	}
	ln := loopbackListener(t)
	runListener(t, ln, f.theater)
	host, guest := dialWire(t, ln), dialWire(t, ln)
	for i, c := range []testWire{host, guest} {
		name := []string{"HostPersona", "GuestPersona"}[i]
		key := f.keys.issue(storage.Persona{ID: int64(i + 1), Name: name})
		c.send("CONN", "TID", "1")
		c.expect("CONN", "PROT", "2")
		c.send("USER", "TID", "2", "LKEY", key)
		c.expect("USER", "NAME", name)
	}
	host.send("CGAM", "TID", "3", "LID", "1", "NAME", "Future Lounge", "MAX-PLAYERS", "4", "B-HOST", "HostPersona")
	gid := host.expect("CGAM", "MAX-PLAYERS", "4")["GID"]
	host.send("EGAM", "TID", "4", "LID", "1", "GID", gid)
	host.expect("EGAM", "TID", "4")
	host.expect("EGRQ", "PID", "1")
	host.send("EGRS", "PID", "1", "ALLOWED", "1")
	host.expect("EGEG", "PID", "1")
	host.send("PENT", "PID", "1", "TID", "5")
	host.expect("PENT", "PID", "1")
	guest.send("EGAM", "TID", "3", "LID", "1", "GID", gid)
	guest.expect("EGAM", "TID", "3")
	pid := host.expect("EGRQ", "UID", "2")["PID"]
	host.send("EGRS", "PID", pid, "ALLOWED", "1")
	guest.expect("EGEG", "PID", pid)

	snapshot := func() (stats.Game, []byte) {
		doc, body := statstest.Document(t, stats.Title{Slug: "tsfp", Name: "TimeSplitters: Future Perfect", Platform: "PS2", Reporter: f})
		return doc.Games[0], body
	}
	g, before := snapshot()
	require.Equal(t, 3, g.PlayersOnline, "one session per connected console")
	require.Equal(t, 1, g.PlayersInLobbies, "the host's self-join is not a second player")
	require.Len(t, g.Lobbies, 1)
	require.Equal(t, "game-"+gid, g.Lobbies[0].ID)
	require.Equal(t, 1, g.Lobbies[0].Players)
	require.Equal(t, 4, *g.Lobbies[0].MaxPlayers)
	require.Equal(t, map[string]any{"joinable": true}, g.Lobbies[0].Attributes)

	host.send("PENT", "PID", pid, "TID", "6")
	host.expect("PENT", "PID", pid)
	g, after := snapshot()
	require.Equal(t, 2, g.PlayersInLobbies)
	require.Equal(t, 2, g.Lobbies[0].Players)
	for _, body := range [][]byte{before, after} {
		statstest.RequireAbsent(t, body, "Future Lounge", "HostPersona", "GuestPersona", "127.0.0.1")
	}
}
