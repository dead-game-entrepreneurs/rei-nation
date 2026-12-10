package nascar04_test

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

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/nascar04"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/nascartest"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/pgtest"
)

func TestAccountRecovery(t *testing.T) {
	store, _ := pgtest.Open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	type email struct{ recipient, subject, body string }
	messages := make(chan email, 4)
	h := nascar04.Definition().New(title.Env{
		PublicIP: netip.MustParseAddr("127.0.0.1"), Store: store,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		SendRecoveryMail: func(_ context.Context, recipient, subject, body string) error {
			messages <- email{recipient, subject, body}
			return nil
		},
	})
	done := make(chan error, 1)
	go func() { done <- aries.Serve(ctx, ln, h) }()
	defer func() {
		cancel()
		assert.NoError(t, <-done)
	}()
	c := nascartest.Dial(t, ln.Addr().String())
	name := "Recovery" + strconv.FormatInt(time.Now().UnixNano(), 36)
	address := name + "@example.test"
	pass := nascartest.EncodePassword(t, "pass")
	edited := nascartest.EncodePassword(t, "changed")
	c.Send("acct", map[string]string{"NAME": name, "PASS": pass})
	c.Expect("acct", nil)
	c.Send("edit", map[string]string{"NAME": name, "PASS": edited, "MAIL": address})
	c.Expect("editpass", nil)
	c.Send("edit", map[string]string{"NAME": name, "PASS": pass, "CHNG": edited, "MAIL": address})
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
	c.Send("auth", map[string]string{"NAME": name, "PASS": edited})
	c.Expect("authpass", nil)
	c.Send("edit", map[string]string{"NAME": name, "PASS": recovery, "CHNG": pass})
	c.Expect("edit", nil)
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
