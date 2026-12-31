package nbastreetv3

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
)

// peerPort serves ProtoMangle over HTTP, its UDP probes and the relayed match packets.
// It differs from the consoles' 3658 so emulators don't bind a shared local port.
const peerPort = 21002

const (
	maxPeerLinks = 256
	peerIdle     = 5 * time.Minute
	peerQuiet    = 30 * time.Second // How long a side is silent before another endpoint may take it.
)

// peerRelay introduces players and forwards their packets. Both ends of a link get
// the same answer, so two consoles with one address still end up apart.
type peerRelay struct {
	publicIP netip.Addr
	log      *slog.Logger
	send     func(data []byte, to netip.AddrPort)
	direct   *demangler.Service // Set when REI_NATION_RELAY=off.

	mu       sync.Mutex
	links    map[string]*peerLink
	ends     map[netip.AddrPort]*peerLink
	admitted uint64 // Counts the calls of admit.
}

// peer is a player of a starting game.
type peer struct {
	persona string
	ip      netip.Addr
}

type peerLink struct {
	kind    string // "match" or "voice".
	names   [2]string
	tag     string
	ip      [2]netip.Addr
	end     [2]netip.AddrPort
	seen    [2]time.Time
	expires time.Time
	flowing bool
	order   uint64 // A newer admission takes an endpoint from an older one, never the reverse.
}

func newPeerRelay(publicIP netip.Addr, socket *net.UDPConn, mode string, log *slog.Logger) *peerRelay {
	r := &peerRelay{publicIP: publicIP, log: log, links: make(map[string]*peerLink), ends: make(map[netip.AddrPort]*peerLink)}
	r.send = func(data []byte, to netip.AddrPort) {
		if socket.SetWriteDeadline(time.Now().Add(100*time.Millisecond)) == nil {
			socket.WriteToUDPAddrPort(data, to)
		}
	}
	if mode == "off" {
		r.direct = demangler.New(demangler.Options{PublicIP: publicIP, Log: log, ProbePort: peerPort})
	}
	return r
}

