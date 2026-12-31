package demangler_test

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
)

func TestDemanglerAdmissionAndObservedEndpoints(t *testing.T) {
	server := netip.MustParseAddr("192.0.2.10")
	host := netip.MustParseAddr("198.51.100.1")
	guest := netip.MustParseAddr("198.51.100.2")
	d := demangler.New(demangler.Options{PublicIP: server})
	cancel, _ := d.Admit("host", host, guest, time.Now().Add(time.Minute))
	lookup := func(ip netip.Addr, name string) string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.0.2.5&myPort=3658&version=1.0", nil)
		r.RemoteAddr = netip.AddrPortFrom(ip, 4242).String()
		r.AddCookie(&http.Cookie{Name: "sessionID", Value: name})
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		return w.Body.String()
	}
	require.Equal(t, "status=failure\n", lookup(netip.MustParseAddr("198.51.100.3"), "host"), "unadmitted address")
	probe := func(ip netip.Addr) string {
		out := lookup(ip, "host")
		_, tag, ok := strings.Cut(out, "tag-0=")
		require.True(t, ok && strings.Contains(out, "targetIP-0=192.0.2.10\ntargetPort-0=3658"),
			"invalid probe response: %q", out)
		tag, _, _ = strings.Cut(tag, "\n")
		return "sourceIP=192.0.2.5\r\nsourcePort=3658\r\ntag=" + tag + "\r\n"
	}
	hostProbe, guestProbe := probe(host), probe(guest)
	hostUDP := netip.AddrPortFrom(host, 41234)
	guestUDP := netip.AddrPortFrom(guest, 42345)
	require.True(t, d.Probe(hostUDP, []byte(hostProbe)) && d.Probe(hostUDP, []byte(guestProbe)),
		"valid/mismatched tags both need to be consumed")
	got := lookup(host, "host")
	require.True(t, strings.HasPrefix(got, "status=probe\n"), "accepted a probe from the wrong address: %q", got)
	d.Probe(guestUDP, []byte(guestProbe))
	d.Probe(netip.AddrPortFrom(guest, 54321), []byte(guestProbe))
	require.Equal(t, "status=success\npeerIP=198.51.100.2\npeerPort=42345\n", lookup(host, "host"), "host observed result")
	require.Equal(t, "status=success\npeerIP=198.51.100.1\npeerPort=41234\n", lookup(guest, "host"), "guest observed result")
	cancel()
	require.Equal(t, "status=failure\n", lookup(host, "host"), "removed session remained visible")
	require.False(t, d.Probe(hostUDP, []byte{0, 1, 2}), "opaque game datagram was consumed")
}

func TestDemanglerNamesATitlesOwnProbePort(t *testing.T) {
	d := demangler.New(demangler.Options{PublicIP: netip.MustParseAddr("192.0.2.10"), ProbePort: 21002})
	host, guest := netip.MustParseAddr("198.51.100.10"), netip.MustParseAddr("203.0.113.20")
	release, ok := d.Admit("#one&two", host, guest, time.Now().Add(time.Minute))
	require.True(t, ok)
	defer release()
	r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.0.2.100&myPort=3658&version=1.0", nil)
	r.RemoteAddr = "198.51.100.10:50000"
	r.Header.Set("Cookie", "sessionID=#one&two")
	w := httptest.NewRecorder()
	d.ServeHTTP(w, r)
	require.Contains(t, w.Body.String(), "targetIP-0=192.0.2.10\ntargetPort-0=21002\n")
	require.Contains(t, w.Body.String(), "sourcePort-0=3658")
}

