// Package connectivity implements the shared DirtySock peer introduction service.
package connectivity

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const DemanglerPort uint16 = 3658

const maxDemanglerSessions = 4096

// Demangler answers ProtoMangle v1 probes for a pair admitted by a game session.
// Advertised peers come from observed UDP endpoints.
type Demangler struct {
	publicIP netip.Addr
	port     uint16
	log      *slog.Logger
	mu       sync.Mutex
	// Titles choose session IDs independently, so one ID can name several pairs.
	sessions map[string][]*session
	// tags finds a probe's slot without scanning every session under the lock.
	tags map[string]slot
}

type slot struct {
	s *session
	i int
}

type session struct {
	ip      [2]netip.Addr
	expires time.Time
	clients [2]peer
	refs    int // admissions of this exact pair still holding it
}

type peer struct {
	tag      string
	local    netip.AddrPort
	observed netip.AddrPort
	seen     time.Time
	claimed  time.Time // when a lookup bound local
}

// abandoned reports whether a slot's console stopped probing or never probed
// after its lookup, so a rejoining console may take the slot.
func (p *peer) abandoned(now time.Time) bool {
	last := p.seen
	if last.IsZero() {
		last = p.claimed
	}
	return p.local.IsValid() && now.Sub(last) >= time.Minute
}

func NewDemangler(publicIP netip.Addr, port uint16) *Demangler {
	return &Demangler{publicIP: publicIP, port: port, log: slog.New(slog.DiscardHandler),
		sessions: make(map[string][]*session), tags: make(map[string]slot)}
}

// Admit lets host and guest look each other up under id until expires and
// reports false when the session limit refused the pair. The same pair admitted
// again is shared until every admission releases it; a different pair with the
// same id and either address replaces it. Callers log, outside their own locks.
func (d *Demangler) Admit(id string, host, guest netip.Addr, expires time.Time) (func(), bool) {
	id = strings.ToLower(id)
	s := &session{ip: [2]netip.Addr{host, guest}, expires: expires, refs: 1}
	for i := range s.clients {
		s.clients[i].tag = newTag()
	}
	s, stored := d.admit(id, s)
	return sync.OnceFunc(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if s.refs--; s.refs > 0 {
			return
		}
		d.forget(s)
		if list := slices.DeleteFunc(d.sessions[id], func(existing *session) bool { return existing == s }); len(list) == 0 {
			delete(d.sessions, id)
		} else {
			d.sessions[id] = list
		}
	}), stored
}

// admit stores s, or joins a live session for the same pair, and reports
// whether the pair is held. Logging stays outside the lock.
func (d *Demangler) admit(id string, s *session) (*session, bool) {
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, existing := range d.sessions[id] {
		if !now.After(existing.expires) && existing.samePair(s) {
			existing.refs++
			// A rejoining console may have a new LAN endpoint. Free abandoned
			// slots with a fresh tag, so a late probe cannot bind the old one.
			for i := range existing.clients {
				if c := &existing.clients[i]; c.abandoned(now) {
					delete(d.tags, c.tag)
					*c = peer{tag: newTag()}
					d.tags[c.tag] = slot{existing, i}
				}
			}
			if s.expires.After(existing.expires) {
				existing.expires = s.expires
			}
			return existing, true
		}
	}
	total := 0
	for key, list := range d.sessions {
		list = slices.DeleteFunc(list, func(existing *session) bool {
			stale := now.After(existing.expires) || key == id && existing.shares(s)
			if stale {
				d.forget(existing)
			}
			return stale
		})
		total += len(list)
		if len(list) == 0 {
			delete(d.sessions, key)
		} else {
			d.sessions[key] = list
		}
	}
	if total >= maxDemanglerSessions {
		return s, false
	}
	d.sessions[id] = append(d.sessions[id], s)
	for i, c := range s.clients {
		d.tags[c.tag] = slot{s, i}
	}
	return s, true
}

func newTag() string {
	var token [12]byte
	rand.Read(token[:])
	return hex.EncodeToString(token[:])
}

// forget drops s's probe tags. Callers hold d.mu.
func (d *Demangler) forget(s *session) {
	for i, c := range s.clients {
		if d.tags[c.tag] == (slot{s, i}) {
			delete(d.tags, c.tag)
		}
	}
}

func (s *session) samePair(other *session) bool {
	return s.ip == other.ip || s.ip == [2]netip.Addr{other.ip[1], other.ip[0]}
}