// admit opens the match and voice links of every pair of players, or none if the relay
// can't carry them all. The client names them "#first&second" and "%first&second" in game order (0x2ec320, 0x2ec710).
func (r *peerRelay) admit(players ...peer) bool {
	expires := time.Now().Add(peerIdle)
	links := make(map[string]*peerLink)
	for i, a := range players {
		for _, b := range players[i+1:] {
			names := [2]string{strings.ToLower(a.persona), strings.ToLower(b.persona)}
			pair := names[0] + "&" + names[1]
			for prefix, kind := range map[string]string{"#": "match", "%": "voice"} {
				links[prefix+pair] = &peerLink{kind: kind, names: names, ip: [2]netip.Addr{a.ip, b.ip}, expires: expires}
			}
		}
	}
	if r.direct != nil {
		return r.admitDirect(links)
	}
	if len(players) > 2 {
		return false // A console sends to all partners from one port, so the relay can't tell them apart.
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	total := len(links)
	for key, link := range r.links {
		if time.Now().After(link.expires) {
			r.drop(key, link)
		} else if next := links[key]; next == nil {
			total++
		} else if next.names != link.names {
			return false // "a&b" with "c" has the key of "a" with "b&c", and its match is still running.
		}
	}
	if total > maxPeerLinks {
		return false
	}
	r.admitted++
	for key, link := range links {
		if old := r.links[key]; old != nil {
			r.drop(key, old)
		}
		var token [12]byte
		rand.Read(token[:])
		link.tag, link.order = hex.EncodeToString(token[:]), r.admitted
		r.links[key] = link
	}
	return true
}

func (r *peerRelay) admitDirect(links map[string]*peerLink) bool {
	var releases []func()
	for key, link := range links {
		release, ok := r.direct.Admit(key, link.ip[0], link.ip[1], link.expires)
		releases = append(releases, release)
		if !ok {
			for _, release := range releases {
				release()
			}
			return false
		}
	}
	return true
}

func (r *peerRelay) drop(key string, link *peerLink) {
	delete(r.links, key)
	for _, end := range link.end {
		if r.ends[end] == link {
			delete(r.ends, end)
		}
	}
}

// ServeHTTP answers ProtoMangle v1. The client asks again after each probe round.
func (r *peerRelay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if r.direct != nil {
		r.direct.ServeHTTP(w, req)
		return
	}
	body := "status=failure\n"
	if source, err := netip.ParseAddrPort(req.RemoteAddr); err == nil {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/getPeerAddress":
			body = r.introduce(req, source.Addr().Unmap())
		case req.Method == http.MethodPost && req.URL.Path == "/connectionStatus":
			body = ""
		}
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Connection", "close")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	fmt.Fprint(w, body)
}

func (r *peerRelay) introduce(req *http.Request, source netip.Addr) string {
	const failure = "status=failure\n"
	cookie, err := req.Cookie("sessionID")
	port, portErr := strconv.ParseUint(req.URL.Query().Get("myPort"), 10, 16)
	if err != nil || portErr != nil || port == 0 {
		r.log.Info("peer request refused", "has_session", err == nil, "has_port", portErr == nil)
		return failure
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	link := r.find(cookie.Value)
	if link == nil || time.Now().After(link.expires) || (link.ip[0] != source && link.ip[1] != source) {
		r.log.Info("peer request refused", "known_link", link != nil)
		return failure
	}
	if link.end[0].IsValid() && link.end[1].IsValid() {
		r.log.Info("peer introduced", "link", link.kind)
		return fmt.Sprintf("status=success\npeerIP=%s\npeerPort=%d\n", r.publicIP, peerPort)
	}
	r.log.Info("peer probe requested", "link", link.kind)
	return fmt.Sprintf("status=probe\ntargetIP-0=%s\ntargetPort-0=%d\ntag-0=%s\nsendCount-0=4\nsourcePort-0=%d\n",
		r.publicIP, peerPort, link.tag, port)
}

func (r *peerRelay) find(session string) *peerLink {
	session = strings.ToLower(strings.Trim(session, "\""))
	if link := r.links[session]; link != nil {
		return link
	}
	if plain, err := url.QueryUnescape(session); err == nil {
		return r.links[strings.ToLower(plain)]
	}
	return nil
}

// receive takes one datagram: a probe that registers its sender, or a match packet.
func (r *peerRelay) receive(from netip.AddrPort, data []byte) {
	if r.direct != nil {
		r.direct.Probe(from, data)
		return
	}
	now := time.Now()
	r.mu.Lock()
	if tag, ok := probeTag(data); ok {
		for _, link := range r.links {
			if link.tag == tag && now.Before(link.expires) {
				r.register(link, from, now)
				break
			}
		}
		r.mu.Unlock()
		return
	}
	link := r.ends[from]
	if link == nil || now.After(link.expires) {
		r.mu.Unlock()
		return
	}
	side := 0
	if link.end[1] == from {
		side = 1
	}
	link.seen[side] = now
	link.expires = now.Add(peerIdle)
	to := link.end[1-side]
	if to.IsValid() && !link.flowing {
		link.flowing = true
		r.log.Info("peer packets relayed", "link", link.kind)
	}
	r.mu.Unlock()
	if to.IsValid() {
		r.send(data, to)
	}
}

func (r *peerRelay) register(link *peerLink, from netip.AddrPort, now time.Time) {
	owner := r.ends[from]
	if owner != nil && owner.order > link.order {
		return // A late probe of an earlier match.
	}
	side := -1
	for i := range link.end {
		if link.end[i] == from {
			side = i
		}
	}
	if side < 0 {
		// Players behind one address fill the free side, then the one quiet the longest. A
		// side in use stays, so nobody else at that address can take over a running match.
		for i := range link.end {
			free := !link.end[i].IsValid() || now.Sub(link.seen[i]) >= peerQuiet
			if free && link.ip[i] == from.Addr() && (side < 0 || link.seen[i].Before(link.seen[side])) {
				side = i
			}
		}
		if side < 0 {
			return
		}
		if r.ends[link.end[side]] == link {
			delete(r.ends, link.end[side])
		}
		link.end[side] = from
		r.log.Info("peer probe received", "link", link.kind, "side", side)
	}
	if owner != nil && owner.order < link.order {
		for i := range owner.end {
			if owner.end[i] == from {
				owner.end[i] = netip.AddrPort{}
			}
		}
	}
	link.seen[side] = now
	link.expires = now.Add(peerIdle)
	r.ends[from] = link
}

// probeTag reads the tag of a ProtoMangle datagram.
func probeTag(data []byte) (string, bool) {
	text := string(data[:min(len(data), 2048)])
	if !strings.HasPrefix(text, "sourceIP=") && !strings.HasPrefix(text, "tag=") {
		return "", false
	}
	for line := range strings.SplitSeq(text, "\n") {
		if tag, ok := strings.CutPrefix(line, "tag="); ok {
			return strings.Trim(tag, " \r\x00"), true
		}
	}
	return "", true
}
