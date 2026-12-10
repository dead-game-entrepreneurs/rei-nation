package aries

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

type Handler interface {
	Handle(context.Context, *Client, Frame)
	Disconnected(*Client)
}

type Client struct {
	conn                net.Conn
	out                 chan outgoing
	done                chan struct{}
	once                sync.Once
	id                  uint64
	initialReadDeadline atomic.Int64
	// Written before done closes and read only after observing its closure.
	closeReason string
	// log carries conn, ip and port; frames is whether it logs them (debug).
	log    *slog.Logger
	frames bool
	opened time.Time
}

var nextClientID atomic.Uint64

type outgoing struct {
	frame   Frame
	written func()
}

func (c *Client) Addr() netip.Addr {
	return c.conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
}

// LocalAddr is the server address this client connected to.
func (c *Client) LocalAddr() netip.Addr {
	if a, ok := c.conn.LocalAddr().(*net.TCPAddr); ok {
		return a.AddrPort().Addr().Unmap()
	}
	return netip.Addr{}
}

func (c *Client) ID() uint64 { return c.id }

// Log is the connection's logger, carrying its conn, ip and port.
func (c *Client) Log() *slog.Logger {
	if c.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.log
}

// ClearInitialReadDeadline lets an authenticated connection use the transport's normal timeout.
func (c *Client) ClearInitialReadDeadline() { c.initialReadDeadline.Store(0) }

// Send queues in order without letting a slow client hold up a title runtime.
func (c *Client) Send(f Frame) {
	c.SendAfter(f, nil)
}

// SendAfter runs written after the entire frame is written to the connection.
func (c *Client) SendAfter(f Frame, written func()) {
	select {
	case <-c.done:
	case c.out <- outgoing{f, written}:
	default:
		c.CloseWithReason("send queue full")
	}
}

func (c *Client) Close() {
	c.CloseWithReason("closed by server")
}

func (c *Client) CloseWithReason(reason string) {
	c.once.Do(func() {
		c.closeReason = reason
		close(c.done)
		c.conn.Close()
	})
}

func (c *Client) CloseReason() string {
	if c.Closed() {
		return c.closeReason
	}
	return ""
}

func (c *Client) Closed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func Serve(ctx context.Context, ln net.Listener, handler Handler) error {
	return ServeWithHeartbeat(ctx, ln, handler, "~png")
}

// ServeWithHeartbeat uses the keepalive command expected by the connected clients.
func ServeWithHeartbeat(ctx context.Context, ln net.Listener, handler Handler, tag string) error {
	return ServeTransport(ctx, ln, handler, HeartbeatTransport(tag))
}

// HeartbeatTransport is the Aries default: tag every five seconds and a
// 45-second read timeout.
func HeartbeatTransport(tag string) Transport {
	return Transport{Heartbeat: Reply(tag, nil), HeartbeatInterval: 5 * time.Second, ReadTimeout: 45 * time.Second}
}

// ServeOptions sets per-protocol connection behavior.
type ServeOptions struct {
	// Heartbeat is the command sent every five seconds. Empty sends none, for
	// clients that run their own keepalive transaction.
	Heartbeat string
	// IdleTimeout closes a silent client. Zero uses the 45-second Aries default;
	// negative sets no read deadline and leaves dead peers to TCP keepalive.
	IdleTimeout time.Duration
	// AuthTimeout closes a client that has not called ClearInitialReadDeadline in time.
	AuthTimeout time.Duration
	// Log and Listener are as in Transport.
	Log      *slog.Logger
	Listener string
}

func ServeWithOptions(ctx context.Context, ln net.Listener, handler Handler, opts ServeOptions) error {
	transport := Transport{ReadTimeout: opts.IdleTimeout, InitialReadTimeout: opts.AuthTimeout, Log: opts.Log, Listener: opts.Listener}
	if transport.ReadTimeout == 0 {
		transport.ReadTimeout = 45 * time.Second
	} else if transport.ReadTimeout < 0 {
		transport.ReadTimeout = 0
	}
	if opts.Heartbeat != "" {
		transport.Heartbeat, transport.HeartbeatInterval = Reply(opts.Heartbeat, nil), 5*time.Second
	}
	return ServeTransport(ctx, ln, handler, transport)
}

type Transport struct {
	Upgrade            func(net.Conn) (net.Conn, error)
	Heartbeat          Frame
	HeartbeatInterval  time.Duration
	ReadTimeout        time.Duration
	InitialReadTimeout time.Duration
	// Log records connections at info and frame headers at debug; nil logs
	// nothing. Listener names the socket in those lines.
	Log      *slog.Logger
	Listener string
}

