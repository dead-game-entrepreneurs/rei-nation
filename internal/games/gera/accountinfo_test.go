package gera

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/fesl"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

// memProfiles adds account profiles and password changes to memStore.
type memProfiles struct {
	*memStore
	profiles map[int64]map[string]string
}

func (s *memProfiles) AccountProfile(_ context.Context, id int64) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.profiles[id] {
		out[k] = v
	}
	return out, nil
}

func (s *memProfiles) UpdateAccountProfile(ctx context.Context, id int64, mail string, details map[string]string) error {
	_, err := s.UpdateAccountSettings(ctx, storage.Account{ID: id}, "", mail, details)
	return err
}

func (s *memProfiles) UpdateAccountSettings(_ context.Context, current storage.Account, hash, mail string,
	details map[string]string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, a := range s.accounts {
		if a.ID != current.ID {
			continue
		}
		if hash != "" {
			if a.Hash != current.Hash {
				return false, nil
			}
			a.Hash = hash
		}
		if mail == conflictMail {
			return false, storage.ErrConflict
		}
		if mail != "" {
			a.Mail = mail
		}
		s.accounts[key] = a
	}
	if s.profiles[current.ID] == nil {
		s.profiles[current.ID] = map[string]string{}
	}
	for k, v := range details {
		s.profiles[current.ID][k] = v
	}
	return true, nil
}

// conflictMail is an address the test store reports as used by another account.
const conflictMail = "taken@example.com"

func TestAccountOptions(t *testing.T) {
	store := &memProfiles{memStore: newMemStore(), profiles: map[int64]map[string]string{}}
	s := Definition(false).New(title.Env{PublicIP: netip.MustParseAddr("192.0.2.10"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: store}).(*server)
	_, conn, cleanup := dialHandler(t, s)
	defer cleanup()
	seq := uint32(0xc0000000)
	call := func(txn string, fields ...fesl.Field) fesl.Message {
		t.Helper()
		seq++
		require.NoError(t, fesl.Encode("acct", seq, txn, fields...).Write(conn))
		f, err := aries.Read(conn)
		require.NoError(t, err)
		return fesl.Decode(f)
	}
	errorCode := func(m fesl.Message) string { v, _ := m.Get("errorCode"); return v }

	require.Equal(t, strconv.Itoa(errNotAuthenticated), errorCode(call("GetAccount")), "GetAccount before login errorCode")
	call("AddAccount", field("name", "bond"), field("password", "pw-1"), field("email", "bond@example.com"),
		field("countryCode", "US"), field("DOBDay", "13"), field("DOBMonth", "4"), field("DOBYear", "1970"),
		field("eaMailFlag", "1"), field("thirdPartyMailFlag", "0"))
	call("Login", field("name", "bond"), field("password", "pw-1"))

	info := call("GetAccount")
	for k, want := range map[string]string{"name": "bond", "email": "bond@example.com", "countryCode": "US",
		"countryDesc": "United States", "DOBDay": "13", "DOBMonth": "4", "DOBYear": "1970", "eaMailFlag": "1",
		"thirdPartyMailFlag": "0"} {
		got, _ := info.Get(k)
		assert.Equal(t, want, got, "GetAccount %s", k)
	}

	require.Empty(t, errorCode(call("UpdateAccount", field("email", "007@example.com"), field("eaMailFlag", "0"))),
		"UpdateAccount errorCode")
	email, _ := call("GetAccount").Get("email")
	require.Equal(t, "007@example.com", email, "email after update")
	require.Equal(t, strconv.Itoa(errBadPassword),
		errorCode(call("UpdateAccount", field("password", "wrong"), field("newPassword", "pw-2"))),
		"password change with a wrong password errorCode")
	require.Empty(t, errorCode(call("UpdateAccount", field("password", "pw-1"), field("newPassword", "pw-2"))),
		"password change errorCode")
	require.Empty(t, errorCode(call("Login", field("name", "bond"), field("password", "pw-2"))),
		"login with the new password errorCode")

	// A rejected update changes nothing, including a valid password change.
	require.Equal(t, strconv.Itoa(errMissingField), errorCode(call("UpdateAccount", field("password", "pw-2"),
		field("newPassword", "pw-3"), field("email", "not an address"))), "invalid email errorCode")
	require.Equal(t, strconv.Itoa(errDuplicate), errorCode(call("UpdateAccount", field("password", "pw-2"),
		field("newPassword", "pw-3"), field("email", conflictMail))), "conflicting email errorCode")
	require.Empty(t, errorCode(call("Login", field("name", "bond"), field("password", "pw-2"))),
		"rejected update changed the password: login errorCode")
}
