package nbastreetv3

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/ssl2/ssl2test"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// Synthetic SSC2 encoding of "pass" from the upstream codec test.
const testPassword = "~Kbx&4f|xq>a[zLz0Z%7F%25Rs9[He@ydyVb"

type testStore struct {
	mu       sync.Mutex
	accounts map[string]storage.Account
	personas map[string]testPersona
	texts    map[string]string
	numbers  map[string]int
	social   testSocial
	// saveMatch, when set, runs before each match is saved and can refuse it.
	saveMatch atomic.Pointer[func() error]
	// loseAnswer makes the next match save report an error although it worked.
	loseAnswer atomic.Bool
	noMailbox  atomic.Bool
	noBuddies  atomic.Bool
}

type testPersona struct {
	owner int64
	storage.Persona
}

func newTestStore() *testStore {
	return &testStore{accounts: make(map[string]storage.Account), personas: make(map[string]testPersona),
		texts: make(map[string]string), numbers: make(map[string]int)}
}

func (s *testStore) CreateAccount(_ context.Context, a storage.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.ToLower(a.Name)
	if _, exists := s.accounts[key]; exists {
		return storage.ErrConflict
	}
	a.ID = int64(len(s.accounts)) + 1
	s.accounts[key] = a
	return nil
}

func (s *testStore) Account(_ context.Context, name string) (storage.Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(name)]
	return a, ok, nil
}

func (s *testStore) CreatePersona(_ context.Context, account int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.personas[strings.ToLower(name)]; exists {
		return storage.ErrConflict
	}
	s.personas[strings.ToLower(name)] = testPersona{owner: account, Persona: storage.Persona{ID: int64(len(s.personas)) + 1, Name: name}}
	return nil
}

