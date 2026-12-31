package nbastreetv3

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/presence"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// testSocial is the store's friends, blocks and mail. Its fields are guarded by testStore.mu.
type testSocial struct {
	friends map[[2]string]bool // Inviter and invited, true once accepted.
	blocked map[[2]string]bool
	mail    []storage.Mail
}

func (s *testStore) FindPersona(ctx context.Context, name string) (string, bool, error) {
	p, ok, err := s.PersonaByName(ctx, name)
	return p.Name, ok, err
}

func (s *testStore) SearchPersonas(_ context.Context, prefix string, limit int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for key, p := range s.personas {
		if strings.HasPrefix(key, strings.ToLower(prefix)) {
			names = append(names, p.Name)
		}
	}
	slices.Sort(names)
	return names[:min(limit, len(names))], nil
}

func (s *testStore) Roster(_ context.Context, name, _ string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for pair := range s.social.blocked {
		if pair[0] == name {
			names = append(names, pair[1])
		}
	}
	return names, nil
}

func (s *testStore) AddBuddy(context.Context, string, string, string, string) (storage.Mail, bool, error) {
	panic("the disc asks before adding a friend")
}

func (s *testStore) ChangeBuddy(_ context.Context, self, other, op string) (bool, error) {
	if s.noBuddies.Load() {
		return false, storage.ErrBlockUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if op == "unblock" {
		delete(s.social.blocked, [2]string{self, other})
		return true, nil
	}
	delete(s.social.friends, [2]string{self, other})
	delete(s.social.friends, [2]string{other, self})
	if op == "block" {
		s.social.blocked[[2]string{self, other}] = true
	}
	return true, nil
}

func (s *testStore) CanContact(_ context.Context, a, b string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.social.blocked[[2]string{a, b}] && !s.social.blocked[[2]string{b, a}], nil
}

func (s *testStore) QueueMail(_ context.Context, _ string, m storage.Mail) (storage.Mail, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m.ID, m.Sent = int64(len(s.social.mail))+1, time.Unix(1_700_000_000, 0)
	s.social.mail = append(s.social.mail, m)
	return m, true, nil
}

func (s *testStore) Mailbox(_ context.Context, _, name string) ([]storage.Mail, error) {
	if s.noMailbox.Load() {
		return nil, errors.New("connection lost")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []storage.Mail
	for _, m := range s.social.mail {
		if m.To == name {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *testStore) AckMail(_ context.Context, _, _ string, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.social.mail[id-1].Delivered = true
	return nil
}

func (s *testStore) Friends(_ context.Context, name string) ([]storage.Friend, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []storage.Friend
	for pair, accepted := range s.social.friends {
		f := storage.Friend{Name: pair[1], State: storage.FriendOutgoing}
		if pair[1] == name {
			f = storage.Friend{Name: pair[0], State: storage.FriendIncoming}
		} else if pair[0] != name {
			continue
		}
		if accepted {
			f.State = storage.FriendAccepted
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *testStore) FriendState(ctx context.Context, self, other string) (storage.FriendState, error) {
	friends, err := s.Friends(ctx, self)
	for _, f := range friends {
		if f.Name == other {
			return f.State, err
		}
	}
	return 0, err
}

func (s *testStore) AcceptedFriends(context.Context, string) ([]storage.Persona, error) {
	panic("not used by this title")
}

func (s *testStore) RequestFriend(_ context.Context, self, other string) (storage.FriendState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.social.blocked[[2]string{other, self}] {
		return 0, storage.ErrFriendUnavailable
	}
	if _, asked := s.social.friends[[2]string{other, self}]; asked {
		s.social.friends[[2]string{other, self}] = true
		return storage.FriendAccepted, nil
	}
	s.social.friends[[2]string{self, other}] = false
	return storage.FriendOutgoing, nil
}

func (s *testStore) AnswerFriend(_ context.Context, self, requester string, accept bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pair := [2]string{requester, self}
	if accepted, asked := s.social.friends[pair]; !asked || accepted {
		return false, nil
	}
	if s.social.friends[pair] = true; !accept {
		delete(s.social.friends, pair)
	}
	return true, nil
}

// startMessenger returns the addresses of a lobby and its Messenger.
func startMessenger(t *testing.T) (lobbyAddr, friendsAddr string) {
	t.Helper()
	return startMessengerWith(t, messengerOptions)
}

func startMessengerWith(t *testing.T, opts aries.ServeOptions) (lobbyAddr, friendsAddr string) {
	t.Helper()
	lobbyAddr, friendsAddr, _ = startMessengerShared(t, opts, nil)
	return lobbyAddr, friendsAddr
}

func startMessengerShared(t *testing.T, opts aries.ServeOptions, hub *presence.Hub) (lobbyAddr, friendsAddr string, store *testStore) {
	t.Helper()
	lobbyAddr, friendsAddr, l := startMessengerRuntime(t, opts, hub)
	return lobbyAddr, friendsAddr, l.env.Store.(*testStore)
}

func startMessengerRuntime(t *testing.T, opts aries.ServeOptions, hub *presence.Hub) (lobbyAddr, friendsAddr string, l *lobby) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	listen := func() net.Listener {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		require.NoError(t, err)
		return ln
	}
	ln, buddy := listen(), listen()
	store := newTestStore()
	store.social = testSocial{friends: make(map[[2]string]bool), blocked: make(map[[2]string]bool)}
	h := Definition().New(title.Env{
		PublicIP: netip.MustParseAddr("127.0.0.1"), Info: Definition().Info, Store: store,
		AuxTCP: map[uint16]net.Listener{messengerPort: buddy}, Presence: hub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}).(*lobby)
	done := make(chan error, 3)
	go func() { done <- aries.Serve(ctx, ln, h) }()
	go func() { done <- aries.ServeWithOptions(ctx, buddy, h.friends, opts) }()
	go func() { done <- hub.Follow(gameKey, h.friends.remotePresence)(ctx) }()
	t.Cleanup(func() {
		cancel()
		for range 3 {
			assert.NoError(t, <-done)
		}
	})
	return ln.Addr().String(), buddy.Addr().String(), h
}

// quiet returns the next frame that is not a Messenger keepalive.
func quiet(c testClient, tag string, fields map[string]string) map[string]string {
	c.t.Helper()
	for {
		if f := c.expect("", nil); f.Tag != "PING" {
			name := strings.TrimRight(f.Tag+string(f.Code[:]), "\x00")
			got := f.Fields()
			require.Equal(c.t, tag, name, "%v", got)
			for k, v := range fields {
				require.Equal(c.t, v, got[k], "%s %s", name, k)
			}
			return got
		}
	}
}

// openMessenger signs a new account in to the lobby and to Messenger, as the disc does.
func openMessenger(t *testing.T, lobby, friends, account, persona string) testClient {
	t.Helper()
	c := signIn(t, lobby, account, persona)
	c.send("pers", map[string]string{"PERS": persona})
	return joinMessenger(t, friends, until(c, "pers").Fields()["LKEY"])
}

func joinMessenger(t *testing.T, friends, key string) testClient {
	t.Helper()
	m := dial(t, friends)
	m.send("AUTH", map[string]string{"PROD": "NBASTREET3", "VERS": "1", "PRES": "x", "USER": "x/NBASTREET3", "LKEY": key})
	quiet(m, "AUTH", map[string]string{"TITL": messengerTitle})
	m.send("PSET", map[string]string{"SHOW": "CHAT", "PROD": "Lobby"})
	quiet(m, "PSET", nil)
	return m
}

func loadRosters(c testClient) (friends []map[string]string) {
	c.t.Helper()
	c.send("RGET", map[string]string{"ID": "1", "LIST": "B", "PRES": "Y", "PEND": "Y"})
	for range atoiDefault(quiet(c, "RGET", map[string]string{"ID": "1"})["SIZE"], 0) {
		friends = append(friends, quiet(c, "ROST", map[string]string{"ID": "1"}))
	}
	for _, f := range friends {
		if f["ATTR"] == "" {
			quiet(c, "PGET", map[string]string{"USER": f["USER"]})
		}
	}
	c.send("RGET", map[string]string{"ID": "2", "LIST": "I"})
	quiet(c, "RGET", map[string]string{"ID": "2", "SIZE": "0"})
	return friends
}

func TestMessengerNeedsLobbyKey(t *testing.T) {
	t.Parallel()
	lobby, friends := startMessenger(t)
	c := signIn(t, lobby, "host", "Hoster")
	c.send("news", map[string]string{"NAME": "7"})
	conf := until(c, "news").Fields()
	assert.Equal(t, "127.0.0.1", conf["BUDDY_SERVER"])
	assert.Equal(t, "21003", conf["BUDDY_PORT"])
	m := dial(t, friends)
	m.send("RGET", map[string]string{"ID": "1"})
	quiet(m, "RGETauth", nil)
	for _, key := range []string{"", "00", strings.Repeat("0", 64)} {
		m.send("AUTH", map[string]string{"USER": "Hoster", "LKEY": key})
		quiet(m, "AUTHauth", nil)
	}
	c.send("pers", map[string]string{"PERS": "Hoster"})
	key := until(c, "pers").Fields()["LKEY"]
	m.send("AUTH", map[string]string{"USER": "Hoster", "PASS": key[:40]})
	quiet(m, "AUTH", nil)
	// A second sign-in replaces the first.
	joinMessenger(t, friends, key)
	requireClosed(t, m, "the replaced Messenger socket stayed open")
}

// During a match the disc is silent on this socket and does not sign in again after it.
func TestMessengerKeepsSilentPlayer(t *testing.T) {
	t.Parallel()
	require.Negative(t, messengerOptions.IdleTimeout, "a match can outlast the idle limit")
	opts := messengerOptions
	opts.AuthTimeout = 2 * time.Second
	lobby, friends := startMessengerWith(t, opts)
	player := openMessenger(t, lobby, friends, "host", "Hoster")
	// Closed at the sign-in limit, which has then passed for the player too.
	requireClosed(t, dial(t, friends), "a stranger outlasted the sign-in limit")
	time.Sleep(500 * time.Millisecond)
	loadRosters(player)
}

func TestFriendRequestMessageAndPresence(t *testing.T) {
	t.Parallel()
	lobby, addr := startMessenger(t)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	loadRosters(host)
	loadRosters(guest)

	host.send("USCH", map[string]string{"ID": "3", "USER": "vis*", "MAXR": "20"})
	quiet(host, "USCH", map[string]string{"ID": "3", "SIZE": "1"})
	quiet(host, "USER", map[string]string{"ID": "3", "USER": "Visitor"})

	host.send("RADM", map[string]string{"ID": "1", "USER": "visitor", "PRES": "Y"})
	quiet(host, "RADM", map[string]string{"ID": "1", "FUSR": "Visitor"})
	quiet(guest, "RNOT", map[string]string{"USER": "Hoster", "CHNG": "A", "ATTR": "R"})
	received := loadRosters(guest)
	require.Len(t, received, 1)
	assert.Equal(t, requestReceived, received[0]["ATTR"])
	sent := loadRosters(host)
	require.Len(t, sent, 1)
	assert.Equal(t, requestSent, sent[0]["ATTR"])
	guest.send("RRSP", map[string]string{"ID": "6", "USER": "Hoster", "ANSW": "Y", "PRES": "Y"})
	quiet(guest, "RNOT", map[string]string{"USER": "Hoster", "CHNG": "A", "ATTR": ""})
	quiet(guest, "PGET", map[string]string{"USER": "Hoster", "SHOW": "CHAT"})
	quiet(guest, "RRSP", map[string]string{"ID": "6"})
	quiet(host, "RNOT", map[string]string{"USER": "Visitor", "CHNG": "A", "ATTR": ""})
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "SHOW": "CHAT", "PROD": "Lobby", "TITL": messengerTitle})

	guest.send("SEND", map[string]string{"ID": "2", "USER": "Hoster/NBASTREET3", "TYPE": "C", "BODY": "run it back"})
	quiet(guest, "SEND", map[string]string{"ID": "2"})
	quiet(host, "RECV", map[string]string{"USER": "Visitor", "TYPE": "C", "BODY": "run it back", "TIME": "1700000000"})

	host.c.Close()
	quiet(guest, "PGET", map[string]string{"USER": "Hoster", "SHOW": "DISC"})
	guest.send("SEND", map[string]string{"ID": "2", "USER": "Hoster", "BODY": "where are you"})
	quiet(guest, "SEND", nil)
	// The message waits for the next sign-in and comes after both rosters, once.
	host = openMessenger(t, lobby, addr, "host2", "Another")
	host.send("SEND", map[string]string{"ID": "2", "USER": "Nobody", "BODY": "hello"})
	quiet(host, "SENDuser", map[string]string{"ID": "2"})
	host.c.Close()
	back := signBackIn(t, lobby, "host", "Hoster")
	back.send("pers", map[string]string{"PERS": "Hoster"})
	host = joinMessenger(t, addr, until(back, "pers").Fields()["LKEY"])
	loadRosters(host)
	quiet(host, "RECV", map[string]string{"BODY": "where are you"})
	quiet(guest, "PGET", map[string]string{"USER": "Hoster", "SHOW": "CHAT"})

	guest.send("RDEL", map[string]string{"ID": "5", "USER": "Hoster", "LIST": "B"})
	quiet(guest, "RDEL", map[string]string{"ID": "5"})
	quiet(host, "RNOT", map[string]string{"USER": "Visitor", "CHNG": "D"})
}

func TestBlockedPlayerCannotReachBlocker(t *testing.T) {
	t.Parallel()
	lobby, addr := startMessenger(t)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	host.send("RADD", map[string]string{"ID": "1", "USER": "Visitor", "LIST": "I"})
	quiet(host, "RADD", map[string]string{"FUSR": "Visitor"})
	quiet(guest, "RNOT", map[string]string{"CHNG": "D"})
	for _, try := range []string{"RADM", "GINV"} {
		guest.send(try, map[string]string{"ID": "1", "USER": "Hoster", "BODY": "hi"})
		quiet(guest, try+"user", map[string]string{"ID": "1"})
	}
	// The disc has no error text for a block, so a notice from its admin contact explains it.
	guest.send("SEND", map[string]string{"ID": "2", "USER": "Hoster", "TYPE": "C", "BODY": "hi"})
	quiet(guest, "SEND", map[string]string{"ID": "2"})
	quiet(guest, "RECV", map[string]string{"USER": "EA_ADMIN", "NOREPLY": "1",
		"BODY": `"Your message to Hoster was not delivered. One of you has blocked the other."`})
	guest.send("USCH", map[string]string{"ID": "3", "USER": "Nobody"})
	quiet(guest, "USCH", nil)
	host.send("USCH", map[string]string{"ID": "3", "USER": "Nobody"})
	quiet(host, "USCH", nil) // The blocked message never reached the blocker.
}

func TestGameInvites(t *testing.T) {
	t.Parallel()
	lobby, addr := startMessenger(t)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	ask := map[string]string{"ID": "8", "USER": "Visitor", "TITL": messengerTitle, "SESS": "3"}
	host.send("GINV", ask)
	quiet(host, "GINV", map[string]string{"ID": "8"})
	// The guest does not know the host yet, so its roster gets the name first.
	quiet(guest, "ROST", map[string]string{"ID": "0", "USER": "Hoster"})
	quiet(guest, "PGET", map[string]string{"USER": "Hoster"})
	quiet(guest, "GNOT", map[string]string{"TYPE": "I", "HOST": "Hoster", "SESS": "3"})
	guest.send("GRSP", map[string]string{"ID": "7", "USER": "Hoster", "ANSW": "N"})
	quiet(guest, "GRSP", map[string]string{"ID": "7"})
	quiet(host, "GNOT", map[string]string{"TYPE": "D", "USER": "Visitor"})

	host.send("GINV", ask)
	quiet(host, "GINV", nil)
	quiet(guest, "GNOT", map[string]string{"TYPE": "I"})
	host.send("GRVK", map[string]string{"ID": "7", "USER": "Visitor"})
	quiet(host, "GRVK", map[string]string{"ID": "7"})
	quiet(guest, "GNOT", map[string]string{"TYPE": "R", "HOST": "Hoster"})
	guest.send("GRSP", map[string]string{"ID": "7", "USER": "Hoster", "ANSW": "Y"})
	quiet(guest, "GRSPuser", nil)

	host.send("GINV", ask)
	quiet(host, "GINV", nil)
	quiet(guest, "GNOT", map[string]string{"TYPE": "I"})
	guest.send("GRSP", map[string]string{"ID": "7", "USER": "Hoster", "ANSW": "Y"})
	quiet(guest, "GRSP", nil)
	quiet(host, "GNOT", map[string]string{"TYPE": "A", "USER": "Visitor"})

	// An open invite is declined when the invited player disconnects.
	host.send("GINV", ask)
	quiet(host, "GINV", nil)
	guest.c.Close()
	quiet(host, "GNOT", map[string]string{"TYPE": "D", "USER": "Visitor"})
	host.send("GINV", ask)
	quiet(host, "GINVuser", nil)
}

// An invite waits while the disc lists the inviter. A newer one must not be followed by the old.
func TestReplacedInviteIsSentOnce(t *testing.T) {
	t.Parallel()
	lobby, addr := startMessenger(t)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	for _, session := range []string{"3", "4"} {
		host.send("GINV", map[string]string{"ID": "8", "USER": "Visitor", "SESS": session})
		quiet(host, "GINV", nil)
		if session == "3" {
			host.send("GRVK", map[string]string{"ID": "7", "USER": "Visitor"})
			quiet(host, "GRVK", nil)
		}
	}
	quiet(guest, "ROST", map[string]string{"USER": "Hoster"})
	quiet(guest, "PGET", map[string]string{"USER": "Hoster"})
	quiet(guest, "GNOT", map[string]string{"TYPE": "R"})
	quiet(guest, "GNOT", map[string]string{"TYPE": "I", "SESS": "4"})
	time.Sleep(introduceDelay + 200*time.Millisecond)
	settled(guest)
}

func TestBlockingFriendRequest(t *testing.T) {
	t.Parallel()
	lobby, addr := startMessenger(t)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	host.send("RADM", map[string]string{"ID": "1", "USER": "Visitor"})
	quiet(host, "RADM", nil)
	quiet(guest, "RNOT", map[string]string{"USER": "Hoster", "ATTR": requestReceived})
	guest.send("RRSP", map[string]string{"ID": "6", "USER": "Hoster", "ANSW": "B"})
	quiet(guest, "RNOT", map[string]string{"USER": "Hoster", "CHNG": "A", "ATTR": ""})
	quiet(guest, "RRSP", map[string]string{"ID": "6"})
	quiet(host, "RNOT", map[string]string{"USER": "Visitor", "CHNG": "D"})
}

func TestMessengerSharesPresenceWithOtherTitles(t *testing.T) {
	hub := presence.New()
	lobby, friends, _ := startMessengerShared(t, messengerOptions, hub)
	host := openMessenger(t, lobby, friends, "host", "Hoster")
	guest := openMessenger(t, lobby, friends, "guest", "Visitor")
	host.send("RADM", map[string]string{"ID": "1", "USER": "Visitor"})
	quiet(host, "RADM", nil)
	quiet(guest, "RNOT", map[string]string{"USER": "Hoster"})
	guest.send("RRSP", map[string]string{"ID": "2", "USER": "Hoster", "ANSW": "Y"})
	quiet(host, "RNOT", map[string]string{"USER": "Visitor"})
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "SHOW": "CHAT"})
	s, ok := hub.Elsewhere("gera", "Visitor")
	require.True(t, ok)
	require.Equal(t, gameKey, s.Title)
	require.Equal(t, "Lobby", s.Fields["PROD"])
	require.Equal(t, messengerTitle, s.Fields["TITL"], "other titles show where the friend plays")
	// The friend moves to another title, then leaves it.
	guest.c.Close()
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "SHOW": "DISC"})
	hub.Set("gera", "Visitor", map[string]string{"SHOW": "CHAT", "TITL": "GoldenEye"})
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "SHOW": "CHAT", "TITL": "GoldenEye"})
	hub.Set("gera", "Visitor", nil)
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "SHOW": "DISC"})
	hub.Set("gera", "Stranger", map[string]string{"SHOW": "CHAT"})
	host.send("EPGT", map[string]string{"ID": "3"})
	quiet(host, "EPGT", nil)
}

