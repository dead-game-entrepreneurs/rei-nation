package tsfp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

func TestFESLFragments(t *testing.T) {
	in := aries.Frame{Tag: "blob", Code: [4]byte{0xc0, 0, 0, 9}}
	want := strings.Repeat("=percent% ", 500)
	out := feslFrames(in, "TXN", "GetBlobContent", "content", want)
	require.GreaterOrEqual(t, len(out), 2, "large response was not fragmented")
	var joined strings.Builder
	for _, part := range out {
		require.Equal(t, uint32(0xf0000009), binary.BigEndian.Uint32(part.Code[:]), "unexpected fragment code: %x", part.Code)
		joined.WriteString(fields(part)["DATA"])
	}
	data, err := base64.StdEncoding.DecodeString(joined.String())
	require.NoError(t, err)
	s := &feslSession{}
	encoded := joined.String()
	total := strconv.Itoa(len(encoded))
	for len(encoded) > 0 {
		n := min(len(encoded), fragmentLimit)
		frame := packet("blob", "size", total, "data", encoded[:n])
		frame.Code = out[0].Code
		encoded = encoded[n:]
		decoded, ready, err := s.receive(frame)
		require.NoError(t, err, "reassemble")
		require.Equal(t, encoded == "", ready, "reassemble ready")
		if ready {
			require.Equal(t, strings.TrimSuffix(string(data), "\x00"), decoded.Body, "fragment reassembly changed the body")
			require.Equal(t, in.Code, decoded.Code, "fragment reassembly changed the code")
			require.Equal(t, want, fields(decoded)["CONTENT"], "fragment reassembly changed the content")
		}
	}
}

func TestRankFragmentBudget(t *testing.T) {
	pairs := []string{"stats.[]", "16"}
	for i := range 16 {
		prefix := "stats." + strconv.Itoa(i) + "."
		pairs = append(pairs, prefix+"key", "S_123456789", prefix+"value", "123456789012345678901234.1234",
			prefix+"rank", strconv.Itoa(i+1), prefix+"text", strings.Repeat("%", 512),
			prefix+"owner", "2147483647", prefix+"name", strings.Repeat("P", 32))
		for j := range 12 {
			detail := prefix + "addStats." + strconv.Itoa(j) + "."
			pairs = append(pairs, detail+"key", "S_123456789", detail+"value", "123456789012345678901234.1234",
				detail+"text", strings.Repeat("%", 512))
		}
	}
	frames := feslFrames(packet("rank"), pairs...)
	require.LessOrEqual(t, len(frames), 240, "maximum admitted ranking reply fragments")
}

func TestRelayProbeTargetChangeClearsStaleReachability(t *testing.T) {
	theater := newTheater(&loginKeys{keys: make(map[string]sessionKey)}, netip.MustParseAddr("127.0.0.22"), "auto")
	for range cap(theater.probeSlots) {
		theater.probeSlots <- struct{}{}
	}
	old := netip.MustParseAddrPort("198.51.100.10:3000")
	current := netip.MustParseAddrPort("203.0.113.20:3000")
	game := &match{external: current, relayProbeAddr: old, relayProbedAt: time.Now(), relayReachable: true, relayProbed: true}
	theater.probeRelay(game)
	require.False(t, game.relayReachable, "stale probe reachability survived target change")
	require.False(t, game.relayProbed, "stale probe result survived target change")
	require.Equal(t, current, game.relayProbeAddr, "probe target after target change")
	require.True(t, game.relayProbedAt.IsZero(), "stale probe time survived target change: %s", game.relayProbedAt)
}

