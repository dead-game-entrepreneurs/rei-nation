package bf2142

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/ssl3test"
)

// memStore is the slice of Rei Nation storage the title uses.
type memStore struct {
	mu       sync.Mutex
	next     int64
	accounts map[string]storage.Account // by lower-case name
	personas map[int64][]storage.Persona
	taken    map[string]bool // persona names ever used, as the database keeps them
	profiles map[int64]map[string]string
}

func newMemStore() *memStore {
	return &memStore{accounts: map[string]storage.Account{}, personas: map[int64][]storage.Persona{},
		taken: map[string]bool{}, profiles: map[int64]map[string]string{}}
}

func (s *memStore) CreateAccount(_ context.Context, a storage.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[strings.ToLower(a.Name)]; ok {
		return storage.ErrConflict
	}
	for _, other := range s.accounts {
		if a.Mail != "" && strings.EqualFold(other.Mail, a.Mail) {
			return storage.ErrConflict
		}
	}
	s.next++
	a.ID = s.next
	s.accounts[strings.ToLower(a.Name)] = a
	return nil
}

// CreateAccountWithProfile undoes the account and profile when check fails, as
// PostgreSQL's transaction rolls back.
func (s *memStore) CreateAccountWithProfile(ctx context.Context, a storage.Account, details map[string]string,
	check func(storage.Account) error) (storage.Account, error) {
	if err := s.CreateAccount(ctx, a); err != nil {
		return storage.Account{}, err
	}
	a, _, _ = s.Account(ctx, a.Name)
	s.mu.Lock()
	if len(details) > 0 {
		s.profiles[a.ID] = maps.Clone(details)
	}
	s.mu.Unlock()
	if err := check(a); err != nil {
		s.mu.Lock()
		delete(s.accounts, strings.ToLower(a.Name))
		delete(s.profiles, a.ID)
		s.mu.Unlock()
		return storage.Account{}, err
	}
	return a, nil
}

func (s *memStore) Account(_ context.Context, name string) (storage.Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(name)]
	return a, ok, nil
}

func (s *memStore) AccountByMail(_ context.Context, mail string) (storage.Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.accounts {
		if strings.EqualFold(a.Mail, mail) {
			return a, true, nil
		}
	}
	return storage.Account{}, false, nil
}

func (s *memStore) CreatePersona(_ context.Context, account int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken[strings.ToLower(name)] {
		return storage.ErrConflict
	}
	s.taken[strings.ToLower(name)] = true
	s.next++
	s.personas[account] = append(s.personas[account], storage.Persona{ID: s.next, Name: name})
	return nil
}

func (s *memStore) Personas(_ context.Context, account int64) ([]storage.Persona, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.personas[account]), nil
}

func (s *memStore) DeletePersona(_ context.Context, account int64, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.personas[account]
	i := slices.IndexFunc(list, func(p storage.Persona) bool { return strings.EqualFold(p.Name, name) })
	if i < 0 {
		return "", nil
	}
	deleted := list[i].Name
	s.personas[account] = slices.Delete(list, i, i+1)
	return deleted, nil
}

func (s *memStore) UpdateAccount(context.Context, storage.Account, string) (bool, error) {
	return false, errors.New("not used")
}
func (s *memStore) ReserveRecovery(context.Context, storage.Account, string) (bool, error) {
	return false, errors.New("not used")
}
func (s *memStore) RecoveryHash(context.Context, int64) (string, error) {
	return "", errors.New("not used")
}
func (s *memStore) UseRecovery(context.Context, storage.Account, string) (bool, error) {
	return false, errors.New("not used")
}

func (s *memStore) AccountProfile(_ context.Context, id int64) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.profiles[id] {
		out[k] = v
	}
	return out, nil
}

func (s *memStore) UpdateAccountProfile(ctx context.Context, id int64, mail string, details map[string]string) error {
	_, err := s.UpdateAccountSettings(ctx, storage.Account{ID: id}, "", mail, details)
	return err
}