// The disc signs in to Messenger with its first key even after its lobby has reconnected.
func TestMessengerKeyOutlivesTheLobbySocket(t *testing.T) {
	t.Parallel()
	lobby, friends := startMessenger(t)
	c := signIn(t, lobby, "host", "Hoster")
	c.send("pers", map[string]string{"PERS": "Hoster"})
	key := until(c, "pers").Fields()["LKEY"]
	c.c.Close()
	require.Eventually(t, func() bool { // The key works only while the persona is in the lobby.
		m := dial(t, friends)
		m.send("AUTH", map[string]string{"USER": "Hoster", "LKEY": key})
		f, err := m.read()
		return err == nil && f.Tag == "AUTH" && f.Code != [4]byte{}
	}, 3*time.Second, 10*time.Millisecond)
	signBackIn(t, lobby, "host", "Hoster")
	joinMessenger(t, friends, key)
}

func TestMessengerKey(t *testing.T) {
	t.Parallel()
	a := storage.Account{ID: 1, Hash: "$2a$10$synthetic"}
	key := messengerKey(a, 4)
	require.Len(t, key, 64)
	require.Equal(t, key, messengerKey(a, 4), "a restarted server makes the same key")
	require.NotEqual(t, key, messengerKey(a, 5), "another persona")
	a.Hash = "$2a$10$changed"
	require.NotEqual(t, key, messengerKey(a, 4), "a changed password")
}