func (s *testStore) Personas(_ context.Context, account int64) ([]storage.Persona, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []storage.Persona
	for _, persona := range s.personas {
		if persona.owner == account {
			out = append(out, persona.Persona)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *testStore) UpdateStats(_ context.Context, title string, persona int64, updates []storage.StatUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range updates {
		key := title + "/" + strconv.FormatInt(persona, 10) + "/" + u.Key
		if u.Text != nil {
			s.texts[key] = *u.Text
		}
		n, err := strconv.Atoi(u.Value)
		if err != nil {
			return err
		}
		if u.Add {
			n += s.numbers[key]
		}
		s.numbers[key] = n
	}
	return nil
}

func (s *testStore) UpdateMatchStats(ctx context.Context, title, match string, players []storage.PersonaUpdates) error {
	if hook := s.saveMatch.Load(); hook != nil {
		if err := (*hook)(); err != nil {
			return err
		}
	}
	for _, p := range players {
		key := title + "/" + strconv.FormatInt(p.Persona, 10) + "/last_match"
		s.mu.Lock()
		saved := s.texts[key] == match
		s.texts[key] = match
		s.mu.Unlock()
		if saved {
			return storage.ErrMatchSaved
		}
		if err := s.UpdateStats(ctx, title, p.Persona, p.Updates); err != nil {
			return err
		}
	}
	if s.loseAnswer.CompareAndSwap(true, false) {
		return errors.New("connection lost")
	}
	return nil
}

func (s *testStore) PersonaStats(_ context.Context, title string, persona int64, keys []string) (string, []storage.StatValue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	values := make([]storage.StatValue, len(keys))
	for i, k := range keys {
		key := title + "/" + strconv.FormatInt(persona, 10) + "/" + k
		values[i] = storage.StatValue{Key: k, Value: strconv.Itoa(s.numbers[key]) + ".0000", Text: s.texts[key]}
		for _, row := range s.board(title, k) {
			if row.PersonaID == persona {
				values[i].Rank = row.Rank
			}
		}
	}
	return "", values, nil
}

func (s *testStore) TopStats(_ context.Context, title, key string, first, count int, extra []string) ([]storage.StatRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := s.board(title, key)
	rows = rows[min(first-1, len(rows)):min(first-1+count, len(rows))]
	for i := range rows {
		for _, k := range extra {
			n := s.numbers[title+"/"+strconv.FormatInt(rows[i].PersonaID, 10)+"/"+k]
			rows[i].Extra = append(rows[i].Extra, storage.StatValue{Key: k, Value: strconv.Itoa(n) + ".0000"})
		}
	}
	return rows, nil
}

// board sorts everyone with the stat as Postgres does. It is called with mu.
func (s *testStore) board(title, key string) []storage.StatRow {
	var rows []storage.StatRow
	for _, p := range s.personas {
		if n, ok := s.numbers[title+"/"+strconv.FormatInt(p.ID, 10)+"/"+key]; ok {
			rows = append(rows, storage.StatRow{PersonaID: p.ID, Name: p.Name,
				StatValue: storage.StatValue{Key: key, Value: strconv.Itoa(n) + ".0000"}})
		}
	}
	number := func(r storage.StatRow) int { return atoiDefault(wholeNumber(r.Value), 0) }
	sort.Slice(rows, func(i, j int) bool {
		if a, b := number(rows[i]), number(rows[j]); a != b {
			return a > b
		}
		return rows[i].PersonaID < rows[j].PersonaID
	})
	for i := range rows {
		rows[i].Rank = int64(i + 1)
		if i > 0 && rows[i].Value == rows[i-1].Value {
			rows[i].Rank = rows[i-1].Rank
		}
	}
	return rows
}

func (s *testStore) PersonaByName(_ context.Context, name string) (storage.Persona, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.personas[strings.ToLower(name)]
	return p.Persona, ok, nil
}

type testClient struct {
	t *testing.T
	c net.Conn
}

func startLobby(t *testing.T) string {
	t.Helper()
	addr, _ := startLobbyRuntime(t)
	return addr
}

func startLobbyRuntime(t *testing.T) (string, *lobby) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	h := Definition().New(title.Env{
		PublicIP: netip.MustParseAddr("127.0.0.1"), Info: Definition().Info, Store: newTestStore(),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	done := make(chan error, 1)
	go func() { done <- aries.Serve(ctx, ln, h) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
	return ln.Addr().String(), h.(*lobby)
}

func dial(t *testing.T, addr string) testClient {
	c, err := net.DialTimeout("tcp4", addr, 3*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	return testClient{t, c}
}

func (c testClient) send(tag string, f map[string]string) {
	c.t.Helper()
	c.sendFrame(aries.Reply(tag, f))
}

func (c testClient) sendFrame(f aries.Frame) {
	c.t.Helper()
	c.c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	require.NoError(c.t, f.Write(c.c))
}

// read skips the server's ~png heartbeat, which bcrypt under -race can outlast.
func (c testClient) read() (aries.Frame, error) {
	c.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		f, err := aries.Read(c.c)
		if err != nil || f.Tag != "~png" {
			return f, err
		}
	}
}

// expect returns the next frame and fails unless it is tag with the given fields.
// An empty tag accepts any command.
func (c testClient) expect(tag string, fields map[string]string) aries.Frame {
	c.t.Helper()
	f, err := c.read()
	require.NoError(c.t, err, "waiting for %s", tag)
	name := f.Tag
	if f.Code != [4]byte{} {
		name += string(f.Code[:])
	}
	if tag != "" {
		require.Equal(c.t, tag, name)
	}
	got := f.Fields()
	for k, v := range fields {
		require.Equal(c.t, v, got[k], "%s %s", tag, k)
	}
	return f
}

func TestStartupMatchesRetailOrder(t *testing.T) {
	c := dial(t, startLobby(t))
	c.send("@tic", map[string]string{"TIC": "RC4+MD5-V2"})
	c.expect("@tic", nil)
	c.send("@dir", map[string]string{"PROD": "NBASTREET PS2", "VERS": "1"})
	c.expect("@dir", map[string]string{"ADDR": "127.0.0.1", "PORT": "21000"})
	c.send("addr", map[string]string{"ADDR": "192.0.2.5", "PORT": "3658"})
	c.expect("addr", nil)
	c.send("skey", map[string]string{"SKEY": "$0123"})
	c.expect("skey", map[string]string{"SKEY": "$" + aries.SSC2Key})

	// LobbyApi caches the new7 body as its config record (0x4d6d98).
	c.send("news", map[string]string{"NAME": "7"})
	conf := c.expect("newsnew7", map[string]string{"TSTT": "30", "KEYPT": "20", "MAX_PAUSE": "3", "STARTING_REP": "100"})
	require.NotContains(t, conf.Body, "BUDDY_SERVER", "advertised Messenger without a Messenger service")
}

func TestAccountPersonaAndLobbyEntry(t *testing.T) {
	addr := startLobby(t)
	c := dial(t, addr)
	c.send("pers", map[string]string{"PERS": "Baller"})
	c.expect("persmaut", nil)

	c.send("acct", map[string]string{"NAME": "hooper", "PASS": testPassword, "MAIL": "hooper@example.test"})
	c.expect("acct", nil)
	c.send("acct", map[string]string{"NAME": "Hooper", "PASS": testPassword})
	c.expect("acctdupl", nil)
	c.send("auth", map[string]string{"NAME": "hooper", "PASS": "~x"})
	c.expect("authpass", nil)
	c.send("auth", map[string]string{"NAME": "hooper", "PASS": testPassword, "MAC": "$00-00-00-00-00-00"})
	c.expect("auth", map[string]string{"NAME": "hooper", "PERSONAS": "", "TOS": "1"})

	c.send("cper", map[string]string{"PERS": "x"})
	c.expect("cperiper", nil)
	c.send("cper", map[string]string{"PERS": "Big Man"})
	c.expect("cper", nil)
	c.send("auth", map[string]string{"NAME": "hooper", "PASS": testPassword})
	c.expect("auth", map[string]string{"PERSONAS": "Big%20Man"})

	c.send("pers", map[string]string{"PERS": "\"Big Man\""})
	pers := c.expect("pers", map[string]string{"PERS": "Big Man", "IDLE": "100000"})
	require.Len(t, pers.Fields()["LKEY"], 64)
	c.sendFrame(aries.Frame{Tag: "sele", Body: "ROOMS=1 MYGAME=1 USERS=1 GAMES=1 ASYNC=1"})
	c.expect("sele", map[string]string{})
	for i, r := range defaultRooms {
		c.expect("+rom", map[string]string{"I": strconv.Itoa(i + 1), "N": r.name, "D": r.court})
	}

	// The lobby loads its own profile and saved settings right after pers.
	c.send("gpro", map[string]string{"PERS": "\"big man\""})
	f := c.expect("gpro", map[string]string{"PERS": "Big Man", "STAT": recordText(map[string]int{repKey: startingRep})})
	require.NotContains(t, f.Body, "BVER", "a new persona already has a baller")
	c.send("gpro", map[string]string{"PERS": "Nobody"})
	c.expect("gproimst", nil)
	c.sendFrame(aries.Frame{Tag: "usld"})
	require.Empty(t, c.expect("usld", nil).Body, "settings of a new persona")
	c.sendFrame(aries.Frame{Tag: "ussv", Body: "CTRL=2"})
	c.expect("ussv", nil)
	c.sendFrame(aries.Frame{Tag: "usld"})
	require.Equal(t, "CTRL=2", c.expect("usld", nil).Body)

	// The game asks for a baller when gpro returns none, then reads it back.
	c.send("gbal", nil)
	c.expect("gbalimst", nil)
	baller := "BVER=3\nRECIPE=$0a0b\nBDATA=%22Big%20Man%22\nBLOCK=!abc~\nATTR0=5"
	c.sendFrame(aries.Frame{Tag: "cbal", Body: baller + "\nJUNK=1"})
	f = c.expect("cbal", map[string]string{"BVER": "3", "BLOCK": "!abc~"})
	require.NotContains(t, f.Body, "JUNK", "cbal echoed a field that is not part of the baller")
	c.send("gbal", nil)
	require.Equal(t, baller, c.expect("gbal", nil).Body)
	c.send("gpro", map[string]string{"PERS": "Big Man"})
	c.expect("gpro", map[string]string{"RECIPE": "$0a0b", "ATTR0": "5"})
	c.send("uatr", map[string]string{"HWFLAG": "1", "HWMASK": "1"})
	c.expect("uatr", nil)

	// A second sign-in to the same persona replaces the first socket.
	d := dial(t, addr)
	d.send("auth", map[string]string{"NAME": "hooper", "PASS": testPassword})
	d.expect("auth", nil)
	d.send("pers", map[string]string{"PERS": "Big Man"})
	d.expect("pers", map[string]string{"PERS": "Big Man"})
	requireClosed(t, c, "the replaced lobby socket stayed open")
}

func TestSharedPersona(t *testing.T) {
	for _, name := range []string{"Big Man", "A_B", "x", "-=[Ace]=-", strings.Repeat("a", 32)} {
		require.True(t, sharedPersona(name), name)
	}
	for _, name := range []string{"", " ", " Ace", "Ace ", "a/b", "a@b", "a\nb", "\u00e9", strings.Repeat("a", 33)} {
		require.False(t, sharedPersona(name), "%q", name)
	}
}

// discList reads a list as the disc does: a leading quote ends it at the next one, commas
// split it, and %xx is decoded last (0x4e3390).
func discList(t *testing.T, list string) (names []string) {
	t.Helper()
	if quoted, ok := strings.CutPrefix(list, `"`); ok {
		list, _, _ = strings.Cut(quoted, `"`)
	}
	for part := range strings.SplitSeq(list, ",") {
		name, err := url.PathUnescape(part)
		require.NoError(t, err)
		names = append(names, name)
	}
	return names
}

// Other titles allow names that would break the persona list.
func TestPersonaListKeepsNamesWhole(t *testing.T) {
	addr, l := startLobbyRuntime(t)
	signIn(t, addr, "hooper", "Zed")
	names := []string{`"Q"`, "-=[Ace]=-", "50%25", "A", "A,B", "B", "Big Man", "Zed"}
	for _, name := range names[:len(names)-1] {
		require.NoError(t, l.env.Store.CreatePersona(context.Background(), 1, name))
	}
	c := dial(t, addr)
	c.send("auth", map[string]string{"NAME": "hooper", "PASS": testPassword})
	require.Equal(t, names, discList(t, c.expect("auth", nil).Fields()["PERSONAS"]))
	// The disc writes these characters as %xx, and quotes a name with a space (0x4e25b8).
	for sent, name := range map[string]string{"A,B": "A,B", "-%3d[Ace]%3d-": "-=[Ace]=-", "50%2525": "50%25", "%22Q%22": `"Q"`, `"Big Man"`: "Big Man"} {
		c = dial(t, addr)
		c.send("auth", map[string]string{"NAME": "hooper", "PASS": testPassword})
		c.expect("auth", nil)
		c.send("pers", map[string]string{"PERS": sent})
		c.expect("pers", map[string]string{"PERS": name})
	}
}

func TestSeleBeforePersonaListsNothing(t *testing.T) {
	c := dial(t, startLobby(t))
	c.sendFrame(aries.Frame{Tag: "sele", Body: "ROOMS=1"})
	c.expect("sele", nil)
	c.send("onln", nil)
	c.expect("onln", nil)
	c.send("news", map[string]string{"NAME": "1"})
	require.Contains(t, c.expect("newsnew1", nil).Body, "NBA Street V3")
}

// The secure server entry and the plain lobby share one listener implementation.
func TestLobbyAcceptsPlainAndSSL(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	def := Definition()
	h := def.New(title.Env{
		PublicIP: netip.MustParseAddr("127.0.0.1"), Info: Definition().Info, Store: newTestStore(),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- def.Serve(ctx, ln, h) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})

	plain := dial(t, ln.Addr().String())
	plain.send("@tic", nil)
	plain.expect("@tic", nil)

	raw := dial(t, ln.Addr().String())
	raw.c.SetDeadline(time.Now().Add(5 * time.Second))
	secure, err := ssl2test.Dial(raw.c)
	require.NoError(t, err)
	raw.c.SetDeadline(time.Time{})
	c := testClient{t, secure}
	c.send("@tic", map[string]string{"TIC": "RC4+MD5-V2"})
	c.expect("@tic", nil)
	c.send("@dir", nil)
	c.expect("@dir", map[string]string{"PORT": "21000"})
}

// The create-account flow shows the TOS_URL document before it sends acct.
func TestConfigPointsMenusAtWebDocuments(t *testing.T) {
	web, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer web.Close()
	l := Definition().New(title.Env{
		PublicIP: netip.MustParseAddr("192.0.2.10"), Info: Definition().Info, Store: newTestStore(),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AuxTCP: map[uint16]net.Listener{webPort: web},
	}).(*lobby)
	require.Equal(t, "http://192.0.2.10:21080/tos.txt", l.configSettings()["TOS_URL"], "TOS_URL")
	rec := httptest.NewRecorder()
	l.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tos.txt", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, strings.HasPrefix(rec.Body.String(), "%{ CMD=news\nTITLE=Terms of Service\n%}\n"), rec.Body.String())
	rec = httptest.NewRecorder()
	l.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/other", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// The page screen closes without text unless the page has one CMD block, under
// 0x400 bytes, with text after it (0x4ee230).
func TestWebDocumentsHaveACommandBlock(t *testing.T) {
	for path, body := range webDocuments {
		block, text, ok := strings.Cut(body, "%}")
		assert.True(t, ok && strings.HasPrefix(block, "%{ CMD=news\n") && len(block) < 0x400, "%s has no usable command block: %q", path, body)
		assert.NotEmpty(t, strings.TrimSpace(text), path)
		assert.NotContains(t, text, "%{", path)
	}
	for _, want := range []string{"Rep", "Street Points", "Quitting", "pause"} {
		assert.Contains(t, webDocuments["/news.txt"], want)
	}
}

func TestLargestProfileFitsOneFrame(t *testing.T) {
	t.Parallel()
	c := signIn(t, startLobby(t), "host", "Hoster")
	for _, upload := range []struct{ tag, head string }{{"cbal", "BVER=1\nBDATA="}, {"ccrt", "COURT="}, {"ctms", "TEAMS="}} {
		c.sendFrame(aries.Frame{Tag: upload.tag, Body: upload.head + strings.Repeat("x", maxLines)})
		c.expect(upload.tag+"fail", nil)
		c.sendFrame(aries.Frame{Tag: upload.tag, Body: upload.head + strings.Repeat("x", maxLines-len(upload.head))})
		c.expect(upload.tag, nil)
	}
	c.send("gpro", map[string]string{"PERS": "Hoster"})
	require.Greater(t, len(c.expect("gpro", nil).Body), 3*maxLines)
}

// Others in the court must hear that a player left before the name and ID change.
func TestChangingPersonaLeavesTheCourt(t *testing.T) {
	t.Parallel()
	addr := startLobby(t)
	host := signIn(t, addr, "host", "Hoster")
	guest := signIn(t, addr, "guest", "Visitor")
	enter := func(c testClient) {
		c.send("move", map[string]string{"IDENT": "2"})
		until(c, "move")
	}
	left := func() {
		t.Helper()
		for {
			if f := until(host, "+usr").Fields(); f["N"] == "" {
				require.Equal(t, "2", f["I"])
				return
			}
		}
	}
	enter(host)
	enter(guest)
	guest.send("cper", map[string]string{"PERS": "Second"})
	until(guest, "cper")
	guest.send("pers", map[string]string{"PERS": "Second"})
	until(guest, "pers")
	left()
	guest.send("pers", map[string]string{"PERS": "Visitor"})
	until(guest, "pers")
	enter(guest)
	signBackIn(t, addr, "guest", "Visitor")
	left()
}

// Silent sockets must not outlive the listener or grow without a limit.
func TestSilentSocketsEndWithTheListener(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	s := newSniffer(ln, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.run(ctx) }()
	waiting := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pending)
	}
	silent := dial(t, ln.Addr().String())
	require.Eventually(t, func() bool { return waiting() == 1 }, 3*time.Second, time.Millisecond)
	s.mu.Lock()
	for range maxUnclassified - 1 {
		near, far := net.Pipe()
		defer far.Close()
		s.pending[near] = true
	}
	s.mu.Unlock()
	requireClosed(t, dial(t, ln.Addr().String()), "a socket over the limit stayed open")
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		require.Fail(t, "the listener still waits for a silent socket")
	}
	requireClosed(t, silent, "the listener left a silent socket open")
}

// requireClosed fails when a read only ran into its deadline, because the socket is still open.
func requireClosed(t *testing.T, c testClient, message string) {
	t.Helper()
	var err error
	for end := time.Now().Add(5 * time.Second); err == nil && time.Now().Before(end); {
		_, err = c.read() // Frames from before the close can still arrive.
	}
	require.Error(t, err, message)
	require.NotErrorIs(t, err, os.ErrDeadlineExceeded, message)
}

func signIn(t *testing.T, addr, account, persona string) testClient {
	c := dial(t, addr)
	c.send("addr", map[string]string{"ADDR": "10.0.0." + strconv.Itoa(len(persona)), "PORT": "3658"})
	c.expect("addr", nil)
	c.send("acct", map[string]string{"NAME": account, "PASS": testPassword})
	c.expect("acct", nil)
	c.send("auth", map[string]string{"NAME": account, "PASS": testPassword})
	c.expect("auth", nil)
	c.send("cper", map[string]string{"PERS": persona})
	c.expect("cper", nil)
	c.send("pers", map[string]string{"PERS": persona})
	c.expect("pers", nil)
	return c
}

func TestTwoPlayersRoomAndGame(t *testing.T) {
	addr := startLobby(t)
	host := signIn(t, addr, "host", "Hoster")
	guest := signIn(t, addr, "guest", "Visitor")

	host.send("move", map[string]string{"IDENT": "1"})
	host.expect("move", map[string]string{"NAME": defaultRooms[0].name, "COUNT": "1"})
	host.expect("+rom", map[string]string{"I": "1", "T": "1"})
	guest.expect("+rom", map[string]string{"I": "1", "T": "1"})
	host.expect("+who", map[string]string{"N": "Hoster", "RI": "1"})
	host.expect("+usr", map[string]string{"N": "Hoster", "R": "1"})
	guest.send("move", map[string]string{"NAME": defaultRooms[0].name})
	guest.expect("move", map[string]string{"COUNT": "2"})
	host.expect("+rom", map[string]string{"T": "2"})
	guest.expect("+rom", map[string]string{"T": "2"})
	for _, c := range []testClient{host, guest} {
		listed := map[string]bool{}
		self := map[testClient]string{host: "Hoster", guest: "Visitor"}[c]
		for range 3 {
			f := c.expect("", nil)
			switch f.Tag {
			case "+who":
				require.Equal(t, self, f.Fields()["N"], "+who")
			case "+usr":
				listed[f.Fields()["N"]] = true
			default:
				require.Fail(t, "unexpected frame", f.Tag)
			}
		}
		require.Equal(t, map[string]bool{"Hoster": true, "Visitor": true}, listed)
	}

	host.send("gcre", map[string]string{"NAME": "Run It", "PARAMS": "1,2,3", "MINSIZE": "2", "MAXSIZE": "2",
		"USERPARAMS": "PG", "USERFLAGS": "0", "CUSTFLAGS": "1", "SYSFLAGS": "262144", "ROOM": "1"})
	host.expect("gcre", map[string]string{"IDENT": "1", "HOST": "Hoster", "SELF": "Hoster", "COUNT": "1",
		"OPPO0": "Hoster", "LADDR0": "10.0.0.6", "OPPARAM0": "PG", "ROOM": "1", "SYSFLAGS": "262144"})
	// The host's challenge lobby stays on LOADING until this arrives.
	host.expect("+mgm", map[string]string{"IDENT": "1", "NAME": "Run It", "SELF": "Hoster", "COUNT": "1"})
	host.expect("+gam", map[string]string{"IDENT": "1", "NAME": "Run It"})
	host.expect("+agm", map[string]string{"IDENT": "1", "NAME": "Run It"})
	guest.expect("+gam", map[string]string{"IDENT": "1", "COUNT": "1", "ROOM": "1"})
	guest.expect("+agm", map[string]string{"IDENT": "1", "COUNT": "1", "ROOM": "1"})

	guest.send("gsea", map[string]string{"START": "0", "COUNT": "50", "ASYNC": "1"})
	guest.expect("gsea", map[string]string{"COUNT": "1"})
	guest.expect("+gam", map[string]string{"IDENT": "1", "PARAMS": "1,2,3"})
	guest.send("gjoi", map[string]string{"IDENT": "1", "USERPARAMS": "C"})
	guest.expect("gjoi", map[string]string{"COUNT": "2", "SELF": "Visitor", "OPPO1": "Visitor", "ADDR1": "127.0.0.1"})
	host.expect("+mgm", map[string]string{"COUNT": "2", "SELF": "Hoster", "OPPARAM1": "C"})
	guest.expect("+mgm", map[string]string{"COUNT": "2", "SELF": "Visitor", "NAME": "Run It"})
	host.expect("+gam", map[string]string{"COUNT": "2"})
	host.expect("+agm", map[string]string{"COUNT": "2"})
	guest.expect("+gam", map[string]string{"COUNT": "2"})
	guest.expect("+agm", map[string]string{"COUNT": "2"})

	// Room chat reaches everyone in the room, and PRIV commands reach one player.
	host.send("mesg", map[string]string{"TEXT": "\"good game\"", "ATTR": "N"})
	host.expect("mesg", nil)
	for _, c := range []testClient{host, guest} {
		c.expect("+msg", map[string]string{"N": "Hoster", "T": "\"good game\"", "F": "N"})
	}
	guest.send("mesg", map[string]string{"PRIV": "Hoster", "TEXT": "requesthome", "ATTR": "N3"})
	guest.expect("mesg", nil)
	host.expect("+msg", map[string]string{"N": "Visitor", "T": "requesthome", "F": "NP3"})
	// Lobby chat goes to every player including the sender, who has already printed it.
	for _, to := range []string{"Hoster", "Visitor"} {
		host.send("mesg", map[string]string{"PRIV": to, "TEXT": "\"hi\"", "ATTR": "2"})
		host.expect("mesg", nil)
	}
	guest.expect("+msg", map[string]string{"N": "Hoster", "T": "\"hi\"", "F": "P2"})
	host.send("mesg", map[string]string{"PRIV": "Hoster", "TEXT": "showPlayerSelection 1", "ATTR": "N3"})
	host.expect("mesg", nil)
	host.expect("+msg", map[string]string{"N": "Hoster", "T": "showPlayerSelection 1", "F": "NP3"})
	guest.send("mesg", map[string]string{"PRIV": "Nobody", "TEXT": "hi"})
	guest.expect("mesgimst", nil)

	guest.send("gsta", nil)
	guest.expect("gstaugam", nil)
	// A joiner may change its own flags, and the host hears about it once.
	guest.send("gset", map[string]string{"NAME": "Hoster-game", "USERFLAGS": "256"})
	guest.expect("gset", map[string]string{"IDENT": "1", "OPFLAG1": "256"})
	host.expect("+mgm", map[string]string{"IDENT": "1", "OPFLAG1": "256"})
	guest.send("gset", map[string]string{"NAME": "Hoster-game", "USERFLAGS": "256"})
	guest.expect("gset", map[string]string{"IDENT": "1", "OPFLAG1": "256"})

	// Nothing may follow +ses, so the list update comes first.
	host.send("gsta", nil)
	host.expect("+gam", map[string]string{"IDENT": "1", "NAME": ""})
	host.expect("+agm", map[string]string{"IDENT": "1", "NAME": ""})
	guest.expect("+gam", map[string]string{"IDENT": "1", "NAME": ""})
	guest.expect("+agm", map[string]string{"IDENT": "1", "NAME": ""})
	host.expect("gsta", map[string]string{"IDENT": "1"})
	host.expect("+ses", map[string]string{"SELF": "Hoster", "OPPO1": "Visitor", "COUNT": "2"})
	guest.expect("+ses", map[string]string{"SELF": "Visitor", "OPPO0": "Hoster"})

	// The host leaving closes the game for the guest.
	host.send("glea", nil)
	host.expect("glea", map[string]string{"IDENT": "1"})
	guest.expect("+mgm", map[string]string{"IDENT": "1", "NAME": ""})
	guest.send("gsea", nil)
	guest.expect("gsea", map[string]string{"COUNT": "0"})

	guest.send("user", map[string]string{"PERS": "hoster"})
	guest.expect("user", map[string]string{"PERS": "Hoster", "N": "Hoster"})
	guest.send("user", map[string]string{"PERS": "Nobody"})
	guest.expect("userimst", nil)
	guest.sendFrame(aries.Frame{Tag: "ccrt", Body: "COURT=%22Park%22\nCVER=2\nCLOCK=!x\nCOST=0"})
	guest.expect("ccrt", nil)
	guest.expect("+usr", nil)
	host.expect("+usr", nil)
	guest.send("gpro", map[string]string{"PERS": "Visitor"})
	guest.expect("gpro", map[string]string{"COURT": "%22Park%22", "CVER": "2"})
	host.send("gcrt", map[string]string{"PERS": "Visitor"})
	host.expect("gcrt", map[string]string{"COURT": "%22Park%22", "CVER": "2", "CLOCK": "!x"})
	host.send("gcrt", map[string]string{"PERS": "Nobody"})
	host.expect("gcrtimst", nil)
}

// View Challenges inside a court is filled by +agm, not by a gsea search.
func TestCourtListsItsOwnGames(t *testing.T) {
	addr := startLobby(t)
	host := signIn(t, addr, "host", "Hoster")
	guest := signIn(t, addr, "guest", "Visitor")
	enter := func(c testClient, room string) map[string]string {
		c.send("move", map[string]string{"IDENT": room})
		c.expect("move", map[string]string{"IDENT": room})
		return c.expect("", nil).Fields()
	}
	enter(host, "2")
	host.send("gcre", map[string]string{"NAME": "Run It", "MINSIZE": "2", "MAXSIZE": "2", "ROOM": "2"})
	for host.expect("", nil).Tag != "+agm" {
	}
	for guest.expect("", nil).Tag != "+gam" {
	}
	require.Empty(t, enter(guest, "3")["NAME"], "game listed in another court")
	for guest.expect("", nil).Tag != "+usr" {
	}
	guest.send("move", map[string]string{"IDENT": "2"})
	for {
		if f := guest.expect("", nil); f.Tag == "move" {
			break
		}
	}
	guest.expect("+agm", map[string]string{"IDENT": "1", "NAME": "Run It", "HOST": "Hoster", "ROOM": "2"})
}

// Only the player who made a court can remove someone from it.
func TestCourtCreatorRemovesPlayer(t *testing.T) {
	addr := startLobby(t)
	host := signIn(t, addr, "host", "Hoster")
	guest := signIn(t, addr, "guest", "Visitor")
	host.send("room", map[string]string{"NAME": "@Harlem.Hoster", "DESC": "25"})
	until(host, "room")
	guest.send("move", map[string]string{"NAME": "@Harlem.Hoster"})
	until(guest, "move")
	kick := func(c testClient, name string) string {
		c.send("kick", map[string]string{"PERS": name})
		for {
			if f := c.expect("", nil); f.Tag == "kick" {
				return strings.TrimRight(string(f.Code[:]), "\x00")
			}
		}
	}
	require.Equal(t, "auth", kick(guest, "Hoster"), "a visitor's kick")
	require.Equal(t, "uusr", kick(host, "Nobody"), "kicking a stranger")
	require.Equal(t, "", kick(host, "Visitor"), "kick")
	for {
		if f := until(guest, "+who").Fields(); f["RI"] == "0" {
			require.Equal(t, []string{"", "Visitor"}, []string{f["RM"], f["N"]}, "the removed player's +who")
			break
		}
	}
	require.Equal(t, "uusr", kick(host, "Visitor"), "a second kick")
	// A listed court has no creator.
	for _, c := range []testClient{host, guest} {
		c.send("move", map[string]string{"IDENT": "2"})
		until(c, "move")
	}
	require.Equal(t, "auth", kick(host, "Visitor"), "a kick from a listed court")
}

// A court password keeps strangers out of the court and out of its challenges.
func TestCourtPassword(t *testing.T) {
	addr := startLobby(t)
	host := signIn(t, addr, "host", "Hoster")
	guest := signIn(t, addr, "guest", "Visitor")
	code := func(c testClient, tag string, fields map[string]string) string {
		c.send(tag, fields)
		f := until(c, tag)
		return strings.TrimRight(string(f.Code[:]), "\x00")
	}
	court := map[string]string{"NAME": "@Harlem.Hoster", "DESC": "25", "PASS": "ab12"}
	require.Equal(t, "", code(host, "room", court), "room")
	var ident string
	for {
		if f := until(guest, "+rom").Fields(); f["N"] == "@Harlem.Hoster" {
			ident = f["I"]
			require.Equal(t, "AP", f["F"], "flags of a court with a password")
			for _, value := range f {
				require.NotContains(t, value, "ab12", "the court list holds the password")
			}
			break
		}
	}
	for _, pass := range []string{"", "AB12", "ab1"} {
		fields := map[string]string{"IDENT": ident}
		if pass != "" {
			fields["PASS"] = pass
		}
		require.Equal(t, "pass", code(guest, "move", fields), "move with password %q", pass)
	}

	// The court's challenge is missing from every list outside it.
	require.Equal(t, "", code(host, "gcre", map[string]string{"NAME": "Run It", "MINSIZE": "2", "MAXSIZE": "2", "PARAMS": "Hoster,,,,,,-1,-1,-1,-1,-1,-1,,2,1,1,1,1,0,0\n"}), "gcre")
	count := func() string {
		guest.send("gsea", map[string]string{"START": "0", "COUNT": "50"})
		return until(guest, "gsea").Fields()["COUNT"]
	}
	require.Equal(t, "0", count(), "games an outsider found")
	require.Equal(t, "pass", code(guest, "gjoi", map[string]string{"NAME": "Run It"}), "an outsider's gjoi")
	best := map[string]string{"SIZE": "2", "OPTIMATCH": "1", "GAMETYPE": "0", "GAMEMODE": "0"}
	require.Equal(t, "ugam", code(guest, "gqwk", best), "an outsider's Best Match")

	// An outsider can't list a challenge in the court either.
	guest.send("gcre", map[string]string{"NAME": "Intruder", "MINSIZE": "2", "MAXSIZE": "2", "ROOM": ident})
	require.Equal(t, "0", until(guest, "gcre").Fields()["ROOM"], "the room of an outsider's challenge")
	require.Equal(t, "", code(guest, "glea", map[string]string{"NAME": "Intruder"}), "glea")

	// A challenge sent to a friend outside the court carries the game first.
	host.send("mesg", map[string]string{"PRIV": "Visitor", "TEXT": "challenge", "ATTR": "N3"})
	require.Equal(t, "Run It", until(guest, "+gam").Fields()["NAME"], "the challenged friend's game")
	until(guest, "+msg")
	require.Equal(t, "", code(guest, "gjoi", map[string]string{"NAME": "Run It"}), "a challenged friend's gjoi")
	require.Equal(t, "", code(guest, "glea", map[string]string{"NAME": "Run It"}), "glea")

	require.Equal(t, "", code(guest, "move", map[string]string{"IDENT": ident, "PASS": "ab12"}), "move with the right password")
	// The disc sends no password when the creator comes back.
	require.Equal(t, "", code(host, "move", map[string]string{"IDENT": "2"}), "move")
	require.Equal(t, "", code(host, "move", map[string]string{"IDENT": ident}), "the creator's return")
}

// The game is refused before +ses, because the clients would leave the lobby and never connect.
func TestGameNeedsPeerLinks(t *testing.T) {
	addr, l := startLobbyRuntime(t)
	host, guest := signIn(t, addr, "host", "Hoster"), signIn(t, addr, "guest", "Visitor")
	host.send("gcre", map[string]string{"NAME": "Run It", "MINSIZE": "2", "MAXSIZE": "2"})
	until(host, "gcre")
	guest.send("gjoi", map[string]string{"NAME": "Run It"})
	until(guest, "gjoi")
	relay := &peerRelay{links: make(map[string]*peerLink), ends: make(map[netip.AddrPort]*peerLink)}
	for i := range maxPeerLinks {
		relay.links[strconv.Itoa(i)] = &peerLink{expires: time.Now().Add(peerIdle)}
	}
	l.mu.Lock()
	l.peers = relay
	l.mu.Unlock()
	host.send("gsta", nil)
	refused := until(host, "gsta")
	require.Equal(t, "full", string(refused.Code[:]))
	relay.mu.Lock()
	clear(relay.links)
	relay.mu.Unlock()
	host.send("gsta", nil)
	host.expect("+gam", nil)
	host.expect("gsta", map[string]string{"IDENT": "1"})
	until(guest, "+ses")
}

// Best Match asks for one kind of game. Play Now takes only NBA Challenges.
func TestQuickGameJoinsRequestedKind(t *testing.T) {
	addr := startLobby(t)
	hosts := []struct{ account, persona, name, kind string }{
		{"host1", "Hoster", "World", ",,,,,,14,14"},
		{"host2", "Hoster2", "NBA", ",1,,,,,14,14"},
		{"host3", "Hoster33", "Dunks", "1,2,,,1d,14,14,,3"},
	}
	for _, h := range hosts {
		c := signIn(t, addr, h.account, h.persona)
		c.send("gcre", map[string]string{"NAME": h.name, "MINSIZE": "2", "MAXSIZE": "2",
			"PARAMS": h.persona + ",,,,,,-1,-1,-1,-1,-1,-1,,2,1,1,1,1," + h.kind + "\n"})
		for c.expect("", nil).Tag != "gcre" {
		}
	}
	guest := signIn(t, addr, "guest", "Visitor")
	quick := func(f map[string]string) aries.Frame {
		guest.send("gqwk", f)
		for {
			if r := guest.expect("", nil); strings.HasPrefix(r.Tag, "gqwk") {
				return r
			}
		}
	}
	for _, tc := range []struct{ gameType, mode, want string }{{"1", "2", "Dunks"}, {"0", "1", "NBA"}, {"0", "0", "World"}} {
		f := quick(map[string]string{"OPTIMATCH": "1", "GAMETYPE": tc.gameType, "GAMEMODE": tc.mode}).Fields()
		require.Equal(t, tc.want, f["NAME"], "type %s mode %s", tc.gameType, tc.mode)
		guest.send("glea", nil)
		for guest.expect("", nil).Tag != "glea" {
		}
	}
	exhibitions := map[string]string{"OPTIMATCH": "1", "GAMETYPE": "0", "GAMEMODE": "2"}
	require.Empty(t, quick(exhibitions).Fields()["NAME"], "no Exhibition is open")
	playNow := map[string]string{"SIZE": "2", "OPTIMATCH": "0"}
	require.Equal(t, "NBA", quick(playNow).Fields()["NAME"], "Play Now")
	require.Empty(t, quick(playNow).Fields()["NAME"], "no NBA Challenge has a free slot")
}

// Each client closes its lobby socket to enter the match, often seconds before the other.
func TestEnteringMatchKeepsOtherPlayerInGame(t *testing.T) {
	for _, first := range []string{"host", "guest"} {
		t.Run(first, func(t *testing.T) {
			addr := startLobby(t)
			host := signIn(t, addr, "host", "Hoster")
			guest := signIn(t, addr, "guest", "Visitor")
			until := func(c testClient, tag string) {
				for c.expect("", nil).Tag != tag {
				}
			}
			host.send("gcre", map[string]string{"NAME": "Run It", "MINSIZE": "2", "MAXSIZE": "2"})
			until(host, "+gam")
			guest.send("gqwk", map[string]string{"OPTIMATCH": "1"})
			until(guest, "gqwk")
			host.send("gsta", nil)
			until(host, "+ses")
			until(guest, "+ses")
			leaver, stayer := host, guest
			if first == "guest" {
				leaver, stayer = guest, host
			}
			leaver.c.Close()
			// The user reply loses the lobby fields once the server has handled the close.
			name := map[string]string{"host": "Hoster", "guest": "Visitor"}[first]
			for online := true; online; {
				stayer.send("user", map[string]string{"PERS": name})
				f := stayer.expect("", nil)
				for ; f.Tag != "user"; f = stayer.expect("", nil) {
					require.NotEqual(t, "+mgm", f.Tag, "the other player's match was cancelled")
				}
				_, online = f.Fields()["N"]
			}
			stayer.send("glea", nil)
			stayer.expect("glea", map[string]string{"IDENT": "1"})
			stayer.send("gsea", nil)
			stayer.expect("gsea", map[string]string{"COUNT": "0"})
		})
	}
}
