package gera

import (
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// voicePairLifetime bounds a pair the client never released, such as one
// whose player vanished without a Theater notice.
const voicePairLifetime = 3 * time.Hour

// voiceSessionID mirrors the client's "%ligera%li" ProtoMangle session ID,
// smaller user ID first; see docs/games/gera/internet-play.md.
func voiceSessionID(a, b int64) string {
	if b < a {
		a, b = b, a
	}
	return strconv.FormatInt(a, 10) + "gera" + strconv.FormatInt(b, 10)
}

// admitVoice lets p and every other member of g look each other up in the
// demangler. Callers hold h.mu.
func (h *theater) admitVoice(g *hostedGame, p *gamePlayer) {
	d := h.srv.opts.Demangler
	ip, err := netip.ParseAddr(p.ip)
	if d == nil || err != nil || p.uid == 0 {
		return
	}
	expires := time.Now().Add(voicePairLifetime)
	hostSeated := false
	for _, other := range g.players {
		hostSeated = hostSeated || other.uid == g.host.personaID
		otherIP, err := netip.ParseAddr(other.ip)
		if other == p || other.uid == 0 || other.uid == p.uid || err != nil {
			continue
		}
		release := sync.OnceFunc(d.Admit(voiceSessionID(p.uid, other.uid), otherIP, ip, expires))
		p.voice = append(p.voice, release)
		other.voice = append(other.voice, release)
	}
	// The host talks too even before its own seat is approved.
	if hostIP, err := netip.ParseAddr(g.hostIP); !hostSeated && err == nil && g.host.personaID != 0 && g.host.personaID != p.uid {
		p.voice = append(p.voice, sync.OnceFunc(d.Admit(voiceSessionID(p.uid, g.host.personaID), hostIP, ip, expires)))
	}
}

// releaseVoice withdraws p's demangler pairs. Callers hold h.mu.
func releaseVoice(p *gamePlayer) {
	for _, release := range p.voice {
		release()
	}
	p.voice = nil
}