// befriend makes two signed-in players friends and reads everything that causes.
func befriend(host, guest testClient) {
	host.send("RADM", map[string]string{"ID": "1", "USER": "Visitor"})
	quiet(host, "RADM", nil)
	quiet(guest, "RNOT", nil)
	guest.send("RRSP", map[string]string{"ID": "2", "USER": "Hoster", "ANSW": "Y"})
	quiet(guest, "RNOT", nil)
	quiet(guest, "PGET", nil)
	quiet(guest, "RRSP", nil)
	quiet(host, "RNOT", nil)
	quiet(host, "PGET", nil)
}

// settled fails if the server sent c anything before answering a new request.
func settled(c testClient) {
	c.t.Helper()
	c.send("EPGT", map[string]string{"ID": "9"})
	quiet(c, "EPGT", map[string]string{"ID": "9"})
}

func setPresence(c testClient, prod string) {
	c.t.Helper()
	c.send("PSET", map[string]string{"SHOW": "CHAT", "PROD": prod})
	quiet(c, "PSET", nil)
}

// Another title can add a block, which this one learns of only by asking the store.
func TestBlockFromAnotherTitleHidesPresence(t *testing.T) {
	t.Parallel()
	lobby, addr, store := startMessengerShared(t, messengerOptions, presence.New())
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	befriend(host, guest)
	host.send("GINV", map[string]string{"ID": "8", "USER": "Visitor", "SESS": "3"})
	quiet(host, "GINV", nil)
	quiet(guest, "GNOT", map[string]string{"TYPE": "I"})
	_, err := store.ChangeBuddy(context.Background(), "Visitor", "Hoster", "block")
	require.NoError(t, err)
	guest.send("GRSP", map[string]string{"ID": "7", "USER": "Hoster", "ANSW": "Y"})
	quiet(guest, "GRSPuser", nil)
	setPresence(guest, "In a game")
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "SHOW": "DISC", "PROD": ""})
	setPresence(guest, "Lobby")
	settled(host)
}

