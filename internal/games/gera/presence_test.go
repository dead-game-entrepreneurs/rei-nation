package gera

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/fesl"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/presence"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// A friend playing another title shows as online with that title's presence,
// and GoldenEye publishes its own players for the other titles.
func TestMessengerSharesPresenceWithOtherTitles(t *testing.T) {
	hub := presence.New()
	store := newMemSocial()
	s := Definition(false).New(title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: store, Presence: hub}).(*server)
	ctx := context.Background()
	for _, name := range []string{"Bond", "Oddjob"} {
		require.NoError(t, store.CreatePersona(ctx, 1, name))
	}
	store.RequestFriend(ctx, "Bond", "Oddjob")
	store.RequestFriend(ctx, "Oddjob", "Bond")
	bond, _, _ := store.PersonaByName(ctx, "Bond")

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 2)
	go func() { done <- aries.ServeWithOptions(sctx, ln, s.messenger, aries.ServeOptions{IdleTimeout: noIdle}) }()
	runners := s.Services()
	require.Len(t, runners, 1, "only the presence watch runs without listeners")
	go func() { done <- runners[0](sctx) }()
	defer func() { cancel(); <-done; <-done }()

	a := dialMessenger(t, ln.Addr().String(), s.issueKey(identity{accountID: 1, personaID: bond.ID, personaName: bond.Name}))
	a.call("PSET", fesl.Field{Key: "SHOW", Value: "CHAT"}, fesl.Field{Key: "STAT", Value: "Lobby"})
	require.Eventually(t, func() bool {
		got, ok := hub.Elsewhere("tsfp", "Bond")
		return ok && got.Title == gameKey && got.Fields["STAT"] == "Lobby"
	}, time.Second, 10*time.Millisecond, "GoldenEye presence reaches the hub")

	// Oddjob signs in to another title.
	hub.Set("tsfp", "Oddjob", map[string]string{"SHOW": "CHAT", "PROD": "TimeSplitters"})
	online := a.next("PGET")
	expectField(t, online, "USER", "Oddjob")
	expectField(t, online, "PROD", "TimeSplitters")
	expectField(t, a.call("RGET", fesl.Field{Key: "PRES", Value: "Y"}), "SIZE", "1")
	a.next("ROST")
	expectField(t, a.next("PGET"), "PROD", "TimeSplitters")

	// Leaving that title reports Oddjob offline.
	hub.Set("tsfp", "Oddjob", nil)
	expectField(t, a.next("PGET"), "SHOW", "DISC")

	a.conn.Close()
	require.Eventually(t, func() bool {
		_, ok := hub.Elsewhere("tsfp", "Bond")
		return !ok
	}, time.Second, 10*time.Millisecond, "signing off withdraws GoldenEye presence")
}

// Re-authenticating a connection as another persona withdraws the first
// persona's shared presence.
func TestMessengerPersonaSwitchWithdrawsPresence(t *testing.T) {
	hub := presence.New()
	store := newMemSocial()
	s := Definition(false).New(title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: store, Presence: hub}).(*server)
	ctx := context.Background()
	for _, name := range []string{"Bond", "Oddjob"} {
		require.NoError(t, store.CreatePersona(ctx, 1, name))
	}
	bond, _, _ := store.PersonaByName(ctx, "Bond")
	odd, _, _ := store.PersonaByName(ctx, "Oddjob")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- aries.ServeWithOptions(sctx, ln, s.messenger, aries.ServeOptions{IdleTimeout: noIdle}) }()
	defer func() { cancel(); <-done }()

	a := dialMessenger(t, ln.Addr().String(), s.issueKey(identity{accountID: 1, personaID: bond.ID, personaName: bond.Name}))
	a.call("PSET", fesl.Field{Key: "SHOW", Value: "CHAT"})
	require.Eventually(t, func() bool {
		_, ok := hub.Elsewhere("tsfp", "Bond")
		return ok
	}, time.Second, 10*time.Millisecond)
	auth := a.call("AUTH", fesl.Field{Key: "lkey", Value: s.issueKey(identity{accountID: 1, personaID: odd.ID, personaName: odd.Name})})
	require.Equal(t, msgOK, auth.Code)
	_, ok := hub.Elsewhere("tsfp", "Bond")
	require.False(t, ok, "Bond's presence left with the switch")
}
