package tsbo

import (
	"slices"
	"strconv"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// Stats reports the neighbourhood rooms and live visits for the public stats
// document. Both Sims close their lobby sockets for a visit, so a visit's
// players count as online; see docs/games/tsbo/online-map.md#stats.
func (l *lobby) Stats(now time.Time) stats.Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	online, busy := make(map[int64]bool), make(map[int64]bool)
	for _, p := range l.online {
		if p.account.ID == 0 {
			continue
		}
		online[p.account.ID] = true
		if p.room != nil {
			busy[p.account.ID] = true
		}
	}
	var snap stats.Snapshot
	for _, r := range l.rooms {
		// The neighbourhood names are breakin-in's fixed rooms; players cannot name rooms.
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{ID: "room-" + strconv.Itoa(r.id), Players: len(r.members),
			MaxPlayers: r.limit, Attributes: map[string]any{"neighborhood": r.name}})
	}
	var visits []*peerSession
	for _, s := range l.sessions {
		if !slices.Contains(visits, s) && l.visiting(s, now) {
			visits = append(visits, s)
		}
	}
	slices.SortFunc(visits, func(a, b *peerSession) int { return a.id - b.id })
	for _, s := range visits {
		for _, account := range s.accounts {
			online[account], busy[account] = true, true
		}
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{ID: "visit-" + strconv.Itoa(s.id), Playing: true,
			Players: 2, MaxPlayers: 2, GameType: "Visit", Attributes: map[string]any{"kind": s.kind}, StartedAt: s.started})
	}
	delete(online, 0)
	delete(busy, 0)
	snap.PlayersOnline, snap.PlayersInLobbies = len(online), len(busy)
	return snap
}

// visiting reports whether s still counts as a visit in progress: neither Sim
// has signed in to the lobby again since its +ses, and it has not expired.
func (l *lobby) visiting(s *peerSession, now time.Time) bool {
	if now.Sub(s.started) > sessionLifetime {
		return false
	}
	for i, name := range s.personas {
		if p := l.online[name]; p != nil && p.client != s.clients[i] {
			return false
		}
	}
	return true
}