func (s *memStore) UpdateAccountSettings(_ context.Context, current storage.Account, _, mail string, details map[string]string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mail != "" {
		for key, a := range s.accounts {
			if a.ID != current.ID && strings.EqualFold(a.Mail, mail) {
				return false, storage.ErrConflict
			}
			if a.ID == current.ID {
				a.Mail = mail
				s.accounts[key] = a
			}
		}
	}
	if s.profiles[current.ID] == nil {
		s.profiles[current.ID] = map[string]string{}
	}
	for k, v := range details {
		s.profiles[current.ID][k] = v
	}
	return true, nil
}

// fakeRenwspy answers the EA link endpoint: accounts get user 1000+id and
// profile 2000+id, personas profile 3000+id; a non-zero status fails every call.
type fakeRenwspy struct {
	mu       sync.Mutex
	token    string
	requests []linkRequest
	status   int
}

func (f *fakeRenwspy) fail(status int) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
}

func (f *fakeRenwspy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != linkPath || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+f.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var in linkRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, in)
	status := f.status
	f.mu.Unlock()
	if status != 0 {
		http.Error(w, "synthetic failure", status)
		return
	}
	out := linkResponse{UserID: 1000 + in.AccountID, ProfileID: 2000 + in.AccountID}
	if in.PersonaID != 0 {
		out.ProfileID = 3000 + in.PersonaID
	}
	if in.Ticket {
		out.Ticket, out.Challenge = "ticket-"+strconv.FormatInt(out.ProfileID, 10), "challenge"
	}
	_ = json.NewEncoder(w).Encode(out)
}

type harness struct {
	t     *testing.T
	store *memStore
	link  *fakeRenwspy
	addr  string
	crypt *stringCrypter
}

func writeFile(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, b, 0o600))
	return path
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	certPEM, keyPEM := ssl3test.KeyPair(t)
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	require.NoError(t, err)
	strKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	h := &harness{t: t, store: newMemStore(), link: &fakeRenwspy{token: strings.Repeat("t", 40)}}
	web := httptest.NewServer(h.link)
	t.Cleanup(web.Close)
	def := Definition(Config{
		CertFile: writeFile(t, dir, "cert.pem", certPEM), KeyFile: writeFile(t, dir, "key.pem", keyPEM),
		StrCryptKey: writeFile(t, dir, "strcrypt.pem", strKey), TOS: writeFile(t, dir, "tos.txt", []byte("Play nice.")),
		MessagingHost: "messaging.test", MessagingPort: 13505, TheaterHost: "theater.test", TheaterPort: 18305,
		RenwspyURL: web.URL, LinkTokenFile: writeFile(t, dir, "token", []byte(h.link.token+"\n")),
	})
	require.NoError(t, def.Validate(netip.MustParseAddr("192.0.2.10")))
	h.crypt, err = newStringCrypter(strKey)
	require.NoError(t, err)
	rt := def.New(title.Env{Info: def.Info, Store: h.store})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	h.addr = ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- def.Serve(ctx, ln, rt) }()
	t.Cleanup(func() { cancel(); <-done })
	return h
}

type client struct {
	t    *testing.T
	conn io.ReadWriteCloser
	n    uint32
}

func (h *harness) dial() *client {
	h.t.Helper()
	raw, err := net.Dial("tcp", h.addr)
	require.NoError(h.t, err)
	require.NoError(h.t, raw.SetDeadline(time.Now().Add(10*time.Second)))
	conn, err := ssl3test.Dial(raw, ssl3test.Options{})
	require.NoError(h.t, err)
	c := &client{t: h.t, conn: conn}
	h.t.Cleanup(func() { conn.Close() })
	return c
}

