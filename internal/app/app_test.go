package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/connectivity"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/gera"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/nascar04"
)

func TestSelect(t *testing.T) {
	address := netip.MustParseAddr("127.0.0.1")
	conf := Config{Games: "nascar04", Bind: address, PublicIP: address, HealthPort: 8086}
	g := nascar04.Definition()
	if got, err := conf.Select([]game.Definition{g}); err != nil || len(got) != 1 {
		t.Fatalf("select NASCAR: %v, %v", got, err)
	}
	for _, titles := range []string{"", "typo", "nascar04,nascar04", "nascar04,"} {
		invalid := conf
		invalid.Games = titles
		if _, err := invalid.Select([]game.Definition{g}); err == nil {
			t.Fatalf("accepted title list %q", titles)
		}
	}
	conf.HealthPort = g.TCPPort
	if _, err := conf.Select([]game.Definition{g}); err == nil {
		t.Fatal("accepted overlapping health and game ports")
	}
}

func TestFailedBindReleasesPreviouslyBoundHealthPort(t *testing.T) {
	held, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	healthProbe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	healthPort := healthProbe.Addr().(*net.TCPAddr).AddrPort().Port()
	healthProbe.Close()
	address := netip.MustParseAddr("127.0.0.1")
	conf := Config{Games: "nascar04", Bind: address, PublicIP: address, HealthPort: healthPort}
	g := nascar04.Definition()
	g.TCPPort = held.Addr().(*net.TCPAddr).AddrPort().Port()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := Run(context.Background(), conf, []game.Definition{g}, nil, log); err == nil {
		t.Fatal("started with an occupied title listener")
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(healthPort))))
	if err != nil {
		t.Fatal("health listener leaked after startup failed", err)
	}
	l.Close()
}

func TestSelectSharesDemanglerPort(t *testing.T) {
	address := netip.MustParseAddr("127.0.0.1")
	conf := Config{Games: "nascar04,gera,peer", Bind: address, PublicIP: address, HealthPort: 8086}
	// A second ProtoMangle title must not collide with NASCAR on port 3658.
	peer := game.Definition{Key: "peer", TCPPort: 20000, Demangler: true, New: func(game.Options) game.Runtime { return nil }}
	registry := []game.Definition{nascar04.Definition(), gera.Definition(false), peer}
	if got, err := conf.Select(registry); err != nil || len(got) != 3 {
		t.Fatalf("select demangler titles: %v, %v", got, err)
	}
	for name, change := range map[string]func(*game.Definition){
		"second UDP claim": func(d *game.Definition) { d.DemanglerOther = true },
		"own TCP 3658":     func(d *game.Definition) { d.AuxTCP = []uint16{connectivity.DemanglerPort} },
		"own UDP 3658":     func(d *game.Definition) { d.UDP = []uint16{connectivity.DemanglerPort} },
	} {
		invalid, pair := peer, conf
		change(&invalid)
		pair.Games = "nascar04,peer"
		if _, err := pair.Select([]game.Definition{nascar04.Definition(), invalid}); err == nil || !strings.Contains(err.Error(), "demangler") {
			t.Fatalf("%s: got %v", name, err)
		}
	}
	conf.Games, conf.HealthPort = "nascar04", connectivity.DemanglerPort
	if _, err := conf.Select(registry); err == nil {
		t.Fatal("accepted health port on the demangler port")
	}
}
