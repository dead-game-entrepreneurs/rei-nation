package tsfp

import (
	"slices"
	"strconv"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// Stats reports signed-in accounts and Theater's hosted games for the public
// stats document. Which B- attributes carry the mode and map is not known, so
// they stay out; see docs/games/tsfp/online-map.md#stats.
func (f *fesl) Stats(time.Time) stats.Snapshot {
	var snap stats.Snapshot
	accounts := make(map[int64]bool)
	f.mu.Lock()
	for _, s := range f.clients {
		if s.account != 0 {
			accounts[s.account] = true
		}
	}
	f.mu.Unlock()
	snap.PlayersOnline = len(accounts)

	t := f.theater
	t.mu.Lock()
	defer t.mu.Unlock()
	playing := make(map[int64]bool)
	ids := make([]int, 0, len(t.games))
	for id := range t.games {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		g := t.games[id]
		players := 1
		playing[g.host.ID] = true
		for pid, p := range g.players {
			if pid != 1 && p.active {
				players++
				playing[p.persona.ID] = true
			}
		}
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{
			ID: "game-" + strconv.Itoa(g.id), Players: players, MaxPlayers: g.playerLimit(),
			// J=C makes Theater refuse joins (theater.go join); O and W admit.
			Attributes: map[string]any{"joinable": g.join != "C"},
		})
	}
	// Theater knows personas, not accounts; each signed-in account plays as one persona.
	snap.PlayersInLobbies = min(len(playing), snap.PlayersOnline)
	return snap
}