func (s *session) shares(other *session) bool {
	return slices.Contains(other.ip[:], s.ip[0]) || slices.Contains(other.ip[:], s.ip[1])
}

// versions maps the ProtoMangle version a client sends to its HTTP handler.
// Add a revision only from a client trace; see docs/protomangle.md.
var versions = map[string]func(*Demangler, *http.Request, netip.Addr) (string, bool){
	"1.0": (*Demangler).serveV1,
}

func (d *Demangler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Older clients read the key/value body directly and expect a fixed size.
	body := "status=failure\n"
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if source, err := netip.ParseAddrPort(r.RemoteAddr); err == nil && r.ParseForm() == nil {
		version := r.Form.Get("version")
		if serve, ok := versions[version]; !ok {
			d.log.Warn("demangler request with unknown version", "source", source.Addr().Unmap(),
				"method", r.Method, "path", clip(r.URL.Path), "version", clip(version))
		} else if reply, handled := serve(d, r, source.Addr().Unmap()); handled {
			body = reply
		} else {
			d.log.Warn("demangler request with unknown path", "source", source.Addr().Unmap(),
				"method", r.Method, "path", clip(r.URL.Path), "version", version)
		}
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Connection", "close")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	fmt.Fprint(w, body)
}

// clip bounds client-chosen text before it reaches the log, which escapes it.
func clip(s string) string {
	if len(s) > 64 {
		return s[:64]
	}
	return s
}

// Probe returns true for ProtoMangle datagrams, including invalid and expired tags.
func (d *Demangler) Probe(from netip.AddrPort, data []byte) bool {
	if !bytes.HasPrefix(data, []byte("sourceIP=")) && !bytes.HasPrefix(data, []byte("tag=")) {
		return false
	}
	if len(data) > 2048 {
		return true
	}
	var tag string
	for line := range strings.SplitSeq(string(data), "\n") {
		if val, ok := strings.CutPrefix(line, "tag="); ok {
			tag = strings.TrimSpace(val)
			break
		}
	}
	if len(tag) != 24 {
		return true
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if ref, ok := d.tags[tag]; ok && !now.After(ref.s.expires) && ref.s.ip[ref.i] == from.Addr() {
		if p := &ref.s.clients[ref.i]; p.local.IsValid() && (p.observed == from || now.Sub(p.seen) >= time.Minute) {
			p.observed, p.seen = from, now
		}
	}
	return true
}

// Service owns the ProtoMangle listeners for every title in the process.
// Clients hardcode the port, so titles share one instance instead of binding it.
type Service struct {
	*Demangler
	listener net.Listener
	udp      *net.UDPConn
	other    atomic.Pointer[func(netip.AddrPort, []byte)]
}

func NewService(publicIP netip.Addr, listener net.Listener, udp *net.UDPConn, log *slog.Logger) *Service {
	d := NewDemangler(publicIP, DemanglerPort)
	d.log = log
	return &Service{Demangler: d, listener: listener, udp: udp}
}

// HandleOther claims UDP datagrams on the demangler port that are not probes.
// Only one title may claim them; later claims return false.
func (s *Service) HandleOther(h func(from netip.AddrPort, data []byte)) bool {
	return s.other.CompareAndSwap(nil, &h)
}

// Conn is the demangler's UDP socket, for a title that answers from this port.
func (s *Service) Conn() *net.UDPConn {
	return s.udp
}

func (s *Service) Services() []func(context.Context) error {
	return []func(context.Context) error{
		func(ctx context.Context) error { return ServeHTTP(ctx, s.listener, s.Demangler) },
		func(ctx context.Context) error {
			return ServeUDP(ctx, s.udp, func(from netip.AddrPort, data []byte) {
				if !s.Probe(from, data) {
					if h := s.other.Load(); h != nil {
						(*h)(from, data)
					}
				}
			})
		},
	}
}

func ServeHTTP(ctx context.Context, listener net.Listener, h http.Handler) error {
	s := &http.Server{Handler: h, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, MaxHeaderBytes: 4096, BaseContext: func(net.Listener) context.Context { return ctx }}
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	err := s.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func ServeUDP(ctx context.Context, s *net.UDPConn, receive func(netip.AddrPort, []byte)) error {
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	// Leave room for the full UDP datagram so large peer packets aren't truncated.
	buf := make([]byte, 65536)
	for {
		n, from, err := s.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		receive(from, buf[:n])
	}
}
