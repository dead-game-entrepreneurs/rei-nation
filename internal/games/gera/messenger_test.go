package gera

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/fesl"
)

func TestMessengerAuthAndPresence(t *testing.T) {
	s := newTestServer(t)
	key := s.issueKey(identity{accountID: 1, personaID: 7, personaName: "Agent47"})

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- aries.ServeWithOptions(ctx, ln, s.messenger, aries.ServeOptions{IdleTimeout: time.Minute})
	}()
	defer func() {
		cancel()
		<-done
		ln.Close()
	}()

	conn, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	call := func(kind string, fields ...fesl.Field) fesl.Message {
		t.Helper()
		require.NoError(t, fesl.Packet(kind, 0, fields...).Write(conn))
		f, err := aries.Read(conn)
		require.NoError(t, err)
		return fesl.Decode(f)
	}

	// A request before AUTH is rejected with the "auth" status.
	require.Equal(t, msgAuth, call("RGET", fesl.Field{Key: "id", Value: "1"}).Code, "pre-auth RGET code")

	// A bad key is rejected.
	require.Equal(t, msgAuth,
		call("AUTH", fesl.Field{Key: "id", Value: "2"}, fesl.Field{Key: "lkey", Value: "deadbeef"}).Code, "bad-key AUTH code")

	// The real key authenticates and returns the persona name.
	authed := call("AUTH", fesl.Field{Key: "id", Value: "3"}, fesl.Field{Key: "lkey", Value: key})
	require.Equal(t, "AUTH", authed.Service, "AUTH reply service")
	require.Equal(t, msgOK, authed.Code, "AUTH reply code")
	expectField(t, authed, "USER", "Agent47")
	expectField(t, authed, "ID", "3")

	require.Equal(t, msgOK,
		call("PSET", fesl.Field{Key: "id", Value: "4"}, fesl.Field{Key: "show", Value: "CHAT"}).Code, "PSET code")
	ping := call("PING", fesl.Field{Key: "id", Value: "5"})
	require.Equal(t, "PING", ping.Service, "PING reply service")
	require.Equal(t, msgOK, ping.Code, "PING reply code")
	roster := call("RGET", fesl.Field{Key: "id", Value: "6"}, fesl.Field{Key: "list", Value: "B"})
	expectField(t, roster, "SIZE", "0")
}
