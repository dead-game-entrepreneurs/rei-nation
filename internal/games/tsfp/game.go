// Package tsfp implements the TimeSplitters: Future Perfect PlayStation 2 services.
package tsfp

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/ssl2"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

const (
	gameKey       = "tsfp"
	feslPort      = 18070
	theaterPort   = 18071
	messengerPort = 18072
)

type RemoteRelayConfig struct {
	TokensFile, CertFile, KeyFile string
}

func Definition(certFile, keyFile, relayAddress string, remote ...RemoteRelayConfig) title.Definition {
	var transport *ssl2.Server
	var relayIP netip.Addr
	var relayHub *remoteRelayHub
	var relayConfig RemoteRelayConfig
	if len(remote) != 0 {
		relayConfig = remote[0]
	}
	auxTCP := []uint16{theaterPort, messengerPort}
	if relayConfig.TokensFile != "" {
		auxTCP = append(auxTCP, relayControlPort)
	}
	return title.Definition{
		Info: game.Info{Key: gameKey, Name: "TimeSplitters: Future Perfect", Platform: "PS2", TCPPort: feslPort, AuxTCP: auxTCP, UDP: []uint16{theaterPort}},
		Validate: func(publicIP netip.Addr) error {
			var err error
			transport, err = ssl2.Load(certFile, keyFile)
			if err != nil {
				return fmt.Errorf("load TSFP FESL certificate and key: %w", err)
			}
			if relayAddress == "" {
				if relayConfig.TokensFile != "" {
					return fmt.Errorf("set REI_NATION_TSFP_RELAY_IP for the remote relay")
				}
				return nil
			}
			relayIP, err = netip.ParseAddr(relayAddress)
			if err != nil || !relayIP.Is4() || relayIP.IsUnspecified() || relayIP.IsMulticast() ||
				relayIP == netip.MustParseAddr("255.255.255.255") || relayIP == publicIP {
				return fmt.Errorf("REI_NATION_TSFP_RELAY_IP must be a distinct reachable IPv4 address")
			}
			if relayConfig.TokensFile != "" {
				if relayConfig.CertFile == "" || relayConfig.KeyFile == "" {
					return fmt.Errorf("set both REI_NATION_TSFP_RELAY_CONTROL_CERT and REI_NATION_TSFP_RELAY_CONTROL_KEY")
				}
				relayHub, err = newRemoteRelayHub(relayIP, relayConfig.TokensFile,
					relayConfig.CertFile, relayConfig.KeyFile)
				if err != nil {
					return fmt.Errorf("load TSFP relay control certificate: %w", err)
				}
				return nil
			}
			socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(relayIP, 0)))
			if err != nil {
				return fmt.Errorf("bind REI_NATION_TSFP_RELAY_IP: %w", err)
			}
			return socket.Close()
		},
		New: func(opts title.Env) title.Runtime {
			keys := &loginKeys{keys: make(map[string]sessionKey)}
			log := opts.Log
			if log == nil {
				log = slog.Default()
			}
			f := &fesl{opts: opts, keys: keys, clients: make(map[*aries.Client]*feslSession), log: log}
			if relayHub != nil {
				relayHub.log = log
			}
			f.theater = newTheater(keys, relayIP, opts.Relay, relayHub)
			f.theater.udp = opts.UDP[theaterPort]
			f.theater.log = log
			f.messenger = newMessenger(keys, opts.Store)
			f.messenger.log = log
			f.messenger.hub = opts.Presence
			f.content, _ = opts.Store.(storage.TSFPStore)
			f.ranking, _ = opts.Store.(storage.TSFPRankStore)
			return f
		},
		Serve: func(ctx context.Context, ln net.Listener, h title.Runtime) error {
			return aries.ServeTransport(ctx, ln, h, aries.Transport{
				Upgrade: transport.Accept, Heartbeat: packet("fsys", "TXN", "Ping"),
				HeartbeatInterval: time.Minute, ReadTimeout: 300 * time.Second,
				Log: h.(*fesl).opts.Log, Listener: "fesl",
			})
		},
	}
}

func (f *fesl) Services() []func(context.Context) error {
	services := []func(context.Context) error{
		func(ctx context.Context) error {
			return aries.ServeTransport(ctx, f.opts.AuxTCP[theaterPort], f.theater, aries.Transport{
				Heartbeat: aries.Frame{Tag: "PING", Terminate: true}, HeartbeatInterval: 30 * time.Second,
				ReadTimeout: 100 * time.Second, Log: f.opts.Log, Listener: "theater",
			})
		},
		func(ctx context.Context) error {
			return service.ServeUDP(ctx, f.opts.UDP[theaterPort], f.theater.echo)
		},
		func(ctx context.Context) error {
			ln := f.opts.AuxTCP[messengerPort]
			return aries.ServeTransport(ctx, keepaliveListener{ln}, f.messenger,
				aries.Transport{InitialReadTimeout: 20 * time.Second, Log: f.opts.Log, Listener: "messenger"})
		},
		func(ctx context.Context) error { return f.theater.sweep(ctx, f.opts.UDP[theaterPort]) },
	}
	if f.messenger.store != nil && f.messenger.hub != nil {
		services = append(services, f.messenger.hub.Follow(gameKey, f.messenger.remotePresence))
	}
	if f.theater.relayHub != nil {
		services = append(services, func(ctx context.Context) error {
			return f.theater.relayHub.serve(ctx, f.opts.AuxTCP[relayControlPort])
		})
	}
	return services
}

type keepaliveListener struct{ net.Listener }

func (l keepaliveListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetKeepAliveConfig(net.KeepAliveConfig{
			Enable: true, Idle: 30 * time.Second, Interval: 15 * time.Second, Count: 4,
		})
	}
	return conn, err
}

type sessionKey struct {
	persona storage.Persona
	expires time.Time
}

type loginKeys struct {
	mu   sync.Mutex
	keys map[string]sessionKey
}

const maxLoginKeys = 4096
const maxPersonaLoginKeys = 4

func (k *loginKeys) issue(p storage.Persona) string {
	// Account-level keys have no authority to enter Theater or Messenger.
	key := token(24)
	if p.ID == 0 {
		return key
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	now := time.Now()
	var oldestID string
	var oldest time.Time
	personaKeys := 0
	for id, entry := range k.keys {
		if !now.Before(entry.expires) {
			delete(k.keys, id)
			continue
		}
		if entry.persona.ID == p.ID {
			personaKeys++
			if oldestID == "" || entry.expires.Before(oldest) {
				oldestID, oldest = id, entry.expires
			}
		}
	}
	if personaKeys >= maxPersonaLoginKeys {
		delete(k.keys, oldestID)
	}
	if len(k.keys) >= maxLoginKeys {
		oldestID = ""
		for id, entry := range k.keys {
			if oldestID == "" || entry.expires.Before(oldest) {
				oldestID, oldest = id, entry.expires
			}
		}
		delete(k.keys, oldestID)
	}
	k.keys[key] = sessionKey{p, now.Add(24 * time.Hour)}
	return key
}

func (k *loginKeys) lookup(key string) (storage.Persona, bool) {
	if len(key) != 48 {
		return storage.Persona{}, false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	entry, ok := k.keys[key]
	if ok && !time.Now().Before(entry.expires) {
		delete(k.keys, key)
		ok = false
	}
	return entry.persona, ok
}