func TestRelayRouteSelection(t *testing.T) {
	host := netip.MustParseAddr("198.51.100.10")
	guest := netip.MustParseAddr("203.0.113.20")
	open := routeFacts{mode: "auto", host: host, guest: guest, oneGuestSeat: true, hostProbed: true,
		hostAccepts: true, guestObserved: true, guestKeptPort: true}
	for _, test := range []struct {
		name   string
		change func(*routeFacts)
		want   relayRoute
		reason string
	}{
		{"open host, kept port", func(*routeFacts) {}, direct, "host_accepts_guest_kept_port"},
		{"same public IP", func(f *routeFacts) { f.guest, f.mode = host, "always" }, direct, "same_public_ip"},
		{"always", func(f *routeFacts) { f.mode = "always" }, forcedRelay, "relay_always"},
		{"match already relayed", func(f *routeFacts) { f.matchRelayed = true }, forcedRelay, "match_relayed"},
		{"more guest seats", func(f *routeFacts) { f.oneGuestSeat = false }, forcedRelay, "more_guest_seats"},
		{"host not probed yet", func(f *routeFacts) { f.hostProbed, f.hostAccepts = false, false }, forcedRelay, "host_not_probed"},
		{"host filters", func(f *routeFacts) { f.hostAccepts = false }, forcedRelay, "host_filters"},
		{"guest never echoed", func(f *routeFacts) { f.guestObserved, f.guestKeptPort = false, false }, forcedRelay, "guest_not_observed"},
		{"guest port remapped", func(f *routeFacts) { f.guestKeptPort = false }, forcedRelay, "guest_port_remapped"},
	} {
		t.Run(test.name, func(t *testing.T) {
			facts := open
			test.change(&facts)
			route, reason := relayRouteFor(facts)
			require.Equal(t, test.want, route, "route")
			require.Equal(t, test.reason, reason, "reason")
		})
	}
}

func TestTheaterRelaysUnprobedHostAcrossRemappedPorts(t *testing.T) {
	ln := loopbackListener(t)
	keys := &loginKeys{keys: make(map[string]sessionKey)}
	relayIP := netip.MustParseAddr("127.0.0.22")
	theater := newTheater(keys, relayIP, "auto")
	for range cap(theater.probeSlots) {
		theater.probeSlots <- struct{}{} // keep the host unprobed
	}
	var logs lockedBuffer
	theater.log = slog.New(slog.NewTextHandler(&logs, nil))
	runListener(t, ln, theater)
	host, guest := dialWireFrom(t, ln, "127.0.0.2"), dialWireFrom(t, ln, "127.0.0.3")
	for i, c := range []testWire{host, guest} {
		c.send("USER", "TID", "1", "LKEY", keys.issue(storage.Persona{ID: int64(i + 1), Name: "Synthetic" + strconv.Itoa(i)}))
		c.expect("USER", "TID", "1")
	}
	hostUDP, guestUDP := testUDP(t, "127.0.0.2"), testUDP(t, "127.0.0.3")
	hostPort := strconv.Itoa(int(hostUDP.LocalAddr().(*net.UDPAddr).Port))
	host.send("CGAM", "TID", "2", "LID", "1", "MAX-PLAYERS", "2", "PORT", hostPort)
	gid := host.expect("CGAM", "TID", "2")["GID"]
	host.send("EGAM", "TID", "3", "LID", "1", "GID", gid, "PORT", hostPort)
	host.expect("EGAM", "TID", "3")
	host.expect("EGRQ", "PID", "1")
	host.send("EGRS", "PID", "1", "ALLOWED", "1")
	host.expect("EGEG", "PID", "1")

	// The guest declares port 3000 but its router sends from another port.
	guest.send("EGAM", "TID", "2", "LID", "1", "GID", gid, "PORT", "3000")
	guest.expect("EGAM", "TID", "2")
	request := host.expect("EGRQ", "IP", relayIP.String())
	host.send("EGRS", "PID", request["PID"], "ALLOWED", "1")
	entry := guest.expect("EGEG", "I", relayIP.String())
	guestRelay := netip.MustParseAddrPort(relayIP.String() + ":" + request["PORT"])
	hostRelay := netip.MustParseAddrPort(relayIP.String() + ":" + entry["P"])
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Contains(c, logs.String(), "reason=host_not_probed")
	}, time.Second, 5*time.Millisecond, "route reason was not logged")

	// The host probes the guest's relay port first, as on EGRQ.
	_, err := hostUDP.WriteToUDPAddrPort([]byte("host probe"), guestRelay)
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	_, err = guestUDP.WriteToUDPAddrPort([]byte("guest probe"), hostRelay)
	require.NoError(t, err)
	data, from := receiveUDP(t, hostUDP)
	require.Equal(t, "guest probe", string(data))
	require.Equal(t, guestRelay, from, "host saw the guest somewhere but its relay port")
	_, err = hostUDP.WriteToUDPAddrPort([]byte("host reply"), guestRelay)
	require.NoError(t, err)
	data, from = receiveUDP(t, guestUDP)
	require.Equal(t, "host reply", string(data), "reply did not reach the guest's remapped port")
	require.Equal(t, hostRelay, from)
}

