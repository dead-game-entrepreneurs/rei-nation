package connectivity

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDemanglerAdmissionAndObservedEndpoints(t *testing.T) {
	server := netip.MustParseAddr("192.0.2.10")
	host := netip.MustParseAddr("198.51.100.1")
	guest := netip.MustParseAddr("198.51.100.2")
	d := NewDemangler(server, 3658)
	cancel, _ := d.Admit("host", host, guest, time.Now().Add(time.Minute))
	lookup := func(ip netip.Addr, name string) string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=10.0.0.5&myPort=3658&version=1.0", nil)
		r.RemoteAddr = netip.AddrPortFrom(ip, 4242).String()
		r.AddCookie(&http.Cookie{Name: "sessionID", Value: name})
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		return w.Body.String()
	}
	if result := lookup(netip.MustParseAddr("198.51.100.3"), "host"); result != "status=failure\n" {
		t.Fatalf("unadmitted address got %q", result)
	}
	probe := func(ip netip.Addr) string {
		out := lookup(ip, "host")
		_, tag, ok := strings.Cut(out, "tag-0=")
		if !ok || !strings.Contains(out, "targetIP-0=192.0.2.10\ntargetPort-0=3658") {
			t.Fatalf("invalid probe response: %q", out)
		}
		tag, _, _ = strings.Cut(tag, "\n")
		return "sourceIP=10.0.0.5\r\nsourcePort=3658\r\ntag=" + tag + "\r\n"
	}
	hostProbe, guestProbe := probe(host), probe(guest)
	hostUDP := netip.AddrPortFrom(host, 41234)
	guestUDP := netip.AddrPortFrom(guest, 42345)
	if !d.Probe(hostUDP, []byte(hostProbe)) || !d.Probe(hostUDP, []byte(guestProbe)) {
		t.Fatal("valid/mismatched tags both need to be consumed")
	}
	if got := lookup(host, "host"); !strings.HasPrefix(got, "status=probe\n") {
		t.Fatal("accepted a probe from the wrong address", got)
	}
	d.Probe(guestUDP, []byte(guestProbe))
	d.Probe(netip.AddrPortFrom(guest, 54321), []byte(guestProbe))
	if got := lookup(host, "host"); got != "status=success\npeerIP=198.51.100.2\npeerPort=42345\n" {
		t.Fatalf("host observed result: %q", got)
	}
	if got := lookup(guest, "host"); got != "status=success\npeerIP=198.51.100.1\npeerPort=41234\n" {
		t.Fatalf("guest observed result: %q", got)
	}
	cancel()
	if result := lookup(host, "host"); result != "status=failure\n" {
		t.Fatal("removed session remained visible", result)
	}
	if d.Probe(hostUDP, []byte{0, 1, 2}) {
		t.Fatal("opaque game datagram was consumed")
	}
}

func TestDemanglerSessionIDsAreScopedByAddress(t *testing.T) {
	d := NewDemangler(netip.MustParseAddr("192.0.2.10"), DemanglerPort)
	addr := netip.MustParseAddr
	lookup := func(ip string) string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=10.0.0.5&myPort=3658&version=1.0", nil)
		r.RemoteAddr = netip.AddrPortFrom(addr(ip), 4242).String()
		r.AddCookie(&http.Cookie{Name: "sessionID", Value: "shared"})
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		return w.Body.String()
	}
	tag := func(ip string) string {
		_, tag, _ := strings.Cut(lookup(ip), "tag-0=")
		tag, _, _ = strings.Cut(tag, "\n")
		return tag
	}
	expires := time.Now().Add(time.Minute)
	// Two titles can pick the same ID for unrelated pairs.
	releaseA, _ := d.Admit("shared", addr("198.51.100.1"), addr("198.51.100.2"), expires)
	d.Admit("SHARED", addr("203.0.113.1"), addr("203.0.113.2"), expires)
	firstA, firstB := tag("198.51.100.1"), tag("203.0.113.1")
	if len(firstA) != 24 || len(firstB) != 24 || firstA == firstB {
		t.Fatalf("pairs sharing an ID were not kept apart: %q %q", firstA, firstB)
	}
	// A new pair for the same host supersedes its earlier one only.
	d.Admit("shared", addr("198.51.100.1"), addr("198.51.100.3"), expires)
	if got := tag("198.51.100.1"); got == firstA || len(got) != 24 {
		t.Fatalf("re-admitted host kept its old session: %q", got)
	}
	if got := lookup("198.51.100.2"); got != "status=failure\n" {
		t.Fatalf("superseded guest still admitted: %q", got)
	}
	if got := tag("203.0.113.1"); got != firstB {
		t.Fatalf("other title's pair changed: %q", got)
	}
	releaseA()
	if got := tag("198.51.100.1"); len(got) != 24 {
		t.Fatal("releasing a superseded pair removed its replacement")
	}
	// Probes find slots through the tag index, which must track live sessions.
	if live := len(d.sessions["shared"]); len(d.tags) != 2*live || live != 2 {
		t.Fatalf("%d tags for %d sessions", len(d.tags), live)
	}
}