// A player can come online in another title after pushPresence saw them offline, which needs no check.
func TestPresenceIsSentAsChecked(t *testing.T) {
	t.Parallel()
	hub := presence.New()
	lobby, addr, l := startMessengerRuntime(t, messengerOptions, hub)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	m := l.friends
	m.mu.Lock()
	hub.Set("gera", "Visitor", map[string]string{"SHOW": "CHAT", "TITL": "GoldenEye"})
	m.pushPresence(context.Background(), m.online["Hoster"], "Visitor", nil)
	m.mu.Unlock()
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "SHOW": "DISC", "TITL": messengerTitle})
}

// deadlineStore records whether a presence check could have waited forever.
type deadlineStore struct {
	messengerStore
	bounded chan bool
}

func (s deadlineStore) CanContact(ctx context.Context, a, b string) (bool, error) {
	_, ok := ctx.Deadline()
	s.bounded <- ok
	return s.messengerStore.CanContact(ctx, a, b)
}

func TestPresenceCheckFromAnotherTitleIsBounded(t *testing.T) {
	t.Parallel()
	hub := presence.New()
	lobby, addr, l := startMessengerRuntime(t, messengerOptions, hub)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	m, bounded := l.friends, make(chan bool, 1)
	m.mu.Lock()
	m.store = deadlineStore{m.store, bounded}
	m.online["Hoster"].watch["Visitor"] = watchDirect
	m.mu.Unlock()
	hub.Set("gera", "Visitor", map[string]string{"SHOW": "CHAT"})
	quiet(host, "PGET", map[string]string{"USER": "Visitor"})
	require.True(t, <-bounded, "the store call had no deadline")
}

