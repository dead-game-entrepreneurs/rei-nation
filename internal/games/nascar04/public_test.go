package nascar04

import (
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
