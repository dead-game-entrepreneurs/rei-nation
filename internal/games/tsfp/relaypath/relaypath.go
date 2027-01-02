// Package relaypath tracks where each member of a TSFP relay room sends from.
//
// A room gives every member one relay port that stands for them. A router with
// destination-dependent mapping uses a new public port toward each relay port,
// so the relay learns, per port, the source each member uses there and answers
// the member from that port at that address. See
// docs/games/tsfp/online-map.md#relay-assessment.
package relaypath

import "net/netip"

// Room holds one relay room's addressing. Callers serialize access.
type Room[K comparable] struct {
	peers map[K]*peer[K]
}

type peer[K comparable] struct {
	hint   netip.AddrPort       // Theater's observation when the member was added
	latest netip.AddrPort       // the last source seen from the member on any port
	toward map[K]netip.AddrPort // the source it uses toward another member's port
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
	r.peers[key] = &peer[K]{hint: hint, toward: make(map[K]netip.AddrPort)}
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

// Sender finds the member that sent from `from` to target's port: by the
// source learned there, else by Theater's observation, else by public IP. Two
// members behind one IP are told apart only while one has not used this port.
func (r *Room[K]) Sender(target K, from netip.AddrPort) (K, bool) {
	var zero K
	if key, n := r.match(target, func(p *peer[K]) bool { return p.toward[target] == from }); n == 1 {
		return key, true
	}
	if key, n := r.match(target, func(p *peer[K]) bool { return p.hint == from }); n == 1 {
		return key, true
	}
	if key, n := r.match(target, func(p *peer[K]) bool { return p.hint.Addr() == from.Addr() }); n == 1 {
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

// Heard records that sender used `from` toward target's port. It reports
// whether that source is new for the pair.
func (r *Room[K]) Heard(sender, target K, from netip.AddrPort) bool {
	p := r.peers[sender]
	if p == nil {
		return false
	}
	p.latest = from
	if p.toward[target] == from {
		return false
	}
	p.toward[target] = from
	return true
}

// Address is where to send to key from via's relay port: the source key uses
// toward that port, else its latest source, else Theater's observation.
func (r *Room[K]) Address(key, via K) netip.AddrPort {
	p := r.peers[key]
	if p == nil {
		return netip.AddrPort{}
	}
	if from, ok := p.toward[via]; ok {
		return from
	}
	if p.latest.IsValid() {
		return p.latest
	}
	return p.hint
}