func TestWatchedStrangerIsFollowedAcrossTitles(t *testing.T) {
	t.Parallel()
	hub := presence.New()
	lobby, addr, store := startMessengerShared(t, messengerOptions, hub)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	host.send("PADD", map[string]string{"USER": "Visitor"})
	quiet(host, "PADD", nil)
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "SHOW": "CHAT"})
	guest.c.Close()
	quiet(host, "PGET", map[string]string{"SHOW": "DISC"})
	hub.Set("gera", "Visitor", map[string]string{"SHOW": "CHAT", "TITL": "GoldenEye"})
	quiet(host, "PGET", map[string]string{"SHOW": "CHAT", "TITL": "GoldenEye"})
	hub.Set("gera", "Visitor", nil)
	quiet(host, "PGET", map[string]string{"SHOW": "DISC"})
	_, err := store.ChangeBuddy(context.Background(), "Visitor", "Hoster", "block")
	require.NoError(t, err)
	hub.Set("gera", "Visitor", map[string]string{"SHOW": "CHAT"})
	quiet(host, "PGET", map[string]string{"SHOW": "DISC"})
}

func TestBlockEndsOpenInvites(t *testing.T) {
	t.Parallel()
	lobby, addr := startMessenger(t)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	befriend(host, guest)
	host.send("GINV", map[string]string{"ID": "8", "USER": "Visitor", "SESS": "3"})
	quiet(host, "GINV", nil)
	quiet(guest, "GNOT", map[string]string{"TYPE": "I"})
	guest.send("RADD", map[string]string{"ID": "1", "USER": "Hoster", "LIST": "I"})
	quiet(guest, "RADD", nil)
	quiet(host, "GNOT", map[string]string{"TYPE": "D", "USER": "Visitor"})
	quiet(host, "RNOT", map[string]string{"CHNG": "D"})
	guest.send("GRSP", map[string]string{"ID": "7", "USER": "Hoster", "ANSW": "N"})
	quiet(guest, "GRSPuser", nil)
}

