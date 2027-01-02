// Package relaypath learns, per relay port, the source each relay room member
// sends from. See docs/games/tsfp/online-map.md#relay-assessment.
package relaypath

import (
	"net/netip"
	"time"
)

// RebindAfter is how long a learned source must be quiet before another port
// at the same public IP may take its place.
const RebindAfter = 10 * time.Second

// Room holds one relay room's addressing. Callers serialize access.
type Room[K comparable] struct {
	peers map[K]*peer[K]
}

type peer[K comparable] struct {
	hint   netip.AddrPort // Theater's observation when the member was added
	latest netip.AddrPort // the last source seen from the member on any port
	toward map[K]source   // the source it uses toward another member's port
}

type source struct {
	from  netip.AddrPort
	heard time.Time
}

// Set adds a member or updates its Theater observation. A new public IP
// starts the member over; the same IP keeps what was learned.
func (r *Room[K]) Set(key K, hint netip.AddrPort) {
	if r.peers == nil {
		r.peers = make(map[K]*peer[K])
	}
	if p := r.peers[key]; p != nil && p.hint.Addr() == hint.Addr() {
		p.hint = hint
		return
	}
	r.peers[key] = &peer[K]{hint: hint, toward: make(map[K]source)}
}

// Remove forgets a member and every source learned toward its port.
func (r *Room[K]) Remove(key K) {
	delete(r.peers, key)
	for _, p := range r.peers {
		delete(p.toward, key)
	}
}

// Hint is the Theater observation a member was added with.
func (r *Room[K]) Hint(key K) netip.AddrPort {
	if p := r.peers[key]; p != nil {
		return p.hint
	}
	return netip.AddrPort{}
}

// Sender finds who sent from `from` to target's port: by learned source, else,
// among members not active on that port, by Theater's observation or public IP.
func (r *Room[K]) Sender(target K, from netip.AddrPort, now time.Time) (K, bool) {
	var zero K
	if key, n := r.match(target, func(p *peer[K]) bool {
		s, ok := p.toward[target]
		return ok && s.from == from
	}); n == 1 {
		return key, true
	}
	idle := func(p *peer[K]) bool {
		s, ok := p.toward[target]
		return !ok || now.Sub(s.heard) >= RebindAfter
	}
	if key, n := r.match(target, func(p *peer[K]) bool { return idle(p) && p.hint == from }); n == 1 {
		return key, true
	}
	if key, n := r.match(target, func(p *peer[K]) bool { return idle(p) && p.hint.Addr() == from.Addr() }); n == 1 {
		return key, true
	}
	if key, n := r.match(target, func(p *peer[K]) bool {
		_, heard := p.toward[target]
		return !heard && p.hint.Addr() == from.Addr()
	}); n == 1 {
		return key, true
	}
	return zero, false
}

func (r *Room[K]) match(target K, ok func(*peer[K]) bool) (K, int) {
	var found K
	n := 0
	for key, p := range r.peers {
		if key != target && ok(p) {
			found, n = key, n+1
		}
	}
	return found, n
}

// Heard records that sender used `from` toward target's port at now. It
// reports whether that source is new for the pair.
func (r *Room[K]) Heard(sender, target K, from netip.AddrPort, now time.Time) bool {
	p := r.peers[sender]
	if p == nil {
		return false
	}
	p.latest = from
	fresh := p.toward[target].from != from
	p.toward[target] = source{from: from, heard: now}
	return fresh
}

// Address is where to send to key from via's relay port: the source key uses
// toward that port, else its latest source, else Theater's observation.
func (r *Room[K]) Address(key, via K) netip.AddrPort {
	p := r.peers[key]
	if p == nil {
		return netip.AddrPort{}
	}
	if s, ok := p.toward[via]; ok {
		return s.from
	}
	if p.latest.IsValid() {
		return p.latest
	}
	return p.hint
}