func TestDemanglerAdmitViaAnswersWithTheRelay(t *testing.T) {
	host := netip.MustParseAddr("198.51.100.1")
	guest := netip.MustParseAddr("198.51.100.2")
	relay := netip.MustParseAddrPort("192.0.2.10:10901")
	d := demangler.New(demangler.Options{PublicIP: netip.MustParseAddr("192.0.2.10")})
	lookup := func(ip netip.Addr) string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.0.2.5&myPort=3658&version=1.0", nil)
		r.RemoteAddr = netip.AddrPortFrom(ip, 4242).String()
		r.AddCookie(&http.Cookie{Name: "sessionID", Value: "Host"})
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		return w.Body.String()
	}
	probe := func(ip netip.Addr, port uint16) {
		_, tag, ok := strings.Cut(lookup(ip), "tag-0=")
		require.True(t, ok, "no probe for %s", ip)
		tag, _, _ = strings.Cut(tag, "\n")
		d.Probe(netip.AddrPortFrom(ip, port), []byte("sourceIP=192.0.2.5\r\nsourcePort=3658\r\ntag="+tag+"\r\n"))
	}
	release, ok := d.AdmitVia("host", host, guest, time.Now().Add(time.Minute), relay)
	require.True(t, ok)
	require.True(t, strings.HasPrefix(lookup(host), "status=probe\n"), "answered before the host probed")
	// A relayed peer only needs its own mapping open, so it need not wait for the other.
	probe(host, 41234)
	want := "status=success\npeerIP=192.0.2.10\npeerPort=10901\n"
	require.Equal(t, want, lookup(host), "host was not sent to the relay")
	probe(guest, 42345)
	require.Equal(t, want, lookup(guest), "guest was not sent to the relay")
	// A direct admission of the same pair replaces the relayed one.
	d.Admit("host", host, guest, time.Now().Add(time.Minute))
	release()
	probe(host, 41234)
	probe(guest, 42345)
	require.Equal(t, "status=success\npeerIP=198.51.100.2\npeerPort=42345\n", lookup(host), "direct pair kept the relay")
}

func TestDemanglerRelaysPeersThatShareAnEndpoint(t *testing.T) {
	// Two PCSX2 Sockets-mode consoles behind one router: same public IP, same
	// reported LAN endpoint (192.0.2.100:3658), different NAT ports.
	router := netip.MustParseAddr("198.51.100.7")
	relay := netip.MustParseAddrPort("192.0.2.10:10901")
	d := demangler.New(demangler.Options{PublicIP: netip.MustParseAddr("192.0.2.10")})
	lookup := func() string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.0.2.100&myPort=3658&version=1.0", nil)
		r.RemoteAddr = netip.AddrPortFrom(router, 4242).String()
		r.AddCookie(&http.Cookie{Name: "sessionID", Value: "host"})
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		return w.Body.String()
	}
	_, ok := d.AdmitVia("host", router, router, time.Now().Add(time.Minute), relay)
	require.True(t, ok)
	first := lookup()
	_, tag, found := strings.Cut(first, "tag-0=")
	require.True(t, found, "no probe: %q", first)
	tag, _, _ = strings.Cut(tag, "\n")
	d.Probe(netip.AddrPortFrom(router, 41000), []byte("sourceIP=192.0.2.100\r\nsourcePort=3658\r\ntag="+tag+"\r\n"))
	want := "status=success\npeerIP=192.0.2.10\npeerPort=10901\n"
	require.Equal(t, want, lookup(), "first console")
	require.Equal(t, want, lookup(), "second console, indistinguishable from the first")
}

func TestServeSplitsProbesFromOtherTraffic(t *testing.T) {
	open := func() *net.UDPConn {
		s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
		require.NoError(t, err)
		t.Cleanup(func() { s.Close() })
		return s
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	server, client := open(), open()
	s := demangler.New(demangler.Options{PublicIP: netip.MustParseAddr("127.0.0.1"), TCP: ln, UDP: server,
		Log: slog.New(slog.DiscardHandler)})
	got := make(chan string, 4)
	require.True(t, s.HandleOther(func(_ netip.AddrPort, data []byte) { got <- string(data) }), "first claim refused")
	require.False(t, s.HandleOther(func(netip.AddrPort, []byte) {}), "second title claimed demangler UDP")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	for _, serve := range s.Runners() {
		go func() { done <- serve(ctx) }()
	}
	to := server.LocalAddr().(*net.UDPAddr).AddrPort()
	for _, packet := range []string{"tag=0123456789abcdef01234567\r\n", "sourceIP=192.0.2.5\r\n", "\x00race"} {
		client.WriteToUDPAddrPort([]byte(packet), to)
	}
	select {
	case data := <-got:
		require.Equal(t, "\x00race", data, "probe reached the title handler")
	case <-time.After(time.Second):
		require.FailNow(t, "game datagram was not handed to the title")
	}
	cancel()
	for range 2 {
		require.NoError(t, <-done)
	}
	select {
	case data := <-got:
		require.FailNow(t, "extra datagrams reached the title", "%q", data)
	default:
	}
}
