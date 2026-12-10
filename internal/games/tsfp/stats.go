package tsfp

import (
	"slices"
	"strconv"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// Stats reports live sessions and Theater's hosted games for the public stats
// document. A session is a FESL connection signed in to an account; one in a
// hosted game is in a lobby. Which B- attributes carry the mode and map is not
// known, so they stay out; see docs/games/tsfp/online-map.md#stats.
func (f *fesl) Stats(time.Time) stats.Snapshot {
	var snap stats.Snapshot
	var personas []int64
	f.mu.Lock()
	for _, s := range f.clients {
		if s.account != 0 {
			snap.PlayersOnline++
			personas = append(personas, s.persona.ID)
		}
	}
	f.mu.Unlock()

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
	// Theater knows personas: a FESL session counts when its persona is in a game.
	for _, id := range personas {
		if id != 0 && playing[id] {
			snap.PlayersInLobbies++
		}
	}
	return snap
}