func TestServeSplitsProbesFromOtherTraffic(t *testing.T) {
	open := func() *net.UDPConn {
		s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server, client := open(), open()
	s := NewService(netip.MustParseAddr("127.0.0.1"), ln, server, slog.New(slog.DiscardHandler))
	got := make(chan string, 4)
	if !s.HandleOther(func(_ netip.AddrPort, data []byte) { got <- string(data) }) {
		t.Fatal("first claim refused")
	}
	if s.HandleOther(func(netip.AddrPort, []byte) {}) {
		t.Fatal("second title claimed demangler UDP")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	for _, serve := range s.Services() {
		go func() { done <- serve(ctx) }()
	}
	to := server.LocalAddr().(*net.UDPAddr).AddrPort()
	for _, packet := range []string{"tag=0123456789abcdef01234567\r\n", "sourceIP=10.0.0.5\r\n", "\x00race"} {
		client.WriteToUDPAddrPort([]byte(packet), to)
	}
	select {
	case data := <-got:
		if data != "\x00race" {
			t.Fatalf("probe reached the title handler: %q", data)
		}
	case <-time.After(time.Second):
		t.Fatal("game datagram was not handed to the title")
	}
	cancel()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 0 {
		t.Fatalf("extra datagrams reached the title: %q", <-got)
	}
}

func TestDemanglerVersionDispatch(t *testing.T) {
	var logs strings.Builder
	d := NewDemangler(netip.MustParseAddr("192.0.2.10"), DemanglerPort)
	d.log = slog.New(slog.NewTextHandler(&logs, nil))
	serve := func(method, target, body string) string {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.RemoteAddr = "198.51.100.1:4242"
		if body != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		return w.Body.String()
	}
	// GoldenEye's DirtySock posts its status as a form body, not a query.
	status := "myIP=10.0.0.5&myPort=3658&version=1.0&status=connected&gameFeatureID=gera-ps2-2004&latency=40"
	if got := serve("POST", "/connectionStatus", status); got != "" {
		t.Fatalf("connection status reply: %q", got)
	}
	if !strings.Contains(logs.String(), "feature=gera-ps2-2004") || !strings.Contains(logs.String(), "status=connected") {
		t.Fatalf("connection status not logged: %s", logs.String())
	}
	logs.Reset()
	if got := serve("GET", "/getPeerAddress?myIP=10.0.0.5&myPort=3658&version=2.0", ""); got != "status=failure\n" {
		t.Fatalf("unknown version reply: %q", got)
	}
	if !strings.Contains(logs.String(), "unknown version") || !strings.Contains(logs.String(), `2.0`) {
		t.Fatalf("unknown version not logged: %s", logs.String())
	}
	logs.Reset()
	if got := serve("GET", "/somethingElse?version=1.0", ""); got != "status=failure\n" || !strings.Contains(logs.String(), "unknown path") {
		t.Fatalf("unknown path: reply %q, logs %s", got, logs.String())
	}
}

// Two admissions of one pair, such as the same personas in two rooms, share it
// until both release; a repeated release must not drop the other's hold.
func TestDemanglerSharesRepeatedPair(t *testing.T) {
	d := NewDemangler(netip.MustParseAddr("192.0.2.10"), DemanglerPort)
	host, guest := netip.MustParseAddr("198.51.100.1"), netip.MustParseAddr("198.51.100.2")
	lookup := func(port string) string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=10.0.0.5&myPort="+port+"&version=1.0", nil)
		r.RemoteAddr = netip.AddrPortFrom(host, 4242).String()
		r.AddCookie(&http.Cookie{Name: "sessionID", Value: "20gera30"})
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		_, tag, ok := strings.Cut(w.Body.String(), "tag-0=")
		tag, _, _ = strings.Cut(tag, "\n")
		if !ok {
			return ""
		}
		return tag
	}
	expires := time.Now().Add(time.Minute)
	first, _ := d.Admit("20gera30", host, guest, expires)
	pending := lookup("6000")
	if pending == "" {
		t.Fatal("first admission not visible")
	}
	// A console between its lookup and first probe keeps its slot and tag.
	second, _ := d.Admit("20gera30", guest, host, expires)
	if len(d.sessions["20gera30"]) != 1 {
		t.Fatalf("repeated pair stored %d times", len(d.sessions["20gera30"]))
	}
	if got := lookup("6000"); got != pending {
		t.Fatalf("pending slot lost its tag on re-admission: %q, want %q", got, pending)
	}

	// A console that never probed for a minute has abandoned the slot: a
	// rejoin from a new LAN port takes it with a fresh tag.
	d.sessions["20gera30"][0].clients[0].claimed = time.Now().Add(-2 * time.Minute)
	third, _ := d.Admit("20gera30", host, guest, expires)
	fresh := lookup("6001")
	if fresh == "" || fresh == pending {
		t.Fatalf("rejoin from a new LAN port got tag %q (old %q)", fresh, pending)
	}
	hostUDP := netip.AddrPortFrom(host, 41234)
	d.Probe(hostUDP, []byte("sourceIP=10.0.0.5\r\nsourcePort=6000\r\ntag="+pending+"\r\n"))
	if c := d.sessions["20gera30"][0].clients[0]; c.observed.IsValid() {
		t.Fatalf("a late probe with the old tag bound %s", c.observed)
	}

	second()
	second()
	third()
	if lookup("6001") != fresh {
		t.Fatal("releasing some admissions withdrew the last one")
	}
	first()
	if lookup("6001") != "" || len(d.tags) != 0 {
		t.Fatal("pair remained after every admission released")
	}
}

func TestDemanglerReportsRefusedPairs(t *testing.T) {
	d := NewDemangler(netip.MustParseAddr("192.0.2.10"), DemanglerPort)
	expires := time.Now().Add(time.Minute)
	for i := range maxDemanglerSessions {
		guest := netip.AddrFrom4([4]byte{198, 51, byte(i >> 8), byte(i)})
		if _, ok := d.Admit("pair"+strconv.Itoa(i), netip.MustParseAddr("203.0.113.1"), guest, expires); !ok {
			t.Fatalf("pair %d refused below the limit", i)
		}
	}
	release, ok := d.Admit("one-too-many", netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("203.0.113.3"), expires)
	if ok {
		t.Fatal("pair past the session limit was reported as admitted")
	}
	release() // a refused pair's release must be safe to call
}
