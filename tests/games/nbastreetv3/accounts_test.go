package nbastreetv3_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/nbastreetv3"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/nascartest"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/pgtest"
)

// serve runs the lobby on a loopback port until the test ends.
func serve(t *testing.T, store *storage.Postgres, mail func(context.Context, string, string, string) error) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	h := nbastreetv3.Definition().New(title.Env{
		PublicIP: netip.MustParseAddr("127.0.0.1"), Store: store,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), SendRecoveryMail: mail,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- aries.Serve(ctx, ln, h) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
	return ln.Addr().String()
}

// Edit Account and recovery use the shared accounts. Only edit sends plain passwords.
func TestAccountEditAndRecovery(t *testing.T) {
	store, _ := pgtest.Open(t)
	type email struct{ recipient, subject, body string }
	messages := make(chan email, 4)
	addr := serve(t, store, func(_ context.Context, recipient, subject, body string) error {
		messages <- email{recipient, subject, body}
		return nil
	})
	c := nascartest.Dial(t, addr)
	name := "Recovery" + strconv.FormatInt(time.Now().UnixNano(), 36)
	address := name + "@example.test"
	pass := nascartest.EncodePassword(t, "pass")
	edited := nascartest.EncodePassword(t, "changed")
	c.Send("acct", map[string]string{"NAME": name, "PASS": pass})
	c.Expect("acct", nil)
	c.Send("edit", map[string]string{"NAME": name, "PASS": "changed", "MAIL": address})
	c.Expect("editpass", nil)
	c.Send("edit", map[string]string{"NAME": name, "PASS": "pass", "CHNG": "changed", "MAIL": address})
	c.Expect("edit", nil)
	c.Send("auth", map[string]string{"NAME": name, "PASS": pass})
	c.Expect("authpass", nil)

	c.Send("lost", map[string]string{"NAME": name})
	require.Empty(t, c.Expect("lost", nil).Body, "recovery returned data to the requester")
	message := <-messages
	_, secret, ok := strings.Cut(message.body, "recovery password: ")
	secret, _, _ = strings.Cut(secret, "\r\n")
	require.True(t, ok, "incorrect password recovery email")
	require.Len(t, secret, 12, "incorrect password recovery email")
	require.Equal(t, address, message.recipient, "incorrect password recovery email")
	c.Send("lost", map[string]string{"NAME": name})
	c.Expect("lost", nil)
	require.Empty(t, messages, "repeat recovery request bypassed the cooldown")
	c.Send("auth", map[string]string{"NAME": name, "PASS": edited})
	c.Expect("auth", map[string]string{"MAIL": address})
	recovery := nascartest.EncodePassword(t, secret)
	c.Send("auth", map[string]string{"NAME": name, "PASS": recovery})
	c.Expect("auth", nil)
	// The disc keeps this Messenger key, so the next sign-in must give the same one.
	persona := "P" + name[len(name)-9:]
	c.Send("cper", map[string]string{"PERS": persona})
	c.Expect("cper", nil)
	messengerKey := func(c nascartest.Client, pass string) string {
		c.Send("auth", map[string]string{"NAME": name, "PASS": pass})
		c.Expect("auth", nil)
		c.Send("pers", map[string]string{"PERS": persona})
		return c.Expect("pers", nil).Fields()["LKEY"]
	}
	c.Send("pers", map[string]string{"PERS": persona})
	key := c.Expect("pers", nil).Fields()["LKEY"]
	c = nascartest.Dial(t, addr)
	require.Equal(t, key, messengerKey(c, recovery), "the key after a recovery")
	c.Conn.Close()

	c = nascartest.Dial(t, addr)
	c.Send("auth", map[string]string{"NAME": name, "PASS": edited})
	c.Expect("authpass", nil)
	c.Send("auth", map[string]string{"NAME": name, "PASS": recovery})
	c.Expect("auth", nil)
	c.Send("edit", map[string]string{"NAME": name, "PASS": secret, "CHNG": "pass"})
	c.Expect("edit", nil)
	c.Send("pers", map[string]string{"PERS": persona})
	key = c.Expect("pers", nil).Fields()["LKEY"]
	c = nascartest.Dial(t, addr)
	require.Equal(t, key, messengerKey(c, pass), "the key after an edit")
	c.Send("auth", map[string]string{"NAME": name, "PASS": recovery})
	c.Expect("authpass", nil)
	c.Send("lost", map[string]string{"MAIL": strings.ToLower(address)})
	c.Expect("lost", nil)
	message = <-messages
	require.Equal(t, address, message.recipient, "incorrect account-name recovery email")
	require.Contains(t, message.body, name, "incorrect account-name recovery email")
	c.Send("lost", map[string]string{"NAME": name + "None"})
	c.Expect("lost", nil)
	require.Empty(t, messages, "unknown account produced email")
}