// A guest whose router kept its port goes direct only when no later guest can
// join; otherwise a remapped guest would be relayed beside a direct one.
func TestTheaterGoesDirectOnlyInTwoSeatMatches(t *testing.T) {
	for _, test := range []struct {
		seats       string
		guest, host string // the addresses each side is handed
		reason      string
	}{
		{"2", "127.0.0.3", "127.0.0.2", "reason=host_accepts_guest_kept_port"},
		{"4", "127.0.0.22", "127.0.0.22", "reason=more_guest_seats"},
	} {
		t.Run(test.seats+" seats", func(t *testing.T) {
			ln := loopbackListener(t)
			keys := &loginKeys{keys: make(map[string]sessionKey)}
			theater := newTheater(keys, netip.MustParseAddr("127.0.0.22"), "auto")
			for range cap(theater.probeSlots) {
				theater.probeSlots <- struct{}{} // probe results are set below
			}
			var logs lockedBuffer
			theater.log = slog.New(slog.NewTextHandler(&logs, nil))
			runListener(t, ln, theater)
			wires := []testWire{dialWireFrom(t, ln, "127.0.0.2"), dialWireFrom(t, ln, "127.0.0.3"), dialWireFrom(t, ln, "127.0.0.4")}
			for i, c := range wires {
				c.send("USER", "TID", "1", "LKEY", keys.issue(storage.Persona{ID: int64(i + 1), Name: "Synthetic" + strconv.Itoa(i)}))
				c.expect("USER", "TID", "1")
			}
			host, kept, remapped := wires[0], wires[1], wires[2]
			host.send("CGAM", "TID", "2", "LID", "1", "MAX-PLAYERS", test.seats, "PORT", "3000")
			gid := host.expect("CGAM", "TID", "2")["GID"]
			host.send("EGAM", "TID", "3", "LID", "1", "GID", gid, "PORT", "3000")
			host.expect("EGAM", "TID", "3")
			host.expect("EGRQ", "PID", "1")
			host.send("EGRS", "PID", "1", "ALLOWED", "1")
			host.expect("EGEG", "PID", "1")

			id, err := strconv.Atoi(gid)
			require.NoError(t, err)
			theater.mu.Lock()
			g := theater.games[id]
			g.relayProbeAddr = theater.endpoint(g.owner, g.external)
			g.relayProbed, g.relayReachable = true, true
			for c, s := range theater.sessions {
				if c.Addr() == netip.MustParseAddr("127.0.0.3") {
					s.endpoint = netip.MustParseAddrPort("127.0.0.3:3000") // its ECHO kept the port
				}
			}
			theater.mu.Unlock()

			kept.send("EGAM", "TID", "2", "LID", "1", "GID", gid, "PORT", "3000")
			kept.expect("EGAM", "TID", "2")
			request := host.expect("EGRQ", "IP", test.guest)
			host.send("EGRS", "PID", request["PID"], "ALLOWED", "1")
			kept.expect("EGEG", "I", test.host)
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				assert.Contains(c, logs.String(), test.reason)
			}, time.Second, 5*time.Millisecond, "route reason was not logged")
			if test.seats == "2" {
				return
			}
			remapped.send("EGAM", "TID", "2", "LID", "1", "GID", gid, "PORT", "3000")
			remapped.expect("EGAM", "TID", "2")
			host.expect("EGRQ", "IP", "127.0.0.22")
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				assert.Contains(c, logs.String(), "reason=match_relayed")
			}, time.Second, 5*time.Millisecond, "second guest was not relayed with the first")
		})
	}
}

func dialWireFrom(t *testing.T, ln net.Listener, ip string) testWire {
	t.Helper()
	dialer := net.Dialer{Timeout: time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}}
	conn, err := dialer.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	return testWire{t, conn}
}

func TestMapNameKeyMatchesLegacyCaseFold(t *testing.T) {
	require.Equal(t, "strasse arena", mapNameKey("  Straße   Arena "), "map key")
}

func TestLoginKeysAreBoundedPerPersona(t *testing.T) {
	keys := &loginKeys{keys: make(map[string]sessionKey)}
	persona := storage.Persona{ID: 1, Name: "Player"}
	issued := make([]string, maxPersonaLoginKeys+2)
	for i := range issued {
		issued[i] = keys.issue(persona)
	}
	require.Len(t, keys.keys, maxPersonaLoginKeys, "retained keys")
	_, ok := keys.lookup(issued[0])
	require.False(t, ok, "oldest persona key was not retired")
	_, ok = keys.lookup(issued[len(issued)-1])
	require.True(t, ok, "newest persona key was not retained")
}

