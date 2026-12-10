package gera

import (
	"slices"
	"strconv"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// Stats reports signed-in accounts and Theater's hosted games for the public
// stats document. The game's B- attributes are not decoded yet, so mode and
// map stay unknown; see docs/games/gera/online-map.md#stats.
func (s *server) Stats(time.Time) stats.Snapshot {
	var snap stats.Snapshot
	online := make(map[int64]bool)
	// A key with no expiry belongs to a live FESL connection.
	s.keysMu.Lock()
	for _, e := range s.keys {
		if e.expires.IsZero() && e.id.accountID != 0 {
			online[e.id.accountID] = true
		}
	}
	s.keysMu.Unlock()

	h := s.theater
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range h.sessions {
		if t.authed && t.id.accountID != 0 {
			online[t.id.accountID] = true
		}
	}
	playing := make(map[int64]bool)
	ids := make([]int, 0, len(h.games))
	for id := range h.games {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		g := h.games[id]
		players := 1
		playing[g.host.accountID] = true
		for pid, p := range g.players {
			if pid == 1 || !p.entered {
				continue
			}
			players++
			if t := h.sessions[p.writer]; t != nil && t.id.accountID != 0 {
				playing[t.id.accountID] = true
			}
		}
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{
			ID: "game-" + strconv.Itoa(g.gid), Players: players, MaxPlayers: g.max,
			// J=C makes Theater refuse joins (theater.go enterGame); O and W admit.
			Attributes: map[string]any{"joinable": g.join != "C"},
		})
	}
	delete(playing, 0)
	snap.PlayersOnline = len(online)
	snap.PlayersInLobbies = len(playing)
	return snap
}
