package storage

import (
	"context"
	"embed"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migrations are applied in filename order; each name starts with its version
// number (0001_initial.sql, 0002_..., with no gaps).
//
//go:embed migrations/*.sql
var migrations embed.FS

// migrationLock is the pg_advisory_xact_lock key the earlier startup code
// also used, so an old and a new binary never initialize at once.
const migrationLock = 1249901214

type migration struct {
	version int
	name    string
}

func migrationList() ([]migration, error) {
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return nil, err
	}
	list := make([]migration, 0, len(entries))
	for i, entry := range entries {
		version, err := strconv.Atoi(strings.SplitN(entry.Name(), "_", 2)[0])
		if err != nil {
			return nil, fmt.Errorf("storage: migration %s: bad version prefix", entry.Name())
		}
		if version != i+1 {
			return nil, fmt.Errorf("storage: migration %s: expected version %d", entry.Name(), i+1)
		}
		list = append(list, migration{version, entry.Name()})
	}
	return list, nil
}

// migrate applies pending migrations up to target (all when target is 0) and
// their version records in one transaction. A database migrated by a newer
// binary is refused rather than run against an older schema.
func migrate(ctx context.Context, pool *pgxpool.Pool, target int) error {
	list, err := migrationList()
	if err != nil {
		return err
	}
	if target == 0 || target > len(list) {
		target = len(list)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(migrationLock)); err != nil {
		return err
	}
	for _, stmt := range []string{"CREATE SCHEMA IF NOT EXISTS eanation", `CREATE TABLE IF NOT EXISTS eanation.schema_migrations (
		version integer PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`} {
		if _, err = tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	var current int
	if err = tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM eanation.schema_migrations`).Scan(&current); err != nil {
		return err
	}
	if current > len(list) {
		return fmt.Errorf("storage: database schema version %d is newer than this binary (%d)", current, len(list))
	}
	for _, m := range list[min(current, target):target] {
		sql, err := migrations.ReadFile("migrations/" + m.name)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("storage: migration %s: %w", m.name, err)
		}
		if _, err = tx.Exec(ctx, `INSERT INTO eanation.schema_migrations (version) VALUES ($1)`, m.version); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
