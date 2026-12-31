package nbastreetv3

import (
	"errors"
	"maps"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

func until(c testClient, tag string) aries.Frame {
	c.t.Helper()
	for {
		if f := c.expect("", nil); f.Tag == tag {
			return f
		}
	}
}

// startMatch signs two players in, starts a game and returns the report the disc would send.
func startMatch(t *testing.T, addr string) (host, guest testClient, report map[string]string) {
	t.Helper()
	host, guest = signIn(t, addr, "host", "Hoster"), signIn(t, addr, "guest", "Visitor")
	host.send("gcre", map[string]string{"NAME": "Run It", "MINSIZE": "2", "MAXSIZE": "2"})
	until(host, "+gam")
	guest.send("gqwk", map[string]string{"OPTIMATCH": "1"})
	until(guest, "gqwk")
	host.send("gsta", nil)
	when, err := strconv.ParseInt(until(host, "+ses").Fields()["WHEN"], 10, 64)
	require.NoError(t, err)
	until(guest, "+ses")
	report = map[string]string{
		"WHEN": time.Unix(when, 0).UTC().Format("2006.1.2 15:04:05"), "GAMEMODE": "0", "GAMETYPE": "0",
		"WINSCORE": "21", "TEAM0SCR": "21", "TEAM1SCR": "15", "DISC0": "0", "DISC1": "0", "REPT": "Hoster",
		"NAME0": "Hoster", "SCORE0": "21", "STEALS0": "3", "TRICKPT0": "4000", "DUNK0": "5", "BLOCK0": "1", "GAMEBRK0": "2", "REBOUND0": "18",
		"NAME1": "Visitor", "SCORE1": "15", "STEALS1": "0", "TRICKPT1": "10", "DUNK1": "1", "BLOCK1": "0", "GAMEBRK1": "0", "REBOUND1": "7",
	}
	return host, guest, report
}

// playMatch also closes both sockets as the clients do and signs both players back in.
func playMatch(t *testing.T, addr string) (host, guest testClient, report map[string]string) {
	t.Helper()
	host, guest, report = startMatch(t, addr)
	host.c.Close()
	guest.c.Close()
	return signBackIn(t, addr, "host", "Hoster"), signBackIn(t, addr, "guest", "Visitor"), report
}

func signBackIn(t *testing.T, addr, account, persona string) testClient {
	t.Helper()
	c := dial(t, addr)
	c.send("auth", map[string]string{"NAME": account, "PASS": testPassword})
	c.expect("auth", nil)
	c.send("pers", map[string]string{"PERS": persona})
	c.expect("pers", nil)
	return c
}

// profileSlots reads a hex list the way the disc does.
func profileSlots(t *testing.T, c testClient, persona, field string) []string {
	t.Helper()
	c.send("gpro", map[string]string{"PERS": persona})
	return strings.Split(until(c, "gpro").Fields()[field], ",")
}

func TestMatchReportCountsOnce(t *testing.T) {
	t.Parallel()
	addr := startLobby(t)
	host, guest, report := playMatch(t, addr)
	host.send("rank", report)
	until(host, "rank")
	report["REPT"] = "Visitor"
	guest.send("rank", report)
	until(guest, "rank")
	stat := strings.Join(profileSlots(t, guest, "Hoster", "STAT"), ",")
	assert.Equal(t, "0,1,6c,1,0,0,0,0,0,0,0,0,0,0,0,1f4", stat, "winner")
	stat = strings.Join(profileSlots(t, guest, "Visitor", "STAT"), ",")
	assert.Equal(t, "0,1,60,0,1,0,0,0,0,0,0,0,0,0,0,64", stat, "loser")
	info := profileSlots(t, guest, "Hoster", "INFO")
	require.Len(t, info, infoSlots)
	for slot, want := range map[int]string{2: "3", 3: "3", 4: "fa0", 5: "fa0", 7: "5", 8: "5", 11: "1", 13: "2", 19: "12", 20: "12"} {
		assert.Equal(t, want, info[slot], "INFO slot %d", slot)
	}
}

// The user profile and the court player card do not read gpro.
func TestRecordReachesPlayerScreens(t *testing.T) {
	t.Parallel()
	host, guest, report := playMatch(t, startLobby(t))
	guest.send("move", map[string]string{"IDENT": "2"})
	require.Equal(t, "0,0,64,0,0,0,0,0,0,0,0,0,0,0,0,0", until(guest, "+usr").Fields()["S"], "S before the report")
	host.send("rank", report)
	until(host, "rank")
	lostRecord := "0,1,60,0,1,0,0,0,0,0,0,0,0,0,0,64"
	f := until(guest, "+usr").Fields()
	assert.Equal(t, []string{"Visitor", lostRecord}, []string{f["N"], f["S"]}, "court record")
	guest.send("user", map[string]string{"PERS": "Hoster"})
	assert.Equal(t, "0,1,6c,1,0,0,0,0,0,0,0,0,0,0,0,1f4", until(guest, "user").Fields()["STAT"], "winner profile")
	guest.send("pers", map[string]string{"PERS": "Visitor"})
	until(guest, "pers")
	guest.send("user", map[string]string{"PERS": "Visitor"})
	loser := until(guest, "user").Fields()
	assert.Equal(t, "2", loser["RANK"])
	assert.Equal(t, lostRecord, loser["STAT"], "record after signing in again")
}

// Neither report is answered before the save, so both players then see the new totals.
func TestReportIsAnsweredAfterTheSave(t *testing.T) {
	t.Parallel()
	addr, l := startLobbyRuntime(t)
	host, guest, report := playMatch(t, addr)
	saving, release := make(chan struct{}), make(chan struct{})
	hook := func() error {
		close(saving)
		<-release
		return nil
	}
	l.env.Store.(*testStore).saveMatch.Store(&hook)
	host.send("rank", report)
	<-saving
	guest.send("rank", report)
	guest.c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	f, err := aries.Read(guest.c)
	for err == nil && f.Tag == "~png" {
		f, err = aries.Read(guest.c)
	}
	close(release)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded, "the second report was answered with %s during the save", f.Tag)
	for _, c := range []testClient{host, guest} {
		until(c, "rank")
		for _, persona := range []string{"Hoster", "Visitor"} {
			assert.Equal(t, "1", profileSlots(t, c, persona, "STAT")[1], "games of %s after the reply", persona)
		}
	}
}

