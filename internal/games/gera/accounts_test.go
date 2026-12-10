package gera

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/fesl"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// memStore is an in-memory IdentityStore for exercising the account flow.
type memStore struct {
	mu       sync.Mutex
	accounts map[string]storage.Account
	personas map[int64][]storage.Persona
	nextAcct int64
	nextPers int64
}

func newMemStore() *memStore {
	return &memStore{accounts: map[string]storage.Account{}, personas: map[int64][]storage.Persona{}}
}

func (s *memStore) CreateAccount(_ context.Context, a storage.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[strings.ToLower(a.Name)]; ok {
		return storage.ErrConflict
	}
	s.nextAcct++
	a.ID = s.nextAcct
	s.accounts[strings.ToLower(a.Name)] = a
	return nil
}

func (s *memStore) Account(_ context.Context, name string) (storage.Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(name)]
	return a, ok, nil
}

func (s *memStore) CreatePersona(_ context.Context, account int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, list := range s.personas {
		for _, p := range list {
			if strings.EqualFold(p.Name, name) {
				return storage.ErrConflict
			}
		}
	}
	s.nextPers++
	s.personas[account] = append(s.personas[account], storage.Persona{ID: s.nextPers, Name: name})
	return nil
}

func (s *memStore) Personas(_ context.Context, account int64) ([]storage.Persona, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]storage.Persona(nil), s.personas[account]...), nil
}

// acctConn drives the server's account handler directly, without SSL or a
// socket, by pairing the handler with a lightweight in-memory client.
func newTestServer(t *testing.T) *server {
	t.Helper()
	def := Definition(false)
	opts := title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: newMemStore()}
	return def.New(opts).(*server)
}

// pipeClient connects the aries server to the test over a real socket so the
// exchange runs end to end through the frame codec, minus SSL.
func dialHandler(t *testing.T, s *server) (*aries.Frame, net.Conn, func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- aries.ServeWithOptions(ctx, ln, s, aries.ServeOptions{IdleTimeout: idleTimeout}) }()
	conn, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	conn = &perCallDeadline{Conn: conn}
	return nil, conn, func() {
		conn.Close()
		cancel()
		<-done
		ln.Close()
	}
}

// perCallDeadline bounds each read and write separately, so slow bcrypt calls
// under -race do not use up the time of later requests.
type perCallDeadline struct{ net.Conn }

func (c *perCallDeadline) Read(p []byte) (int, error) {
	c.Conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	return c.Conn.Read(p)
}

func (c *perCallDeadline) Write(p []byte) (int, error) {
	c.Conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return c.Conn.Write(p)
}

func TestAccountFlow(t *testing.T) {
	s := newTestServer(t)
	_, conn, cleanup := dialHandler(t, s)
	defer cleanup()

	seq := uint32(0xc0000000)
	call := func(service, txn string, fields ...fesl.Field) fesl.Message {
		t.Helper()
		seq++
		require.NoError(t, fesl.Encode(service, seq, txn, fields...).Write(conn))
		f, err := aries.Read(conn)
		require.NoError(t, err)
		m := fesl.Decode(f)
		require.Equal(t, seq, m.Code, "%s %s: reply code", service, txn)
		return m
	}
	noError := func(m fesl.Message) {
		t.Helper()
		code, ok := m.Get("errorCode")
		require.False(t, ok, "%s returned errorCode %s", m.TXN, code)
	}

	// Terms screen: must come back with a non-empty, decodable body.
	tos := call("acct", "GetTos")
	noError(tos)
	v, _ := tos.Get("tos")
	require.Contains(t, v, "preservation", "GetTos tos")

	countries := call("acct", "GetCountryList")
	v, _ = countries.Get("countryList.0.ISOCode")
	require.Equal(t, "US", v, "country ISOCode")

	noError(call("acct", "AddAccount",
		fesl.Field{Key: "name", Value: "tester"}, fesl.Field{Key: "password", Value: "pw-123"},
		fesl.Field{Key: "email", Value: "t@example.com"}, fesl.Field{Key: "countryCode", Value: "US"}))

	// Duplicate registration is rejected.
	dup := call("acct", "AddAccount",
		fesl.Field{Key: "name", Value: "tester"}, fesl.Field{Key: "password", Value: "pw-123"})
	code, _ := dup.Get("errorCode")
	require.Equal(t, strconv.Itoa(errDuplicate), code, "duplicate account errorCode")

	// Wrong password is rejected, correct one logs in.
	bad := call("acct", "Login",
		fesl.Field{Key: "name", Value: "tester"}, fesl.Field{Key: "password", Value: "wrong"})
	code, _ = bad.Get("errorCode")
	require.Equal(t, strconv.Itoa(errBadPassword), code, "bad password errorCode")
	login := call("acct", "Login",
		fesl.Field{Key: "name", Value: "tester"}, fesl.Field{Key: "password", Value: "pw-123"})
	noError(login)
	v, _ = login.Get("lkey")
	require.NotEmpty(t, v, "login did not return an lkey")

	// Persona creation and selection.
	noError(call("acct", "AddSubAccount", fesl.Field{Key: "name", Value: "Agent47"}))
	subs := call("acct", "GetSubAccounts")
	v, _ = subs.Get("subAccounts.[]")
	require.Equal(t, "1", v, "subAccounts count")
	v, _ = subs.Get("subAccounts.0")
	require.Equal(t, "Agent47", v, "persona name")
	persona := call("acct", "LoginSubAccount", fesl.Field{Key: "name", Value: "Agent47"})
	noError(persona)
	personaKey, _ := persona.Get("lkey")
	require.NotEmpty(t, personaKey, "persona login did not return an lkey")
	_, ok := s.lookupKey(personaKey)
	require.True(t, ok, "persona key not accepted while logged in")

	// Logout revokes every key the connection was issued.
	noError(call("acct", "Logout"))
	loginKey, _ := login.Get("lkey")
	for _, key := range []string{loginKey, personaKey} {
		_, ok := s.lookupKey(key)
		require.False(t, ok, "key still accepted after logout")
	}
}