// Accounts imported from TSFP keep their old password hash.
func TestMigratedAccountSignsInAndEdits(t *testing.T) {
	store, suffix := pgtest.Open(t)
	name := "tsfp" + suffix
	require.NoError(t, store.CreateAccount(context.Background(), storage.Account{Name: name, Loc: "enUS",
		Hash: "tsfp-pbkdf2-sha256$200000$ABEiM0RVZneImaq7zN3u/w$zIxkCkk8EKxKh6AIEb2p1UqdDFhzgSdke893n+kliMU"}))
	c := nascartest.Dial(t, serve(t, store, nil))
	c.Send("auth", map[string]string{"NAME": name, "PASS": nascartest.EncodePassword(t, "wrong")})
	c.Expect("authpass", nil)
	c.Send("auth", map[string]string{"NAME": name, "PASS": nascartest.EncodePassword(t, "game-pass")})
	c.Expect("auth", nil)
	c.Send("edit", map[string]string{"NAME": name, "PASS": "game-pass", "CHNG": "changed"})
	c.Expect("edit", nil)
	c.Send("auth", map[string]string{"NAME": name, "PASS": nascartest.EncodePassword(t, "changed")})
	c.Expect("auth", nil)
}

// Edit My Account asks for the account by NAME before a persona is chosen. The reply holds
// the email address, so nobody else may read it.
func TestAccountDetails(t *testing.T) {
	store, _ := pgtest.Open(t)
	addr := serve(t, store, nil)
	pass := nascartest.EncodePassword(t, "pass")
	suffix := pgtest.Suffix()
	mine, other := "mine"+suffix, "other"+suffix
	c := nascartest.Dial(t, addr)
	for _, name := range []string{mine, other} {
		c.Send("acct", map[string]string{"NAME": name, "PASS": pass, "MAIL": name + "@example.test", "SPAM": "YN"})
		c.Expect("acct", nil)
	}
	c.Send("user", map[string]string{"NAME": mine})
	require.Empty(t, c.Expect("userimst", nil).Body, "answered before sign-in")

	c.Send("auth", map[string]string{"NAME": mine, "PASS": pass})
	c.Expect("auth", map[string]string{"SPAM": "YN"})
	c.Send("user", map[string]string{"NAME": mine})
	c.Expect("user", map[string]string{"NAME": mine, "MAIL": mine + "@example.test", "SPAM": "YN"})
	for _, name := range []string{other, "none" + suffix, ""} {
		c.Send("user", map[string]string{"NAME": name})
		require.Empty(t, c.Expect("userimst", nil).Body, "answered for another account")
	}

	// The disc quotes a password with spaces and escapes %, which sign-in must then match.
	c.Send("edit", map[string]string{"NAME": mine, "PASS": "pass", "CHNG": `"~a 50%25"`, "MAIL": "new" + suffix + "@example.test", "SPAM": "NY"})
	c.Expect("edit", nil)
	c.Send("auth", map[string]string{"NAME": mine, "PASS": pass})
	c.Expect("authpass", nil)
	c.Send("auth", map[string]string{"NAME": mine, "PASS": nascartest.EncodePassword(t, "~a 50%")})
	c.Expect("auth", nil)
	c.Send("user", map[string]string{"NAME": mine})
	c.Expect("user", map[string]string{"MAIL": "new" + suffix + "@example.test", "SPAM": "NY"})
	c.Send("edit", map[string]string{"NAME": mine, "PASS": `"~a 50%25"`})
	c.Expect("edit", nil)
	account, _, err := store.Account(context.Background(), mine)
	require.NoError(t, err)
	profile, err := store.AccountProfile(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"eaMailFlag": "0", "thirdPartyMailFlag": "1"}, profile)
}

// The menu waits for rept forever, so every report is answered. Only complaints are saved.
func TestPlayerFeedback(t *testing.T) {
	store, _ := pgtest.Open(t)
	c := nascartest.Dial(t, serve(t, store, nil))
	c.Send("rept", map[string]string{"PERS": "Nobody", "TYPE": "cheating"})
	c.Expect("reptmaut", nil)

	suffix := pgtest.Suffix()
	target := pgtest.Personas(t, store, suffix, "tgt")[0].Name
	name := "rep" + suffix
	pass := nascartest.EncodePassword(t, "pass")
	c.Send("acct", map[string]string{"NAME": name, "PASS": pass})
	c.Expect("acct", nil)
	c.Send("auth", map[string]string{"NAME": name, "PASS": pass})
	c.Expect("auth", nil)
	persona := "R" + suffix
	c.Send("cper", map[string]string{"PERS": persona})
	c.Expect("cper", nil)
	c.Send("pers", map[string]string{"PERS": persona})
	c.Expect("pers", nil)

	report := func(pers, kind string) int {
		c.Send("rept", map[string]string{"PERS": pers, "TYPE": kind, "TEXT": "", "LANG": "en", "PROD": "test"})
		c.Expect("rept", nil)
		rating, err := store.Reputation(context.Background(), "nbastreetv3", target)
		require.NoError(t, err)
		return rating
	}
	require.Equal(t, 5, report(target, "goodsession"), "praise counted as a complaint")
	require.Equal(t, 5, report(target, "unheard-of"))
	require.Equal(t, 5, report("Nobody"+suffix[:3], "cheating"))
	require.Equal(t, 4, report(target, "cheating"))
	require.Equal(t, 4, report(target, "language"), "one player's second complaint counted again")
}
