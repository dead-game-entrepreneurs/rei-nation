// Package game defines the contract between a title and the server process.
package game

import (
	"context"
	"log/slog"
	"net"
	"net/netip"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/connectivity"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

type Definition struct {
	Key     string
	TCPPort uint16
	AuxTCP  []uint16
	UDP     []uint16
	// Demangler asks the process for the shared ProtoMangle service on port
	// 3658. DemanglerOther also claims its non-probe UDP; one title at most.
	Demangler      bool
	DemanglerOther bool
	New            func(Options) Runtime
	// Serve runs the main TCP listener. Nil uses aries.Serve. A title sets it
	// when its clients need SSL or a different keepalive or idle limit.
	Serve    func(context.Context, net.Listener, Runtime) error
	Validate func(netip.Addr) error
}

type Runtime interface {
	aries.Handler
	Services() []func(context.Context) error
}

type Options struct {
	PublicIP netip.Addr
	TCPPort  uint16
	Store    storage.IdentityStore
	Log      *slog.Logger
	AuxTCP   map[uint16]net.Listener
	UDP      map[uint16]*net.UDPConn
	// Demangler is set only for titles whose Definition requests it.
	Demangler *connectivity.Service
	Relay     string
	// RelayDir holds the GoldenEye relay certificate and tokens; RelayForce lists
	// personas (names, IDs or "*") that always join through a relay.
	RelayDir         string
	RelayForce       []string
	SendRecoveryMail func(ctx context.Context, recipient, subject, body string) error
}