// send writes one request; pairs are key, value, ...
func (c *client) send(tag string, pairs ...string) {
	c.t.Helper()
	c.n++
	var b strings.Builder
	for i := 0; i < len(pairs); i += 2 {
		b.WriteString(pairs[i] + "=" + pairs[i+1] + "\n")
	}
	f := aries.Frame{Tag: tag, Body: b.String()}
	binary.BigEndian.PutUint32(f.Code[:], 0xc0000000|c.n)
	require.NoError(c.t, f.Write(c.conn))
}

func (c *client) read() (aries.Frame, fields) {
	c.t.Helper()
	f, err := aries.Read(c.conn)
	require.NoError(c.t, err)
	return f, parse(f.Body)
}

func (c *client) call(tag string, pairs ...string) fields {
	c.t.Helper()
	c.send(tag, pairs...)
	_, in := c.read()
	return in
}

func TestFESLAccountFlow(t *testing.T) {
	h := newHarness(t)
	c := h.dial()

	c.send("fsys", "TXN", "Hello", "TID", "1", "clientString", "bf2142-pc", "sku", "125170")
	f, hello := c.read()
	require.Equal(t, "fsys", f.Tag)
	require.Equal(t, uint32(0x80000001), binary.BigEndian.Uint32(f.Code[:]))
	require.Equal(t, "eagames", hello.value("domainPartition.domain"))
	require.Equal(t, "theater.test", hello.value("theaterIp"))
	require.Equal(t, "18305", hello.value("theaterPort"))
	f, mem := c.read()
	require.Equal(t, "MemCheck", mem.value("TXN"))
	require.Equal(t, uint32(0x80000000), binary.BigEndian.Uint32(f.Code[:]))

	tos := c.call("acct", "TXN", "GetTos", "TID", "2")
	require.Equal(t, `"Play nice."`, tos.value("tos"))

	bad := c.call("acct", "TXN", "AddAccount", "TID", "3", "name", "Synth", "password", "pw", "email", "not-mail")
	require.Equal(t, "21", bad.value("errorCode"))
	require.Equal(t, "Account.EmailAddress", bad.value("errorContainer.0.fieldName"))
	add := c.call("acct", "TXN", "AddAccount", "TID", "4", "name", "Synth", "password", "secret1",
		"email", "synth@example.test", "countryCode", "US", "DOBDay", "2", "DOBMonth", "3", "DOBYear", "1990")
	require.Empty(t, add.value("errorCode"), add)
	acct, ok, _ := h.store.Account(context.Background(), "synth")
	require.True(t, ok)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(acct.Hash), []byte("secret1")))
	require.Equal(t, strconv.FormatInt(1000+acct.ID, 10), add.value("userId"))
	require.Equal(t, strconv.FormatInt(2000+acct.ID, 10), add.value("profileId"))
	require.Equal(t, "US", acct.Loc)
	dup := c.call("acct", "TXN", "AddAccount", "TID", "5", "name", "synth", "password", "x", "email", "other@example.test")
	require.Equal(t, "160", dup.value("errorCode"))

	require.Equal(t, "101", c.call("acct", "TXN", "Login", "TID", "6", "name", "Nobody", "password", "x").value("errorCode"))
	require.Equal(t, "122", c.call("acct", "TXN", "Login", "TID", "7", "name", "Synth", "password", "wrong").value("errorCode"))
	login := c.call("acct", "TXN", "Login", "TID", "8", "name", "Synth", "password", "secret1", "returnEncryptedInfo", "1")
	require.Len(t, login.value("lkey"), 24)
	require.Equal(t, "Synth", login.value("displayName"))
	require.Equal(t, strconv.FormatInt(2000+acct.ID, 10), login.value("profileId"))
	require.Equal(t, "2590", login.value("entitledGameFeatureWrappers.0.gameFeatureId"))
	sealed, err := h.crypt.Decrypt(urlDecode(login.value("encryptedLoginInfo")))
	require.NoError(t, err)
	require.Equal(t, `\name\Synth\password\secret1`, sealed)

	require.Equal(t, "21", c.call("acct", "TXN", "AddSubAccount", "TID", "9", "name", "bad/name").value("errorCode"))
	require.Equal(t, "182", c.call("acct", "TXN", "AddSubAccount", "TID", "10", "name", "Soldier").value("errorCode"))
	require.Equal(t, "160", c.call("acct", "TXN", "AddSubAccount", "TID", "11", "name", "soldier").value("errorCode"))
	subs := c.call("acct", "TXN", "GetSubAccounts", "TID", "12")
	require.Equal(t, "1", subs.value("subAccounts.[]"))
	require.Equal(t, `"Soldier"`, subs.value("subAccounts.0"))

	persona := h.store.personas[acct.ID][0]
	sel := c.call("acct", "TXN", "LoginSubAccount", "TID", "13", "name", "SOLDIER")
	require.Equal(t, strconv.FormatInt(3000+persona.ID, 10), sel.value("profileId"))
	require.Equal(t, login.value("lkey"), sel.value("lkey"))
	pre := c.call("acct", "TXN", "GameSpyPreAuth", "TID", "14")
	require.Equal(t, "ticket-"+strconv.FormatInt(3000+persona.ID, 10), pre.value("ticket"))
	require.Equal(t, "challenge", pre.value("challenge"))

	got := c.call("acct", "TXN", "GetAccount", "TID", "15")
	require.Equal(t, "1990", got.value("dobYear"))
	require.Equal(t, "synth@example.test", got.value("email"))
	require.Equal(t, `"United States"`, got.value("countryDesc"))
	require.Empty(t, c.call("acct", "TXN", "UpdateAccount", "TID", "16", "email", "new@example.test").value("errorCode"))
	_, ok, _ = h.store.AccountByMail(context.Background(), "new@example.test")
	require.True(t, ok)

	c.send("dobj", "TXN", "GetObjectInventory", "TID", "17", "domainId", "eagames", "subdomainId", "bf2142",
		"partitionKey", "online_content", "objectIds.[]", "1", "objectIds.0", "bf2142_bp1")
	f, inv := c.read()
	require.Equal(t, "dobj", f.Tag)
	require.Equal(t, "2", inv.value("entitlements.[]"))
	require.Equal(t, "245445381", inv.value("entitlements.1entitleId"))

	require.Empty(t, c.call("acct", "TXN", "DisableSubAccount", "TID", "18", "name", "Soldier").value("errorCode"))
	require.Equal(t, "0", c.call("acct", "TXN", "GetSubAccounts", "TID", "19").value("subAccounts.[]"))
	pre = c.call("acct", "TXN", "GameSpyPreAuth", "TID", "20")
	require.Equal(t, "ticket-"+strconv.FormatInt(2000+acct.ID, 10), pre.value("ticket"), "account ticket once the persona is gone")

	// A second client signs in with the saved login.
	c2 := h.dial()
	again := c2.call("acct", "TXN", "Login", "TID", "1", "encryptedInfo", login.value("encryptedLoginInfo"))
	require.Equal(t, "Synth", again.value("displayName"), again)
}