func TestFailedBlockKeepsTheFriend(t *testing.T) {
	t.Parallel()
	lobby, addr, store := startMessengerShared(t, messengerOptions, nil)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	befriend(host, guest)
	store.noBuddies.Store(true)
	host.send("RADD", map[string]string{"ID": "1", "USER": "Visitor", "LIST": "I"})
	quiet(host, "RADDuser", nil)
	host.send("RDEL", map[string]string{"ID": "1", "USER": "Visitor", "LIST": "B"})
	quiet(host, "RDELuser", nil)
	settled(guest)
	setPresence(guest, "In a game")
	quiet(host, "PGET", map[string]string{"USER": "Visitor", "PROD": "In a game"})
}

func TestMailWaitsForAWorkingMailbox(t *testing.T) {
	t.Parallel()
	lobby, addr, store := startMessengerShared(t, messengerOptions, nil)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	guest := openMessenger(t, lobby, addr, "guest", "Visitor")
	host.send("SEND", map[string]string{"ID": "2", "USER": "Visitor", "BODY": "run it back"})
	quiet(host, "SEND", nil)
	store.noMailbox.Store(true)
	loadRosters(guest)
	settled(guest)
	store.noMailbox.Store(false)
	loadRosters(guest)
	quiet(guest, "RECV", map[string]string{"BODY": "run it back"})
}

