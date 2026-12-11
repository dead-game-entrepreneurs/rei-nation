package tsbo

import (
	"slices"
	"strconv"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// Stats reports live visits for the public stats document; the neighbourhood
// rooms are chat. A console signs in as one persona, so sessions are counted by
// persona; both Sims close their lobby sockets for a visit, so a visit's Sims
// count as online. See docs/games/tsbo/online-map.md#stats.
func (l *lobby) Stats(now time.Time) stats.Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	online, busy := make(map[string]bool), make(map[string]bool)
	for key := range l.online {
		online[key] = true // the neighbourhood rooms are chat; visits are games
	}
	var snap stats.Snapshot
	var visits []*peerSession
	for _, s := range l.sessions {
		if !slices.Contains(visits, s) && visiting(s, now) {
			visits = append(visits, s)
		}
	}
	slices.SortFunc(visits, func(a, b *peerSession) int { return a.id - b.id })
	for _, s := range visits {
		for _, key := range s.personas {
			online[key], busy[key] = true, true
		}
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{ID: "visit-" + strconv.Itoa(s.id), Playing: true,
			Players: 2, MaxPlayers: 2, GameType: "Visit", Attributes: map[string]any{"kind": s.kind}, StartedAt: s.started})
	}
	snap.PlayersOnline, snap.PlayersInLobbies = len(online), len(busy)
	return snap
}

// visiting reports whether s still counts as a visit in progress: neither Sim
// has signed in to the lobby again since its +ses, and it has not expired.
func visiting(s *peerSession, now time.Time) bool {
	return !s.ended && now.Sub(s.started) <= sessionLifetime
}