func TestFESLNeedsLogin(t *testing.T) {
	h := newHarness(t)
	c := h.dial()
	require.Empty(t, c.call("acct", "TXN", "AddAccount", "TID", "1", "name", "Synth", "password", "secret1",
		"email", "synth@example.test").value("errorCode"))
	for _, txn := range []string{"AddSubAccount", "LoginSubAccount", "DisableSubAccount"} {
		require.Equal(t, "101", c.call("acct", "TXN", txn, "TID", "2", "name", "Soldier").value("errorCode"), txn)
	}
	require.Equal(t, "122", c.call("acct", "TXN", "GameSpyPreAuth", "TID", "3").value("errorCode"))
}

func TestFESLRefusedPersonaLink(t *testing.T) {
	h := newHarness(t)
	c := h.dial()
	require.Empty(t, c.call("acct", "TXN", "AddAccount", "TID", "1", "name", "Synth", "password", "secret1",
		"email", "synth@example.test").value("errorCode"))
	require.NotEmpty(t, c.call("acct", "TXN", "Login", "TID", "2", "name", "Synth", "password", "secret1").value("lkey"))
	require.Equal(t, "182", c.call("acct", "TXN", "AddSubAccount", "TID", "3", "name", "Soldier").value("errorCode"))
	h.link.fail(http.StatusConflict)
	require.Equal(t, "122", c.call("acct", "TXN", "LoginSubAccount", "TID", "4", "name", "Soldier").value("errorCode"))
	require.Equal(t, "122", c.call("acct", "TXN", "GameSpyPreAuth", "TID", "5").value("errorCode"))
	require.Equal(t, "122", c.call("acct", "TXN", "Login", "TID", "6", "name", "Synth", "password", "secret1").value("errorCode"))
}

