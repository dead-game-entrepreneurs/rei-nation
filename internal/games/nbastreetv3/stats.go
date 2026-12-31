package nbastreetv3

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// matchLifetime ends a match in the stats when neither player signs in again.
const matchLifetime = 2 * time.Hour

var modeNames = [...]string{worldChallenge: "World Challenge", nbaChallenge: "NBA Challenge", exhibition: "Exhibition"}

// Stats reports waiting games and matches in progress. Courts are chat. Both players close
// their lobby sockets for a match, so sessions are counted by persona.
func (l *lobby) Stats(now time.Time) stats.Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	online, busy := make(map[string]bool), make(map[string]bool)
	for key := range l.online {
		online[key] = true
	}
	var snap stats.Snapshot
	for _, g := range l.openGames() {
		for _, m := range g.members {
			busy[strings.ToLower(m.p.persona)] = true
		}
		snap.Lobbies = append(snap.Lobbies, statsLobby(g.id, g.params, len(g.members), g.maxSize))
	}
	var playing []*startedMatch
	for _, m := range l.started {
		if !m.ended && now.Sub(time.Unix(m.when, 0)) <= matchLifetime && !slices.Contains(playing, m) {
			playing = append(playing, m)
		}
	}
	slices.SortFunc(playing, func(a, b *startedMatch) int { return a.id - b.id })
	for _, m := range playing {
		for _, name := range m.names {
			key := strings.ToLower(name)
			online[key], busy[key] = true, true
		}
		entry := statsLobby(m.id, m.params, 2, 2)
		entry.Playing, entry.StartedAt = true, time.Unix(m.when, 0)
		snap.Lobbies = append(snap.Lobbies, entry)
	}
	snap.PlayersOnline, snap.PlayersInLobbies = len(online), len(busy)
	return snap
}

func statsLobby(id int, params string, players, limit int) stats.Lobby {
	kind, mode := gameKind(params)
	entry := stats.Lobby{ID: "game-" + strconv.Itoa(id), Players: players, MaxPlayers: limit,
		Attributes: map[string]any{"dunk_contest": kind == dunkContest}}
	if mode >= 0 && mode < len(modeNames) {
		entry.GameType = modeNames[mode]
	}
	return entry
}
