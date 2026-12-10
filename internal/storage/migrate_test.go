package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// scratchPool creates an empty database beside the test database, so a
// migration can be applied step by step. It skips without CREATEDB.
func scratchPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("REI_NATION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set REI_NATION_TEST_DATABASE_URL to a test PostgreSQL database (scripts/test-postgres)")
	}
	ctx := context.Background()
	// Parse first so URL and keyword DSNs both select the scratch database.
	config, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	admin, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { admin.Close(ctx) })
	var b [4]byte
	rand.Read(b[:])
	name := "rei_migrate_" + hex.EncodeToString(b[:])
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Skipf("cannot create a scratch database: %v", err)
	}
	var pool *pgxpool.Pool
	t.Cleanup(func() {
		if pool != nil {
			pool.Close()
		}
		admin.Exec(ctx, "DROP DATABASE "+name)
	})
	config.ConnConfig.Database = name
	pool, err = pgxpool.NewWithConfig(ctx, config)
	require.NoError(t, err)
	return pool
}

// 0002 merges each title's friends and blocks into one graph without touching
// accounts or personas. Synthetic personas cover every merge rule.
func TestSharedSocialMigrationMergesTitles(t *testing.T) {
	pool := scratchPool(t)
	ctx := context.Background()
	require.NoError(t, migrate(ctx, pool, 1))
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}
	exec("INSERT INTO eanation.accounts (name,password_hash,mail,loc) VALUES ('acct','x','','')")
	for _, name := range []string{"ann", "ben", "cat", "dan", "eve", "fay"} {
		exec("INSERT INTO eanation.personas (account_id,name) SELECT id,$1 FROM eanation.accounts", name)
	}
	buddy := func(title, a, b, inviter string, accepted bool) {
		exec("INSERT INTO eanation.buddies (title,a,b,inviter,accepted) VALUES ($1,$2,$3,$4,$5)", title, a, b, inviter, accepted)
	}
	buddy("nascar04", "ann", "ben", "ann", true) // friends in one title,
	buddy("gera", "ann", "ben", "ben", false)    // pending in another: friends
	buddy("gera", "ann", "cat", "ann", false)    // requested both ways
	buddy("tsfp", "ann", "cat", "cat", false)    // in different titles: friends
	buddy("tsfp", "ben", "cat", "cat", false)    // one request: stays pending
	buddy("gera", "ben", "dan", "dan", false)
	buddy("tsfp", "ben", "dan", "dan", false) // the same request twice: one row
	buddy("nascar04", "dan", "eve", "dan", true)
	exec("INSERT INTO eanation.ignored (title,owner,target) VALUES ('gera','eve','dan'),('tsfp','eve','dan'),('tsfp','fay','ann')")
	exec(`INSERT INTO eanation.mailbox (title,sender,recipient,kind,body) VALUES
		('nascar04','dan','eve','C','x'),('nascar04','ann','ben','C','y')`)

	require.NoError(t, migrate(ctx, pool, 0))

	rows, err := pool.Query(ctx, "SELECT a,b,inviter,accepted FROM eanation.buddies ORDER BY a,b")
	require.NoError(t, err)
	type row struct {
		A, B, Inviter string
		Accepted      bool
	}
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	require.NoError(t, err)
	require.Equal(t, []row{
		{"ann", "ben", "ann", true},
		{"ann", "cat", "ann", true},
		{"ben", "cat", "cat", false},
		{"ben", "dan", "dan", false},
	}, got, "dan and eve's friendship ends with eve's block")
	var blocks, mail, personas int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM eanation.ignored").Scan(&blocks))
	require.Equal(t, 2, blocks, "one block per pair")
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM eanation.mailbox").Scan(&mail))
	require.Equal(t, 1, mail, "mail between blocked personas is dropped")
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM eanation.personas").Scan(&personas))
	require.Equal(t, 6, personas)

	// Migrating again is a no-op, and a newer schema is refused.
	require.NoError(t, migrate(ctx, pool, 0))
	_, err = pool.Exec(ctx, "INSERT INTO eanation.schema_migrations (version) VALUES (999)")
	require.NoError(t, err)
	require.ErrorContains(t, migrate(ctx, pool, 0), "newer than this binary")
}

func TestMigrationNamesAreNumbered(t *testing.T) {
	list, err := migrationList()
	require.NoError(t, err)
	require.NotEmpty(t, list)
	require.Equal(t, "0001_initial.sql", list[0].name)
}

// A database the earlier startup code created has the 0001 schema but no
// version table; 0001 must apply over it unchanged.
func TestMigrationAdoptsUnversionedDatabase(t *testing.T) {
	pool := scratchPool(t)
	ctx := context.Background()
	initial, err := migrations.ReadFile("migrations/0001_initial.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(initial))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO eanation.accounts (name,password_hash,mail,loc) VALUES ('acct','x','','')`)
	require.NoError(t, err)
	require.NoError(t, migrate(ctx, pool, 0))
	var version, accounts int
	require.NoError(t, pool.QueryRow(ctx, "SELECT max(version) FROM eanation.schema_migrations").Scan(&version))
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM eanation.accounts").Scan(&accounts))
	list, err := migrationList()
	require.NoError(t, err)
	require.Equal(t, len(list), version)
	require.Equal(t, 1, accounts)
}