// A refused link (409, 422) is a wrong password to the game; any other failure
// is a system error, except GameSpyPreAuth, which reports every failure as 122.
func TestFESLLinkFailureCodes(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusConflict: "122", http.StatusUnprocessableEntity: "122",
		http.StatusUnauthorized: "99", http.StatusServiceUnavailable: "99",
	} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			h := newHarness(t)
			c := h.dial()
			require.Empty(t, c.call("acct", "TXN", "AddAccount", "TID", "1", "name", "Synth", "password", "secret1",
				"email", "synth@example.test").value("errorCode"))
			require.NotEmpty(t, c.call("acct", "TXN", "Login", "TID", "2", "name", "Synth", "password", "secret1").value("lkey"))
			require.Equal(t, "182", c.call("acct", "TXN", "AddSubAccount", "TID", "3", "name", "Soldier").value("errorCode"))
			h.link.fail(status)
			require.Equal(t, want, c.call("acct", "TXN", "LoginSubAccount", "TID", "4", "name", "Soldier").value("errorCode"))
			require.Equal(t, want, c.call("acct", "TXN", "Login", "TID", "5", "name", "Synth", "password", "secret1").value("errorCode"))
			require.Equal(t, "122", c.call("acct", "TXN", "GameSpyPreAuth", "TID", "6").value("errorCode"))
		})
	}
}

// AddAccount keeps nothing when renwspy refuses or fails, so the name stays free.
func TestFESLAddAccountIsAllOrNothing(t *testing.T) {
	h := newHarness(t)
	c := h.dial()
	add := func(tid string) string {
		return c.call("acct", "TXN", "AddAccount", "TID", tid, "name", "Synth", "password", "secret1",
			"email", "synth@example.test", "DOBYear", "1990").value("errorCode")
	}
	h.link.fail(http.StatusConflict)
	require.Equal(t, "122", add("1"))
	h.link.fail(http.StatusServiceUnavailable)
	require.Equal(t, "99", add("2"))
	_, found, _ := h.store.Account(context.Background(), "Synth")
	require.False(t, found)
	_, found, _ = h.store.AccountByMail(context.Background(), "synth@example.test")
	require.False(t, found)

	h.link.fail(0)
	require.Empty(t, add("3"))
	a, found, _ := h.store.Account(context.Background(), "Synth")
	require.True(t, found)
	d, _ := h.store.AccountProfile(context.Background(), a.ID)
	require.Equal(t, "1990", d["DOBYear"])
}

// A sealed login belongs to the request that made or sent it: a later plain
// login on the same connection does not get it back.
func TestFESLSavedLoginIsPerRequest(t *testing.T) {
	h := newHarness(t)
	c := h.dial()
	for _, name := range []string{"SynthA", "SynthB"} {
		require.Empty(t, c.call("acct", "TXN", "AddAccount", "TID", "1", "name", name, "password", "secret1",
			"email", strings.ToLower(name)+"@example.test").value("errorCode"))
	}
	a := c.call("acct", "TXN", "Login", "TID", "2", "name", "SynthA", "password", "secret1", "returnEncryptedInfo", "1")
	require.NotEmpty(t, a.value("encryptedLoginInfo"))
	b := c.call("acct", "TXN", "Login", "TID", "3", "name", "SynthB", "password", "secret1")
	require.Equal(t, "SynthB", b.value("displayName"))
	require.False(t, b.has("encryptedLoginInfo"), "B's reply must not carry A's sealed login")
}

