package nascar04

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRaceStopsCountingWhenReportedEndedOrExpired(t *testing.T) {
	l := &lobby{}
	now := time.Now()
	race := &raceSession{names: [2]string{"Alpha", "Beta"}, expires: now.Add(time.Hour)}
	require.True(t, l.racing(race, now))
	require.False(t, l.racing(race, now.Add(2*time.Hour)))
	race.reported = true
	require.False(t, l.racing(race, now))
	race.reported, race.ended = false, true
	require.False(t, l.racing(race, now))
}

func TestEndedRaceStillMatchesADelayedResult(t *testing.T) {
	l := &lobby{races: map[int64][]*raceSession{}}
	a, b := &player{persona: "Alpha", personaID: 1}, &player{persona: "Beta", personaID: 2}
	now := time.Now()
	race := l.startRace(a, b, now)
	// A rematch ends the first race for stats; its result can still arrive.
	rematch := l.startRace(a, b, now)
	require.True(t, race.ended)
	require.False(t, l.racing(race, now))
	require.True(t, l.racing(rematch, now))
	require.Same(t, race, l.raceForReport(&player{personaID: 1}, strconv.FormatInt(race.when, 10), now))
}
