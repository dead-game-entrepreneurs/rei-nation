package stats_test

import (
	"context"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/gera"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/nascar04"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/tsbo"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/tsfp"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/nascartest"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/statstest"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// titles builds every registered title as the server does, serving only
// NASCAR 04 (on a random loopback port, returned) so tests can sign in.
func titles(t *testing.T) ([]stats.Title, string) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
	store := statstest.NewStore()
	var out []stats.Title
	for i, d := range []title.Definition{
		nascar04.Definition(), gera.Definition(false), tsfp.Definition("", "", ""), tsbo.Definition(),
	} {
		env := title.Env{Info: d.Info, PublicIP: netip.MustParseAddr("127.0.0.1"), Store: store, Log: quiet}
		rt := d.New(env)
		if i == 0 {
			go func() { done <- aries.Serve(ctx, ln, rt) }()
		}
		reporter, ok := rt.(stats.Reporter)
		require.True(t, ok, "%s does not report stats", d.Info.Key)
		out = append(out, stats.Title{Slug: d.Info.Key, Name: d.Info.Name, Platform: d.Info.Platform, Reporter: reporter})
	}
	return out, ln.Addr().String()
}

func fetch(t *testing.T, titles []stats.Title) (stats.Document, []byte) {
	t.Helper()
	srv := httptest.NewServer(stats.Handler(titles, quiet))
	defer srv.Close()
	res, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.Equal(t, "application/json", res.Header.Get("Content-Type"))
	require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return statstest.Validate(t, body), body
}

func TestEveryTitleAppearsWithNobodyOnline(t *testing.T) {
	list, _ := titles(t)
	doc, _ := fetch(t, list)
	require.Equal(t, "revival-stats/v1", doc.Schema)
	require.Equal(t, "rei-nation", doc.Service)
	require.Len(t, doc.Games, 4)
	want := []struct{ slug, name string }{
		{"nascar04", "NASCAR Thunder 2004"}, {"gera", "GoldenEye: Rogue Agent"},
		{"tsfp", "TimeSplitters: Future Perfect"}, {"tsbo", "The Sims Bustin' Out"},
	}
	for i, g := range doc.Games {
		require.Equal(t, want[i].slug, g.Slug)
		require.Equal(t, want[i].name, g.Name)
		require.Equal(t, "PS2", g.Platform)
		require.Zero(t, g.PlayersOnline, g.Slug)
		require.Zero(t, g.PlayersInLobbies, g.Slug)
		require.NotNil(t, g.Lobbies, g.Slug)
		for _, l := range g.Lobbies {
			require.Zero(t, l.Players, "%s %s", g.Slug, l.ID)
			require.Equal(t, "waiting", l.State)
		}
	}
	// The fixed rooms are visible while empty; Theater lists no games.
	require.Len(t, doc.Games[0].Lobbies, 4)
	require.Empty(t, doc.Games[1].Lobbies)
	require.Empty(t, doc.Games[2].Lobbies)
	require.Len(t, doc.Games[3].Lobbies, 5)
	require.Equal(t, "Veronaville", doc.Games[3].Lobbies[0].Attributes["neighborhood"])

	// A title without a reporter is still listed.
	doc, _ = statstest.Document(t, stats.Title{Slug: "quiet", Name: "Quiet", Platform: "PS2"})
	require.Equal(t, []stats.LobbyJSON{}, doc.Games[0].Lobbies)
}

// signIn creates an account and persona on a fresh NASCAR lobby socket.
func signIn(t *testing.T, addr, account, persona, mail string) nascartest.Client {
	c := nascartest.Dial(t, addr)
	pass := nascartest.EncodePassword(t, "synthetic")
	c.Send("acct", map[string]string{"NAME": account, "PASS": pass, "MAIL": mail})
	c.Expect("acct", nil)
	return enter(t, c, account, persona, pass, true)
}

func enter(t *testing.T, c nascartest.Client, account, persona, pass string, create bool) nascartest.Client {
	c.Send("auth", map[string]string{"NAME": account, "PASS": pass})
	c.Expect("auth", nil)
	if create {
		c.Send("cper", map[string]string{"PERS": persona})
		c.Expect("cper", nil)
	}
	c.Send("pers", map[string]string{"PERS": persona})
	c.Expect("pers", map[string]string{"PERS": persona})
	return c
}

