package tsfp

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/tsfp/relaypath"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

const relayFirstPort, relayLastPort = 20000, 20255

type relayRoute uint8

const (
	direct relayRoute = iota
	forcedRelay
)

type relayRoom struct {
	mu      sync.Mutex
	ip      netip.Addr
	members map[int]*relayMember
	path    relaypath.Room[int]
}

type relayMember struct {
	socket *net.UDPConn
	budget float64
	last   time.Time
	closed bool
}

type relaySession interface {
	add(int, netip.AddrPort) error
	address(int) netip.AddrPort
	remove(int)
	close()
}

// routeFacts are what Theater has measured about a join when it picks a route.
type routeFacts struct {
	mode          string
	host, guest   netip.Addr
	matchRelayed  bool
	oneGuestSeat  bool // the match was created for two players
	hostProbed    bool // the relay's probe of the host's current endpoint finished
	hostAccepts   bool // and the host answered it
	guestObserved bool // Theater saw the guest's ECHO
	guestKeptPort bool // from the port the guest declared
}

// relayRouteFor picks a join's route and the reason for the log; see
// docs/games/tsfp/online-map.md#relay-assessment.
func relayRouteFor(f routeFacts) (relayRoute, string) {
	switch {
	case f.host == f.guest:
		return direct, "same_public_ip"
	case f.mode == "always":
		return forcedRelay, "relay_always"
	case f.matchRelayed:
		return forcedRelay, "match_relayed"
	case !f.oneGuestSeat:
		return forcedRelay, "more_guest_seats"
	case !f.hostProbed:
		return forcedRelay, "host_not_probed"
	case !f.hostAccepts:
		return forcedRelay, "host_filters"
	case !f.guestObserved:
		return forcedRelay, "guest_not_observed"
	case !f.guestKeptPort:
		return forcedRelay, "guest_port_remapped"
	}
	return direct, "host_accepts_guest_kept_port"
}

func (t *theater) joinRelay(g *match, pid int, endpoint netip.AddrPort, observed, keptPort bool) (addr netip.AddrPort, route relayRoute, err error) {
	reason, failed := "relay_off", false
	defer func() {
		t.note("TSFP join route", "gid", g.id, "pid", pid, "relayed", route == forcedRelay,
			"reason", reason, "relay_failed", failed)
	}()
	available := t.relayHub != nil && t.relayHub.available() || t.relayHub == nil && t.relayIP.IsValid()
	if !available && t.relayMode != "off" {
		reason = "relay_unavailable"
	}
	if !available || t.relayMode == "off" {
		return endpoint, direct, nil
	}
	host := t.endpoint(g.owner, g.external)
	route, reason = relayRouteFor(routeFacts{mode: t.relayMode, host: host.Addr(), guest: endpoint.Addr(),
		matchRelayed: g.relay != nil, oneGuestSeat: g.capacity <= 2,
		hostProbed: g.relayProbed && g.relayProbeAddr == host, hostAccepts: g.relayReachable,
		guestObserved: observed, guestKeptPort: keptPort})
	if route == direct {
		return endpoint, direct, nil
	}
	room := g.relay
	if room == nil {
		if t.relayHub != nil {
			room = t.relayHub.room(strconv.Itoa(g.id))
		} else {
			// The game treats packets from the Theater IP as control traffic.
			room = &relayRoom{ip: t.relayIP, members: make(map[int]*relayMember)}
		}
		if room.add(1, host) != nil {
			room.close()
			failed = true
			return endpoint, direct, nil
		}
		for otherPID, p := range g.players {
			if otherPID == 1 {
				continue
			}
			if room.add(otherPID, t.endpoint(p.client, p.endpoint)) != nil {
				room.close()
				failed = true
				return endpoint, direct, nil
			}
		}
	}
	if err := room.add(pid, endpoint); err != nil {
		if g.relay == nil {
			room.close()
		}
		failed = true
		if errors.Is(err, errRelayRoomLost) {
			return endpoint, direct, err
		}
		return endpoint, direct, nil
	}
	g.relay = room
	return room.address(pid), route, nil
}

func (r *relayRoom) add(pid int, endpoint netip.AddrPort) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	socket, err := openRelaySocket(r.ip)
	if err != nil {
		return err
	}
	member := &relayMember{socket: socket, budget: 1 << 20, last: time.Now()}
	r.members[pid] = member
	r.path.Set(pid, endpoint)
	go r.receive(pid, member)
	return nil
}

func openRelaySocket(ip netip.Addr) (*net.UDPConn, error) {
	for port := relayFirstPort; port <= relayLastPort; port++ {
		addr := netip.AddrPortFrom(ip, uint16(port))
		if socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(addr)); err == nil {
			return socket, nil
		}
	}
	return nil, errors.New("no TSFP relay port is available")
}

