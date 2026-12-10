// Package title is the contract between the server and a title: what a title
// is, which shared services it composes and what it receives to build itself.
package title

import (
	"context"
	"log/slog"
	"net"
	"net/netip"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/presence"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

// Definition is one registered title. The server builds shared services
// first, then each selected title in REI_NATION_GAMES order.
type Definition struct {
	Info game.Info
	// Services lists the shared services the title composes beyond the presence
	// hub, which every title receives.
	Services Services
	New      func(Env) Runtime
	// Serve runs the main TCP listener. Nil uses aries.Serve. A title sets it
	// when its clients need SSL or a different keepalive or idle limit.
	Serve func(context.Context, net.Listener, Runtime) error
	// Validate checks title settings against the advertised address before
	// any listener is bound.
	Validate func(netip.Addr) error
}

// Services are the optional shared services a title composes.
type Services struct {
	// Demangler asks for the shared ProtoMangle service on port 3658.
	Demangler bool
	// DemanglerOther also claims the port's non-probe UDP; one title at most.
	DemanglerOther bool
}

// UsesDemangler reports whether the title needs the shared demangler.
func (s Services) UsesDemangler() bool {
	return s.Demangler || s.DemanglerOther
}

// Runtime is a built title: the main listener's handler plus its other runners.
type Runtime interface {
	aries.Handler
	Services() []service.Runner
}

// Env is what the server hands a title's New.
type Env struct {
	Info     game.Info
	PublicIP netip.Addr
	// Store is the process database; titles type-assert the interfaces they use.
	Store storage.IdentityStore
	Log   *slog.Logger
	// AuxTCP and UDP hold the title's own bound listeners by port.
	AuxTCP map[uint16]net.Listener
	UDP    map[uint16]*net.UDPConn
	// Demangler is set only for titles whose Services request it.
	Demangler *demangler.Service
	// Presence is the process-wide Messenger presence hub.
	Presence *presence.Hub
	// Relay is REI_NATION_RELAY: auto, always or off.
	Relay string
	// RelayDir holds the GoldenEye relay certificate and tokens; RelayForce lists
	// personas (names, IDs or "*") that always join through a relay.
	RelayDir         string
	RelayForce       []string
	SendRecoveryMail func(ctx context.Context, recipient, subject, body string) error
}
