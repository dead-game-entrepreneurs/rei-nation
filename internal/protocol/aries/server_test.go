package aries

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type deadlineHandler struct {
	clear        bool
	handled      chan struct{}
	disconnected chan struct{}
}

func (h *deadlineHandler) Handle(_ context.Context, c *Client, _ Frame) {
	if h.clear {
		c.ClearInitialReadDeadline()
	}
	h.handled <- struct{}{}
}

func (h *deadlineHandler) Disconnected(*Client) { close(h.disconnected) }

func TestInitialReadDeadlineClearsAfterAuthentication(t *testing.T) {
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	h := &deadlineHandler{clear: true, handled: make(chan struct{}, 2), disconnected: make(chan struct{})}
	transport := Transport{InitialReadTimeout: 40 * time.Millisecond}
	go serveClient(ctx, newClient(ctx, server, transport), h, transport)
	frame := Frame{Tag: "AUTH", Terminate: true}
	require.NoError(t, frame.Write(client))
	<-h.handled
	time.Sleep(80 * time.Millisecond)
	require.NoError(t, client.SetWriteDeadline(time.Now().Add(time.Second)))
	require.NoError(t, frame.Write(client), "authenticated connection retained initial deadline")
	<-h.handled
	cancel()
	select {
	case <-h.disconnected:
	case <-time.After(time.Second):
		require.FailNow(t, "connection did not stop")
	}
}

func TestInitialReadDeadlineClosesIdleClient(t *testing.T) {
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close() })
	h := &deadlineHandler{handled: make(chan struct{}, 1), disconnected: make(chan struct{})}
	transport := Transport{InitialReadTimeout: 20 * time.Millisecond}
	go serveClient(t.Context(), newClient(t.Context(), server, transport), h, transport)
	select {
	case <-h.disconnected:
	case <-time.After(time.Second):
		require.FailNow(t, "idle connection outlived initial deadline")
	}
}
