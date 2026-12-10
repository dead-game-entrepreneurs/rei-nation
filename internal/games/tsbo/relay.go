package tsbo

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
)

const (
	// relayPort is where relayed Sims send game traffic after the demangler
	// points them here; voicePort carries headset audio to the same peer IP.
	relayPort = uint16(10901)
	voicePort = uint16(6000)
	maxPairs  = 128
)

// forcedDirectTarget is TEST-NET-1, so a forced relay's direct attempt fails
// without reaching any host.
const forcedDirectTarget = "192.0.2.1"

// relay forwards a pair's datagrams by source address. The game sends no
// lobby identity, so each public address belongs to one pair at a time.
type relay struct {
	mu          sync.Mutex
	mode        string
	endpoint    netip.AddrPort
	game, voice *net.UDPConn
	pairs       map[netip.Addr]*relayPair
}

type relayPair struct {
	address     [2]netip.Addr
	game, voice [2]netip.AddrPort
	active      time.Time // last forwarded datagram
	expires     time.Time
	ends        time.Time
}

func newRelay(mode string, endpoint netip.AddrPort, game, voice *net.UDPConn) *relay {
	return &relay{mode: mode, endpoint: endpoint, game: game, voice: voice, pairs: make(map[netip.Addr]*relayPair)}
}

func (r *relay) forced() bool {
	return r != nil && r.mode == "always"
}

func wanAddress(addr netip.Addr) bool {
	return addr.Is4() && addr.IsGlobalUnicast() && !addr.IsPrivate() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(addr)
}

// admit reserves the relay for a pair's fallback and returns its release, or
// nil with refused set when the relay wanted the pair but had no room.
func (r *relay) admit(host, guest netip.Addr) (release func(), refused bool) {
	if r == nil || r.mode == "off" || host == guest {
		return nil, false
	}
	if r.mode != "always" && (!wanAddress(host) || !wanAddress(guest)) {
		return nil, false
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.pairs {
		if now.After(p.expires) {
			r.drop(p)
		}
	}
	for _, ip := range []netip.Addr{host, guest} {
		if p := r.pairs[ip]; p != nil {
			// The lobby already released these Sims' own pairs, so a pair active
			// in the last minute belongs to another console on the same address.
			if now.Sub(p.active) < time.Minute {
				return nil, true
			}
			r.drop(p)
		}
	}
	if len(r.pairs) >= 2*maxPairs {
		return nil, true
	}
	// The fallback starts within 160 s of +ses; traffic extends the hold.
	// Admission counts as activity, so the direct attempt keeps its pair.
	p := &relayPair{address: [2]netip.Addr{host, guest}, active: now, expires: now.Add(5 * time.Minute),
		ends: now.Add(6 * time.Hour)}
	r.pairs[host], r.pairs[guest] = p, p
	return sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.drop(p)
	}), false
}

// drop removes p. Callers hold r.mu.
func (r *relay) drop(p *relayPair) {
	for _, ip := range p.address {
		if r.pairs[ip] == p {
			delete(r.pairs, ip)
		}
	}
}

func (r *relay) forward(voice bool, from netip.AddrPort, data []byte) {
	if len(data) == 0 {
		return
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.pairs[from.Addr()]
	if p == nil || now.After(p.expires) {
		return
	}
	side := 0
	if from.Addr() == p.address[1] {
		side = 1
	}
	endpoints, out := &p.game, r.game
	if voice {
		endpoints, out = &p.voice, r.voice
	}
	if current := endpoints[side]; current.IsValid() && current != from {
		return
	}
	endpoints[side] = from
	p.active = now
	p.expires = now.Add(10 * time.Minute)
	if p.ends.Before(p.expires) {
		p.expires = p.ends
	}
	if to := endpoints[1-side]; to.IsValid() && out.SetWriteDeadline(now.Add(100*time.Millisecond)) == nil {
		out.WriteToUDPAddrPort(data, to)
	}
}

func (r *relay) runners() []service.Runner {
	return []service.Runner{
		func(ctx context.Context) error {
			return service.ServeUDP(ctx, r.game, func(from netip.AddrPort, data []byte) { r.forward(false, from, data) })
		},
		func(ctx context.Context) error {
			return service.ServeUDP(ctx, r.voice, func(from netip.AddrPort, data []byte) { r.forward(true, from, data) })
		},
	}
}
