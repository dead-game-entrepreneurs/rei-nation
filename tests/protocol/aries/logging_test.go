package aries_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

type echoHandler struct{}

func (echoHandler) Handle(_ context.Context, c *aries.Client, f aries.Frame) {
	c.Send(aries.Reply(f.Tag, map[string]string{"OK": "1"}))
}
func (echoHandler) Disconnected(*aries.Client) {}

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// Connections are logged at info and frame headers at debug, never bodies.
func TestTransportLogsConnectionsAndFrameHeaders(t *testing.T) {
	var out lockedLog
	log := slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- aries.ServeTransport(ctx, ln, echoHandler{}, aries.Transport{ReadTimeout: time.Minute, Log: log, Listener: "test"})
	}()
	conn, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	require.NoError(t, aries.Reply("auth", map[string]string{"PASS": "synthetic-secret"}).Write(conn))
	reply, err := aries.Read(conn)
	require.NoError(t, err)
	require.Equal(t, "auth", reply.Tag)
	conn.Close()
	require.Eventually(t, func() bool { return strings.Contains(out.String(), "connection closed") }, time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)

	logs := out.String()
	for _, want := range []string{`"msg":"connection opened"`, `"listener":"test"`, `"ip":"127.0.0.1"`,
		`"msg":"frame received"`, `"msg":"frame sent"`, `"tag":"auth"`, `"reason":"peer closed socket"`, `"duration_ms"`} {
		require.Contains(t, logs, want)
	}
	require.NotContains(t, logs, "synthetic-secret", "frame bodies are never logged")

	// At info, frames stay out of the log.
	var quiet lockedLog
	info := slog.New(slog.NewJSONHandler(&quiet, nil))
	ln, err = net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel = context.WithCancel(context.Background())
	go func() { done <- aries.ServeTransport(ctx, ln, echoHandler{}, aries.Transport{Log: info}) }()
	conn, err = net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	require.NoError(t, aries.Reply("auth", nil).Write(conn))
	_, err = aries.Read(conn)
	require.NoError(t, err)
	conn.Close()
	require.Eventually(t, func() bool { return strings.Contains(quiet.String(), "connection closed") }, time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	require.NotContains(t, quiet.String(), "frame received")
}

// A connection whose transport upgrade fails, such as an aborted SSL
// handshake, is still logged as opened and closed.
func TestTransportLogsFailedUpgrades(t *testing.T) {
	var out lockedLog
	log := slog.New(slog.NewJSONHandler(&out, nil))
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	upgrade := func(net.Conn) (net.Conn, error) { return nil, errors.New("handshake aborted") }
	go func() {
		done <- aries.ServeTransport(ctx, ln, echoHandler{}, aries.Transport{Upgrade: upgrade, Log: log, Listener: "fesl"})
	}()
	conn, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	require.Eventually(t, func() bool { return strings.Contains(out.String(), "connection closed") }, time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	require.Contains(t, out.String(), `"msg":"connection opened"`)
	require.Contains(t, out.String(), `"reason":"transport upgrade failed"`)
}