// A failed save counts for nobody, and the other player's report still saves the match.
func TestSecondReportRecoversAFailedSave(t *testing.T) {
	t.Parallel()
	addr, l := startLobbyRuntime(t)
	host, guest, report := playMatch(t, addr)
	store := l.env.Store.(*testStore)
	hook := func() error { return errors.New("disk full") }
	store.saveMatch.Store(&hook)
	host.send("rank", report)
	until(host, "rank")
	for _, persona := range []string{"Hoster", "Visitor"} {
		require.Equal(t, "0", profileSlots(t, host, persona, "STAT")[1], persona)
	}
	store.saveMatch.Store(nil)
	for _, c := range []testClient{guest, host} {
		c.send("rank", report)
		until(c, "rank")
	}
	for _, persona := range []string{"Hoster", "Visitor"} {
		require.Equal(t, "1", profileSlots(t, host, persona, "STAT")[1], persona)
	}
}

// A save can work while its answer is lost. The other player's report must not count it again.
func TestLostSaveAnswerCountsOnce(t *testing.T) {
	t.Parallel()
	addr, l := startLobbyRuntime(t)
	host, guest, report := playMatch(t, addr)
	l.env.Store.(*testStore).loseAnswer.Store(true)
	for _, c := range []testClient{host, guest, host} {
		c.send("rank", report)
		until(c, "rank")
	}
	stat := strings.Join(profileSlots(t, guest, "Hoster", "STAT"), ",")
	require.Equal(t, "0,1,6c,1,0,0,0,0,0,0,0,0,0,0,0,1f4", stat, "winner")
	stat = strings.Join(profileSlots(t, guest, "Visitor", "STAT"), ",")
	require.Equal(t, "0,1,60,0,1,0,0,0,0,0,0,0,0,0,0,64", stat, "loser")
	l.mu.Lock()
	defer l.mu.Unlock()
	require.Equal(t, "0,1,6c,1,0,0,0,0,0,0,0,0,0,0,0,1f4", l.online["hoster"].record, "the lobby's copy")
}

