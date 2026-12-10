// Package pgtest opens the PostgreSQL database named by
// REI_NATION_TEST_DATABASE_URL for tests and makes synthetic personas.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

// Open migrates and opens the test database, skipping when none is set, and
// returns a random suffix so names from different runs never collide.
func Open(t testing.TB) (*storage.Postgres, string) {
	t.Helper()
	dsn := os.Getenv("REI_NATION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set REI_NATION_TEST_DATABASE_URL to a test PostgreSQL database (scripts/test-postgres)")
	}
	p, err := storage.Open(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	return p, Suffix()
}

// Suffix is a short random hex string.
func Suffix() string {
	var b [4]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Personas creates one account named "acct"+suffix holding a persona for each
// name+suffix and returns them in order.
func Personas(t testing.TB, p *storage.Postgres, suffix string, names ...string) []storage.Persona {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, p.CreateAccount(ctx, storage.Account{Name: "acct" + suffix, Hash: "x"}))
	acct, ok, err := p.Account(ctx, "acct"+suffix)
	require.NoError(t, err)
	require.True(t, ok)
	var out []storage.Persona
	for _, n := range names {
		require.NoError(t, p.CreatePersona(ctx, acct.ID, n+suffix))
		persona, ok, err := p.PersonaByName(ctx, n+suffix)
		require.NoError(t, err)
		require.True(t, ok, "persona %s", n)
		out = append(out, persona)
	}
	return out
}
