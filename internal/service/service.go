// Package service holds what shared services and title runtimes run on: the
// long-running Runner and the UDP and HTTP serving loops. Each shared service
// lives in its own subpackage.
package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// Runner is one long-running part of a service or title, such as a listener
// loop. The server starts every Runner and stops them all when one fails.
type Runner = func(context.Context) error

// ServeUDP reads datagrams from s until ctx ends, passing each to receive with
// its source address unmapped to IPv4.
func ServeUDP(ctx context.Context, s *net.UDPConn, receive func(netip.AddrPort, []byte)) error {
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	// Leave room for the full UDP datagram so large peer packets aren't truncated.
	buf := make([]byte, 65536)
	for {
		n, from, err := s.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		receive(from, buf[:n])
	}
}

// ServeHTTP serves h on listener with the short limits console HTTP clients need.
func ServeHTTP(ctx context.Context, listener net.Listener, h http.Handler) error {
	s := &http.Server{Handler: h, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, MaxHeaderBytes: 4096, BaseContext: func(net.Listener) context.Context { return ctx }}
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	err := s.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