// A report from the pair's previous match must not decide the current one.
func TestReportOfAnotherMatchIsIgnored(t *testing.T) {
	t.Parallel()
	host, guest, report := playMatch(t, startLobby(t))
	old := maps.Clone(report)
	old["WHEN"], old["SCORE0"], old["SCORE1"] = "2005.2.8 12:00:00", "15", "21"
	host.send("rank", old)
	until(host, "rank")
	require.Equal(t, "0", profileSlots(t, host, "Hoster", "STAT")[1], "games after the old report")
	guest.send("rank", report)
	until(guest, "rank")
	require.Equal(t, []string{"1", "6c", "1"}, profileSlots(t, guest, "Hoster", "STAT")[1:4])
}

func TestRepeatedStartKeepsTheSavedResult(t *testing.T) {
	t.Parallel()
	host, guest, report := startMatch(t, startLobby(t))
	host.send("rank", report)
	until(host, "rank")
	host.send("gsta", nil)
	require.Equal(t, "1", until(host, "gsta").Fields()["IDENT"])
	guest.send("rank", report)
	until(guest, "rank")
	require.Equal(t, "1", profileSlots(t, guest, "Hoster", "STAT")[1])
}

func TestMatchReportOutcomes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change      map[string]string
		host, guest string // STAT slots 1 to 15.
	}{
		"NBA challenge": {map[string]string{"GAMEMODE": "1", "SCORE0": "3", "SCORE1": "21"},
			"1,64,0,0,0,0,0,0,0,0,0,0,1,0,0", "1,64,0,0,0,0,0,0,0,0,0,1,0,0,0"},
		"exhibition dunk contest": {map[string]string{"GAMEMODE": "2", "GAMETYPE": "1", "WINSCORE": "", "STEALS0": "", "STEALS1": ""},
			"1,64,0,0,0,0,0,0,1,0,0,0,0,0,0", "1,64,0,0,0,0,0,0,0,1,0,0,0,0,0"},
		"World Challenge dunk contest": {map[string]string{"GAMETYPE": "1", "WINSCORE": "", "STEALS0": "", "STEALS1": ""},
			"1,64,0,0,0,0,0,0,1,0,0,0,0,0,0", "1,64,0,0,0,0,0,0,0,1,0,0,0,0,0"},
		"disconnect": {map[string]string{"SCORE0": "12", "SCORE1": "9", "DISC1": "1"},
			"1,64,0,0,0,0,0,0,0,0,0,0,0,0,0", "1,64,0,0,0,1,0,0,0,0,0,0,0,0,0"},
		"quit while ahead": {map[string]string{"SCORE0": "12", "SCORE1": "9", "DISC0": "2"},
			"1,60,0,1,0,0,1,0,0,0,0,0,0,0,0", "1,6c,1,0,0,0,0,0,0,0,0,0,0,0,1f4"},
		"quit an exhibition": {map[string]string{"GAMEMODE": "2", "SCORE0": "12", "SCORE1": "9", "DISC1": "2"},
			"1,64,0,0,0,0,0,0,1,0,0,0,0,0,0", "1,64,0,0,0,0,1,0,0,1,0,0,0,0,0"},
		"players in the other order": {map[string]string{"NAME0": "Visitor", "NAME1": "Hoster"},
			"1,60,0,1,0,0,0,0,0,0,0,0,0,0,64", "1,6c,1,0,0,0,0,0,0,0,0,0,0,0,1f4"},
		"other opponent": {map[string]string{"NAME1": "Nobody"},
			"0,64,0,0,0,0,0,0,0,0,0,0,0,0,0", "0,64,0,0,0,0,0,0,0,0,0,0,0,0,0"},
		"same player twice": {map[string]string{"NAME1": "Hoster"},
			"0,64,0,0,0,0,0,0,0,0,0,0,0,0,0", "0,64,0,0,0,0,0,0,0,0,0,0,0,0,0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			host, _, report := playMatch(t, startLobby(t))
			maps.Copy(report, tc.change)
			host.send("rank", report)
			until(host, "rank")
			for persona, want := range map[string]string{"Hoster": tc.host, "Visitor": tc.guest} {
				assert.Equal(t, want, strings.Join(profileSlots(t, host, persona, "STAT")[1:], ","), "%s STAT", persona)
			}
		})
	}
}

func TestRepChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		own, other int
		o          outcome
		want       int
	}{
		{100, 100, won, 108}, {300, 100, won, 303}, {100, 1000, won, 180}, {1, 500, won, 101}, {9999, 9999, won, 9999},
		{100, 100, lost, 96}, {300, 100, forfeited, 288}, {100, 1000, lost, 99}, {3000, 1, lost, 2900}, {2, 2, lost, 1},
		{100, 100, disconnected, 100}, {100, 100, undecided, 100},
	} {
		assert.Equal(t, tc.want, repAfter(tc.own, tc.other, tc.o), "Rep %d against %d with outcome %d", tc.own, tc.other, tc.o)
	}
}

// The client reads STAT in the cbal reply, and keeps its own count after ccrt.
func TestUploadsSpendStreetPoints(t *testing.T) {
	t.Parallel()
	host, _, report := playMatch(t, startLobby(t))
	host.send("rank", report)
	until(host, "rank")
	record := func(want string) {
		t.Helper()
		s := profileSlots(t, host, "Hoster", "STAT")
		assert.Equal(t, want, s[2]+" "+s[15], "Rep and Street Points")
	}
	host.sendFrame(aries.Frame{Tag: "cbal", Body: "BVER=1\nBNEW=0\nCOST=200"})
	s := until(host, "cbal").Fields()["STAT"]
	assert.True(t, strings.HasSuffix(s, ",12c"), "STAT after spending 200 of 500: %s", s)
	host.sendFrame(aries.Frame{Tag: "ccrt", Body: "COURT=1\nCOST=50"})
	until(host, "ccrt")
	record("6c fa")
	host.sendFrame(aries.Frame{Tag: "cbal", Body: "BVER=1\nBNEW=0\nCOST=-900"})
	until(host, "cbal")
	record("6c fa")
	host.sendFrame(aries.Frame{Tag: "ccrt", Body: "COURT=1\nCOST=900"})
	until(host, "ccrt")
	record("6c 0")
	host.sendFrame(aries.Frame{Tag: "cbal", Body: "BVER=1\nBNEW=1\nCOST=0"})
	until(host, "cbal")
	record("64 0")
}

func TestReportWithoutMatchIsIgnored(t *testing.T) {
	t.Parallel()
	addr := startLobby(t)
	_, _, report := playMatch(t, addr)
	stranger := signIn(t, addr, "stranger", "Stranger")
	stranger.send("rank", report)
	until(stranger, "rank")
	require.Equal(t, "0", profileSlots(t, stranger, "Hoster", "STAT")[1], "a stranger's report")
}

// The client sends ctbk after every match and gives up on the lobby without a reply.
func TestUploadsAreAnswered(t *testing.T) {
	t.Parallel()
	c := signIn(t, startLobby(t), "host", "Hoster")
	c.sendFrame(aries.Frame{Tag: "ctbk", Body: "TRCKBK=1,2,ff"})
	c.expect("ctbk", nil)
	c.sendFrame(aries.Frame{Tag: "ctms", Body: "TEAMS=5,6,7"})
	c.expect("ctms", nil)
	c.sendFrame(aries.Frame{Tag: "cbal", Body: "BVER=1\nATTR0=40\nATTR9=7"})
	c.expect("cbal", map[string]string{"TEAMS": "5,6,7"})
	info := profileSlots(t, c, "Hoster", "INFO")
	require.Equal(t, []string{"28", "7"}, []string{info[135], info[144]}, "attributes")
}
