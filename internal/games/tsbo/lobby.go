package tsbo

import (
	"crypto/rand"
	"encoding/binary"
	"log/slog"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

type room struct {
	id      int
	name    string
	limit   int
	members map[*player]bool
}

// initialRooms are breakin-in's neighbourhood lobbies, each limited to 24.
func initialRooms() []*room {
	names := []string{"Veronaville", "Strangetown", "Pleasantview", "Belladonna Cove", "Riverblossom Hills"}
	rooms := make([]*room, len(names))
	for i, name := range names {
		rooms[i] = &room{id: i + 1, name: name, limit: 24, members: make(map[*player]bool)}
	}
	return rooms
}

type challenge struct {
	to   *player
	host bool
	kind string
}

// peerSession is one +ses handoff and the demangler and relay holds it took.
type peerSession struct {
	personas [2]string // lowercased host and guest
	started  time.Time
	release  []func()
	// id numbers the visit for the stats document; clients and accounts are
	// the lobby sessions that got +ses (see stats.go).
	id       int
	kind     string
	clients  [2]*aries.Client
	accounts [2]int64
}

// sessionLifetime bounds how long an unreplaced handoff keeps its holds.
const sessionLifetime = 6 * time.Hour

// kindValue matches the KIND the client sends with HOST=1; breakin-in saw only 0.
var kindValue = regexp.MustCompile(`^[0-9]{0,4}$`)

// lobbyEvent carries what handleLobby logs after the lobby lock is released.
type lobbyEvent struct {
	unsupported  string
	started      bool
	host, guest  uint64
	route        string
	refusedPair  bool
	relayRefused bool
}

func (e lobbyEvent) log(log *slog.Logger) {
	if e.unsupported != "" {
		log.Debug("unsupported Aries command", "command", e.unsupported)
	}
	if e.started {
		log.Info("Bustin' Out session handed off", "host_connection", e.host, "guest_connection", e.guest,
			"fallback", e.route)
	}
	if e.relayRefused {
		log.Warn("Bustin' Out relay full or address busy; fallback is direct ProtoMangle", "host_connection", e.host)
	}
	if e.refusedPair {
		log.Warn("demangler session limit reached; session pair not admitted", "host_connection", e.host)
	}
}

func (l *lobby) handleLobby(p *player, tag string, f map[string]string) lobbyEvent {
	// breakin-in ignores lobby commands before a persona is selected.
	if p.persona == "" || l.online[strings.ToLower(p.persona)] != p {
		return lobbyEvent{}
	}
	switch tag {
	case "move":
		l.move(p, nameValue(f["NAME"]))
	case "mesg":
		l.message(p, f)
	case "auxi":
		if text, ok := f["TEXT"]; ok && wireText(text, 2048) {
			p.auxi = text
		}
		p.client.Send(aries.Reply("auxi", map[string]string{"TEXT": p.auxi}))
		if p.room != nil {
			for member := range p.room.members {
				member.client.Send(userInfo(p, member))
			}
		}
	case "chal":
		return l.challenge(p, f)
	case "user":
		p.client.Send(aries.Reply("user", map[string]string{
			"PERS": p.persona, "LAST": wireTime(time.Now()), "STAT": "", "ADDR": p.client.Addr().String(),
			"SERV": l.env.PublicIP.String(), "RANK": "99999", "MESG": p.account.Name,
		}))
	case "onln":
		// breakin-in answers with a +usr row and an echo; an offline name gets onlnimst.
		target := l.online[strings.ToLower(nameValue(f["PERS"]))]
		if target == nil {
			p.client.Send(aries.Reply("onlnimst", nil))
			break
		}
		p.client.Send(userInfo(target, p))
		roomName := ""
		if target.room != nil {
			roomName = target.room.name
		}
		p.client.Send(aries.Reply("onln", map[string]string{"PERS": target.persona, "ROOM": roomName}))
	default:
		// breakin-in leaves unknown commands, including room creation, unanswered.
		return lobbyEvent{unsupported: tag}
	}
	return lobbyEvent{}
}

func (l *lobby) findRoom(name string) *room {
	for _, r := range l.rooms {
		if strings.EqualFold(r.name, name) {
			return r
		}
	}
	return nil
}

func (l *lobby) move(p *player, name string) {
	old := p.room
	l.leave(p)
	// The client ignores +pop for its current room, so the room just left is
	// counted for p only after +who has moved it elsewhere.
	defer func() {
		if old != nil {
			p.client.Send(popInfo(old))
		}
	}()
	r := l.findRoom(name)
	if r == nil {
		// Backing out sends an empty move; +who with RI=0 clears the current room.
		p.client.Send(aries.Reply("move", map[string]string{"NAME": ""}))
		p.client.Send(whoInfo(p, nil))
		return
	}
	if len(r.members) >= r.limit {
		p.client.Send(aries.Reply("movefull", nil))
		p.client.Send(whoInfo(p, nil))
		return
	}
	p.room = r
	r.members[p] = true
	id := strconv.Itoa(r.id)
	p.client.Send(aries.Reply("move", map[string]string{
		"IDENT": id, "NAME": r.name, "COUNT": strconv.Itoa(len(r.members)), "FLAGS": "C",
	}))
	p.client.Send(whoInfo(p, r))
	for member := range r.members {
		member.client.Send(userInfo(p, member))
		if member != p {
			p.client.Send(userInfo(member, p))
		}
	}
	l.broadcastPopulation(r, nil)
}

// leave drops p's challenges and room membership and tells the room.
func (l *lobby) leave(p *player) {
	p.pending = challenge{}
	for _, other := range l.online {
		if other.pending.to == p {
			other.pending = challenge{}
		}
	}
	r := p.room
	if r == nil {
		return
	}
	p.room = nil
	delete(r.members, p)
	gone := aries.Reply("+usr", map[string]string{"I": strconv.FormatInt(p.personaID, 10), "T": strconv.Itoa(len(r.members))})
	left := aries.Reply("+msg", map[string]string{"F": "C", "T": "\"has left the room\"", "N": p.persona})
	for member := range r.members {
		member.client.Send(gone)
		member.client.Send(left)
	}
	l.broadcastPopulation(r, p)
}

// broadcastPopulation sends r's count to every signed-in player except skip.
func (l *lobby) broadcastPopulation(r *room, skip *player) {
	pop := popInfo(r)
	for _, p := range l.online {
		if p != skip {
			p.client.Send(pop)
		}
	}
}

func popInfo(r *room) aries.Frame {
	return aries.Reply("+pop", map[string]string{"Z": strconv.Itoa(r.id) + "/" + strconv.Itoa(len(r.members))})
}

func roomInfo(r *room) aries.Frame {
	return aries.Reply("+rom", map[string]string{
		"I": strconv.Itoa(r.id), "N": r.name, "H": "Rei Nation", "F": "CK",
		"T": strconv.Itoa(len(r.members)), "L": strconv.Itoa(r.limit), "P": "0",
	})
}

// whoInfo tells p its own row and current room; the client reads RT as that
// room's count only when RI changes. A nil room clears it.
func whoInfo(p *player, r *room) aries.Frame {
	id, name, flags, count := "0", "", "", "0"
	if r != nil {
		id, name, flags, count = strconv.Itoa(r.id), r.name, "C", strconv.Itoa(len(r.members))
	}
	return aries.Reply("+who", map[string]string{
		"I": strconv.FormatInt(p.personaID, 10), "N": p.persona, "M": p.account.Name, "F": "",
		"A": p.client.Addr().String(), "S": "", "X": p.auxi, "R": name, "RI": id, "RF": flags, "RT": count,
	})
}

// userInfo is p's room row as viewer sees it. F letters are bit flags: U
// (0x200000) marks the viewer's own row, which the client will not invite
// (0x265100); H is breakin-in's. T is the room's count, which updates the
// viewer's current room.
func userInfo(p, viewer *player) aries.Frame {
	flags, count := "H", "0"
	if p == viewer {
		flags = "HU"
	}
	if p.room != nil {
		count = strconv.Itoa(len(p.room.members))
	}
	return aries.Reply("+usr", map[string]string{
		"I": strconv.FormatInt(p.personaID, 10), "N": p.persona, "M": p.account.Name, "F": flags,
		"A": p.client.Addr().String(), "P": "0", "S": "", "X": p.auxi, "G": "0", "T": count,
	})
}

func (l *lobby) message(p *player, f map[string]string) {
	text, attr := f["TEXT"], f["ATTR"]
	if !wireText(text, 2048) || !wireText(attr, 16) {
		return
	}
	msg := map[string]string{"N": p.persona, "T": text}
	if target, private := f["PRIV"]; private {
		// Private attributes N<x> arrive at the recipient as EP<x>.
		if len(attr) > 1 && attr[0] == 'N' {
			msg["F"] = "EP" + attr[1:]
		}
		if to := l.online[strings.ToLower(nameValue(target))]; to != nil {
			to.client.Send(aries.Reply("+msg", msg))
		}
		return
	}
	if p.room != nil {
		frame := aries.Reply("+msg", msg)
		for member := range p.room.members {
			member.client.Send(frame)
		}
	}
}

// challenge pairs two Sims who name each other in chal; the one sending
// HOST=1 hosts. PERS=* withdraws, as in breakin-in.
func (l *lobby) challenge(p *player, f map[string]string) lobbyEvent {
	p.pending = challenge{}
	target := nameValue(f["PERS"])
	to := l.online[strings.ToLower(target)]
	if target == "*" || to == nil || to == p || p.room == nil || to.room != p.room || !kindValue.MatchString(f["KIND"]) {
		return lobbyEvent{}
	}
	p.pending = challenge{to: to, host: f["HOST"] == "1", kind: f["KIND"]}
	if to.pending.to != p {
		return lobbyEvent{}
	}
	host, guest := p, to
	switch {
	case p.pending.host:
	case to.pending.host:
		host, guest = to, p
	default:
		return lobbyEvent{}
	}
	kind := host.pending.kind
	p.pending, to.pending = challenge{}, challenge{}
	return l.startSession(host, guest, kind)
}

// endSession releases s's holds and forgets it for both personas.
func (l *lobby) endSession(s *peerSession) {
	for _, release := range s.release {
		release()
	}
	for _, name := range s.personas {
		if l.sessions[name] == s {
			delete(l.sessions, name)
		}
	}
}

// startSession sends +ses to both Sims. The client tries the +ses address for
// 10 s, then asks the demangler, whose answer may point at the relay.
func (l *lobby) startSession(host, guest *player, kind string) lobbyEvent {
	now := time.Now()
	// Release both Sims' earlier handoffs, even from closed lobby sockets, so
	// the demangler and relay start fresh for this pair.
	for name, s := range l.sessions {
		if name == strings.ToLower(host.persona) || name == strings.ToLower(guest.persona) ||
			now.Sub(s.started) > sessionLifetime {
			l.endSession(s)
		}
	}
	hostIP, guestIP := host.client.Addr(), guest.client.Addr()
	event := lobbyEvent{started: true, host: host.client.ID(), guest: guest.client.ID(), route: "protomangle"}
	l.nextSession++
	s := &peerSession{personas: [2]string{strings.ToLower(host.persona), strings.ToLower(guest.persona)}, started: now,
		id: l.nextSession, kind: kind, clients: [2]*aries.Client{host.client, guest.client},
		accounts: [2]int64{host.account.ID, guest.account.ID}}
	var via netip.AddrPort
	// Behind one router, consoles that both reported a LAN address meet over
	// the LAN. PCSX2 in Sockets mode reports 192.0.2.100 instead, so those
	// pairs, which share UDP 3658's address, can only meet at the relay.
	sameRouter := hostIP == guestIP && !(host.reported.IsValid() && guest.reported.IsValid())
	if release, refused := l.relay.admit(hostIP, guestIP, sameRouter); release != nil {
		s.release = append(s.release, release)
		via, event.route = l.relay.endpoint, "relay"
	} else {
		event.relayRefused = refused
	}
	if l.demangler != nil {
		// The game names its ProtoMangle session after the host persona.
		expires := now.Add(5 * time.Minute)
		var release func()
		var ok bool
		if via.IsValid() {
			release, ok = l.demangler.AdmitVia(host.persona, hostIP, guestIP, expires, via)
		} else {
			release, ok = l.demangler.Admit(host.persona, hostIP, guestIP, expires)
		}
		s.release = append(s.release, release)
		event.refusedPair = !ok
	}
	l.sessions[s.personas[0]], l.sessions[s.personas[1]] = s, s
	var random [4]byte
	rand.Read(random[:])
	seed := strconv.FormatUint(uint64(binary.BigEndian.Uint32(random[:])%2147483647)+1, 10)
	roomName := host.room.name
	for _, pair := range [][2]*player{{host, guest}, {guest, host}} {
		self, other := pair[0], pair[1]
		address := other.client.Addr().String()
		switch {
		case via.IsValid() && (l.relay.forced() || sameRouter):
			// Forced relay aims the direct attempt at an unrouted address (RFC 5737),
			// not this server, whose UDP 3658 may carry NASCAR's race relay.
			address = forcedDirectTarget
		case hostIP == guestIP && other.reported.IsValid():
			address = other.reported.String()
		}
		self.client.Send(aries.Reply("+ses", map[string]string{
			"IDENT": "1", "WHEN": wireTime(now), "NAME": "session", "HOST": host.persona, "ROOM": roomName,
			"COUNT": "2", "USERFLAGS": "0", "SYSFLAGS": "0", "KIND": kind,
			"SELF": self.persona, "OPPO": other.persona, "OPID": strconv.FormatInt(other.personaID, 10),
			"P1": host.persona, "P2": guest.persona, "P3": "", "P4": "", "AUTH": "",
			"ADDR": address, "FROM": address, "SEED": seed,
		}))
	}
	return event
}
