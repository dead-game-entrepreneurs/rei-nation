package nbastreetv3

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rankingRows asks for a list as the disc does and reads the rows it announces.
func rankingRows(t *testing.T, c testClient, ask map[string]string) (header map[string]string, rows []map[string]string) {
	t.Helper()
	f := map[string]string{"CHAN": "6", "CI": "0", "II": "0", "VI": "0", "SEQN": "4", "COLS": "1"}
	for k, v := range ask {
		f[k] = v
	}
	c.send("snap", f)
	reply := until(c, "snap")
	header = reply.Fields()
	require.Zero(t, reply.Code, "snap %v", ask)
	require.Equal(t, []string{f["CHAN"], f["SEQN"]}, []string{header["CHAN"], header["SEQN"]}, "snap %v", ask)
	count, err := strconv.Atoi(header["RANGE"])
	require.NoError(t, err)
	for range count {
		rows = append(rows, until(c, "+snp").Fields())
	}
	return header, rows
}

// The disc reads R with this grammar (0x4defc8) and refuses the list when the counts disagree.
func TestCategoryListMatchesItsCounts(t *testing.T) {
	t.Parallel()
	c := signIn(t, startLobby(t), "host", "Hoster")
	c.send("cate", map[string]string{"VIEW": "main"})
	f := until(c, "cate").Fields()
	parts := strings.Split(f["R"], ",")
	text := func(limit int) {
		require.NotEmpty(t, parts)
		require.NotEmpty(t, parts[0])
		require.LessOrEqual(t, len(parts[0]), limit, parts[0])
		parts = parts[1:]
	}
	number := func() int {
		n, err := strconv.Atoi(parts[0])
		require.NoError(t, err)
		parts = parts[1:]
		return n
	}
	categories, indexes, variations := atoiDefault(f["CC"], 0), 0, 0
	for range categories {
		text(31)
		n := number()
		indexes += n
		for range n {
			text(31)
			v := number()
			for range v {
				text(31)
				assert.Equal(t, variations, number(), "board number")
				for range number() {
					number()
				}
				variations++
			}
		}
	}
	assert.Empty(t, parts, "left after reading every category")
	assert.NotZero(t, categories)
	assert.Equal(t, strconv.Itoa(indexes), f["IC"])
	assert.Equal(t, strconv.Itoa(variations), f["VC"])
}

func TestRankingsShowSavedMatches(t *testing.T) {
	t.Parallel()
	addr := startLobby(t)
	host, guest, report := playMatch(t, addr)
	_, rows := rankingRows(t, host, map[string]string{"START": "0"})
	require.Empty(t, rows, "rows before any result")
	host.send("rank", report)
	until(host, "rank")

	header, rows := rankingRows(t, guest, map[string]string{"START": "0"})
	assert.Equal(t, []string{"5", "Rank", "Name", "Rep", ""},
		[]string{header["CC"], header["COLNAME0"], header["COLNAME1"], header["COLNAME2"], header["COLNAME5"]})
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"1,Hoster,108,1,0", "Hoster", "1", "108", "1"},
		[]string{rows[0]["S"], rows[0]["N"], rows[0]["R"], rows[0]["P"], rows[0]["O"]})
	assert.Equal(t, "2,Visitor,96,0,1", rows[1]["S"])
	// Dunks by best game.
	_, rows = rankingRows(t, guest, map[string]string{"CHAN": "9", "II": "2", "VI": "1", "START": "1", "RANGE": "20"})
	require.Len(t, rows, 1, "rows from the second place")
	assert.Equal(t, "2,Visitor,1,1,1", rows[0]["S"])
	// A place of one's own, by name and by the sign the disc uses for an empty name.
	for _, find := range []string{"$", "Visitor"} {
		_, rows = rankingRows(t, guest, map[string]string{"FIND": find, "RANGE": "1"})
		require.Len(t, rows, 1, "FIND %s", find)
		assert.Equal(t, "2", rows[0]["R"], "FIND %s", find)
	}
	host.c.Close()
	signIn(t, addr, "third", "Bystander")
	_, rows = rankingRows(t, guest, map[string]string{"BUDDIES": "Visitor,Bystander,Nobody,hoster"})
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"Hoster", "Visitor"}, []string{rows[0]["N"], rows[1]["N"]}, "friends")
}

func TestRankingRefusesWhatItDoesNotList(t *testing.T) {
	t.Parallel()
	c := signIn(t, startLobby(t), "host", "Hoster")
	for _, bad := range []map[string]string{
		{"CI": "1"}, {"CI": "-1"}, {"II": "7"}, {"VI": "2"}, {"VI": "x"}, {"CHAN": "5"}, {"CHAN": "10"}, {"SEQN": ""},
	} {
		f := map[string]string{"CHAN": "6", "CI": "0", "II": "0", "VI": "0", "SEQN": "1", "START": "0"}
		for k, v := range bad {
			f[k] = v
		}
		c.send("snap", f)
		reply := until(c, "snap")
		assert.Equal(t, "fail", string(reply.Code[:]), "snap %v", bad)
	}
	for _, ask := range []map[string]string{{"START": "-100"}, {"START": "500"}, {"START": "0", "RANGE": "0"}} {
		_, rows := rankingRows(t, c, ask)
		assert.Empty(t, rows, "%v", ask)
	}
}

func TestOfflineProfileShowsRecord(t *testing.T) {
	t.Parallel()
	addr, l := startLobbyRuntime(t)
	host, guest, report := playMatch(t, addr)
	host.send("rank", report)
	until(host, "rank")
	host.c.Close()
	require.Eventually(t, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.online["hoster"] == nil
	}, 3*time.Second, time.Millisecond)
	const want = "0,1,6c,1,0,0,0,0,0,0,0,0,0,0,0,1f4"
	assert.Equal(t, want, strings.Join(profileSlots(t, guest, "hoster", "STAT"), ","), "gpro STAT")
	guest.send("user", map[string]string{"PERS": "hoster"})
	f := until(guest, "user").Fields()
	assert.Equal(t, []string{"Hoster", want}, []string{f["PERS"], f["STAT"]})
}
