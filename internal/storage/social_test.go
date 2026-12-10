package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// A friendship list merged past the 100-row roster cap still reaches every
// friend for presence; only the roster shows 100.
func TestAcceptedFriendsIsNotCapped(t *testing.T) {
	dsn := os.Getenv("REI_NATION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set REI_NATION_TEST_DATABASE_URL to a test PostgreSQL database (scripts/test-postgres)")
	}
	ctx := context.Background()
	p, err := Open(ctx, dsn)
	require.NoError(t, err)
	defer p.Close()
	var b [4]byte
	rand.Read(b[:])
	suffix := hex.EncodeToString(b[:])
	require.NoError(t, p.CreateAccount(ctx, Account{Name: "acct" + suffix, Hash: "x"}))
	acct, _, err := p.Account(ctx, "acct"+suffix)
	require.NoError(t, err)
	owner := "owner" + suffix
	require.NoError(t, p.CreatePersona(ctx, acct.ID, owner))
	// Rows are written directly, as migration 0002 can leave them.
	for i := range 101 {
		friend := "f" + strconv.Itoa(i) + suffix
		require.NoError(t, p.CreatePersona(ctx, acct.ID, friend))
		_, err := p.pool.Exec(ctx, "INSERT INTO eanation.buddies (a,b,inviter,accepted) VALUES ($1,$2,$1,true)",
			min(owner, friend), max(owner, friend))
		require.NoError(t, err)
	}
	all, err := p.AcceptedFriends(ctx, owner)
	require.NoError(t, err)
	require.Len(t, all, 101)
	roster, err := p.Friends(ctx, owner)
	require.NoError(t, err)
	require.Len(t, roster, 100)
	state, err := p.FriendState(ctx, owner, "f100"+suffix)
	require.NoError(t, err)
	require.Equal(t, FriendAccepted, state)
}