// A list asked for before login is answered after it, with its own TID.
func TestFESLDeferredListKeepsTID(t *testing.T) {
	h := newHarness(t)
	c := h.dial()
	require.Empty(t, c.call("acct", "TXN", "AddAccount", "TID", "1", "name", "Synth", "password", "secret1",
		"email", "synth@example.test").value("errorCode"))
	c.send("acct", "TXN", "GetSubAccounts", "TID", "12")
	c.send("acct", "TXN", "NuGetPersonas", "TID", "14")
	login := c.call("acct", "TXN", "Login", "TID", "13", "name", "Synth", "password", "secret1")
	require.Equal(t, "13", login.value("TID"))
	_, subs := c.read()
	require.Equal(t, "GetSubAccounts", subs.value("TXN"))
	require.Equal(t, "12", subs.value("TID"))
	_, nu := c.read()
	require.Equal(t, "NuGetPersonas", nu.value("TXN"))
	require.Equal(t, "14", nu.value("TID"))
}

// A soldier deleted on one connection is gone from another's list.
func TestFESLPersonaListsAreFresh(t *testing.T) {
	h := newHarness(t)
	c1, c2 := h.dial(), h.dial()
	require.Empty(t, c1.call("acct", "TXN", "AddAccount", "TID", "1", "name", "Synth", "password", "secret1",
		"email", "synth@example.test").value("errorCode"))
	for _, c := range []*client{c1, c2} {
		require.NotEmpty(t, c.call("acct", "TXN", "Login", "TID", "2", "name", "Synth", "password", "secret1").value("lkey"))
	}
	require.Equal(t, "182", c1.call("acct", "TXN", "AddSubAccount", "TID", "3", "name", "Soldier").value("errorCode"))
	require.Equal(t, "1", c2.call("acct", "TXN", "GetSubAccounts", "TID", "4").value("subAccounts.[]"))
	require.Empty(t, c1.call("acct", "TXN", "DisableSubAccount", "TID", "5", "name", "Soldier").value("errorCode"))
	require.Equal(t, "0", c2.call("acct", "TXN", "GetSubAccounts", "TID", "6").value("subAccounts.[]"))
	require.Equal(t, "101", c2.call("acct", "TXN", "LoginSubAccount", "TID", "7", "name", "Soldier").value("errorCode"))
}

func TestParseFirstKeyWins(t *testing.T) {
	f := parse("TXN=Login\nname=a\nname=b\nflag\n\x00")
	require.Equal(t, []string{"TXN", "name", "flag"}, f.keys)
	require.Equal(t, "a", f.value("name"))
	require.True(t, f.has("flag"))
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"Soldier": true, "a.b-c_d": true, strings.Repeat("x", 20): true,
		"": false, strings.Repeat("x", 21): false, "@lead": false, "+x": false, "#x": false, ":x": false,
		"two words": false, "back\\slash": false, "com,ma": false, "a/b": false, "a@b": false, "quote\"": false, "tilde~": false,
	} {
		require.Equal(t, want, validName(name), "%q", name)
	}
}

func TestLoadToken(t *testing.T) {
	dir := t.TempDir()
	_, err := loadToken(writeFile(t, dir, "short", []byte("abc")))
	require.Error(t, err)
	_, err = loadToken(filepath.Join(dir, "missing"))
	require.Error(t, err)
	token, err := loadToken(writeFile(t, dir, "ok", []byte(strings.Repeat("k", 32)+"\n")))
	require.NoError(t, err)
	require.Len(t, token, 32)
}
