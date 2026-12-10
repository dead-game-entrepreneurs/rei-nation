package tsfp

import (
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/presence"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// A friendship made in another title is a TSFP friendship, and that friend's
// presence in the other title shows in TSFP Messenger.
func TestMessengerSharesFriendsAndPresence(t *testing.T) {
	dsn := os.Getenv("REI_NATION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set REI_NATION_TEST_DATABASE_URL (scripts/test-postgres)")
	}
	ctx := t.Context()
	db, err := storage.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	suffix := token(4)
	require.NoError(t, db.CreateAccount(ctx, storage.Account{Name: "acct" + suffix, Hash: "x"}))
	acct, _, err := db.Account(ctx, "acct"+suffix)
	require.NoError(t, err)
	var ps []storage.Persona
	for _, name := range []string{"Tsfp", "Gera Spy"} { // GoldenEye allows spaces
		require.NoError(t, db.CreatePersona(ctx, acct.ID, name+suffix))
		p, _, err := db.PersonaByName(ctx, name+suffix)
		require.NoError(t, err)
		ps = append(ps, p)
	}
	here, there := ps[0], ps[1]
	// The friendship is made through GoldenEye's request and answer.
	_, err = db.RequestFriend(ctx, there.Name, here.Name)
	require.NoError(t, err)
	ok, err := db.AnswerFriend(ctx, here.Name, there.Name, true)
	require.NoError(t, err)
	require.True(t, ok)

	hub := presence.New()
	handler := Definition("", "", "").New(title.Env{Store: db, PublicIP: netip.MustParseAddr("127.0.0.1"), Presence: hub}).(*fesl)
	stop := hub.Watch(gameKey, func(name string) { handler.messenger.remotePresence(ctx, name) })
	t.Cleanup(stop)
	ln := loopbackListener(t)
	runListener(t, ln, handler.messenger)
	c := dialWire(t, ln)
	c.send("AUTH", "ID", "1", "LKEY", handler.keys.issue(here))
	c.expect("AUTH", "USER", here.Name)
	c.send("PSET", "ID", "2", "SHOW", "CHAT", "STAT", "Menus")
	c.expect("PSET", "ID", "2")
	// The PSET reply can be written before the hub update.
	require.Eventually(t, func() bool {
		got, ok := hub.Elsewhere("gera", here.Name)
		return ok && got.Fields["STAT"] == "Menus"
	}, time.Second, 10*time.Millisecond, "TSFP publishes its players")

	hub.Set("gera", there.Name, map[string]string{"SHOW": "CHAT", "PROD": "GoldenEye"})
	c.expect("PGET", "USER", there.Name, "PROD", "GoldenEye")
	c.send("RGET", "ID", "3", "LIST", "B", "PRES", "Y")
	c.expect("RGET", "SIZE", "1")
	c.expect("ROST", "USER", there.Name, "ATTR", "S")
	c.expect("PGET", "USER", there.Name, "PROD", "GoldenEye")

	hub.Set("gera", there.Name, nil)
	c.expect("PGET", "USER", there.Name, "SHOW", "DISC")
	c.conn.Close()
	require.Eventually(t, func() bool {
		_, ok := hub.Elsewhere("gera", here.Name)
		return !ok
	}, time.Second, 10*time.Millisecond, "signing off withdraws TSFP presence")
}
