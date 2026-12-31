package storage_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/pgtest"
)

func TestFriendRequests(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	ps := pgtest.Personas(t, p, suffix, "a", "b", "c")
	a, b, c := ps[0].Name, ps[1].Name, ps[2].Name

	s, err := p.RequestFriend(ctx, a, b)
	require.NoError(t, err)
	require.Equal(t, storage.FriendOutgoing, s)
	s, err = p.RequestFriend(ctx, a, b)
	require.NoError(t, err)
	require.Equal(t, storage.FriendOutgoing, s, "repeat request")
	friends, err := p.Friends(ctx, b)
	require.NoError(t, err)
	require.Equal(t, []storage.Friend{{ID: ps[0].ID, Name: a, State: storage.FriendIncoming}}, friends)
	// Only the recipient can answer.
	ok, _ := p.AnswerFriend(ctx, a, b, true)
	require.False(t, ok, "sender answered its own request")
	ok, err = p.AnswerFriend(ctx, b, a, true)
	require.NoError(t, err)
	require.True(t, ok)
	friends, err = p.Friends(ctx, a)
	require.NoError(t, err)
	require.Len(t, friends, 1)
	require.Equal(t, storage.FriendAccepted, friends[0].State)

	// Crossing requests accept each other.
	p.RequestFriend(ctx, a, c)
	s, err = p.RequestFriend(ctx, c, a)
	require.NoError(t, err)
	require.Equal(t, storage.FriendAccepted, s, "crossing request")

	// A declined request is gone; a block refuses new requests.
	p.RequestFriend(ctx, b, c)
	ok, _ = p.AnswerFriend(ctx, c, b, false)
	require.True(t, ok, "decline failed")
	_, err = p.ChangeBuddy(ctx, c, b, "block")
	require.NoError(t, err)
	_, err = p.RequestFriend(ctx, b, c)
	require.ErrorIs(t, err, storage.ErrFriendUnavailable, "request to a blocker")
	ok, err = p.ChangeBuddy(ctx, a, b, "remove")
	require.NoError(t, err)
	require.True(t, ok)
	friends, err = p.Friends(ctx, b)
	require.NoError(t, err)
	require.Empty(t, friends, "b's roster after remove")
}

