package gera

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// Stats reports live sessions and Theater's hosted games for the public stats
// document. A session is a logged-in FESL connection, identified by its latest
// key, or a Theater connection whose persona has none; a console holds one
// persona at a time, so each persona counts once. The game's B- attributes are
// not decoded yet; see docs/games/gera/online-map.md#stats.
func (s *server) Stats(time.Time) stats.Snapshot {
	var snap stats.Snapshot
	online := make(map[string]bool)
	s.keysMu.Lock()
	for c, keys := range s.clientKeys {
		// A later login on the same connection supersedes its earlier keys.
		if len(keys) == 0 {
			continue
		}
		if e, ok := s.keys[keys[len(keys)-1]]; ok {
			online[sessionKey(e.id, c)] = true
		}
	}
	s.keysMu.Unlock()

	h := s.theater
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, t := range h.sessions {
		if t.authed {
			online[sessionKey(t.id, c)] = true
		}
	}
	playing := make(map[string]bool)
	ids := make([]int, 0, len(h.games))
	for id := range h.games {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		g := h.games[id]
		players := 1
		playing[personaKey(g.host.personaID)] = true
		for pid, p := range g.players {
			if pid == 1 || !p.entered {
				continue
			}
			players++
			playing[personaKey(p.uid)] = true
		}
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{
			ID: "game-" + strconv.Itoa(g.gid), Players: players, MaxPlayers: g.max,
			// J=C makes Theater refuse joins (theater.go enterGame); O and W admit.
			Attributes: map[string]any{"joinable": g.join != "C"},
		})
	}
	for key := range playing {
		// A host that re-authenticated as another persona leaves a stale copy.
		if online[key] {
			snap.PlayersInLobbies++
		}
	}
	snap.PlayersOnline = len(online)
	return snap
}

func personaKey(id int64) string { return "p" + strconv.FormatInt(id, 10) }

// sessionKey names a session by persona, or by connection before one is chosen.
func sessionKey(id identity, c *aries.Client) string {
	if id.personaID != 0 {
		return personaKey(id.personaID)
	}
	return fmt.Sprintf("c%p", c)
}