// lostStore can't look anyone up.
type lostStore struct{ messengerStore }

func (lostStore) PersonaByName(context.Context, string) (storage.Persona, bool, error) {
	return storage.Persona{}, false, errors.New("connection lost")
}

// TSFP allows a comma in a name, and the disc separates recipients with one.
func TestMessageToANameWithAComma(t *testing.T) {
	t.Parallel()
	lobby, addr, l := startMessengerRuntime(t, messengerOptions, nil)
	store := l.env.Store.(*testStore)
	host := openMessenger(t, lobby, addr, "host", "Hoster")
	for _, name := range []string{"Ann", "Bob", "Ann,Bob"} {
		require.NoError(t, store.CreatePersona(context.Background(), 99, name))
	}
	received := func() (to []string) {
		store.mu.Lock()
		defer store.mu.Unlock()
		for _, m := range store.social.mail {
			to = append(to, m.To)
		}
		store.social.mail = nil
		return to
	}
	for _, c := range []struct {
		user string
		want []string
	}{
		{"Ann,Bob", []string{"Ann,Bob"}},
		{"ann,bob/NBASTREET3", []string{"Ann,Bob"}},
		{"Ann,Hoster,Bob", []string{"Ann", "Bob"}},
		{"Ann/NBASTREET3,Bob", []string{"Ann", "Bob"}},
		{"Ann@x,Bob", []string{"Ann", "Bob"}},
	} {
		host.send("SEND", map[string]string{"ID": "2", "USER": c.user, "BODY": "run it back"})
		quiet(host, "SEND", nil)
		require.Equal(t, c.want, received(), c.user)
	}
	m := l.friends
	m.mu.Lock()
	m.store = lostStore{m.store}
	m.mu.Unlock()
	host.send("SEND", map[string]string{"ID": "2", "USER": "Ann,Bob", "BODY": "run it back"})
	quiet(host, "SENDfail", nil)
	require.Empty(t, received())
}

