// Package storage owns the PostgreSQL state of every title. Accounts,
// personas, profiles, friends and blocks are shared by all titles; stats,
// reports, mail and title content are kept per title. The schema lives in
// embedded migrations under migrations/.
package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrConflict = errors.New("identity already exists")

type Account struct {
	ID   int64
	Name string
	Hash string
	Mail string
	Loc  string
}

type Persona struct {
	ID   int64
	Name string
}

type IdentityStore interface {
	CreateAccount(context.Context, Account) error
	Account(context.Context, string) (Account, bool, error)
	CreatePersona(context.Context, int64, string) error
	Personas(context.Context, int64) ([]Persona, error)
}

type Postgres struct {
	pool *pgxpool.Pool
}

func Open(ctx context.Context, dsn string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL configuration")
	}
	p := &Postgres{pool: pool}
	if err := p.initialize(ctx); err != nil {
		p.Close()
		return nil, fmt.Errorf("initialize Rei Nation database: %w", err)
	}
	return p, nil
}

func (p *Postgres) Close() { p.pool.Close() }

func (p *Postgres) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }

func (p *Postgres) initialize(ctx context.Context) error {
	return migrate(ctx, p.pool, 0)
}

func (p *Postgres) FindPersona(ctx context.Context, name string) (string, bool, error) {
	var canonical string
	err := p.pool.QueryRow(ctx, "SELECT name FROM eanation.personas WHERE lower(name) = lower($1) AND deleted_at IS NULL", name).Scan(&canonical)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return canonical, err == nil, err
}

func (p *Postgres) CreateAccount(ctx context.Context, a Account) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO eanation.accounts (name, password_hash, mail, loc)
		VALUES ($1, $2, $3, $4)`, a.Name, a.Hash, a.Mail, a.Loc)
	return conflict(err)
}

func (p *Postgres) Account(ctx context.Context, name string) (Account, bool, error) {
	var a Account
	err := p.pool.QueryRow(ctx, `SELECT id, name, password_hash, mail, loc FROM eanation.accounts
		WHERE lower(name) = lower($1)`, name).Scan(&a.ID, &a.Name, &a.Hash, &a.Mail, &a.Loc)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, false, nil
	}
	return a, err == nil, err
}

func (p *Postgres) CreatePersona(ctx context.Context, id int64, name string) error {
	_, err := p.pool.Exec(ctx, "INSERT INTO eanation.personas (account_id, name) VALUES ($1, $2)", id, name)
	return conflict(err)
}

func (p *Postgres) Personas(ctx context.Context, id int64) ([]Persona, error) {
	rows, err := p.pool.Query(ctx, "SELECT id, name FROM eanation.personas WHERE account_id = $1 AND deleted_at IS NULL ORDER BY name", id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Persona])
}

func conflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrConflict
	}
	return err
}
