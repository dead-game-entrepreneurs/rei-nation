// Package server binds every listener, builds the shared services and one
// runtime per selected title, and runs them until one fails or ctx ends.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/presence"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// Store is what the server needs from the database: identities for titles and
// a ping for readiness.
type Store interface {
	storage.IdentityStore
	Ping(context.Context) error
}

// Options are the validated process settings.
type Options struct {
	Bind       netip.Addr
	PublicIP   netip.Addr
	HealthPort uint16
	// Env carries the settings copied into every title's title.Env.
	Env title.Env
}

// Run binds health, shared-service and title listeners, then serves them all.
// A bind failure releases everything bound so far.
func Run(ctx context.Context, o Options, selected []title.Definition, store Store, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var listeners []net.Listener
	var packets []*net.UDPConn
	defer func() {
		for _, ln := range listeners {
			ln.Close()
		}
		for _, socket := range packets {
			socket.Close()
		}
	}()
	bind := func(host netip.Addr, port uint16) (net.Listener, error) {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", netip.AddrPortFrom(host, port).String())
		if err != nil {
			return nil, err
		}
		listeners = append(listeners, ln)
		return ln, nil
	}
	bindUDP := func(port uint16) (*net.UDPConn, error) {
		s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(o.Bind, port)))
		if err != nil {
			return nil, err
		}
		packets = append(packets, s)
		return s, nil
	}
	health, err := bind(netip.MustParseAddr("127.0.0.1"), o.HealthPort)
	if err != nil {
		return fmt.Errorf("bind health: %w", err)
	}

	// Shared services come first so titles can depend on them.
	var runners []service.Runner
	hub := presence.New()
	var mangle *demangler.Service
	if slices.ContainsFunc(selected, func(d title.Definition) bool { return d.Services.UsesDemangler() }) {
		ln, err := bind(o.Bind, demangler.Port)
		if err != nil {
			return fmt.Errorf("bind demangler TCP %d: %w", demangler.Port, err)
		}
		udp, err := bindUDP(demangler.Port)
		if err != nil {
			return fmt.Errorf("bind demangler UDP %d: %w", demangler.Port, err)
		}
		mangle = demangler.New(demangler.Options{PublicIP: o.PublicIP, TCP: ln, UDP: udp, Log: log.With("service", "demangler")})
		runners = append(runners, mangle.Runners()...)
	}

	type built struct {
		def title.Definition
		ln  net.Listener
		env title.Env
	}
	var titles []built
	for _, d := range selected {
		ln, err := bind(o.Bind, d.Info.TCPPort)
		if err != nil {
			return fmt.Errorf("bind %s: %w", d.Info.Key, err)
		}
		env := o.Env
		env.Info, env.PublicIP, env.Store, env.Presence = d.Info, o.PublicIP, store, hub
		env.Log = log.With("game", d.Info.Key)
		env.AuxTCP, env.UDP = make(map[uint16]net.Listener), make(map[uint16]*net.UDPConn)
		if d.Services.UsesDemangler() {
			env.Demangler = mangle
		}
		for _, port := range d.Info.AuxTCP {
			if env.AuxTCP[port], err = bind(o.Bind, port); err != nil {
				return fmt.Errorf("bind %s TCP %d: %w", d.Info.Key, port, err)
			}
		}
		for _, port := range d.Info.UDP {
			if env.UDP[port], err = bindUDP(port); err != nil {
				return fmt.Errorf("bind %s UDP %d: %w", d.Info.Key, port, err)
			}
		}
		titles = append(titles, built{d, ln, env})
	}

	ports := make(map[string]int, len(selected))
	public := make([]stats.Title, 0, len(titles))
	handlers := make([]title.Runtime, len(titles))
	for i, t := range titles {
		ports[t.def.Info.Key] = int(t.def.Info.TCPPort)
		handlers[i] = t.def.New(t.env)
		reporter, _ := handlers[i].(stats.Reporter)
		public = append(public, stats.Title{Slug: t.def.Info.Key, Name: t.def.Info.Name,
			Platform: t.def.Info.Platform, Reporter: reporter})
	}
	web := healthServer(store, ports, public, log)
	runners = append(runners, func(context.Context) error {
		err := web.Serve(health)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	if mangle != nil {
		log.Info("demangler listeners ready", "port", demangler.Port, "public_ip", o.PublicIP)
	}
	for i, t := range titles {
		handler := handlers[i]
		runners = append(runners, func(ctx context.Context) error {
			if t.def.Serve != nil {
				return t.def.Serve(ctx, t.ln, handler)
			}
			transport := aries.HeartbeatTransport("~png")
			transport.Log, transport.Listener = t.env.Log, "main"
			return aries.ServeTransport(ctx, t.ln, handler, transport)
		})
		runners = append(runners, handler.Services()...)
		log.Info("title listeners ready", "game", t.def.Info.Key, "bind", t.ln.Addr(), "public_ip", o.PublicIP)
	}

	results := make(chan error, len(runners))
	for _, run := range runners {
		go func() { results <- run(ctx) }()
	}
	var first error
	remaining := len(runners)
	select {
	case <-ctx.Done():
	case first = <-results:
		remaining--
	}
	cancel()
	web.Close()
	for range remaining {
		if err := <-results; first == nil {
			first = err
		}
	}
	return first
}

// healthServer answers /healthz with the selected titles once the database
// responds, and /api/v1/stats with the public stats document (docs/stats-api.md).
func healthServer(store Store, ports map[string]int, public []stats.Title, log *slog.Logger) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/stats", stats.Handler(public, log))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		check, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if store.Ping(check) != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			Games map[string]int `json:"games"`
		}{ports})
	})
	return &http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second}
}
