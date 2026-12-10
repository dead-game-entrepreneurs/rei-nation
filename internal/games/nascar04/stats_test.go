package nascar04

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

func TestRaceLookupAfterRematch(t *testing.T) {
	l := lobby{races: make(map[int64][]*raceSession)}
	host, guest := &player{persona: "Alice", personaID: 1}, &player{persona: "Bob", personaID: 2}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	first := l.startRace(host, guest, now)
	second := l.startRace(host, guest, now)
	require.NotEqual(t, first.when, second.when, "rematch reused an admission timestamp")
	rejoined := &player{personaID: host.personaID}
	require.Same(t, first, l.raceForReport(rejoined, "2026.1.2 3:04:05", now),
		"after reconnect the retail timestamp did not select the first race")
	require.Same(t, second, l.raceForReport(rejoined, strconv.FormatInt(second.when, 10), now),
		"the rematch timestamp did not select the second race")
	require.Nil(t, l.raceForReport(rejoined, "2026.1.2 3:04:05", first.expires), "expired race remained eligible")
}

func TestReportBindsToRaceAndNormalizesReplay(t *testing.T) {
	race := &raceSession{id: "receipt", names: [2]string{"Alice", "Bob"}}
	f := map[string]string{
		"NAME0": "bob", "NAME1": "ALICE", "SET_RANKED": "1",
		"FINISPOS0": "42", "FINISPOS1": "1", "STARTPOS1": "1", "LAPSLED1": "5", "LAPSCOMP1": "5",
		"WHEN": "123", "RACETIME": "2660",
	}
	report, key, ok := parseReport(race, f)
	rows := report.Rows
	require.True(t, ok, "rows=%+v", rows)
	require.Equal(t, "Bob", rows[0].Name)
	require.Equal(t, "Alice", rows[1].Name)
	var total storage.RaceTotals
	total.Add(rows[1], rows[0], 10)
	total.Add(storage.RaceRow{DisconnectTime: 200}, rows[0], 101)
	require.Equal(t, int64(2), total.Starts, "totals=%+v", total)
	require.Equal(t, int64(1), total.Wins, "totals=%+v", total)
	require.Equal(t, int64(1), total.Losses, "totals=%+v", total)
	require.Equal(t, int64(1), total.DNFs, "totals=%+v", total)
	require.Equal(t, int64(-1), total.Streak, "totals=%+v", total)
	require.Equal(t, int64(1), total.Poles, "totals=%+v", total)
	require.Equal(t, int64(5), total.Led, "totals=%+v", total)
	require.Equal(t, int64(1), total.BestFinish, "totals=%+v", total)
	require.Equal(t, int64(1), total.RaceWins, "totals=%+v", total)
	f["NAME0"], f["NAME1"] = "Alice", "Bob"
	_, reversed, ok := parseReport(race, f)
	require.True(t, ok, "reordered player report rejected")
	require.Equal(t, key, reversed, "reordered player report got a new fingerprint")
	f["NAME0"] = "Bob"
	_, _, ok = parseReport(race, f)
	require.False(t, ok, "duplicate persona in malformed guest report accepted")
	f["NAME0"] = "Other"
	_, _, ok = parseReport(race, f)
	require.False(t, ok, "report awarded a result to a nonparticipant")
}

func TestRetailAbortReport(t *testing.T) {
	for _, key := range []string{"DISCTIME", "DISQTIME"} {
		t.Run(key, func(t *testing.T) {
			race := &raceSession{id: "receipt", names: [2]string{"Alice", "Bob"}}
			f := map[string]string{
				"NAME0": "Alice", "NAME1": "Bob", "SET_RANKED": "1", "WHEN": "2026.11.24 10:15:02",
				"SET_TRACKID": "13", "SET_TRACK": "TALLADEGA%b1", "SET_CAUTIONS": "0", "SET_NUMAI": "41",
				"STARTPOS0": "24", "STARTPOS1": "22", key + "0": "0", key + "1": "2345",
			}
			report, fingerprint, ok := parseReport(race, f)
			require.True(t, ok, "abort report: %+v", report)
			require.NotEqual(t, race.id, fingerprint, "abort report: %+v", report)
			require.Nil(t, report.Elapsed, "abort report: %+v", report)
			require.NotNil(t, report.TrackID, "abort report: %+v", report)
			require.Equal(t, int32(13), *report.TrackID, "abort report: %+v", report)
			require.Equal(t, f["SET_TRACK"], report.Track, "abort report: %+v", report)
			require.Equal(t, int64(41), report.Settings["SET_NUMAI"], "abort report: %+v", report)
			var winner, loser storage.RaceTotals
			winner.Add(report.Rows[0], report.Rows[1], 11)
			loser.Add(report.Rows[1], report.Rows[0], 2)
			require.Equal(t, int64(1), winner.Wins, "abort totals: winner=%+v", winner)
			require.Equal(t, int64(1), winner.Top100Wins, "abort totals: winner=%+v", winner)
			require.Equal(t, int64(0), winner.RaceWins, "abort totals: winner=%+v", winner)
			require.Equal(t, int64(0), winner.FinishSamples, "abort totals: winner=%+v", winner)
			require.Equal(t, int64(1), loser.Losses, "abort totals: loser=%+v", loser)
			require.Equal(t, int64(1), loser.DNFs, "abort totals: loser=%+v", loser)
			require.Equal(t, int64(1), loser.Disconnects+loser.Disqualifications, "abort totals: loser=%+v", loser)
			delete(f, key+"1")
			_, _, ok = parseReport(race, f)
			require.False(t, ok, "report with neither finish nor abort accepted")
		})
	}
}