// One friend graph serves every title: a request made in a title that asks
// first is pending everywhere, and NASCAR 04's immediate add accepts it.
func TestFriendsAreSharedAcrossTitles(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	ps := pgtest.Personas(t, p, suffix, "ace", "bond", "cole")
	ace, bond, cole := ps[0].Name, ps[1].Name, ps[2].Name

	// GoldenEye-style request: pending in TSFP's roster, absent from NASCAR's.
	_, err := p.RequestFriend(ctx, ace, bond)
	require.NoError(t, err)
	roster, err := p.TSFPRoster(ctx, bond)
	require.NoError(t, err)
	require.Equal(t, []storage.TSFPBuddy{{Persona: ps[0], State: "R"}}, roster)
	names, err := p.Roster(ctx, bond, "B")
	require.NoError(t, err)
	require.Empty(t, names, "NASCAR lists only accepted buddies")

	// NASCAR's add accepts it and notifies in NASCAR's mailbox only.
	notice, added, err := p.AddBuddy(ctx, "nascar04", bond, ace, "added")
	require.NoError(t, err)
	require.True(t, added)
	require.NotZero(t, notice.ID)
	friends, err := p.Friends(ctx, ace)
	require.NoError(t, err)
	require.Equal(t, []storage.Friend{{ID: ps[1].ID, Name: bond, State: storage.FriendAccepted}}, friends)
	names, err = p.Roster(ctx, ace, "B")
	require.NoError(t, err)
	require.Equal(t, []string{bond}, names)
	_, _, err = p.AddBuddy(ctx, "nascar04", ace, bond, "again")
	require.NoError(t, err)
	mail, err := p.Mailbox(ctx, "nascar04", ace)
	require.NoError(t, err)
	require.Len(t, mail, 1, "re-adding an accepted buddy sends nothing")
	mail, err = p.Mailbox(ctx, "gera", ace)
	require.NoError(t, err)
	require.Empty(t, mail, "mail stays in the title that wrote it")

	// TSFP sees the same friendship and can remove it for everyone.
	previous, current, err := p.TSFPFriendship(ctx, ace, bond, "remove")
	require.NoError(t, err)
	require.Equal(t, "S", previous)
	require.Empty(t, current)
	friends, err = p.Friends(ctx, bond)
	require.NoError(t, err)
	require.Empty(t, friends)

	// A block made in one title stops requests, contact and mail in all of them.
	_, err = p.RequestFriend(ctx, cole, ace)
	require.NoError(t, err)
	_, queued, err := p.QueueMail(ctx, "tsfp", storage.Mail{From: cole, To: ace, Kind: "C", Body: "synthetic"})
	require.NoError(t, err)
	require.True(t, queued)
	changed, err := p.ChangeBuddy(ctx, ace, cole, "block")
	require.NoError(t, err)
	require.True(t, changed)
	ok, err := p.CanContact(ctx, cole, ace)
	require.NoError(t, err)
	require.False(t, ok)
	_, current, err = p.TSFPFriendship(ctx, cole, ace, "request")
	require.NoError(t, err)
	require.Empty(t, current)
	_, _, err = p.AddBuddy(ctx, "nascar04", cole, ace, "added")
	require.Error(t, err)
	mail, err = p.Mailbox(ctx, "tsfp", ace)
	require.NoError(t, err)
	require.Empty(t, mail, "blocking drops the pair's mail in every title")
	friends, err = p.Friends(ctx, ace)
	require.NoError(t, err)
	require.Empty(t, friends, "blocking drops the pending request")
	blocked, err := p.Roster(ctx, ace, "I")
	require.NoError(t, err)
	require.Equal(t, []string{cole}, blocked)
}

func TestPlayerStats(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	title := "test-" + suffix
	ps := pgtest.Personas(t, p, suffix, "x", "y", "z")
	text := "note"
	for _, u := range []struct {
		persona int64
		value   string
	}{{ps[0].ID, "5"}, {ps[0].ID, "2.5"}, {ps[1].ID, "9"}, {ps[2].ID, "7.5"}} {
		require.NoError(t, p.UpdateStats(ctx, title, u.persona, []storage.StatUpdate{{Key: "kills", Value: u.value, Add: true}}))
	}
	require.NoError(t, p.UpdateStats(ctx, title, ps[0].ID,
		[]storage.StatUpdate{{Key: "best", Value: "3", Text: &text}, {Key: "best", Value: "1"}}))

	name, values, err := p.PersonaStats(ctx, title, ps[0].ID, []string{"kills", "best", "none"})
	require.NoError(t, err)
	require.Equal(t, ps[0].Name, name)
	require.Equal(t, []storage.StatValue{{Key: "kills", Value: "7.5000", Rank: 2},
		{Key: "best", Value: "1.0000", Text: "note", Rank: 1}, {Key: "none", Value: "0.0000"}}, values)

	board, err := p.TopStats(ctx, title, "kills", 2, 5, []string{"best"})
	require.NoError(t, err)
	require.Len(t, board, 2)
	// x and z tie at 7.5 for second place; the lower persona ID comes first.
	require.EqualValues(t, 2, board[0].Rank)
	require.EqualValues(t, 2, board[1].Rank)
	require.Equal(t, ps[0].ID, board[0].PersonaID)
	require.Equal(t, "1.0000", board[0].Extra[0].Value)
	require.Equal(t, "0.0000", board[1].Extra[0].Value)

	// 13 comes before 6, although "6" sorts higher as text.
	for i, value := range []string{"6", "13"} {
		require.NoError(t, p.UpdateStats(ctx, title, ps[i].ID, []storage.StatUpdate{{Key: "dunks", Value: value, Add: true}}))
	}
	board, err = p.TopStats(ctx, title, "dunks", 1, 5, nil)
	require.NoError(t, err)
	require.Len(t, board, 2)
	require.Equal(t, "13.0000", board[0].Value)
	require.EqualValues(t, 1, board[0].Rank)
	require.EqualValues(t, 2, board[1].Rank)

	// Stats stay per title.
	_, values, err = p.PersonaStats(ctx, "other-"+suffix, ps[0].ID, []string{"kills"})
	require.NoError(t, err)
	require.Equal(t, "0.0000", values[0].Value)
}