func TestTheaterAdmission(t *testing.T) {
	ln := loopbackListener(t)
	keys := &loginKeys{keys: make(map[string]sessionKey)}
	theater := newTheater(keys, netip.Addr{}, "off")
	var logs lockedBuffer
	theater.log = slog.New(slog.NewTextHandler(&logs, nil))
	runListener(t, ln, theater)
	host, guest, next := dialWire(t, ln), dialWire(t, ln), dialWire(t, ln)
	for i, c := range []testWire{host, guest, next} {
		name := "Player" + strconv.Itoa(i)
		key := keys.issue(storage.Persona{ID: int64(i + 1), Name: name})
		c.send("CONN", "TID", "1")
		c.expect("CONN", "PROT", "2")
		c.send("USER", "TID", "2", "LKEY", key)
		c.expect("USER", "NAME", name)
	}
	host.send("CGAM", "TID", "3", "LID", "1", "MAX-PLAYERS", "2")
	gid := host.expect("CGAM", "MAX-PLAYERS", "2")["GID"]
	host.send("EGAM", "TID", "4", "LID", "1", "GID", gid)
	host.expect("EGAM", "TID", "4")
	host.expect("EGRQ", "PID", "1")
	host.send("EGRS", "PID", "1", "ALLOWED", "1")
	host.expect("EGEG", "PID", "1")
	host.send("PENT", "PID", "1", "TID", "5")
	host.expect("PENT", "PID", "1")
	guest.send("EGAM", "TID", "3", "LID", "1", "GID", gid)
	guest.expect("EGAM", "TID", "3")
	first := host.expect("EGRQ", "UID", "2")["PID"]
	next.send("EGAM", "TID", "3", "LID", "1", "GID", gid)
	next.expect("EGAMjden", "REASON", "f")
	guest.send("EGAM", "TID", "9", "LID", "1", "GID", gid)
	guest.expect("EGAMjden", "REASON", "f")
	for _, cause := range []string{"cause=full", `cause="persona already listed"`} {
		// Theater writes logs after releasing its lock, so they can trail the reply.
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			assert.Contains(c, logs.String(), cause)
		}, time.Second, 5*time.Millisecond, "join denial %s was not logged", cause)
	}
	guest.send("GDAT", "TID", "4", "LID", "1", "GID", gid)
	guest.expect("GDAT", "AP", "1", "JP", "1")
	guest.expect("GDET", "GID", gid)
	guest.expect("PDAT", "PID", "1")
	host.send("EGRS", "PID", first, "ALLOWED", "1")
	guest.expect("EGEG", "PID", first)
	host.send("PENT", "PID", first, "TID", "6")
	host.expect("PENT", "PID", first)
	guest.send("ECNL", "TID", "5", "LID", "1", "GID", gid)
	host.expect("KICK", "PID", first)
	guest.expect("ECNL", "TID", "5")
	next.send("EGAM", "TID", "4", "LID", "1", "GID", gid)
	next.expect("EGAM", "TID", "4")
	host.expect("EGRQ", "PID", "3")
	host.conn.Close()
	next.expect("GREM", "GID", gid)
}

