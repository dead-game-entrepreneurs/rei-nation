package nascar04

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRaceStopsCountingWhenReportedOrExpired(t *testing.T) {
	l := &lobby{online: map[string]*player{}}
	now := time.Now()
	race := &raceSession{names: [2]string{"Alpha", "Beta"}, expires: now.Add(time.Hour)}
	require.True(t, l.racing(race, now))
	l.online["alpha"] = &player{race: race}
	require.True(t, l.racing(race, now), "the socket that got +ses can still be open")
	l.online["alpha"] = &player{}
	require.False(t, l.racing(race, now), "a driver back in the lobby on a new socket")
	delete(l.online, "alpha")
	race.reported = true
	require.False(t, l.racing(race, now))
	race.reported = false
	require.False(t, l.racing(race, now.Add(2*time.Hour)))
}