func TestMatchStatsSaveTogether(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	title := "test-" + suffix
	ps := pgtest.Personas(t, p, suffix, "x", "y")
	win := []storage.StatUpdate{{Key: "games", Value: "1", Add: true}}
	games := func(i int) string {
		_, values, err := p.PersonaStats(ctx, title, ps[i].ID, []string{"games"})
		require.NoError(t, err)
		return values[0].Value
	}
	require.Error(t, p.UpdateMatchStats(ctx, title, "a", []storage.PersonaUpdates{{Persona: ps[0].ID, Updates: win},
		{Persona: ps[1].ID, Updates: []storage.StatUpdate{{Key: "games", Value: "many"}}}}))
	require.Equal(t, "0.0000", games(0), "the first player's change was kept after the second failed")
	both := []storage.PersonaUpdates{{Persona: ps[0].ID, Updates: win}, {Persona: ps[1].ID, Updates: win}}
	require.NoError(t, p.UpdateMatchStats(ctx, title, "a", both), "a save that failed can be tried again")
	require.ErrorIs(t, p.UpdateMatchStats(ctx, title, "a", both), storage.ErrMatchSaved)
	require.Equal(t, "1.0000", games(0))
	require.Equal(t, "1.0000", games(1))

	// The first player's next match must not let the old one count again for the second.
	require.NoError(t, p.UpdateMatchStats(ctx, title, "b", both[:1]))
	require.ErrorIs(t, p.UpdateMatchStats(ctx, title, "a", both), storage.ErrMatchSaved)
	require.Equal(t, "2.0000", games(0))
	require.Equal(t, "1.0000", games(1))
	require.NoError(t, p.UpdateMatchStats(ctx, title, "c", both))
	require.Equal(t, "3.0000", games(0))
}

func TestAccountProfile(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	pgtest.Personas(t, p, suffix)
	acct, _, err := p.Account(ctx, "acct"+suffix)
	require.NoError(t, err)
	d, err := p.AccountProfile(ctx, acct.ID)
	require.NoError(t, err)
	require.Empty(t, d)
	require.NoError(t, p.UpdateAccountProfile(ctx, acct.ID, "", map[string]string{"DOBDay": "1", "eaMailFlag": "1"}))
	require.NoError(t, p.UpdateAccountProfile(ctx, acct.ID, suffix+"@example.com", map[string]string{"eaMailFlag": "0"}))
	d, err = p.AccountProfile(ctx, acct.ID)
	require.NoError(t, err)
	require.Equal(t, "1", d["DOBDay"])
	require.Equal(t, "0", d["eaMailFlag"])
	a, _, _ := p.Account(ctx, "acct"+suffix)
	require.Equal(t, suffix+"@example.com", a.Mail)
}

// The account and its profile are kept only when check accepts the account.
func TestCreateAccountWithProfile(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	name, mail := "new"+suffix, "new"+suffix+"@example.com"
	refused := errors.New("synthetic link refusal")
	_, err := p.CreateAccountWithProfile(ctx, storage.Account{Name: name, Hash: "x", Mail: mail},
		map[string]string{"DOBYear": "1990"}, func(storage.Account) error { return refused })
	require.ErrorIs(t, err, refused)
	_, found, err := p.Account(ctx, name)
	require.NoError(t, err)
	require.False(t, found, "a refused check rolls the account back")

	var seen int64
	a, err := p.CreateAccountWithProfile(ctx, storage.Account{Name: name, Hash: "x", Mail: mail},
		map[string]string{"DOBYear": "1990"}, func(a storage.Account) error { seen = a.ID; return nil })
	require.NoError(t, err)
	require.Equal(t, seen, a.ID)
	got, found, err := p.Account(ctx, name)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, a.ID, got.ID)
	d, err := p.AccountProfile(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, "1990", d["DOBYear"])

	_, err = p.CreateAccountWithProfile(ctx, storage.Account{Name: name, Hash: "x"}, nil,
		func(storage.Account) error { return nil })
	require.ErrorIs(t, err, storage.ErrConflict)
}