func TestTheaterEchoAndRelayPorts(t *testing.T) {
	keys := &loginKeys{keys: make(map[string]sessionKey)}
	theater := newTheater(keys, netip.Addr{}, "off")
	ln := loopbackListener(t)
	theater.udp = testUDP(t, "127.0.0.1")
	runListener(t, ln, theater)
	for i := range 2 {
		c := dialWire(t, ln)
		key := keys.issue(storage.Persona{ID: int64(i + 1), Name: "Synthetic" + strconv.Itoa(i)})
		c.send("USER", "TID", "1", "LKEY", key)
		c.expect("USER", "TID", "1")
	}
	a, b := testUDP(t, "127.0.0.1"), testUDP(t, "127.0.0.1")
	theaterAddr := theater.udp.LocalAddr().(*net.UDPAddr).AddrPort()
	aAddr, bAddr := a.LocalAddr().(*net.UDPAddr).AddrPort(), b.LocalAddr().(*net.UDPAddr).AddrPort()
	var echo bytes.Buffer
	require.NoError(t, packet("ECHO", "TID", "42", "TYPE", "1").Write(&echo))
	theater.echo(aAddr, echo.Bytes())
	reply, source := receiveUDP(t, a)
	frame, err := aries.Read(bytes.NewReader(reply))
	require.NoError(t, err)
	require.Equal(t, theaterAddr, source, "echo source")
	require.Equal(t, "ECHO", frame.Tag, "echo tag")
	f := fields(frame)
	require.Equal(t, "1", f["TYPE"], "unexpected echo fields: %v", f)
	require.Equal(t, "42", f["TID"], "unexpected echo fields: %v", f)
	require.Equal(t, strconv.Itoa(int(aAddr.Port())), f["PORT"], "unexpected echo fields: %v", f)
	theater.mu.Lock()
	for _, session := range theater.sessions {
		assert.False(t, session.endpoint.IsValid(), "ambiguous ECHO overwrote a Theater endpoint")
	}
	theater.mu.Unlock()
	room := &relayRoom{ip: netip.MustParseAddr("127.0.0.22"), members: make(map[int]*relayMember)}
	t.Cleanup(room.close)
	require.NoError(t, room.add(1, aAddr))
	require.NoError(t, room.add(2, bAddr))
	_, err = a.WriteToUDPAddrPort([]byte("synthetic peer packet"), room.address(2))
	require.NoError(t, err)
	data, from := receiveUDP(t, b)
	require.Equal(t, "synthetic peer packet", string(data), "datagram from %s", from)
	require.Equal(t, room.address(1), from, "datagram source")
}

func testUDP(t *testing.T, ip string) *net.UDPConn {
	t.Helper()
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ip)})
	require.NoError(t, err)
	t.Cleanup(func() { socket.Close() })
	return socket
}

func receiveUDP(t *testing.T, socket *net.UDPConn) ([]byte, netip.AddrPort) {
	t.Helper()
	socket.SetReadDeadline(time.Now().Add(2 * time.Second))
	var data [512]byte
	n, from, err := socket.ReadFromUDPAddrPort(data[:])
	require.NoError(t, err)
	return data[:n], from
}

