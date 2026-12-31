package demangler

import (
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// serveV1 answers ProtoMangle 1.0, the DirtySock revision NASCAR 04,
// GoldenEye and The Sims Bustin' Out ship. The wire format is described in docs/services/demangler.md.
func (d *Service) serveV1(r *http.Request, source netip.Addr) (string, bool) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/getPeerAddress":
		return d.getPeer(r, source), true
	case r.Method == http.MethodPost && r.URL.Path == "/connectionStatus":
		d.log.Info("demangler connection status", "source", source, "status", clip(r.Form.Get("status")),
			"feature", clip(r.Form.Get("gameFeatureID")), "latency", clip(r.Form.Get("latency")))
		return "", true
	}
	return "", false
}

func (d *Service) getPeer(r *http.Request, source netip.Addr) string {
	const failure = "status=failure\n"
	cookie, err := r.Cookie("sessionID")
	localIP, ipErr := netip.ParseAddr(r.Form.Get("myIP"))
	localPort, portErr := strconv.ParseUint(r.Form.Get("myPort"), 10, 16)
	if err != nil || ipErr != nil || !localIP.Is4() || portErr != nil || localPort == 0 {
		return failure
	}
	id := strings.ToLower(strings.Trim(cookie.Value, "\""))
	body, found := d.lookup(id, source, netip.AddrPortFrom(localIP, uint16(localPort)))
	if !found {
		// Titles derive the ID from persona names or IDs; logging it lets a
		// live test confirm the derivation.
		d.log.Info("demangler lookup missed", "source", source, "session", clip(id))
	}
	return body
}

// lookup answers a getPeerAddress request under d.mu and reports whether the
// session existed, so the caller can log a miss without holding the lock.
func (d *Service) lookup(id string, source netip.Addr, local netip.AddrPort) (string, bool) {
	const failure = "status=failure\n"
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	var s *session
	for _, candidate := range slices.Backward(d.sessions[id]) {
		if !now.After(candidate.expires) && slices.Contains(candidate.ip[:], source) {
			s = candidate
			break
		}
	}
	if s == nil {
		return failure, false
	}
	i := -1
	for index, candidate := range s.clients {
		if s.ip[index] == source && candidate.local == local {
			i = index
			break
		}
	}
	if i == -1 {
		for index, candidate := range s.clients {
			if s.ip[index] == source && !candidate.local.IsValid() {
				i = index
				s.clients[i].local, s.clients[i].claimed = local, now
				break
			}
		}
	}
	if i == -1 {
		return failure, true
	}
	me, other := s.clients[i], s.clients[1-i]
	// A relayed peer needs only its own NAT mapping open. Peers behind one
	// router may report the same LAN endpoint and share a slot, so waiting
	// for the other slot could stall them.
	if s.via.IsValid() && now.Sub(me.seen) < time.Minute {
		return fmt.Sprintf("status=success\npeerIP=%s\npeerPort=%d\n", s.via.Addr(), s.via.Port()), true
	}
	if !s.via.IsValid() && now.Sub(me.seen) < time.Minute && now.Sub(other.seen) < time.Minute {
		addr := other.observed
		if s.ip[0] == s.ip[1] && other.local.Addr().IsPrivate() {
			addr = other.local
		}
		return fmt.Sprintf("status=success\npeerIP=%s\npeerPort=%d\n", addr.Addr(), addr.Port()), true
	}
	return fmt.Sprintf("status=probe\ntargetIP-0=%s\ntargetPort-0=%d\ntag-0=%s\nsendCount-0=4\nsourcePort-0=%d\n",
		d.publicIP, d.port, me.tag, local.Port()), true
}