func TestSessionKeyExpiresAfterDisconnect(t *testing.T) {
	s := newTestServer(t)
	c := &aries.Client{}
	key := s.issueSessionKey(c, identity{accountID: 1, personaID: 2, personaName: "Agent47"})
	s.revokeKeys(c, time.Minute)
	_, ok := s.lookupKey(key)
	require.True(t, ok, "key revoked before its reconnect grace ended")
	s.keysMu.Lock()
	e := s.keys[key]
	e.expires = time.Now().Add(-time.Second)
	s.keys[key] = e
	s.keysMu.Unlock()
	_, ok = s.lookupKey(key)
	require.False(t, ok, "key accepted after its grace ended")
}

func TestSubAccountsBeforeLogin(t *testing.T) {
	s := newTestServer(t)
	_, conn, cleanup := dialHandler(t, s)
	defer cleanup()
	require.NoError(t, fesl.Encode("acct", 0xc0000001, "GetSubAccounts").Write(conn))
	f, err := aries.Read(conn)
	require.NoError(t, err)
	m := fesl.Decode(f)
	code, _ := m.Get("errorCode")
	require.Equal(t, strconv.Itoa(errNoSuchUser), code, "errorCode before login")
}

func TestRankService(t *testing.T) {
	s := newTestServer(t)
	_, conn, cleanup := dialHandler(t, s)
	defer cleanup()
	seq := uint32(0xc0000000)
	call := func(service, txn string, fields ...fesl.Field) fesl.Message {
		t.Helper()
		seq++
		require.NoError(t, fesl.Encode(service, seq, txn, fields...).Write(conn))
		f, err := aries.Read(conn)
		require.NoError(t, err)
		m := fesl.Decode(f)
		require.Equal(t, seq, m.Code, "%s reply code", txn)
		require.Equal(t, txn, m.TXN, "%s reply TXN", txn)
		return m
	}

	// Stats reads need a persona.
	code, _ := call("rank", "GetRankedStats").Get("errorCode")
	require.Equal(t, strconv.Itoa(errNoSuchUser), code, "GetRankedStats before login errorCode")
	call("acct", "AddAccount", fesl.Field{Key: "name", Value: "ranker"}, fesl.Field{Key: "password", Value: "pw"})
	call("acct", "Login", fesl.Field{Key: "name", Value: "ranker"}, fesl.Field{Key: "password", Value: "pw"})
	call("acct", "AddSubAccount", fesl.Field{Key: "name", Value: "R1"})
	call("acct", "LoginSubAccount", fesl.Field{Key: "name", Value: "R1"})

	v, _ := call("rank", "GetRankedStats").Get("stats.[]")
	require.Equal(t, "0", v, "GetRankedStats stats.[]")
	sid, _ := call("rank", "GetSessionId").Get("sessionId")
	require.NotContains(t, []string{"", "0"}, sid, "GetSessionId sessionId")
	for _, txn := range []string{"StartReport", "UpdateStats", "EndReport"} {
		code, ok := call("rank", txn).Get("errorCode")
		require.False(t, ok, "%s errorCode = %q", txn, code)
	}
	_, ok := call("rank", "GetDateRange").Get("errorCode")
	require.True(t, ok, "unknown rank transaction should get an error reply, not silence")
}
