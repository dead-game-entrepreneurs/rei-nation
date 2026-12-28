// Package bf2142 is Battlefield 2142's FESL on Rei Nation accounts, linked to
// renwspy's GameSpy profiles (docs/games/bf2142/fesl.md).
package bf2142

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/ssl3"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

const (
	gameKey  = "bf2142"
	feslPort = 18300 // upstream's FESL-bf2142 compose service
	// handshakeTimeout bounds the SSL handshake, as ssl2's Accept does.
	handshakeTimeout = 20 * time.Second
	// Partition the client sends in GetObjectInventory (upstream
	// ObjectInventoryRepository.cs).
	domain    = "eagames"
	subdomain = "bf2142"
	partition = "online_content"
)

type country struct {
	Code, Name string
	Region     int
}

type feature struct{ id, status int }

type item struct {
	objectID  string
	entitleID int64
}

// features and inventory are what upstream's web backend granted every
// account: feature 2590 and two Northern Strike booster pack entitlements.
var (
	features     = []feature{{2590, 0}}
	inventory    = []item{{"bf2142_bp1", 114793868}, {"bf2142_bp1", 245445381}}
	dateEntitled = time.Date(2008, 5, 1, 8, 30, 52, 0, time.UTC) // upstream defaultDate
)

// Config is the REI_NATION_BF2142_* settings (docs/configuration.md).
type Config struct {
	CertFile, KeyFile string
	// TLS also serves clients that offer TLS 1.0 or later.
	TLS              bool
	StrCryptKey, TOS string
	MessagingHost    string
	MessagingPort    int
	TheaterHost      string
	TheaterPort      int
	RenwspyURL       string
	LinkTokenFile    string
	linker           Linker // tests only
	now              func() time.Time
}

// Definition registers the title; Validate loads its files.
func Definition(c Config) title.Definition {
	var ssl *ssl3.Config
	var crypt *stringCrypter
	var tos string
	link := c.linker
	return title.Definition{
		Info: game.Info{Key: gameKey, Name: "Battlefield 2142", Platform: "PC", TCPPort: feslPort},
		Validate: func(netip.Addr) error {
			var err error
			if ssl, err = ssl3.LoadConfig(c.CertFile, c.KeyFile); err != nil {
				return fmt.Errorf("load BF2142 FESL certificate and key: %w", err)
			}
			if c.TLS {
				ssl.TLS = &tls.Config{Certificates: []tls.Certificate{ssl.TLSCertificate()}, MinVersion: tls.VersionTLS10}
			}
			if c.StrCryptKey != "" {
				if crypt, err = loadStringCrypter(c.StrCryptKey); err != nil {
					return fmt.Errorf("REI_NATION_BF2142_STRCRYPT_KEY: %w", err)
				}
			}
			if c.TOS != "" {
				b, err := os.ReadFile(c.TOS)
				if err != nil {
					return fmt.Errorf("REI_NATION_BF2142_TOS: %w", err)
				}
				tos = string(b)
			}
			if link == nil {
				token, err := loadToken(c.LinkTokenFile)
				if err != nil {
					return err
				}
				link = newHTTPLinker(c.RenwspyURL, token)
			}
			return nil
		},
		New: func(env title.Env) title.Runtime {
			log := env.Log
			if log == nil {
				log = slog.Default()
			}
			store, _ := env.Store.(accountStore)
			now := c.now
			if now == nil {
				now = time.Now
			}
			return &server{
				store: store, link: link, log: log, tos: tos, crypt: crypt, now: now, start: now(),
				hello: helloFields{c.MessagingHost, c.TheaterHost, c.MessagingPort, c.TheaterPort},
				peers: make(map[*aries.Client]*peer),
			}
		},
		Serve: func(ctx context.Context, ln net.Listener, rt title.Runtime) error {
			return aries.ServeTransport(ctx, keepaliveListener{ln}, rt, aries.Transport{
				Upgrade: func(raw net.Conn) (net.Conn, error) {
					// A client that never finishes the handshake gives up its slot.
					if err := raw.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
						return nil, err
					}
					conn := ssl3.Server(raw, ssl)
					if err := conn.Handshake(); err != nil {
						return nil, err
					}
					return conn, raw.SetDeadline(time.Time{})
				},
				// Upstream's activity timeout is twice its 120 s ping.
				ReadTimeout: 2 * pingInterval, InitialReadTimeout: 30 * time.Second,
				Log: rt.(*server).log, Listener: "fesl",
			})
		},
	}
}

// loadToken reads the renwspy link token, shared with
// RENWSPY_EA_LINK_TOKEN_FILE.
func loadToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("REI_NATION_BF2142_LINK_TOKEN_FILE: %w", err)
	}
	token := strings.TrimSpace(string(b))
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("REI_NATION_BF2142_LINK_TOKEN_FILE must hold one token of at least 32 characters")
	}
	return token, nil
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