// The lobby's private messages follow the same blocks, except between players in one game.
func TestBlockedPlayerCannotChallenge(t *testing.T) {
	t.Parallel()
	addr, l := startLobbyRuntime(t)
	host, guest := signIn(t, addr, "host", "Hoster"), signIn(t, addr, "guest", "Visitor")
	store := l.env.Store.(*testStore)
	store.mu.Lock()
	store.social.blocked = map[[2]string]bool{{"Hoster", "Visitor"}: true}
	store.mu.Unlock()
	host.send("gcre", map[string]string{"NAME": "Run It", "MINSIZE": "2", "MAXSIZE": "2"})
	until(host, "+gam")
	until(guest, "+gam")
	for from, to := range map[testClient]string{host: "Visitor", guest: "Hoster"} {
		from.send("mesg", map[string]string{"PRIV": to, "TEXT": "CMD=challenge", "ATTR": "N3"})
		from.expect("mesg", nil)
		from.expect("+msg", map[string]string{"N": to, "T": "ignore", "F": "P3"})
		from.send("mesg", map[string]string{"PRIV": to, "TEXT": "abortChal", "ATTR": "N3"})
		from.expect("mesgimst", nil)
	}
	guest.send("gjoi", map[string]string{"NAME": "Run It"})
	until(guest, "+gam")
	guest.send("mesg", map[string]string{"PRIV": "Hoster", "TEXT": "requesthome", "ATTR": "N3"})
	until(guest, "mesg")
	require.Equal(t, "requesthome", until(host, "+msg").Fields()["T"])
}
