package nascar04

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
)

// Stats reports rooms and races in progress for the public stats document.
// Drivers close their lobby sockets while racing and keep Messenger, so both
// count towards players online; see docs/games/nascar04/online-map.md#stats.
func (l *lobby) Stats(now time.Time) stats.Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	online, busy := make(map[int64]bool), make(map[int64]bool)
	for _, p := range l.online {
		online[p.account.ID] = true
		if p.room != nil {
			busy[p.account.ID] = true
		}
	}
	if l.buddy != nil {
		// The lobby lock comes before the Messenger lock.
		l.buddy.mu.Lock()
		for _, user := range l.buddy.online {
			if user.owner != nil {
				online[user.owner.account.ID] = true
			}
		}
		l.buddy.mu.Unlock()
	}

	var snap stats.Snapshot
	rooms := make([]*room, 0, len(l.rooms))
	for _, r := range l.rooms {
		rooms = append(rooms, r)
	}
	slices.SortFunc(rooms, func(a, b *room) int { return a.id - b.id })
	for _, r := range rooms {
		// Room names are omitted: players name the rooms they create.
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{ID: "room-" + strconv.Itoa(r.id), Players: len(r.members),
			MaxPlayers: r.limit, Attributes: map[string]any{"player_created": !r.permanent}})
	}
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
		for _, account := range race.accounts {
			online[account], busy[account] = true, true
		}
		snap.Lobbies = append(snap.Lobbies, stats.Lobby{ID: "race-" + strconv.Itoa(race.seq), Playing: true,
			Players: 2, MaxPlayers: 2, GameType: "Head-to-head", StartedAt: race.started})
	}
	delete(online, 0)
	delete(busy, 0)
	snap.PlayersOnline, snap.PlayersInLobbies = len(online), len(busy)
	return snap
}

// racing reports whether race is still in progress: no result has been
// recorded, it has not expired, and neither driver is back in the lobby on a
// later session (a reconnect to report, or a newer race).
func (l *lobby) racing(race *raceSession, now time.Time) bool {
	if race.reported || !now.Before(race.expires) {
		return false
	}
	for _, name := range race.names {
		if p := l.online[strings.ToLower(name)]; p != nil && p.race != race {
			return false
		}
	}
	return true
}