func (t *theater) probeRelay(g *match) {
	available := t.relayHub != nil && t.relayHub.available() || t.relayHub == nil && t.relayIP.IsValid()
	if !available || t.relayMode == "off" || t.relayMode == "always" {
		return
	}
	target := t.endpoint(g.owner, g.external)
	if g.relayProbeAddr == target && time.Since(g.relayProbedAt) < 5*time.Minute {
		return
	}
	if g.relayProbeAddr != target {
		g.relayReachable, g.relayProbed = false, false
		g.relayProbeAddr = target
		g.relayProbedAt = time.Time{}
	}
	select {
	case t.probeSlots <- struct{}{}:
	default:
		return
	}
	g.relayProbeAddr, g.relayProbedAt = target, time.Now()
	probed := g.relayProbedAt
	go func() {
		defer func() { <-t.probeSlots }()
		ok := false
		var probeErr error
		var link *relayControlLink
		if t.relayHub != nil {
			ok, link, probeErr = t.relayHub.probe(target)
		} else {
			ok = relayProbe(t.relayIP, target)
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.games[g.id] == g && g.relayProbeAddr == target && g.relayProbedAt == probed {
			if probeErr != nil || t.relayHub != nil && !t.relayHub.current(link) {
				g.relayProbedAt = time.Time{}
				return
			}
			g.relayReachable, g.relayProbed = ok, true
		}
	}()
}

func relayProbe(ip netip.Addr, target netip.AddrPort) bool {
	socket, err := openRelaySocket(ip)
	if err != nil {
		return false
	}
	defer socket.Close()
	n, _ := strconv.ParseUint(token(4), 16, 32)
	tid := strconv.FormatUint(n%0x7ffffffe+1, 10)
	probe := packet("PROB", "TID", tid, "TYPE", "1")
	probe.Code[0] = 0xc0
	var wire bytes.Buffer
	wire.Write([]byte{0xff, 0xff})
	if probe.Write(&wire) != nil {
		return false
	}
	var buf [128]byte
	for range 4 {
		if _, err := socket.WriteToUDPAddrPort(wire.Bytes(), target); err != nil {
			return false
		}
		if socket.SetReadDeadline(time.Now().Add(500*time.Millisecond)) != nil {
			return false
		}
		for {
			size, from, err := socket.ReadFromUDPAddrPort(buf[:])
			if err != nil {
				break
			}
			if from.Addr() != target.Addr() {
				continue
			}
			data := bytes.TrimPrefix(buf[:size], []byte{0xff, 0xff})
			if len(data) < 12 || data[8] != 0 || data[9] != 0 || data[10] != 0 || int(data[11]) != len(data) {
				continue
			}
			frame, err := aries.Read(bytes.NewReader(data))
			if err == nil && frame.Tag == "PROB" && frame.Code == [4]byte{} && fields(frame)["TID"] == tid {
				return true
			}
		}
	}
	return false
}

func (r *relayRoom) address(pid int) netip.AddrPort {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.members[pid].socket.LocalAddr().(*net.UDPAddr).AddrPort()
}

func (r *relayRoom) remove(pid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if member := r.members[pid]; member != nil {
		delete(r.members, pid)
		r.path.Remove(pid)
		member.closed = true
		member.socket.Close()
	}
}

func (r *relayRoom) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for pid, member := range r.members {
		delete(r.members, pid)
		r.path.Remove(pid)
		member.closed = true
		member.socket.Close()
	}
}

func (r *relayRoom) receive(pid int, target *relayMember) {
	var data [2049]byte
	for {
		n, from, err := target.socket.ReadFromUDPAddrPort(data[:])
		if err != nil {
			return
		}
		if n > 0 && n <= 2048 {
			r.forward(pid, target, from, data[:n])
		}
	}
}

func (r *relayRoom) forward(pid int, target *relayMember, from netip.AddrPort, data []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if target.closed {
		return
	}
	now := time.Now()
	senderPID, ok := r.path.Sender(pid, from, now)
	sender := r.members[senderPID]
	if !ok || sender == nil {
		return
	}
	sender.budget = min(1<<20, sender.budget+now.Sub(sender.last).Seconds()*(512<<10))
	sender.last = now
	if sender.budget < float64(len(data)) {
		return
	}
	sender.budget -= float64(len(data))
	r.path.Heard(senderPID, pid, from, now)
	_, _ = sender.socket.WriteToUDPAddrPort(data, r.path.Address(pid, senderPID))
}
