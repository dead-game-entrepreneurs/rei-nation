package nascar04

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/presence"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// A buddy made in another title is on the NASCAR roster and shows that
// title's presence; a persona that is not a buddy stays offline to NASCAR.
func TestMessengerSharesFriendsAndPresence(t *testing.T) {
	dsn := os.Getenv("REI_NATION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set REI_NATION_TEST_DATABASE_URL (scripts/test-postgres)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db, err := storage.Open(ctx, dsn)
	require.NoError(t, err)
	defer db.Close()
	suffix := testPersonaSuffix()
	driver, friend, stranger := "N"+suffix, "G"+suffix, "S"+suffix
	require.NoError(t, db.CreateAccount(ctx, storage.Account{Name: "other" + suffix, Hash: "x"}))
	other, _, err := db.Account(ctx, "other"+suffix)
	require.NoError(t, err)
	require.NoError(t, db.CreatePersona(ctx, other.ID, friend))
	require.NoError(t, db.CreatePersona(ctx, other.ID, stranger))

	hub := presence.New()
	lobbyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	buddyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	h := Definition().New(title.Env{PublicIP: netip.MustParseAddr("127.0.0.1"), Store: db, Presence: hub,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AuxTCP: map[uint16]net.Listener{buddyPort: buddyLn}})
	runners := append(h.Services(), func(ctx context.Context) error { return aries.Serve(ctx, lobbyLn, h) })
	done := make(chan error, len(runners))
	for _, run := range runners {
		go func() { done <- run(ctx) }()
	}
	defer func() {
		cancel()
		for range runners {
			<-done
		}
	}()

	lobby := dial(t, lobbyLn.Addr().String())
	lobby.send("acct", map[string]string{"NAME": driver, "PASS": testPassword})
	lobby.expect("acct", nil)
	lobby.send("auth", map[string]string{"NAME": driver, "PASS": testPassword})
	lobby.expect("auth", map[string]string{"NAME": driver})
	lobby.send("cper", map[string]string{"PERS": driver})
	lobby.expect("cper", nil)
	lobby.send("pers", map[string]string{"PERS": driver})
	key := lobby.expect("pers", map[string]string{"PERS": driver}).Fields()["LKEY"]
	require.Eventually(t, func() bool {
		got, ok := hub.Elsewhere("gera", driver)
		return ok && got.Title == gameKey
	}, time.Second, 10*time.Millisecond, "a lobby sign-in is published")

	// The friendship is made through GoldenEye's request and answer.
	_, err = db.RequestFriend(ctx, friend, driver)
	require.NoError(t, err)
	_, err = db.AnswerFriend(ctx, driver, friend, true)
	require.NoError(t, err)

	m := dial(t, buddyLn.Addr().String())
	m.send("AUTH", map[string]string{"LKEY": key[:48], "PROD": "TEST", "VERS": "1.0"})
	m.expect("AUTH", map[string]string{"TITL": "TEST"})
	m.send("RGET", map[string]string{"ID": "1", "LIST": "B"})
	m.expect("RGET", map[string]string{"ID": "1", "SIZE": "1"})
	m.expect("ROST", map[string]string{"USER": friend})
	m.expect("PGET", map[string]string{"USER": friend, "SHOW": "DISC"})
	m.send("PADD", map[string]string{"USER": stranger})
	m.expect("PGET", map[string]string{"USER": stranger, "SHOW": "DISC"})

	hub.Set("gera", friend, map[string]string{"SHOW": "CHAT", "PROD": "GoldenEye", "TITL": "GERA"})
	online := m.expect("PGET", map[string]string{"USER": friend, "SHOW": "CHAT", "TITL": "GERA"})
	require.NotContains(t, online.Fields(), "PROD", "another title's product would offer Challenge")
	hub.Set("tsfp", stranger, map[string]string{"SHOW": "CHAT", "PROD": "TimeSplitters"})
	m.expect("PGET", map[string]string{"USER": stranger, "SHOW": "DISC"})
	hub.Set("gera", friend, nil)
	m.expect("PGET", map[string]string{"USER": friend, "SHOW": "DISC"})

	// A block made in another title ends the disclosure without a new RGET.
	_, err = db.ChangeBuddy(ctx, friend, driver, "block")
	require.NoError(t, err)
	hub.Set("gera", friend, map[string]string{"SHOW": "CHAT", "TITL": "GERA"})
	m.expect("PGET", map[string]string{"USER": friend, "SHOW": "DISC"})
}

// When a buddy leaves the NASCAR lobby while playing another title, NASCAR
// shows that title's status only if the friendship still holds.
func TestLobbyDepartureRechecksFriendshipBeforeRemotePresence(t *testing.T) {
	dsn := os.Getenv("REI_NATION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set REI_NATION_TEST_DATABASE_URL (scripts/test-postgres)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db, err := storage.Open(ctx, dsn)
	require.NoError(t, err)
	defer db.Close()
	hub := presence.New()
	lobbyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	buddyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	h := Definition().New(title.Env{PublicIP: netip.MustParseAddr("127.0.0.1"), Store: db, Presence: hub,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AuxTCP: map[uint16]net.Listener{buddyPort: buddyLn}})
	runners := append(h.Services(), func(ctx context.Context) error { return aries.Serve(ctx, lobbyLn, h) })
	done := make(chan error, len(runners))
	for _, run := range runners {
		go func() { done <- run(ctx) }()
	}
	defer func() {
		cancel()
		for range runners {
			<-done
		}
	}()
	signIn := func(name string) (testClient, string) {
		c := dial(t, lobbyLn.Addr().String())
		c.send("acct", map[string]string{"NAME": name, "PASS": testPassword})
		c.expect("acct", nil)
		c.send("auth", map[string]string{"NAME": name, "PASS": testPassword})
		c.expect("auth", map[string]string{"NAME": name})
		c.send("cper", map[string]string{"PERS": name})
		c.expect("cper", nil)
		c.send("pers", map[string]string{"PERS": name})
		return c, c.expect("pers", map[string]string{"PERS": name}).Fields()["LKEY"]
	}
	suffix := testPersonaSuffix()
	driver, blocker, keeper := "D"+suffix, "B"+suffix, "K"+suffix
	_, key := signIn(driver)
	blockerLobby, _ := signIn(blocker)
	keeperLobby, _ := signIn(keeper)
	for _, friend := range []string{blocker, keeper} {
		_, err = db.RequestFriend(ctx, friend, driver)
		require.NoError(t, err)
		_, err = db.AnswerFriend(ctx, driver, friend, true)
		require.NoError(t, err)
	}

	m := dial(t, buddyLn.Addr().String())
	m.send("AUTH", map[string]string{"LKEY": key[:48], "PROD": "TEST", "VERS": "1.0"})
	m.expect("AUTH", map[string]string{"TITL": "TEST"})
	m.send("RGET", map[string]string{"ID": "1", "LIST": "B"})
	m.expect("RGET", map[string]string{"ID": "1", "SIZE": "2"})
	m.expect("PGET", map[string]string{"USER": blocker, "SHOW": "CHAT"})
	m.expect("PGET", map[string]string{"USER": keeper, "SHOW": "CHAT"})
	for _, friend := range []string{blocker, keeper} {
		hub.Set("gera", friend, map[string]string{"SHOW": "CHAT", "TITL": "GERA"})
	}
	_, err = db.ChangeBuddy(ctx, blocker, driver, "block")
	require.NoError(t, err)
	blockerLobby.c.Close()
	keeperLobby.c.Close()

	// The keeper's GoldenEye status arrives; the blocker never shows online.
	m.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		f, err := aries.Read(m.c)
		require.NoError(t, err, "waiting for the keeper's GoldenEye status")
		if f.Tag != "PGET" {
			continue
		}
		fields := f.Fields()
		if fields["USER"] == blocker {
			require.Equal(t, "DISC", fields["SHOW"], "a block made in another title still hides presence")
		}
		if fields["USER"] == keeper && fields["TITL"] == "GERA" {
			require.Equal(t, "CHAT", fields["SHOW"])
			break
		}
	}
	m.c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	for {
		f, err := aries.Read(m.c)
		if err != nil {
			break
		}
		if fields := f.Fields(); f.Tag == "PGET" && fields["USER"] == blocker {
			require.Equal(t, "DISC", fields["SHOW"], "a block made in another title still hides presence")
		}
	}
}

// gatedStore holds each AcceptedFriends query until the test closes the
// release channel that query handed it.
type gatedStore struct {
	*storage.Postgres
	entered chan chan struct{}
}

func (g gatedStore) AcceptedFriends(ctx context.Context, name string) ([]storage.Persona, error) {
	release := make(chan struct{})
	g.entered <- release
	<-release
	return g.Postgres.AcceptedFriends(ctx, name)
}

// A viewer who loads a roster while a friendship check is pending, and is then
// blocked in another title, never sees that title's status.
func TestRemotePresenceSkipsViewersCachedDuringTheCheck(t *testing.T) {
	dsn := os.Getenv("REI_NATION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set REI_NATION_TEST_DATABASE_URL (scripts/test-postgres)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db, err := storage.Open(ctx, dsn)
	require.NoError(t, err)
	defer db.Close()
	store := gatedStore{Postgres: db, entered: make(chan chan struct{}, 4)}
	hub := presence.New()
	lobbyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	buddyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	h := Definition().New(title.Env{PublicIP: netip.MustParseAddr("127.0.0.1"), Store: store, Presence: hub,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AuxTCP: map[uint16]net.Listener{buddyPort: buddyLn}})
	runners := append(h.Services(), func(ctx context.Context) error { return aries.Serve(ctx, lobbyLn, h) })
	done := make(chan error, len(runners))
	for _, run := range runners {
		go func() { done <- run(ctx) }()
	}
	defer func() {
		cancel()
		for range runners {
			<-done
		}
	}()
	signIn := func(name string) string {
		c := dial(t, lobbyLn.Addr().String())
		c.send("acct", map[string]string{"NAME": name, "PASS": testPassword})
		c.expect("acct", nil)
		c.send("auth", map[string]string{"NAME": name, "PASS": testPassword})
		c.expect("auth", map[string]string{"NAME": name})
		c.send("cper", map[string]string{"PERS": name})
		c.expect("cper", nil)
		c.send("pers", map[string]string{"PERS": name})
		return c.expect("pers", map[string]string{"PERS": name}).Fields()["LKEY"]
	}
	messenger := func(key string) testClient {
		m := dial(t, buddyLn.Addr().String())
		m.send("AUTH", map[string]string{"LKEY": key[:48], "PROD": "TEST", "VERS": "1.0"})
		m.expect("AUTH", map[string]string{"TITL": "TEST"})
		return m
	}
	suffix := testPersonaSuffix()
	early, late, friend := "E"+suffix, "L"+suffix, "F"+suffix
	earlyKey, lateKey := signIn(early), signIn(late)
	require.NoError(t, db.CreateAccount(ctx, storage.Account{Name: "other" + suffix, Hash: "x"}))
	other, _, err := db.Account(ctx, "other"+suffix)
	require.NoError(t, err)
	require.NoError(t, db.CreatePersona(ctx, other.ID, friend))
	for _, viewer := range []string{early, late} {
		_, err = db.RequestFriend(ctx, friend, viewer)
		require.NoError(t, err)
		_, err = db.AnswerFriend(ctx, viewer, friend, true)
		require.NoError(t, err)
	}
	e, l := messenger(earlyKey), messenger(lateKey)
	e.send("RGET", map[string]string{"ID": "1", "LIST": "B"})
	e.expect("PGET", map[string]string{"USER": friend, "SHOW": "DISC"})

	// The friend comes online elsewhere; the check for the early viewer waits.
	hub.Set("gera", friend, map[string]string{"SHOW": "CHAT", "TITL": "GERA"})
	earlyCheck := <-store.entered
	// Meanwhile the late viewer caches the friend, and is then blocked.
	l.send("RGET", map[string]string{"ID": "1", "LIST": "B"})
	l.expect("PGET", map[string]string{"USER": friend, "SHOW": "DISC"})
	lateCheck := <-store.entered // the late roster load queued its own check
	_, err = db.ChangeBuddy(ctx, friend, late, "block")
	require.NoError(t, err)

	// The early check notifies while the late viewer's stale entry still exists.
	close(earlyCheck)
	e.expect("PGET", map[string]string{"USER": friend, "SHOW": "CHAT", "TITL": "GERA"})
	expectOnlyOffline := func() {
		l.c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		for {
			f, err := aries.Read(l.c)
			if err != nil {
				return
			}
			if fields := f.Fields(); f.Tag == "PGET" && fields["USER"] == friend {
				require.Equal(t, "DISC", fields["SHOW"], "the blocked viewer saw another title's status")
			}
		}
	}
	expectOnlyOffline()
	close(lateCheck)
	expectOnlyOffline()
}
