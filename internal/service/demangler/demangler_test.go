package demangler

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDemanglerSessionIDsAreScopedByAddress(t *testing.T) {
	d := New(Options{PublicIP: netip.MustParseAddr("192.0.2.10")})
	addr := netip.MustParseAddr
	lookup := func(ip string) string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.0.2.5&myPort=3658&version=1.0", nil)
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
	require.Len(t, firstA, 24, "pairs sharing an ID were not kept apart: %q %q", firstA, firstB)
	require.Len(t, firstB, 24, "pairs sharing an ID were not kept apart: %q %q", firstA, firstB)
	require.NotEqual(t, firstA, firstB, "pairs sharing an ID were not kept apart")
	// A new pair for the same host supersedes its earlier one only.
	d.Admit("shared", addr("198.51.100.1"), addr("198.51.100.3"), expires)
	got := tag("198.51.100.1")
	require.NotEqual(t, firstA, got, "re-admitted host kept its old session")
	require.Len(t, got, 24, "re-admitted host kept its old session: %q", got)
	require.Equal(t, "status=failure\n", lookup("198.51.100.2"), "superseded guest still admitted")
	require.Equal(t, firstB, tag("203.0.113.1"), "other title's pair changed")
	releaseA()
	require.Len(t, tag("198.51.100.1"), 24, "releasing a superseded pair removed its replacement")
	// Probes find slots through the tag index, which must track live sessions.
	live := len(d.sessions["shared"])
	require.Equal(t, 2, live, "%d tags for %d sessions", len(d.tags), live)
	require.Len(t, d.tags, 2*live, "%d tags for %d sessions", len(d.tags), live)
}

func TestDemanglerVersionDispatch(t *testing.T) {
	var logs strings.Builder
	d := New(Options{PublicIP: netip.MustParseAddr("192.0.2.10")})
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
	status := "myIP=192.0.2.5&myPort=3658&version=1.0&status=connected&gameFeatureID=gera-ps2-2004&latency=40"
	require.Empty(t, serve("POST", "/connectionStatus", status), "connection status reply")
	require.Contains(t, logs.String(), "feature=gera-ps2-2004", "connection status not logged")
	require.Contains(t, logs.String(), "status=connected", "connection status not logged")
	logs.Reset()
	require.Equal(t, "status=failure\n", serve("GET", "/getPeerAddress?myIP=192.0.2.5&myPort=3658&version=2.0", ""),
		"unknown version reply")
	require.Contains(t, logs.String(), "unknown version", "unknown version not logged")
	require.Contains(t, logs.String(), `2.0`, "unknown version not logged")
	logs.Reset()
	got := serve("GET", "/somethingElse?version=1.0", "")
	require.Equal(t, "status=failure\n", got, "unknown path reply")
	require.Contains(t, logs.String(), "unknown path", "unknown path not logged")
}

// Two admissions of one pair, such as the same personas in two rooms, share it
// until both release; a repeated release must not drop the other's hold.
func TestDemanglerSharesRepeatedPair(t *testing.T) {
	d := New(Options{PublicIP: netip.MustParseAddr("192.0.2.10")})
	host, guest := netip.MustParseAddr("198.51.100.1"), netip.MustParseAddr("198.51.100.2")
	lookup := func(port string) string {
		r := httptest.NewRequest("GET", "/getPeerAddress?myIP=192.0.2.5&myPort="+port+"&version=1.0", nil)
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
	require.NotEmpty(t, pending, "first admission not visible")
	// A console between its lookup and first probe keeps its slot and tag.
	second, _ := d.Admit("20gera30", guest, host, expires)
	require.Len(t, d.sessions["20gera30"], 1, "repeated pair stored more than once")
	require.Equal(t, pending, lookup("6000"), "pending slot lost its tag on re-admission")

	// A console that never probed for a minute has abandoned the slot: a
	// rejoin from a new LAN port takes it with a fresh tag.
	d.sessions["20gera30"][0].clients[0].claimed = time.Now().Add(-2 * time.Minute)
	third, _ := d.Admit("20gera30", host, guest, expires)
	fresh := lookup("6001")
	require.NotEmpty(t, fresh, "rejoin from a new LAN port got no tag")
	require.NotEqual(t, pending, fresh, "rejoin from a new LAN port kept the old tag")
	hostUDP := netip.AddrPortFrom(host, 41234)
	d.Probe(hostUDP, []byte("sourceIP=192.0.2.5\r\nsourcePort=6000\r\ntag="+pending+"\r\n"))
	c := d.sessions["20gera30"][0].clients[0]
	require.False(t, c.observed.IsValid(), "a late probe with the old tag bound %s", c.observed)

	second()
	second()
	third()
	require.Equal(t, fresh, lookup("6001"), "releasing some admissions withdrew the last one")
	first()
	require.Empty(t, lookup("6001"), "pair remained after every admission released")
	require.Empty(t, d.tags, "pair remained after every admission released")
}

func TestDemanglerReportsRefusedPairs(t *testing.T) {
	d := New(Options{PublicIP: netip.MustParseAddr("192.0.2.10")})
	expires := time.Now().Add(time.Minute)
	// Distinct session IDs keep pairs apart, so documentation addresses suffice.
	guest := netip.MustParseAddr("198.51.100.2")
	for i := range maxSessions {
		_, ok := d.Admit("pair"+strconv.Itoa(i), netip.MustParseAddr("203.0.113.1"), guest, expires)
		require.True(t, ok, "pair %d refused below the limit", i)
	}
	release, ok := d.Admit("one-too-many", netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("203.0.113.3"), expires)
	require.False(t, ok, "pair past the session limit was reported as admitted")
	release() // a refused pair's release must be safe to call
}