func TestPostgresPS2Services(t *testing.T) {
	dsn := os.Getenv("REI_NATION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set REI_NATION_TEST_DATABASE_URL for the isolated stack")
	}
	ctx := t.Context()
	db, err := storage.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	messengerListener := loopbackListener(t)
	handler := Definition("", "", "").New(title.Env{Store: db, PublicIP: netip.MustParseAddr("127.0.0.1")}).(*fesl)
	runListener(t, messengerListener, handler.messenger)
	feslListener := loopbackListener(t)
	runListener(t, feslListener, handler)
	client := dialWire(t, feslListener)
	client.send("fsys", "TXN", "Hello")
	client.expect("fsys", "TXN", "Hello", "theaterPort", "18071")
	client.expect("fsys", "TXN", "MemCheck")
	login := func(c testWire, prefix string) (name, id, key string) {
		name = prefix + token(5)
		c.send("acct", "TXN", "AddAccount", "NAME", name, "PASSWORD", "synthetic-only")
		c.expect("acct", "TXN", "AddAccount", "ERRORCODE", "")
		c.send("acct", "TXN", "Login", "NAME", name, "PASSWORD", "synthetic-only")
		accountKey := c.expect("acct", "TXN", "Login", "ERRORCODE", "")["LKEY"]
		_, authorized := handler.keys.lookup(accountKey)
		require.False(t, authorized, "account-level key can authenticate a persona")
		c.send("acct", "TXN", "AddSubAccount", "NAME", name)
		c.expect("acct", "TXN", "AddSubAccount", "ERRORCODE", "")
		c.send("acct", "TXN", "LoginSubAccount", "NAME", name)
		got := c.expect("acct", "TXN", "LoginSubAccount", "ERRORCODE", "")
		return name, got["USERID"], got["LKEY"]
	}
	alice, aliceID, aliceKey := login(client, "A")
	bob, _, bobKey := login(dialWire(t, feslListener), "B")
	sender := dialWire(t, messengerListener)
	sender.send("AUTH", "ID", "1", "LKEY", aliceKey)
	sender.expect("AUTH", "USER", alice)
	sender.send("SEND", "ID", "2", "USER", strings.ToLower(bob)+"@messaging.ea.com", "SUBJ", "Test", "BODY", "first offline")
	sender.expect("SEND", "ERRS", "0")
	recipient := dialWire(t, messengerListener)
	recipient.send("AUTH", "ID", "1", "LKEY", bobKey)
	recipient.expect("AUTH", "USER", bob)
	recipient.send("PSET", "ID", "2", "SHOW", "CHAT")
	recipient.expect("PSET", "ID", "2")
	recipient.expect("RECV", "USER", alice, "BODY", "first offline", "SUBJ", "Test")
	sender.send("RADM", "ID", "3", "USER", bob)
	sender.expect("RNOT", "ATTR", "T")
	sender.expect("RADM", "ID", "3")
	recipient.expect("RNOT", "ATTR", "R")
	recipient.send("RRSP", "ID", "3", "USER", alice, "ANSW", "Y")
	recipient.expect("RNOT", "CHNG", "D")
	recipient.expect("RNOT", "ATTR", "S")
	recipient.expect("PGET", "USER", alice)
	recipient.expect("RRSP", "ID", "3")
	raw := []byte("synthetic-" + token(12))
	content := base64.StdEncoding.EncodeToString(raw)
	client.send("blob", "TXN", "AddBlob", "NAME", "Map "+alice, "OWNERID", aliceID, "OWNERTYPE", "1",
		"TYPE", "2", "ICONID", "-1", "FORMATTYPE", "6", "SIZE", strconv.Itoa(len(raw)), "CONTENT", content)
	id := client.expect("blob", "TXN", "AddBlob", "ERRORCODE", "")["BLOBID"]
	client.send("blob", "TXN", "GetBlobContent", "BLOBID", id)
	client.expect("blob", "CONTENT", content, "SIZE", strconv.Itoa(len(content)))
	client.send("blob", "TXN", "UpdateBlobRating", "BLOBID", id, "RATING", "4")
	client.expect("blob", "ERRORCODE", "")
	client.send("blob", "TXN", "GetBlobInfo", "BLOBID", id)
	client.expect("blob", "RATING", "4.0000", "DOWNLOADCOUNT", "1")
	client.send("blob", "TXN", "ListBlobInfo", "NAME", "Map "+alice, "MAXRECORDS", "1")
	client.expect("blob", "BLOBS.0.BLOBID", id, "BLOBS.[]", "1")
	client.send("fdbk", "TXN", "SendFeedback", "ORIGINATORUSERID", aliceID, "TARGETTYPE", "3",
		"TARGETIDS.[]", "1", "TARGETIDS.0", id, "FEEDBACKTYPE", "1")
	client.expect("fdbk", "ERRORCODE", "")
	statID := aliceID
	if len(statID) > 9 {
		statID = statID[len(statID)-9:]
	}
	statKey := "S_" + statID
	for range 2 {
		client.send("rank", "TXN", "UpdateStats", "U.[]", "1", "U.0.OT", "1", "U.0.O", aliceID, "U.0.S.[]", "1",
			"U.0.S.0.K", statKey, "U.0.S.0.UT", "3", "U.0.S.0.V", "1")
		client.expect("rank", "ERRORCODE", "")
	}
	client.send("rank", "TXN", "GetTopN", "KEY", statKey)
	client.expect("rank", "STATS.0.NAME", alice, "STATS.0.VALUE", "1.0000", "STATS.0.RANK", "1")
	client.send("rank", "TXN", "GetStats", "KEYS.[]", "1", "KEYS.0", statKey)
	client.expect("rank", "STATS.0.NAME", alice, "STATS.0.VALUE", "1.0000", "STATS.0.RANK", "1")
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testWire struct {
	t    *testing.T
	conn net.Conn
}

func loopbackListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	return ln
}

func runListener(t *testing.T, ln net.Listener, h aries.Handler) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- aries.ServeTransport(ctx, ln, h, aries.Transport{}) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
}

func dialWire(t *testing.T, ln net.Listener) testWire {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	return testWire{t, conn}
}

func (c testWire) send(tag string, pairs ...string) {
	c.t.Helper()
	c.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	require.NoError(c.t, packet(tag, pairs...).Write(c.conn))
}

func (c testWire) expect(tag string, pairs ...string) map[string]string {
	c.t.Helper()
	c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	f, err := aries.Read(c.conn)
	expected := aries.Reply(tag, nil)
	require.NoError(c.t, err, "want %s", tag)
	require.Equal(c.t, expected.Tag, f.Tag, "want %s", tag)
	require.Equal(c.t, expected.Code, f.Code, "want %s code", tag)
	got := fields(f)
	for i := 0; i < len(pairs); i += 2 {
		require.Equal(c.t, pairs[i+1], got[strings.ToUpper(pairs[i])], "%s: unexpected field %s", tag, pairs[i])
	}
	return got
}
