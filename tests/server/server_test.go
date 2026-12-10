package server_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/nascar04"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/server"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

func TestFailedBindReleasesPreviouslyBoundHealthPort(t *testing.T) {
	held, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer held.Close()
	healthProbe, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	healthPort := healthProbe.Addr().(*net.TCPAddr).AddrPort().Port()
	healthProbe.Close()
	address := netip.MustParseAddr("127.0.0.1")
	g := nascar04.Definition()
	g.Info.TCPPort = held.Addr().(*net.TCPAddr).AddrPort().Port()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	err = server.Run(context.Background(), server.Options{Bind: address, PublicIP: address, HealthPort: healthPort},
		[]title.Definition{g}, nil, log)
	require.Error(t, err, "started with an occupied title listener")
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(healthPort))))
	require.NoError(t, err, "health listener leaked after startup failed")
	l.Close()
}