func ServeTransport(ctx context.Context, ln net.Listener, handler Handler, transport Transport) error {
	const maxClients = 128
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	var clients sync.WaitGroup
	defer func() {
		cancel()
		stop()
		ln.Close()
		clients.Wait()
	}()
	slots := make(chan struct{}, maxClients)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
			clients.Add(1)
			go func() {
				defer clients.Done()
				defer func() { <-slots }()
				c := newClient(ctx, conn, transport)
				if transport.Upgrade != nil {
					stop := context.AfterFunc(ctx, func() { conn.Close() })
					upgraded, err := transport.Upgrade(conn)
					stop()
					if err != nil {
						conn.Close()
						c.logClosed("transport upgrade failed")
						return
					}
					c.conn = upgraded
				}
				serveClient(ctx, c, handler, transport)
			}()
		default:
			conn.Close()
		}
	}
}

// newClient starts a client for an accepted socket and logs it, before any
// transport upgrade, so failed handshakes are logged too.
func newClient(ctx context.Context, conn net.Conn, transport Transport) *Client {
	c := &Client{conn: conn, out: make(chan outgoing, 256), done: make(chan struct{}), id: nextClientID.Add(1),
		opened: time.Now()}
	if transport.Log != nil {
		remote, _ := conn.RemoteAddr().(*net.TCPAddr)
		local, _ := conn.LocalAddr().(*net.TCPAddr)
		c.log = transport.Log.With("conn", c.id)
		if remote != nil {
			c.log = c.log.With("ip", remote.AddrPort().Addr().Unmap(), "port", remote.Port)
		}
		c.frames = c.log.Enabled(ctx, slog.LevelDebug)
		attrs := []any{"listener", transport.Listener}
		if local != nil {
			attrs = append(attrs, "local_port", local.Port)
		}
		c.log.Info("connection opened", attrs...)
	}
	return c
}

func (c *Client) logClosed(reason string) {
	if c.log != nil {
		c.log.Info("connection closed", "reason", reason, "duration_ms", time.Since(c.opened).Milliseconds())
	}
}

func serveClient(ctx context.Context, c *Client, h Handler, transport Transport) {
	conn := c.conn
	// Detect peers that vanish without a FIN. Wrapped connections such as
	// ssl2.Conn do not expose this, so their listeners enable it on the raw socket.
	if ka, ok := conn.(interface {
		SetKeepAlive(bool) error
		SetKeepAlivePeriod(time.Duration) error
	}); ok {
		ka.SetKeepAlive(true)
		ka.SetKeepAlivePeriod(30 * time.Second)
	}
	if transport.InitialReadTimeout > 0 {
		c.initialReadDeadline.Store(time.Now().Add(transport.InitialReadTimeout).UnixNano())
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { c.CloseWithReason("server shutdown") })
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer c.Close()
		var heartbeat <-chan time.Time
		if transport.HeartbeatInterval > 0 {
			ping := time.NewTicker(transport.HeartbeatInterval)
			defer ping.Stop()
			heartbeat = ping.C
		}
		for {
			var entry outgoing
			beat := false
			select {
			case <-c.done:
				return
			case entry = <-c.out:
			case <-heartbeat:
				entry.frame, beat = transport.Heartbeat, true
			}
			if conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil || entry.frame.Write(conn) != nil {
				c.CloseWithReason("socket write failed")
				cancel()
				return
			}
			if c.frames && !beat {
				c.logFrame("frame sent", entry.frame)
			}
			if entry.written != nil {
				entry.written()
			}
		}
	}()
	defer func() {
		c.Close()
		cancel()
		stop()
		h.Disconnected(c)
		<-writerDone
		c.logClosed(c.closeReason)
	}()
	for {
		var deadline time.Time
		if transport.ReadTimeout > 0 {
			deadline = time.Now().Add(transport.ReadTimeout)
		}
		if initial := c.initialReadDeadline.Load(); initial > 0 {
			initialDeadline := time.Unix(0, initial)
			if deadline.IsZero() || initialDeadline.Before(deadline) {
				deadline = initialDeadline
			}
		}
		if conn.SetReadDeadline(deadline) != nil {
			c.CloseWithReason("could not set read deadline")
			return
		}
		frame, err := Read(conn)
		if err != nil {
			c.CloseWithReason(readCloseReason(err))
			return
		}
		if c.frames {
			c.logFrame("frame received", frame)
		}
		request, cancel := context.WithTimeout(ctx, 5*time.Second)
		h.Handle(request, c, frame)
		cancel()
	}
}

// logFrame records a frame's header only: bodies can hold passwords, keys and
// message text, which are never logged.
func (c *Client) logFrame(msg string, f Frame) {
	c.log.Debug(msg, "tag", f.Tag, "code", hex.EncodeToString(f.Code[:]), "size", len(f.Body))
}

func readCloseReason(err error) string {
	var socketErr net.Error
	switch {
	case errors.Is(err, io.EOF):
		return "peer closed socket"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "peer closed during frame"
	case errors.As(err, &socketErr):
		if socketErr.Timeout() {
			return "socket read timed out"
		}
		return "socket read failed"
	default:
		return "invalid Aries frame"
	}
}
