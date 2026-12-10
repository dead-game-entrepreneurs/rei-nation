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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

func TestVoiceSessionIDMatchesClientFormat(t *testing.T) {
	// The client formats "%ligera%li" with the smaller user ID first.
	require.Equal(t, "20gera30", voiceSessionID(30, 20), "voiceSessionID(30, 20)")
	require.Equal(t, "20gera30", voiceSessionID(20, 30), "voiceSessionID(20, 30)")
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
	require.NoError(t, err)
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
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.0.2.5&myPort=6000&version=1.0", nil)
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
		require.True(t, admitted(session), "pair %s was not admitted", session)
	}
	require.False(t, admitted("10gera99"), "unrelated pair admitted")

	b.conn.Close()
	require.Equal(t, "KICK", host.read().Service, "host reply after disconnect")
	require.False(t, admitted("10gera30") || admitted("20gera30"), "departed player's pairs remained")
	require.True(t, admitted("10gera20"), "remaining pair was released with the departed player")
	s.theater.mu.Lock()
	for _, g := range s.theater.games {
		for _, p := range g.players {
			assert.Len(t, p.voice, 1, "seat %d voice pairs after a departure", p.uid)
		}
	}
	s.theater.mu.Unlock()

	host.conn.Close()
	require.Equal(t, "GREM", a.read().Service, "guest reply after host left")
	require.False(t, admitted("10gera20"), "pair remained after the game closed")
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
			require.Equal(t, pid, note.oversized, "oversized note")
		}
		require.Len(t, p.voice, want, "player %d voice pairs", pid)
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
		require.Len(t, p.voice, want, "guest %d voice pairs", pid)
	}

	// Re-approving the host seat must not leave the old occupant in guests' maps.
	g = &hostedGame{gid: 2, hostIP: "127.0.0.1", host: identity{personaID: 1}, players: map[int]*gamePlayer{}}
	guest := &gamePlayer{uid: 2, ip: "127.0.0.1"}
	s.theater.seat(g, 1, &gamePlayer{uid: 1, ip: "127.0.0.1"})
	s.theater.seat(g, 2, guest)
	for range 3 {
		s.theater.seat(g, 1, &gamePlayer{uid: 1, ip: "127.0.0.1"})
	}
	require.Len(t, guest.voice, 1, "guest voice pairs after host seat replacements")
}

// A pair a guest took while the host was unseated ends when the seated host
// leaves, as it does when the host was seated first.
func TestHostSeatDepartureEndsPairsTakenBeforeSeating(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	mangle := demangler.New(demangler.Options{PublicIP: netip.MustParseAddr("192.0.2.10"), Log: quiet})
	s := Definition(false).New(title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"), Log: quiet,
		Store: newMemStore(), Demangler: mangle}).(*server)
	lookup := func(ip string) string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.0.2.5&myPort=6000&version=1.0", nil)
		r.RemoteAddr = ip + ":4242"
		r.AddCookie(&http.Cookie{Name: "sessionID", Value: voiceSessionID(1, 2)})
		w := httptest.NewRecorder()
		mangle.ServeHTTP(w, r)
		return w.Body.String()
	}
	g := &hostedGame{gid: 1, hostIP: "198.51.100.1", host: identity{personaID: 1}, players: map[int]*gamePlayer{}}
	guest := &gamePlayer{uid: 2, ip: "198.51.100.2"}
	s.theater.seat(g, 2, guest)
	require.Contains(t, guest.voice, (*gamePlayer)(nil), "unseated host pair")
	host := &gamePlayer{uid: 1, ip: "198.51.100.1"}
	s.theater.seat(g, 1, host)
	require.NotContains(t, guest.voice, (*gamePlayer)(nil), "the seated host took over the pair")
	require.Contains(t, lookup("198.51.100.2"), "status=probe", "the pair survives the hand-over")

	releaseVoice(host)
	delete(g.players, 1)
	require.Empty(t, guest.voice)
	require.Equal(t, "status=failure\n", lookup("198.51.100.2"), "the departed host's pair is gone")
}