func TestStatsCountPlayersAndRacesWithoutNames(t *testing.T) {
	list, addr := titles(t)
	suffix := strconv.FormatInt(time.Now().UnixNano()%1e6, 10)
	accounts := []string{"StatsHostAcct" + suffix, "StatsGuestAcct" + suffix}
	personas := []string{"Hostp" + suffix, "Guestp" + suffix}
	mails := []string{"host" + suffix + "@example.test", "guest" + suffix + "@example.test"}
	roomName, proposal := "Sunday Cup "+suffix, "Proposal text "+suffix
	host := signIn(t, addr, accounts[0], personas[0], mails[0])
	guest := signIn(t, addr, accounts[1], personas[1], mails[1])

	host.Send("room", map[string]string{"NAME": roomName, "MAX": "8"})
	ident := host.Expect("room", map[string]string{"NAME": roomName}).Fields()["IDENT"]
	host.Send("auxi", map[string]string{"TEXT": proposal})
	host.Expect("auxi", nil)
	guest.Send("move", map[string]string{"IDENT": ident})
	guest.Expect("move", map[string]string{"IDENT": ident})

	doc, body := fetch(t, list)
	nascar := doc.Games[0]
	require.Equal(t, 2, nascar.PlayersOnline)
	require.Equal(t, 2, nascar.PlayersInLobbies)
	created := nascar.Lobbies[len(nascar.Lobbies)-1]
	require.Equal(t, "room-"+ident, created.ID)
	require.Equal(t, 2, created.Players)
	require.Equal(t, 8, *created.MaxPlayers)
	require.Equal(t, true, created.Attributes["player_created"])
	require.Nil(t, created.GameType)
	require.Nil(t, created.StartedAt)

	host.Send("chal", map[string]string{"PERS": personas[1], "HOST": "1"})
	host.Expect("chal", nil)
	guest.Send("chal", map[string]string{"PERS": personas[0]})
	guest.Expect("chal", nil)
	host.Expect("+ses", nil)
	guest.Expect("+ses", nil)
	doc, raceBody := fetch(t, list)
	race := doc.Games[0].Lobbies[len(doc.Games[0].Lobbies)-1]
	require.Equal(t, "playing", race.State)
	require.Equal(t, 2, race.Players)
	require.Equal(t, "Head-to-head", *race.GameType)
	require.NotNil(t, race.StartedAt)

	// A rematch on the same sockets replaces the first race.
	host.Send("chal", map[string]string{"PERS": personas[1], "HOST": "1"})
	host.Expect("chal", nil)
	guest.Send("chal", map[string]string{"PERS": personas[0]})
	guest.Expect("chal", nil)
	host.Expect("+ses", nil)
	guest.Expect("+ses", nil)
	doc, _ = fetch(t, list)
	var races []string
	for _, l := range doc.Games[0].Lobbies {
		if l.State == "playing" {
			races = append(races, l.ID)
		}
	}
	require.Len(t, races, 1, "only the rematch is in progress")
	require.NotEqual(t, race.ID, races[0])

	// The game closes its lobby sockets while racing; the race and its drivers still count.
	host.Conn.Close()
	guest.Conn.Close()
	require.Eventually(t, func() bool {
		doc, _ := fetch(t, list)
		g := doc.Games[0]
		return len(g.Lobbies) == 5 && g.Lobbies[4].State == "playing" && g.PlayersOnline == 2 && g.PlayersInLobbies == 2
	}, 3*time.Second, 20*time.Millisecond, "the created room should close and the race stay listed")

	// A driver back in the lobby ends the race.
	back := enter(t, nascartest.Dial(t, addr), accounts[0], personas[0], nascartest.EncodePassword(t, "synthetic"), false)
	doc, afterBody := fetch(t, list)
	require.Len(t, doc.Games[0].Lobbies, 4)
	require.Equal(t, 1, doc.Games[0].PlayersOnline)
	require.Zero(t, doc.Games[0].PlayersInLobbies)
	// It stays over when that later socket closes too.
	back.Conn.Close()
	require.Eventually(t, func() bool {
		doc, _ = fetch(t, list)
		return doc.Games[0].PlayersOnline == 0
	}, 3*time.Second, 20*time.Millisecond)
	require.Len(t, doc.Games[0].Lobbies, 4)

	private := append(append(append([]string{roomName, proposal, "127.0.0.1"}, accounts...), personas...), mails...)
	for _, b := range [][]byte{body, raceBody, afterBody} {
		statstest.RequireAbsent(t, b, private...)
	}
}

type fixed stats.Snapshot

func (f fixed) Stats(time.Time) stats.Snapshot { return stats.Snapshot(f) }

func TestDocumentKeepsToTheSchema(t *testing.T) {
	long := strings.Repeat("é", 200)
	doc, _ := statstest.Document(t, stats.Title{Slug: "synthetic", Name: "Synthetic", Platform: "PS2", Reporter: fixed{
		PlayersOnline: 1, PlayersInLobbies: 3,
		Lobbies: []stats.Lobby{
			{Playing: true, Players: 2, GameType: long, Map: "  ", Attributes: map[string]any{
				"ok": "yes", "count": 3, "ratio": 0.5, "on": true, "Bad-Key": 1, "nested": map[string]any{}, "nan": math.NaN(),
			}},
			{ID: strings.Repeat("x", 80), MaxPlayers: 4, StartedAt: time.Now()},
		},
	}})
	g := doc.Games[0]
	require.Equal(t, 1, g.PlayersInLobbies, "players in lobbies cannot exceed players online")
	playing, waiting := g.Lobbies[0], g.Lobbies[1]
	require.Equal(t, "playing", playing.State)
	require.Nil(t, playing.StartedAt, "an unknown start encodes as null")
	require.Nil(t, playing.MaxPlayers)
	require.Nil(t, playing.Map)
	require.Equal(t, 128, utf8.RuneCountInString(*playing.GameType))
	require.Equal(t, map[string]any{"ok": "yes", "count": float64(3), "ratio": 0.5, "on": true}, playing.Attributes)
	require.Equal(t, "waiting", waiting.State)
	require.Nil(t, waiting.StartedAt, "only a playing lobby has a start")
	require.Len(t, waiting.ID, 64)
}
