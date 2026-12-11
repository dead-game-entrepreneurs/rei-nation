package nascar04

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// Stats reports races in progress for the public stats document; rooms are
// chat, so their members only count as online.
// A console signs in as one persona, so sessions are counted by persona: its
// lobby socket, its Messenger socket (which stays up while racing) and its
// seat in a race are one session; see docs/games/nascar04/online-map.md#stats.
func (l *lobby) Stats(now time.Time) stats.Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	online, busy := make(map[string]bool), make(map[string]bool)
	for key := range l.online {
		online[key] = true // in a room or not: rooms are chat, races are games
	}
	if l.buddy != nil {
		// The lobby lock comes before the Messenger lock.
		l.buddy.mu.Lock()
		for name := range l.buddy.online {
			online[strings.ToLower(name)] = true
		}
		l.buddy.mu.Unlock()
	}

	var snap stats.Snapshot
	var races []*raceSession
	for _, list := range l.races {
		for _, race := range list {
			if !slices.Contains(races, race) && l.racing(race, now) {
				races = append(races, race)
			}
		}
	}
	slices.SortFunc(races, func(a, b *raceSession) int { return a.seq - b.seq })
	for _, race := range races {
		for _, name := range race.names {
			key := strings.ToLower(name)
			online[key], busy[key] = true, true
		}
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{ID: "race-" + strconv.Itoa(race.seq), Playing: true,
			Players: 2, MaxPlayers: 2, GameType: "Head-to-head", StartedAt: race.started})
	}
	snap.PlayersOnline, snap.PlayersInLobbies = len(online), len(busy)
	return snap
}

// racing reports whether race is still in progress: no result has been
// recorded, no later sign-in or newer race has ended it, and it has not expired.
func (l *lobby) racing(race *raceSession, now time.Time) bool {
	return !race.reported && !race.ended && now.Before(race.expires)
}
