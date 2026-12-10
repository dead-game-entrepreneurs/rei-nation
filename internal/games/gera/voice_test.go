package gera

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

func TestVoiceSessionIDMatchesClientFormat(t *testing.T) {
	// The client formats "%ligera%li" with the smaller user ID first.
	if got := voiceSessionID(30, 20); got != "20gera30" {
		t.Fatalf("voiceSessionID(30, 20) = %q", got)
	}
	if got := voiceSessionID(20, 30); got != "20gera30" {
		t.Fatalf("voiceSessionID(20, 30) = %q", got)
	}
}

// Each approved player can look up every other member by the client's
// session ID until one of them leaves or the game closes.
func TestTheaterAdmitsVoicePairs(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	mangle := demangler.New(demangler.Options{PublicIP: netip.MustParseAddr("192.0.2.10"), Log: quiet})
	s := Definition(false).New(title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"), Log: quiet,
		Store: newMemStore(), Demangler: mangle}).(*server)
	hostKey := s.issueKey(identity{accountID: 1, personaID: 10, personaName: "Host"})
	aKey := s.issueKey(identity{accountID: 2, personaID: 20, personaName: "Talker"})
	bKey := s.issueKey(identity{accountID: 3, personaID: 30, personaName: "Leaver"})
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- aries.ServeWithOptions(ctx, ln, s.theater, aries.ServeOptions{IdleTimeout: time.Minute})
	}()
	defer func() {
		cancel()
		ln.Close()
		<-done
	}()
	admitted := func(session string) bool {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=10.0.0.5&myPort=6000&version=1.0", nil)
		r.RemoteAddr = "127.0.0.1:4242"
		r.AddCookie(&http.Cookie{Name: "sessionID", Value: session})
		w := httptest.NewRecorder()
		mangle.ServeHTTP(w, r)
		return strings.HasPrefix(w.Body.String(), "status=probe\n")
	}

	host := dialTheater(t, s, ln.Addr().String(), hostKey)
	host.send("CGAM", field("tid", "3"), field("lid", "1"), field("name", "Voice Test"), field("port", "18040"))
	gid, _ := host.read().Get("GID")
	a := dialTheater(t, s, ln.Addr().String(), aKey)
	joinApproved(t, host, a, gid)
	b := dialTheater(t, s, ln.Addr().String(), bKey)
	joinApproved(t, host, b, gid)
	for _, session := range []string{"10gera20", "10gera30", "20gera30"} {
		if !admitted(session) {
			t.Fatalf("pair %s was not admitted", session)
		}
	}
	if admitted("10gera99") {
		t.Fatal("unrelated pair admitted")
	}

	b.conn.Close()
	if k := host.read(); k.Service != "KICK" {
		t.Fatalf("host expected KICK after disconnect, got %s", k.Service)
	}
	if admitted("10gera30") || admitted("20gera30") {
		t.Fatal("departed player's pairs remained")
	}
	if !admitted("10gera20") {
		t.Fatal("remaining pair was released with the departed player")
	}
	s.theater.mu.Lock()
	for _, g := range s.theater.games {
		for _, p := range g.players {
			if len(p.voice) != 1 {
				t.Errorf("seat %d keeps %d voice pairs after a departure, want 1", p.uid, len(p.voice))
			}
		}
	}
	s.theater.mu.Unlock()

	host.conn.Close()
	if m := a.read(); m.Service != "GREM" {
		t.Fatalf("guest expected GREM after host left, got %s", m.Service)
	}
	if admitted("10gera20") {
		t.Fatal("pair remained after the game closed")
	}
}

func TestVoicePairsStopAtRetailSize(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	mangle := demangler.New(demangler.Options{PublicIP: netip.MustParseAddr("192.0.2.10"), Log: quiet})
	s := Definition(false).New(title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"), Log: quiet,
		Store: newMemStore(), Demangler: mangle}).(*server)
	g := &hostedGame{gid: 1, hostIP: "127.0.0.1", host: identity{personaID: 1}, players: map[int]*gamePlayer{}}
	for pid := 1; pid <= voiceSeats+1; pid++ {
		p := &gamePlayer{uid: int64(pid), ip: "127.0.0.1"}
		g.players[pid] = p
		note := s.theater.admitVoice(g, p)
		want := pid - 1
		if pid > voiceSeats {
			want = 0
			if note.oversized != pid {
				t.Fatalf("oversized note = %d, want %d", note.oversized, pid)
			}
		}
		if len(p.voice) != want {
			t.Fatalf("player %d has %d voice pairs, want %d", pid, len(p.voice), want)
		}
	}
}

func TestVoiceCountsUnseatedHostAndReplacedSeats(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	mangle := demangler.New(demangler.Options{PublicIP: netip.MustParseAddr("192.0.2.10"), Log: quiet})
	s := Definition(false).New(title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"), Log: quiet,
		Store: newMemStore(), Demangler: mangle}).(*server)
	// The host has no seat yet, so seven guests already make eight talkers.
	g := &hostedGame{gid: 1, hostIP: "127.0.0.1", host: identity{personaID: 99}, players: map[int]*gamePlayer{}}
	for pid := 2; pid <= voiceSeats+1; pid++ {
		p := &gamePlayer{uid: int64(pid), ip: "127.0.0.1"}
		s.theater.seat(g, pid, p)
		want := pid - 1 // the earlier guests plus the host
		if pid > voiceSeats {
			want = 0
		}
		if len(p.voice) != want {
			t.Fatalf("guest %d has %d voice pairs, want %d", pid, len(p.voice), want)
		}
	}

	// Re-approving the host seat must not leave the old occupant in guests' maps.
	g = &hostedGame{gid: 2, hostIP: "127.0.0.1", host: identity{personaID: 1}, players: map[int]*gamePlayer{}}
	guest := &gamePlayer{uid: 2, ip: "127.0.0.1"}
	s.theater.seat(g, 1, &gamePlayer{uid: 1, ip: "127.0.0.1"})
	s.theater.seat(g, 2, guest)
	for range 3 {
		s.theater.seat(g, 1, &gamePlayer{uid: 1, ip: "127.0.0.1"})
	}
	if len(guest.voice) != 1 {
		t.Fatalf("guest keeps %d voice pairs after host seat replacements, want 1", len(guest.voice))
	}
}