// Titles answer the same shared row, so an answer sees the earlier one: a
// request GoldenEye declined is not then accepted by TSFP.
func TestFriendAnswersSeeEachOther(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	ps := pgtest.Personas(t, p, suffix, "req", "ans")
	req, ans := ps[0].Name, ps[1].Name
	_, err := p.RequestFriend(ctx, req, ans)
	require.NoError(t, err)
	ok, err := p.AnswerFriend(ctx, ans, req, false)
	require.NoError(t, err)
	require.True(t, ok)
	previous, current, err := p.TSFPFriendship(ctx, ans, req, "accept")
	require.NoError(t, err)
	require.Empty(t, previous)
	require.Empty(t, current, "nothing left to accept")
	ok, err = p.AnswerFriend(ctx, ans, req, true)
	require.NoError(t, err)
	require.False(t, ok)
}

// Blocks from every title share one limit; a refused block is an error, while
// repeating an existing block is not.
func TestBlockLimitIsSharedAndReported(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	names := []string{"owner"}
	for i := range 101 {
		names = append(names, "t"+strconv.Itoa(i)+"x")
	}
	ps := pgtest.Personas(t, p, suffix, names...)
	owner := ps[0].Name
	for _, target := range ps[1:101] {
		changed, err := p.ChangeBuddy(ctx, owner, target.Name, "block")
		require.NoError(t, err)
		require.True(t, changed)
	}
	changed, err := p.ChangeBuddy(ctx, owner, ps[1].Name, "block")
	require.NoError(t, err, "repeating a block is idempotent")
	require.False(t, changed)
	_, err = p.ChangeBuddy(ctx, owner, ps[101].Name, "block")
	require.ErrorIs(t, err, storage.ErrBlockUnavailable)
	ok, err := p.CanContact(ctx, ps[101].Name, owner)
	require.NoError(t, err)
	require.True(t, ok, "the refused block did not apply")
}

// FriendState answers for one pair however many friends either side has, and
// a TSFP removal also drops NASCAR's unread add notice.
func TestFriendStateAndTSFPRemovalCleanup(t *testing.T) {
	p, suffix := pgtest.Open(t)
	ctx := context.Background()
	ps := pgtest.Personas(t, p, suffix, "one", "two", "three")
	one, two, three := ps[0].Name, ps[1].Name, ps[2].Name
	_, err := p.RequestFriend(ctx, one, two)
	require.NoError(t, err)
	state, err := p.FriendState(ctx, one, two)
	require.NoError(t, err)
	require.Equal(t, storage.FriendOutgoing, state)
	state, err = p.FriendState(ctx, two, one)
	require.NoError(t, err)
	require.Equal(t, storage.FriendIncoming, state)
	state, err = p.FriendState(ctx, one, three)
	require.NoError(t, err)
	require.Zero(t, state)

	_, added, err := p.AddBuddy(ctx, "nascar04", three, one, "added")
	require.NoError(t, err)
	require.True(t, added)
	_, queued, err := p.QueueMail(ctx, "nascar04", storage.Mail{From: three, To: one, Kind: "C", Body: "synthetic"})
	require.NoError(t, err)
	require.True(t, queued)
	_, current, err := p.TSFPFriendship(ctx, one, three, "remove")
	require.NoError(t, err)
	require.Empty(t, current)
	mail, err := p.Mailbox(ctx, "nascar04", one)
	require.NoError(t, err)
	require.Len(t, mail, 1, "only the ordinary message is left")
	require.Equal(t, "C", mail[0].Kind)
}
