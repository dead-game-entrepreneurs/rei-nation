package gera

import (
	"net/netip"
	"strconv"
	"time"
)

const (
	// voicePairLifetime bounds a pair the client never released, such as one
	// whose player vanished without a Theater notice.
	voicePairLifetime = 3 * time.Hour
	// voiceSeats is the retail match size. Larger host-claimed rooms get no
	// more voice pairs, so one game holds at most 28 demangler sessions.
	voiceSeats = 8
)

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
	hostSeated := false
	for _, other := range g.players {
		hostSeated = hostSeated || other.uid == g.host.personaID
	}
	talkers := len(g.players)
	if !hostSeated {
		talkers++ // an unseated host still gets a pair with every guest
	}
	if talkers > voiceSeats {
		h.srv.opts.Log.Warn("voice pairs skipped: game over retail size", "gid", g.gid, "players", talkers)
		return
	}
	expires := time.Now().Add(voicePairLifetime)
	for _, other := range g.players {
		otherIP, err := netip.ParseAddr(other.ip)
		if other == p || other.uid == 0 || other.uid == p.uid || err != nil {
			continue
		}
		release := d.Admit(voiceSessionID(p.uid, other.uid), otherIP, ip, expires)
		p.addVoice(other, release)
		other.addVoice(p, release)
	}
	// The host talks too before its own seat is approved; nil keys that pair.
	if hostIP, err := netip.ParseAddr(g.hostIP); !hostSeated && err == nil && g.host.personaID != 0 && g.host.personaID != p.uid {
		p.addVoice(nil, d.Admit(voiceSessionID(p.uid, g.host.personaID), hostIP, ip, expires))
	}
}

func (p *gamePlayer) addVoice(other *gamePlayer, release func()) {
	if p.voice == nil {
		p.voice = make(map[*gamePlayer]func())
	}
	p.voice[other] = release
}

// seat puts p in g's seat pid with its voice pairs. A re-approved seat
// replaces its occupant, whose pairs go first. Callers hold h.mu.
func (h *theater) seat(g *hostedGame, pid int, p *gamePlayer) {
	if old := g.players[pid]; old != nil {
		releaseVoice(old)
	}
	g.players[pid] = p
	h.admitVoice(g, p)
}

// releaseVoice withdraws p's demangler pairs and drops them from the other
// members' seats. Callers hold h.mu.
func releaseVoice(p *gamePlayer) {
	for other, release := range p.voice {
		release()
		if other != nil {
			delete(other.voice, p)
		}
	}
	p.voice = nil
}
